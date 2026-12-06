package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	storeFamily  = "OpenAI.Codex_2p2nqsd0c76g0"
	storePage    = "ms-windows-store://pdp/?ProductId=9PLM9XGG6VKS"
	storeWebPage = "https://apps.microsoft.com/detail/9PLM9XGG6VKS"
)

var (
	systemKernel     = windows.NewLazySystemDLL("kernel32.dll")
	listPackages     = systemKernel.NewProc("GetPackagesByPackageFamily")
	openPackageInfo  = systemKernel.NewProc("OpenPackageInfoByFullName")
	closePackageInfo = systemKernel.NewProc("ClosePackageInfo")
	getAppIDs        = systemKernel.NewProc("GetPackageApplicationIds")
	getOrigin        = windows.NewLazySystemDLL("kernelbase.dll").NewProc("GetStagedPackageOrigin")
	copyFile         = systemKernel.NewProc("CopyFileW")

	errDesktopMissing = errors.New("当前 Windows 用户尚未安装官方 ChatGPT 桌面版（内含 Codex）。请从 Microsoft Store 安装：" + storeWebPage)
)

// Require a Store main package with an app registered for the current user.
func officialDesktopInstalled() (bool, error) {
	for _, api := range []*windows.LazyProc{listPackages, openPackageInfo, closePackageInfo, getAppIDs, getOrigin} {
		if err := api.Find(); err != nil {
			return false, err
		}
	}
	family, _ := windows.UTF16PtrFromString(storeFamily)
	var count, length uint32
	status, _, _ := listPackages.Call(uintptr(unsafe.Pointer(family)), uintptr(unsafe.Pointer(&count)), 0, uintptr(unsafe.Pointer(&length)), 0)
	if packageUnavailable(status) || (status == 0 && count == 0) {
		return false, nil
	}
	if syscall.Errno(status) != windows.ERROR_INSUFFICIENT_BUFFER {
		return false, fmt.Errorf("读取 Windows 应用注册失败：%d", status)
	}
	if count == 0 || length == 0 || count > 4096 || length > 1<<20 {
		return false, errors.New("Windows 返回的应用注册信息大小异常")
	}
	names, buf := make([]*uint16, count), make([]uint16, length)
	status, _, _ = listPackages.Call(uintptr(unsafe.Pointer(family)), uintptr(unsafe.Pointer(&count)),
		uintptr(unsafe.Pointer(&names[0])), uintptr(unsafe.Pointer(&length)), uintptr(unsafe.Pointer(&buf[0])))
	if packageUnavailable(status) {
		return false, nil
	}
	if status != 0 {
		return false, fmt.Errorf("读取 Windows 应用注册失败：%d", status)
	}
	defer runtime.KeepAlive(buf)
	for _, name := range names[:count] {
		// Full name: Name_Version_Architecture_ResourceId_PublisherId.
		parts := strings.Split(windows.UTF16PtrToString(name), "_")
		if len(parts) != 5 || parts[0]+"_"+parts[4] != storeFamily || parts[3] != "" {
			continue
		}
		registered, err := packageHasApp(name)
		if err != nil {
			return false, err
		}
		if !registered {
			continue
		}
		var origin uint32
		status, _, _ = getOrigin.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&origin)))
		if packageUnavailable(status) {
			continue
		}
		if status != 0 {
			return false, fmt.Errorf("核对桌面端的 Microsoft Store 来源失败：%d", status)
		}
		const packageOriginStore = 3
		if origin == packageOriginStore {
			return true, nil
		}
	}
	return false, nil
}

func packageUnavailable(status uintptr) bool {
	switch syscall.Errno(status) {
	case windows.ERROR_NOT_FOUND, windows.APPMODEL_ERROR_NO_PACKAGE, windows.APPMODEL_ERROR_PACKAGE_NOT_AVAILABLE:
		return true
	}
	return false
}

func packageHasApp(name *uint16) (bool, error) {
	var ref uintptr
	status, _, _ := openPackageInfo.Call(uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&ref)))
	if packageUnavailable(status) {
		return false, nil
	}
	if status != 0 {
		return false, fmt.Errorf("检查当前用户的桌面端安装失败：%d", status)
	}
	defer closePackageInfo.Call(ref)
	var size, count uint32
	status, _, _ = getAppIDs.Call(ref, uintptr(unsafe.Pointer(&size)), 0, uintptr(unsafe.Pointer(&count)))
	if status == 0 || packageUnavailable(status) {
		return status == 0 && count != 0, nil
	}
	if syscall.Errno(status) != windows.ERROR_INSUFFICIENT_BUFFER || size == 0 || size > 1<<20 {
		return false, fmt.Errorf("读取桌面端应用注册失败：%d", status)
	}
	buf := make([]byte, size)
	status, _, _ = getAppIDs.Call(ref, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&count)))
	if packageUnavailable(status) {
		return false, nil
	}
	if status != 0 {
		return false, fmt.Errorf("读取桌面端应用注册失败：%d", status)
	}
	return count != 0, nil
}

func requireOfficialDesktop() error {
	found, err := officialDesktopInstalled()
	if err != nil {
		return fmt.Errorf("无法确认当前 Windows 用户的官方桌面版安装：%w", err)
	}
	if !found {
		return errDesktopMissing
	}
	return nil
}

func ensureOfficialDesktop() error {
	err := requireOfficialDesktop()
	if !errors.Is(err, errDesktopMissing) {
		return err
	}
	url, _ := windows.UTF16PtrFromString(storePage)
	if err := windows.ShellExecute(0, nil, url, nil, nil, windows.SW_SHOWNORMAL); err != nil {
		return fmt.Errorf("%w\nMicrosoft Store 未能自动打开。安装完成后，回到助手再点「安装并配置」。", errDesktopMissing)
	}
	return fmt.Errorf("%w\n已打开 Microsoft Store。安装完成后，回到助手再点「安装并配置」。", errDesktopMissing)
}

func installedHelperPath() (string, error) {
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, windows.KF_FLAG_DEFAULT)
	if err != nil {
		return "", err
	}
	return filepath.Join(local, "AIBJ", "CodexConnect", "bin", "aibj-connect.exe"), nil
}

func installWindowsHelper(source, dest string) error {
	name := "aibj-connect-" + runtime.GOARCH + ".exe"
	if !strings.EqualFold(filepath.Base(source), name) || !strings.EqualFold(filepath.Base(filepath.Dir(source)), "bin") {
		return errors.New("请解压完整的 Windows 助手 ZIP，然后从该目录运行接入")
	}
	manifest, _, err := readOptional(filepath.Join(filepath.Dir(filepath.Dir(source)), "SHA256SUMS"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".aibj-install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	candidate := filepath.Join(stage, "aibj-connect.exe")
	src, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(candidate)
	if err != nil {
		return err
	}
	// Native file copy carries the executable's data streams (including its download zone).
	ok, _, err := copyFile.Call(uintptr(unsafe.Pointer(src)), uintptr(unsafe.Pointer(dst)), 1)
	if ok == 0 {
		return err
	}
	file, err := os.Open(candidate)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, err = io.Copy(hash, file)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	wanted := fmt.Sprintf("%x", hash.Sum(nil))
	matches := 0
	for _, line := range strings.Split(string(manifest), "\n") {
		entry := strings.Fields(line)
		if len(entry) == 2 && entry[1] == "bin/"+name {
			if !strings.EqualFold(entry[0], wanted) {
				return errors.New("助手摘要不符。请从对应版本的发布页重新下载完整的 ZIP")
			}
			matches++
		}
	}
	if matches != 1 {
		return errors.New("助手校验失败。请从对应版本的发布页重新下载完整的 ZIP")
	}
	return os.Rename(candidate, dest)
}

func consoleCommand(path, action string) *exec.Cmd {
	cmd := exec.Command(path, action)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd
}

func runDesktopAction(action string) error {
	source, err := os.Executable()
	if err != nil {
		return err
	}
	switch action {
	case "gui-test", "gui-undo":
		return consoleCommand(source, strings.TrimPrefix(action, "gui-")).Run()
	}
	preflight := consoleCommand(source, "detect")
	var output bytes.Buffer
	preflight.Stdout = &output
	if err := preflight.Run(); err != nil {
		return err
	}
	status := strings.TrimSpace(output.String())
	if status != "ready" && status != "configured" {
		return errors.New("无法确认 Codex 配置状态")
	}
	if err := ensureOfficialDesktop(); err != nil {
		return err
	}
	if status == "configured" {
		fmt.Fprintln(os.Stderr, "请打开官方桌面端，新建 Codex 对话以使用已有配置。")
		return nil
	}
	dest, err := installedHelperPath()
	if err != nil {
		return err
	}
	if err := installWindowsHelper(source, dest); err != nil {
		return fmt.Errorf("安装当前用户的凭据助手失败：%w", err)
	}
	if err := consoleCommand(dest, "connect").Run(); err != nil {
		return err
	}
	fmt.Fprintln(os.Stderr, "请打开官方 ChatGPT 桌面版并新建 Codex 对话。如果桌面版已在运行，请先保存任务，退出后重新打开。")
	return nil
}
