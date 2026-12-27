package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"golang.org/x/sys/windows"
)

const (
	claudeFamily        = "Claude_pzs8sxrjxfjjc"
	claudeMSIXName      = "Claude"
	claudeMSIXPublisher = `CN="Anthropic, PBC", O="Anthropic, PBC", L=San Francisco, S=California, C=US, SERIALNUMBER=4860621, OID.2.5.4.15=Private Organization, OID.1.3.6.1.4.1.311.60.2.1.2=Delaware, OID.1.3.6.1.4.1.311.60.2.1.3=US`
)

// The MSIX keeps its 3P data under %LOCALAPPDATA%\Claude-3p on Windows 11.
func claudeDesktopDataDir() (string, error) {
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", err
	}
	return filepath.Join(local, "Claude-3p"), nil
}

func claudeDesktopInstalled() (bool, error) {
	name, err := storePackage(claudeFamily, false)
	return name != "", err
}

func checkClaudeInstaller(path string) error {
	return checkPackageIdentity(path, runtime.GOARCH, claudeMSIXName, claudeMSIXPublisher)
}

// Open the verified MSIX with App Installer and wait until Windows registers
// the package for this user, as with the ChatGPT installer.
func installClaudeDesktop(ctx context.Context, path string, report desktopProgress) error {
	zone := "[ZoneTransfer]\r\nZoneId=3\r\n"
	if err := os.WriteFile(path+":Zone.Identifier", []byte(zone), 0600); err != nil {
		return fmt.Errorf("无法标记安装包的下载来源：%w", err)
	}
	if err := verifyAndOpenMSIX(ctx, path, checkClaudeInstaller); err != nil {
		return fmt.Errorf("无法验证或打开 Claude 安装包：%w", err)
	}
	report(100, "请在 Windows 安装窗口点「安装」，装好后将自动继续。")
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	timeout := time.NewTimer(15 * time.Minute)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return errors.New("尚未检测到已安装的 Claude 桌面版。请完成安装后再点「安装并配置」")
		case <-ticker.C:
			if ok, err := claudeDesktopInstalled(); err != nil || ok {
				return err
			}
		}
	}
}

func restartClaudeDesktop() error {
	app, err := installedPackage(claudeFamily, false)
	if err != nil {
		return err
	}
	return app.relaunch()
}
