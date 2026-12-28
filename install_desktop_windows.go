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

// The GUI keeps stdin open until completion. EOF cancels setup even if the
// launcher exits unexpectedly. The only input is the final cleanup choice.
func prepareDesktop() error {
	if err := requireOfficialDesktop(); !errors.Is(err, errDesktopMissing) {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// App Installer must not keep the progress pipes alive after we exit.
	for _, pipe := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		if err := windows.SetHandleInformation(windows.Handle(pipe.Fd()), windows.HANDLE_FLAG_INHERIT, 0); err != nil {
			return err
		}
	}
	cleanup := make(chan bool, 1)
	go func() {
		var choice [1]byte
		if _, err := io.ReadFull(os.Stdin, choice[:]); err == nil {
			cleanup <- choice[0] == '1'
		}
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
	identity := func(p string) error { return checkMSIXIdentity(p, runtime.GOARCH) }
	err = withVerifiedMSIX(ctx, path, identity, func(name *uint16) error {
		// A separate install may have finished during the download.
		if err := requireOfficialDesktop(); !errors.Is(err, errDesktopMissing) {
			return err
		}
		return installChatGPT(ctx, report, func() error { return openMSIX(name, ctx.Err) }, installedDesktop)
	})
	if err != nil {
		return fmt.Errorf("无法完成 ChatGPT 安装：%w\n请检查 Windows「应用安装程序」，或按 README 中的离线安装步骤操作。\n%s", err, desktopDownload)
	}
	// Read the launcher's checkbox without putting a modal cleanup prompt
	// between the Windows installer and the configuration terminal.
	if err := cleanupInstaller(ctx, path, func(string, time.Duration) bool {
		fmt.Fprintln(os.Stdout, "cleanup?")
		select {
		case remove := <-cleanup:
			return remove
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
		return false
	}); err != nil {
		report(100, "未能清理安装包，将继续配置。")
	}
	return ctx.Err()
}

const desktopPollInterval = 250 * time.Millisecond

func installChatGPT(ctx context.Context, report desktopProgress, open func() error, lookup func() (windowsDesktop, error)) error {
	// ShellExecute may return before installation or stay in the shell after
	// the desktop starts. Only registration of the verified package counts.
	opened := make(chan error, 1)
	go func() { opened <- open() }()
	report(100, "请在 Windows 窗口点「安装」。助手会自动关闭新打开的 ChatGPT 并继续配置，无需登录。")
	ticker := time.NewTicker(desktopPollInterval)
	defer ticker.Stop()
	timeout := time.NewTimer(15 * time.Minute)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-opened:
			if err != nil {
				return fmt.Errorf("无法打开 ChatGPT 安装包：%w", err)
			}
		case <-timeout.C:
			return errors.New("尚未检测到已安装的 ChatGPT。请完成安装后再点「安装并配置」。")
		case <-ticker.C:
			app, err := lookup()
			if errors.Is(err, errDesktopMissing) {
				continue
			}
			if err != nil {
				return err
			}
			report(100, "ChatGPT 已安装，正在检查并关闭自动启动的客户端，随后将打开配置终端…")
			return closeNewDesktop(ctx, app, 5*time.Second)
		}
	}
}

// Registration precedes auto-launch. Wait briefly for a delayed start, and
// recheck after stopping the app in case it spawned a child mid-snapshot.
func closeNewDesktop(ctx context.Context, app windowsDesktop, grace time.Duration) error {
	deadline := time.Now().Add(grace)
	recheck := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		stopped, err := app.processes(true)
		if err != nil {
			return fmt.Errorf("ChatGPT 已安装，但未能自动关闭：%w。请完全退出 ChatGPT 后再点「安装并配置」", err)
		}
		if recheck || !time.Now().Before(deadline) {
			return nil
		}
		recheck = stopped
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(desktopPollInterval):
		}
	}
}

func openVerifiedMSIX(ctx context.Context, path string, identity func(string) error, beforeOpen func() error) error {
	return withVerifiedMSIX(ctx, path, identity, func(name *uint16) error {
		return openMSIX(name, beforeOpen)
	})
}

func openMSIX(name *uint16, beforeOpen func() error) error {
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
