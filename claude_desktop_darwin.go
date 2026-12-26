package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const claudeAppRequirement = `-R=anchor apple generic and identifier "com.anthropic.claudefordesktop" and certificate leaf[subject.OU] = "Q6L2SF6YDW"`

func claudeDesktopDataDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "Claude-3p"), nil
}

func verifyClaudeApp(app string) error {
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", claudeAppRequirement, app).CombinedOutput(); err != nil {
		return fmt.Errorf("不是 Anthropic 签名的 Claude：%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func claudeAppCandidates() []string {
	home, _ := os.UserHomeDir()
	return []string{"/Applications/Claude.app", filepath.Join(home, "Applications", "Claude.app")}
}

func claudeDesktopApp() string {
	for _, app := range claudeAppCandidates() {
		if info, err := os.Stat(app); err == nil && info.IsDir() && verifyClaudeApp(app) == nil {
			return app
		}
	}
	return ""
}

func claudeDesktopInstalled() (bool, error) { return claudeDesktopApp() != "", nil }

// Anthropic signs and notarizes the DMG contents. Copy the verified app into
// ~/Applications, which needs no administrator password.
func installClaudeDesktop(ctx context.Context, image string, report desktopProgress) error {
	report(100, "正在核对 Claude 安装包…")
	mount, err := os.MkdirTemp("", "aibj-claude-mount-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(mount)
	if out, err := exec.CommandContext(ctx, "/usr/bin/hdiutil", "attach", "-readonly", "-nobrowse", "-mountpoint", mount, image).CombinedOutput(); err != nil {
		return fmt.Errorf("无法打开 Claude 安装包：%s", strings.TrimSpace(string(out)))
	}
	defer exec.Command("/usr/bin/hdiutil", "detach", mount).Run()
	source := filepath.Join(mount, "Claude.app")
	if info, err := os.Lstat(source); err != nil || !info.IsDir() {
		return errors.New("Claude 安装包中没有 Claude.app")
	}
	if err := verifyClaudeApp(source); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	apps := filepath.Join(home, "Applications")
	dest := filepath.Join(apps, "Claude.app")
	if _, err := os.Lstat(dest); err == nil {
		return errors.New("已有未通过签名校验的 " + dest + "，已保留。请先移到废纸篓再重试")
	}
	if err := os.MkdirAll(apps, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(apps, ".aibj-claude-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	report(100, "正在安装 Claude 桌面版…")
	copied := filepath.Join(stage, "Claude.app")
	if out, err := exec.CommandContext(ctx, "/usr/bin/ditto", source, copied).CombinedOutput(); err != nil {
		return fmt.Errorf("复制 Claude 失败：%s", strings.TrimSpace(string(out)))
	}
	if err := verifyClaudeApp(copied); err != nil {
		return err
	}
	return os.Rename(copied, dest)
}

// Quit Claude through its own quit path, then reopen it so the new
// configuration is read at launch.
func restartClaudeDesktop() error {
	app := claudeDesktopApp()
	if app == "" {
		return errors.New("未找到 Claude 桌面版")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	quit := `tell application id "com.anthropic.claudefordesktop" to if it is running then quit`
	_ = exec.CommandContext(ctx, "/usr/bin/osascript", "-e", quit).Run()
	for ctx.Err() == nil {
		if exec.CommandContext(ctx, "/usr/bin/pgrep", "-xq", "Claude").Run() != nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if ctx.Err() != nil {
		return errors.New("等待 Claude 退出超时，请手动退出后重新打开")
	}
	return exec.Command("/usr/bin/open", app).Run()
}

// The DMG is checked through the app's code signature after mounting.
func checkClaudeInstaller(string) error { return nil }
