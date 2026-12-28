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

	"golang.org/x/sys/unix"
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
	return []string{systemClaude, filepath.Join(home, "Applications", "Claude.app")}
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

func claudeResources() (string, error) {
	app := claudeDesktopApp()
	if app == "" {
		return "", errors.New("未找到 Claude 桌面版")
	}
	return filepath.Join(app, "Contents", "Resources"), nil
}

func probeClaudeComponents(ctx context.Context) bool { return httpComponentProbe(ctx, nil) }

func macClaudeVersion(app string) (string, error) {
	b, err := exec.Command("/usr/bin/plutil", "-extract", "CFBundleShortVersionString", "raw", filepath.Join(app, "Contents", "Info.plist")).Output()
	v := strings.TrimSpace(string(b))
	if err != nil || !claudeDesktopVersion.MatchString(v) {
		return "", errors.New("无法核对 Claude 版本")
	}
	return v, nil
}

func macClaudeDestination(offline bool, version string) (string, bool, error) {
	if offline {
		if app := claudeDesktopApp(); app != "" {
			info, err := os.Lstat(app)
			if err != nil || !info.IsDir() {
				return "", false, errors.New("Claude 应用路径异常，已保留原应用")
			}
			current, err := macClaudeVersion(app)
			if err != nil {
				return "", false, err
			}
			return app, true, offlineUpgradeAllowed(current, version, true)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false, err
	}
	dest := filepath.Join(home, "Applications", "Claude.app")
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return "", false, errors.New("已有 " + dest + "，已保留原应用")
	}
	return dest, false, nil
}

func offlinePreflight(cache string, release claudeDesktopRelease) error {
	dest, _, err := macClaudeDestination(true, release.version)
	if err != nil {
		return err
	}
	apps := filepath.Dir(dest)
	if dest != systemClaude && (os.MkdirAll(apps, 0755) != nil || unix.Access(apps, unix.W_OK|unix.X_OK) != nil) {
		return errors.New("没有应用程序目录的写入权限，未更改 Claude")
	}
	var a, c unix.Statfs_t
	if unix.Statfs(cache, &c) != nil || unix.Statfs(apps, &a) != nil {
		return errors.New("无法检查安装所需的磁盘空间")
	}
	need := uint64(release.size)
	if a.Fsid == c.Fsid {
		need += offlineInstallSpace
	}
	if c.Bavail*uint64(c.Bsize) < need || a.Bavail*uint64(a.Bsize) < offlineInstallSpace {
		return errOfflineSpace
	}
	return nil
}

// RENAME_SWAP leaves the old bundle at the private staging path until
// verification finishes. Preserve it there if rollback also fails.
func swapClaudeBundle(staged, dest string, verify func(string) error, swap func(string, string) error) (keepBackup bool, err error) {
	if err = swap(staged, dest); err != nil {
		return false, err
	}
	if err = verify(dest); err != nil {
		if rollback := swap(staged, dest); rollback != nil {
			return true, fmt.Errorf("校验失败，旧版保留在 %s，未能自动恢复：%w", staged, rollback)
		}
		return false, fmt.Errorf("校验失败，已恢复旧版：%w", err)
	}
	return false, nil
}

func installClaudeDesktop(ctx context.Context, image string, report desktopProgress, version string, offline bool) error {
	report(100, "正在核对 Claude 安装包…")
	mount, err := os.MkdirTemp("", "aibj-claude-mount-")
	if err != nil {
		return err
	}
	defer os.Remove(mount)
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
	if offline {
		v, err := macClaudeVersion(source)
		if err != nil || v != version || !preseeded(filepath.Join(source, "Contents", "Resources")) {
			return errors.New("Claude 离线包的版本或预装组件不符")
		}
	}
	dest, replace, err := macClaudeDestination(offline, version)
	if err != nil {
		return err
	}
	apps := filepath.Dir(dest)
	if err := os.MkdirAll(apps, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(apps, ".aibj-claude-")
	if replace && dest == systemClaude && errors.Is(err, os.ErrPermission) {
		return authorizeClaudeReplacement(ctx, source, dest, version, report)
	}
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(stage)
		}
	}()
	report(100, "正在安装 Claude 桌面版…")
	copied := filepath.Join(stage, "Claude.app")
	if out, err := exec.CommandContext(ctx, "/usr/bin/ditto", source, copied).CombinedOutput(); err != nil {
		return fmt.Errorf("复制 Claude 失败：%s", strings.TrimSpace(string(out)))
	}
	if err := verifyClaudeApp(copied); err != nil {
		return err
	}
	if !replace {
		return unix.RenamexNp(copied, dest, unix.RENAME_EXCL)
	}
	// Stage and verify the full copy before interrupting the running app.
	if err := quitClaudeDesktop(ctx); err != nil {
		return err
	}
	if current, ok, err := macClaudeDestination(true, version); err != nil || !ok || current != dest {
		return errors.New("Claude 安装状态已变化，保留现有应用")
	}
	var denied bool
	keep, err = swapClaudeBundle(copied, dest, verifyClaudeApp, func(a, b string) error {
		err := unix.RenamexNp(a, b, unix.RENAME_SWAP)
		denied = errors.Is(err, os.ErrPermission)
		return err
	})
	if denied && !keep && dest == systemClaude {
		if err := os.RemoveAll(stage); err != nil {
			return err
		}
		return authorizeClaudeReplacement(ctx, source, dest, version, report)
	}
	return err
}

// Quit Claude through its own quit path, then reopen it so the new
// configuration is read at launch.
func restartClaudeDesktop() error {
	app := claudeDesktopApp()
	if app == "" {
		return errors.New("未找到 Claude 桌面版")
	}
	if err := quitClaudeDesktop(context.Background()); err != nil {
		return err
	}
	return exec.Command("/usr/bin/open", app).Run()
}

func quitClaudeDesktop(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 40*time.Second)
	defer cancel()
	quit := `tell application id "com.anthropic.claudefordesktop" to if it is running then quit`
	_ = exec.CommandContext(ctx, "/usr/bin/osascript", "-e", quit).Run()
	for ctx.Err() == nil {
		err := exec.CommandContext(ctx, "/usr/bin/pgrep", "-xq", "Claude").Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return nil
		}
		if err != nil {
			return errors.New("无法确认 Claude 已退出")
		}
		time.Sleep(500 * time.Millisecond)
	}
	if ctx.Err() != nil {
		return errors.New("等待 Claude 退出超时，请手动退出后重新打开")
	}
	return nil
}

// The DMG is checked through the app's code signature after mounting.
func checkClaudeInstaller(string) error { return nil }
