package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/sys/windows"
)

// Use the system Appx module for the current user only. Neither the file
// path nor the precise package full name is interpolated into a script.
func runClaudeAppx(action, value string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	dir := filepath.Join(system, "WindowsPowerShell", "v1.0")
	script := `$ErrorActionPreference='Stop'
Import-Module "$PSHOME\Modules\Appx\Appx.psd1"
`
	switch action {
	case "check":
		script += `Get-Command -Module Appx -Name Add-AppxPackage,Remove-AppxPackage -ErrorAction Stop | Out-Null`
	case "remove":
		script += `Remove-AppxPackage -Package $env:AIBJ_CLAUDE_PACKAGE`
	case "install":
		script += `Add-AppxPackage -Path $env:AIBJ_CLAUDE_PACKAGE`
	default:
		return errors.New("未知的 Claude 安装操作")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "AIBJ_CLAUDE_PACKAGE="+value)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("Windows 无法完成 Claude 安装包变更：%w", err)
	}
	return nil
}

func verifyRegisteredClaude(expected string, offline bool) error {
	name, err := storePackage(claudeFamily, false)
	if err != nil {
		return err
	}
	if name != expected {
		return errors.New("Claude 注册版本或架构不符")
	}
	resources, err := claudeResources()
	if err != nil {
		return err
	}
	if !populatedFile(filepath.Join(resources, "app.asar")) || preseeded(resources) != offline {
		return errors.New("未能确认 Claude 安装内容")
	}
	return nil
}

// The caller holds the verified offline MSIX open throughout. Only the exact
// native version of a standard installation can enter the removal path.
func reinstallClaudeDesktop(ctx context.Context, path, version string, report desktopProgress) error {
	platform, err := claudeDesktopPlatform("windows", runtime.GOARCH)
	if err != nil {
		return err
	}
	arch := "x64"
	if runtime.GOARCH == "arm64" {
		arch = "arm64"
	}
	expected := "Claude_" + version + ".0_" + arch + "__pzs8sxrjxfjjc"
	if err := verifyRegisteredClaude(expected, false); err != nil {
		return err
	}
	if err := runClaudeAppx("check", ""); err != nil {
		return errors.New("Windows 应用安装服务不可用，已保留当前版本")
	}
	report(0, "正在准备同版本 Claude 标准包，以便安装失败时恢复…")
	standard, err := latestClaudeDesktop(ctx, nil, claudeFromMirror, platform)
	if err != nil {
		return err
	}
	if standard.version != version {
		return errors.New("镜像版本已变化，已保留原应用，请重新安装")
	}
	fallback, err := downloadClaudeRelease(ctx, standard, filepath.Dir(path), report)
	if err != nil {
		return err
	}
	if err := os.WriteFile(fallback+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0600); err != nil {
		return err
	}
	identity := func(p string) error {
		return checkMSIXRelease(p, runtime.GOARCH, claudeMSIXName, claudeMSIXPublisher, version, false)
	}
	return withVerifiedMSIX(ctx, fallback, identity, func(*uint16) error {
		data, err := claudeDesktopDataDir()
		if err != nil {
			return err
		}
		action, err := windowsOfflinePlan(version)
		if err != nil {
			return err
		}
		if action != reinstallClaude {
			return errors.New("Claude 安装状态已变化，已保留当前版本")
		}
		app, err := installedPackage(claudeFamily, false)
		if err != nil {
			return err
		}
		if _, err := app.processes(true); err != nil {
			return err
		}
		report(100, "正在备份资料并重装同版本 Claude，请勿关闭助手…")
		removed := false
		return replaceClaudeMSIX(ctx, data, claudeReinstallOps{
			remove: func() error {
				if err := verifyRegisteredClaude(expected, false); err != nil {
					return err
				}
				if err := runClaudeAppx("remove", expected); err != nil {
					return err
				}
				removed = true
				return nil
			},
			install: func() error {
				if err := runClaudeAppx("install", path); err != nil {
					return err
				}
				return verifyRegisteredClaude(expected, true)
			},
			rollback: func() error {
				name, err := storePackage(claudeFamily, false)
				if err != nil {
					return err
				}
				if name != "" {
					if name != expected {
						return errors.New("当前安装版本已变化，已停止恢复")
					}
					if err := verifyRegisteredClaude(expected, false); !removed || err == nil {
						return err
					}
					if err := runClaudeAppx("remove", expected); err != nil {
						return err
					}
				}
				if err := runClaudeAppx("install", fallback); err != nil {
					return err
				}
				return verifyRegisteredClaude(expected, false)
			},
		})
	})
}
