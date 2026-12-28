package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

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

func claudeResources() (string, error) {
	app, err := installedPackage(claudeFamily, false)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(app.exe), "resources"), nil
}

func currentClaudeVersion() (string, error) {
	name, err := storePackage(claudeFamily, false)
	if err != nil || name == "" {
		return "", err
	}
	return registeredClaudeVersion(name)
}

func offlinePreflight(cache string, release claudeDesktopRelease) error {
	current, err := currentClaudeVersion()
	if err != nil {
		return err
	}
	if err := offlineUpgradeAllowed("windows", current, release.version); err != nil {
		return err
	}
	apps, err := windows.GetWindowsDirectory()
	if err != nil {
		return err
	}
	need := uint64(release.size)
	if strings.EqualFold(filepath.VolumeName(cache), filepath.VolumeName(apps)) {
		need += offlineInstallSpace
	}
	for _, v := range []struct {
		dir  string
		size uint64
	}{{cache, need}, {apps, offlineInstallSpace}} {
		var available uint64
		if err := windows.GetDiskFreeSpaceEx(windows.StringToUTF16Ptr(v.dir), &available, nil, nil); err != nil {
			return err
		}
		if available < v.size {
			return errOfflineSpace
		}
	}
	return nil
}

func stopForClaudeUpgrade(version string) error {
	current, err := currentClaudeVersion()
	if err != nil || current == "" {
		return err
	}
	if err := offlineUpgradeAllowed("windows", current, version); err != nil {
		return err
	}
	app, err := installedPackage(claudeFamily, false)
	if err != nil {
		return err
	}
	_, err = app.processes(true)
	return err
}

// Open the verified MSIX with App Installer and wait until Windows registers
// the package for this user, as with the ChatGPT installer.
func installClaudeDesktop(ctx context.Context, path string, report desktopProgress, version string, offline bool) error {
	zone := "[ZoneTransfer]\r\nZoneId=3\r\n"
	if err := os.WriteFile(path+":Zone.Identifier", []byte(zone), 0600); err != nil {
		return fmt.Errorf("无法标记安装包的下载来源：%w", err)
	}
	var beforeOpen func() error
	if offline {
		beforeOpen = func() error { return stopForClaudeUpgrade(version) }
	}
	if err := openVerifiedMSIX(ctx, path, checkClaudeInstaller, beforeOpen); err != nil {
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
			current, err := currentClaudeVersion()
			if err != nil {
				return err
			}
			if current == "" {
				continue
			}
			cmp, err := compareDesktopVersions(current, version)
			if err != nil {
				return err
			}
			if cmp < 0 {
				continue
			}
			if offline {
				resources, err := claudeResources()
				if err != nil || !preseeded(resources) {
					return errors.New("已检测到新版 Claude，但未确认离线组件，请重新检查安装状态")
				}
			}
			return nil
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

// INTERNET_OPEN_TYPE_PRECONFIG uses the user's Internet Options, including
// enabled proxy and auto-configuration. Do not use a disabled ProxyServer value.
func probeClaudeComponents(ctx context.Context) bool {
	result := make(chan bool, 1)
	go func() { result <- wininetClaudeProbe() }()
	select {
	case <-ctx.Done():
		return false
	case ok := <-result:
		return ok
	}
}

func wininetClaudeProbe() bool {
	dll := windows.NewLazySystemDLL("wininet.dll")
	closeHandle := dll.NewProc("InternetCloseHandle")
	agent := windows.StringToUTF16Ptr("AIBJ Connect")
	session, _, _ := dll.NewProc("InternetOpenW").Call(uintptr(unsafe.Pointer(agent)), 0, 0, 0, 0)
	if session == 0 {
		return false
	}
	defer closeHandle.Call(session)
	var timeout uint32 = 10000
	// INTERNET_OPTION_CONNECT_TIMEOUT, SEND_TIMEOUT, RECEIVE_TIMEOUT
	for _, option := range []uintptr{2, 5, 6} {
		dll.NewProc("InternetSetOptionW").Call(session, option, uintptr(unsafe.Pointer(&timeout)), 4)
	}
	// Reload, no cache writes, redirects, cookies, authentication or UI.
	const flags = 0x80000000 | 0x04000000 | 0x00200000 | 0x00080000 | 0x00040000 | 0x00000200
	url := windows.StringToUTF16Ptr(componentURL)
	req, _, _ := dll.NewProc("InternetOpenUrlW").Call(session, uintptr(unsafe.Pointer(url)), 0, 0, flags, 0)
	if req == 0 {
		return false
	}
	defer closeHandle.Call(req)
	var status uint32
	size := uint32(4)
	const queryStatusNumber = 19 | 0x20000000
	ok, _, _ := dll.NewProc("HttpQueryInfoW").Call(req, queryStatusNumber, uintptr(unsafe.Pointer(&status)), uintptr(unsafe.Pointer(&size)), 0)
	if ok == 0 || status != 200 {
		return false
	}
	var buf [128]byte
	for n := 0; n < len(buf); {
		var read uint32
		ok, _, _ := dll.NewProc("InternetReadFile").Call(req, uintptr(unsafe.Pointer(&buf[n])), uintptr(len(buf)-n), uintptr(unsafe.Pointer(&read)))
		if ok == 0 {
			return false
		}
		if read == 0 {
			return claudeDesktopVersion.MatchString(strings.TrimSpace(string(buf[:n])))
		}
		n += int(read)
	}
	return false
}
