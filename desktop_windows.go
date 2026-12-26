package main

import (
	"bufio"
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

const storeFamily = "OpenAI.Codex_2p2nqsd0c76g0"

var (
	systemKernel     = windows.NewLazySystemDLL("kernel32.dll")
	listPackages     = systemKernel.NewProc("GetPackagesByPackageFamily")
	openPackageInfo  = systemKernel.NewProc("OpenPackageInfoByFullName")
	closePackageInfo = systemKernel.NewProc("ClosePackageInfo")
	getAppIDs        = systemKernel.NewProc("GetPackageApplicationIds")
	getOrigin        = windows.NewLazySystemDLL("kernelbase.dll").NewProc("GetStagedPackageOrigin")
	copyFile         = systemKernel.NewProc("CopyFileW")

	desktopDownload   = desktopMSIXURL(runtime.GOARCH)
	errDesktopMissing = errors.New("当前 Windows 用户尚未安装官方 ChatGPT 桌面版（内含 Codex）。请下载并双击安装 OpenAI 官方安装包。\n" + desktopDownload)
)

// OpenAI's direct MSIX is also Store-signed. Keep checking the package and user registration.
func officialDesktopInstalled() (bool, error) {
	name, err := officialDesktopPackage()
	return name != "", err
}

func officialDesktopPackage() (string, error) { return storePackage(storeFamily, true) }

// storePackage returns the full name of a package in this family that is
// registered for the current user, or "" when there is none. The family name
// already pins the publisher. OpenAI's direct MSIX also reports the Store
// origin; Anthropic's sideloaded MSIX does not, so storeOnly is optional.
func storePackage(storeFamily string, storeOnly bool) (string, error) {
	for _, api := range []*windows.LazyProc{listPackages, openPackageInfo, closePackageInfo, getAppIDs, getOrigin} {
		if err := api.Find(); err != nil {
			return "", err
		}
	}
	family, _ := windows.UTF16PtrFromString(storeFamily)
	var count, length uint32
	status, _, _ := listPackages.Call(uintptr(unsafe.Pointer(family)), uintptr(unsafe.Pointer(&count)), 0, uintptr(unsafe.Pointer(&length)), 0)
	if packageUnavailable(status) || (status == 0 && count == 0) {
		return "", nil
	}
	if syscall.Errno(status) != windows.ERROR_INSUFFICIENT_BUFFER {
		return "", fmt.Errorf("读取 Windows 应用注册失败：%d", status)
	}
	if count == 0 || length == 0 || count > 4096 || length > 1<<20 {
		return "", errors.New("Windows 返回的应用注册信息大小异常")
	}
	names, buf := make([]*uint16, count), make([]uint16, length)
	status, _, _ = listPackages.Call(uintptr(unsafe.Pointer(family)), uintptr(unsafe.Pointer(&count)),
		uintptr(unsafe.Pointer(&names[0])), uintptr(unsafe.Pointer(&length)), uintptr(unsafe.Pointer(&buf[0])))
	if packageUnavailable(status) {
		return "", nil
	}
	if status != 0 {
		return "", fmt.Errorf("读取 Windows 应用注册失败：%d", status)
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
			return "", err
		}
		if !registered {
			continue
		}
		if !storeOnly {
			return windows.UTF16PtrToString(name), nil
		}
		var origin uint32
		status, _, _ = getOrigin.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&origin)))
		if packageUnavailable(status) {
			continue
		}
		if status != 0 {
			return "", fmt.Errorf("核对官方桌面版的安装包来源失败：%d", status)
		}
		const packageOriginStore = 3
		if origin == packageOriginStore {
			return windows.UTF16PtrToString(name), nil
		}
	}
	return "", nil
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
	if desktopDownload == "" {
		return errors.New("助手支持 x64 和 ARM64 版 Windows。")
	}
	if windows.RtlGetVersion().BuildNumber < 19041 {
		return errors.New("官方桌面版需要 Windows 10（内部版本 19041 或更高）或 Windows 11。请升级系统或换用符合要求的电脑")
	}
	found, err := officialDesktopInstalled()
	if err != nil {
		return fmt.Errorf("无法确认当前 Windows 用户的官方桌面版安装：%w", err)
	}
	if !found {
		return errDesktopMissing
	}
	return nil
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

func consoleCommand(path string, args ...string) *exec.Cmd {
	cmd := exec.Command(path, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd
}

func runDesktopAction(action string) error {
	source, err := os.Executable()
	if err != nil {
		return err
	}
	switch action {
	case "gui-test", "gui-undo", "gui-claude-test", "gui-claude-undo", "gui-claude-desktop-test", "gui-claude-desktop-undo":
		return consoleCommand(source, strings.TrimPrefix(action, "gui-")).Run()
	case "gui-claude-connect", "gui-claude-desktop-connect":
		// Claude Code calls the per-user copy, so install it before configuring.
		dest, err := installedHelperPath()
		if err != nil {
			return err
		}
		if err := installWindowsHelper(source, dest); err != nil {
			return fmt.Errorf("安装当前用户的凭据助手失败：%w", err)
		}
		return consoleCommand(dest, strings.TrimPrefix(action, "gui-")).Run()
	}
	preflight := consoleCommand(source, "detect")
	if action == "prepare-desktop" {
		preflight.Stdin = nil
		preflight.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	}
	var output bytes.Buffer
	preflight.Stdout = &output
	if err := preflight.Run(); err != nil {
		return err
	}
	status := routeStatus(strings.TrimSpace(output.String()))
	switch status {
	case conflict:
		return errors.New("请先处理上述配置冲突，原设置已保留")
	case ready, configured, manual, repair:
	default:
		return errors.New("无法确认 Codex 配置状态")
	}
	if action == "prepare-desktop" {
		return prepareDesktop()
	}
	if err := requireOfficialDesktop(); err != nil {
		return err
	}
	args, err := desktopConnectArgs(status, bufio.NewReader(os.Stdin))
	if err != nil || len(args) == 0 {
		return err
	}
	dest, err := installedHelperPath()
	if err != nil {
		return err
	}
	if err := installWindowsHelper(source, dest); err != nil {
		return fmt.Errorf("安装当前用户的凭据助手失败：%w", err)
	}
	return consoleCommand(dest, args...).Run()
}

// Ask before copying the helper. Installing a replacement may itself repair
// the existing command, so pass the user's choice through the second check.
func desktopConnectArgs(status routeStatus, in *bufio.Reader) ([]string, error) {
	switch status {
	case configured:
		fmt.Fprintln(os.Stderr, desktopCheck)
		return nil, nil
	case ready:
		return []string{"connect"}, nil
	case manual, repair:
		if !confirm(in, "是否安装当前版本的凭据助手，并继续备份、切换或修复提供方？原登录凭据将保留。") {
			return nil, errors.New("已取消，保留原配置和助手")
		}
		return []string{"connect", "-reconfigure"}, nil
	default:
		return nil, errors.New("请先处理配置冲突，原设置已保留")
	}
}
