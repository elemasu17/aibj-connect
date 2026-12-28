package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The GUI holds the other end of the pipe until completion. Closing it cancels
// an in-flight download, including when the launcher exits unexpectedly.
func prepareDesktop() error {
	if err := requireOfficialDesktop(); !errors.Is(err, errDesktopMissing) {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		cancel()
	}()
	report := func(percent int, text string) { fmt.Fprintf(os.Stdout, "%d\t%s\n", percent, text) }
	report(0, "正在检查 ChatGPT 安装包…")
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(cache, "aibj-chatgpt-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path, err := stageDesktopInstaller(ctx, dir, report)
	if err != nil {
		return fmt.Errorf("未能下载官方 ChatGPT 安装包：%w\n请再点「安装并配置」，助手会尝试续传。也可以手动下载安装。\n%s", err, desktopDownload)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Retain the Internet zone for the Windows installation prompt.
	zone := "[ZoneTransfer]\r\nZoneId=3\r\nHostUrl=" + desktopDownload + "\r\n"
	if err := os.WriteFile(path+":Zone.Identifier", []byte(zone), 0600); err != nil {
		return fmt.Errorf("无法标记安装包的下载来源：%w", err)
	}
	if err := verifyAndOpenMSIX(ctx, path, func(p string) error { return checkMSIXIdentity(p, runtime.GOARCH) }); err != nil {
		return fmt.Errorf("无法验证或打开 ChatGPT 安装包：%w\n请检查 Windows「应用安装程序」，或按 README 中的离线安装步骤操作。\n%s", err, desktopDownload)
	}
	report(100, "请在 Windows 安装窗口点「安装」，装好后将自动继续。")
	// ShellExecute may return immediately or hand off to an existing process.
	// Only the registered app is proof of a completed installation.
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	timeout := time.NewTimer(15 * time.Minute)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout.C:
			return errors.New("尚未检测到已安装的 ChatGPT。请完成安装后再点「安装并配置」。")
		case <-ticker.C:
			if err := requireOfficialDesktop(); !errors.Is(err, errDesktopMissing) {
				if err == nil {
					report(100, "ChatGPT 已安装。请确认是否清理安装包，20 秒后默认保留。")
					if cleanupErr := offerInstallerCleanup(ctx, dir); cleanupErr != nil {
						report(100, "未能清理安装包，将继续配置。")
					}
				}
				return err
			}
		}
	}
}

func verifyAndOpenMSIX(ctx context.Context, path string, identity func(string) error) error {
	return openVerifiedMSIX(ctx, path, identity, nil)
}

func openVerifiedMSIX(ctx context.Context, path string, identity func(string) error, beforeOpen func() error) error {
	return withVerifiedMSIX(ctx, path, identity, func(name *uint16) error {
		// The MSIX file association can delegate to a COM shell extension.
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE)
		if err != nil && err != syscall.Errno(windows.S_FALSE) {
			return err
		}
		defer windows.CoUninitialize()
		if beforeOpen != nil {
			if err := beforeOpen(); err != nil {
				return err
			}
		}
		return windows.ShellExecute(0, nil, name, nil, nil, windows.SW_SHOWNORMAL)
	})
}

func withVerifiedMSIX(ctx context.Context, path string, identity func(string) error, use func(*uint16) error) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	// Keep the file read-only through signature verification and handoff.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	// Recheck the final file while replacements are locked out.
	if err := identity(path); err != nil {
		return err
	}
	info := windows.WinTrustFileInfo{Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: name, File: handle}
	data := windows.WinTrustData{
		Size:                            uint32(unsafe.Sizeof(windows.WinTrustData{})),
		UIChoice:                        windows.WTD_UI_NONE,
		UnionChoice:                     windows.WTD_CHOICE_FILE,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&info),
		StateAction:                     windows.WTD_STATEACTION_VERIFY,
	}
	err = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	_ = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, &data)
	if err != nil {
		return fmt.Errorf("Windows 数字签名校验失败：%w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return use(name)
}
