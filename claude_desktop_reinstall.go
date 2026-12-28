package main

import (
	"context"
	"errors"
	"fmt"
	"os"
)

type windowsOfflineAction int

const (
	upgradeClaude windowsOfflineAction = iota
	reinstallClaude
	keepClaude
)

func allowClaudeReinstall(build uint32, productType byte) bool {
	const workstation = 1 // VER_NT_WORKSTATION
	return productType == workstation && build >= 22000
}

func planWindowsOffline(current, target string, canReinstall, preseed bool) (windowsOfflineAction, error) {
	if err := offlineUpgradeAllowed(current, target, true); err != nil {
		return keepClaude, err
	}
	if current == "" || current != target+".0" {
		return upgradeClaude, nil
	}
	if preseed {
		return keepClaude, nil
	}
	if !canReinstall {
		return keepClaude, errors.New("此系统只能升级到更高版本的 Claude 离线版，已保留当前版本")
	}
	return reinstallClaude, nil
}

// Move the whole profile on its own volume, including history, permissions
// and any large VM files. Never merge or overwrite a newly created profile.
const claudeBackupSuffix = ".aibj-before-reinstall"

func restoreClaudeProfile(data string) error {
	backup := data + claudeBackupSuffix
	info, err := os.Lstat(backup)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := os.Lstat(data); !errors.Is(err, os.ErrNotExist) || !info.IsDir() {
		return fmt.Errorf("未覆盖现有资料，Claude 原资料备份保留在 %s", backup)
	}
	if err := os.Rename(backup, data); err != nil {
		return fmt.Errorf("无法恢复 Claude 资料，备份保留在 %s：%w", backup, err)
	}
	return nil
}

type claudeReinstallOps struct {
	remove, install, rollback func() error
}

// Both installers are verified and held open before entering this section.
// Once unregistered, complete the transaction even if the caller cancels.
func replaceClaudeMSIX(ctx context.Context, data string, ops claudeReinstallOps) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(data)
	if err != nil || !info.IsDir() {
		return errors.New("无法确认 Claude 资料目录，未卸载应用")
	}
	backup := data + claudeBackupSuffix
	if _, err := os.Lstat(backup); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("无法创建 Claude 备份，未卸载应用，请检查 %s", backup)
	}
	if err := os.Rename(data, backup); err != nil {
		return fmt.Errorf("无法备份 Claude 资料，未卸载应用：%w", err)
	}
	defer func() {
		if restore := restoreClaudeProfile(data); restore != nil {
			err = errors.Join(err, restore)
		}
	}()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err = ops.remove(); err == nil {
		err = ops.install()
	}
	if err == nil {
		return nil
	}
	if rollback := ops.rollback(); rollback != nil {
		return errors.Join(err, fmt.Errorf("未能自动恢复 Claude 标准版：%w", rollback))
	}
	return fmt.Errorf("未能改装离线版，已保留或恢复标准版：%w", err)
}
