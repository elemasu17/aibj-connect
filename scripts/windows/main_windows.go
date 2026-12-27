//go:build windows

package main

import (
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const accountButtonID = 4

// Claude Code buttons use IDs 5 to 7, after the Codex row and the account button.
const claudeButtonID = 5

var (
	user32         = windows.NewLazySystemDLL("user32.dll")
	kernel32       = windows.NewLazySystemDLL("kernel32.dll")
	gdi32          = windows.NewLazySystemDLL("gdi32.dll")
	defWindow      = user32.NewProc("DefWindowProcW")
	createWindow   = user32.NewProc("CreateWindowExW")
	sendMessage    = user32.NewProc("SendMessageW")
	loadImage      = user32.NewProc("LoadImageW")
	systemMetric   = user32.NewProc("GetSystemMetrics")
	instance       uintptr
	moduleDir      string
	font           uintptr
	status         uintptr
	manifestDigest string
	launcherPath   string
	openBrowser    = func(url string) error {
		return windows.ShellExecute(0, wide("open"), wide(url), nil, nil, windows.SW_SHOWNORMAL)
	}
	buttonActions = [...]string{"gui-connect", "gui-test", "gui-undo"}
	claudeActions = [...]string{"gui-claude-desktop-connect", "gui-claude-desktop-test", "gui-claude-desktop-undo"}
)

// These structures follow the Win32 WNDCLASSW and MSG layouts on both architectures.
type windowClass struct {
	Style                              uint32
	Proc                               uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	MenuName, ClassName                *uint16
}
type msg struct {
	Window         uintptr
	ID             uint32
	WParam, LParam uintptr
	Time           uint32
	X, Y           int32
	Private        uint32
}

func wide(s string) *uint16 { return windows.StringToUTF16Ptr(s) }
func ptr(s *uint16) uintptr { return uintptr(unsafe.Pointer(s)) }
func brandIcon(widthMetric, heightMetric uintptr) uintptr {
	w, _, _ := systemMetric.Call(widthMetric)
	h, _, _ := systemMetric.Call(heightMetric)
	// RT_GROUP_ICON #1, IMAGE_ICON. Each non-shared handle retains the requested size.
	icon, _, _ := loadImage.Call(instance, 1, 1, w, h, 0)
	return icon
}
func message(window uintptr, text string) {
	user32.NewProc("MessageBoxW").Call(window, ptr(wide(text)), ptr(wide("AIBJ Connect")), 0x10)
}
func control(parent uintptr, class, title string, style, x, y, w, h, id uintptr) uintptr {
	handle, _, _ := createWindow.Call(0, ptr(wide(class)), ptr(wide(title)), 0x50000000|style,
		x, y, w, h, parent, id, instance, 0)
	sendMessage.Call(handle, 0x30, font, 1)
	return handle
}
func run(action string, open func(string, string) error) error {
	switch action {
	case "gui-connect", "gui-test", "gui-undo", "gui-claude-desktop-connect", "gui-claude-desktop-test", "gui-claude-desktop-undo",
		"update-check", "update-apply", "account-info":
	default:
		return errors.New("未知操作。")
	}
	var process, native uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &process, &native); err != nil {
		return fmt.Errorf("无法识别 Windows 架构：%w", err)
	}
	var name string
	switch native {
	case pe.IMAGE_FILE_MACHINE_AMD64:
		name = "aibj-connect-amd64.exe"
	case pe.IMAGE_FILE_MACHINE_ARM64:
		name = "aibj-connect-arm64.exe"
	default:
		return errors.New("助手支持 x64 和 ARM64 版 Windows。")
	}
	missing := errors.New("无法读取助手文件。请完整解压 ZIP，保留 bin 文件夹与 SHA256SUMS。如安全软件已拦截，请保留拦截。")
	invalid := errors.New("助手文件与发行版本不一致，已停止运行。请核对下载来源和 ZIP 的 SHA-256。")
	manifestFile, err := os.Open(filepath.Join(moduleDir, "SHA256SUMS"))
	if err != nil {
		return missing
	}
	defer manifestFile.Close()
	// The manifest contains two helper hashes. Bound the read before trusting its contents.
	const maxManifest = 4096
	manifest, err := io.ReadAll(io.LimitReader(manifestFile, maxManifest+1))
	if err != nil || len(manifest) > maxManifest {
		return invalid
	}
	sum := sha256.Sum256(manifest)
	if hex.EncodeToString(sum[:]) != manifestDigest {
		return invalid
	}
	var want string
	for _, line := range strings.Split(string(manifest), "\n") {
		digest, member, ok := strings.Cut(line, "  ")
		if ok && member == "bin/"+name {
			want = digest
			break
		}
	}
	if len(want) != sha256.Size*2 {
		return invalid
	}
	path := filepath.Join(moduleDir, "bin", name)
	// Deny writes and replacements between hashing the EXE and handing it to Windows.
	handle, err := windows.CreateFile(wide(path), windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return missing
	}
	file := os.NewFile(uintptr(handle), path)
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return missing
	}
	if hex.EncodeToString(hash.Sum(nil)) != want {
		return invalid
	}
	return open(path, action)
}

func openHelper(path, action string) error {
	if err := windows.ShellExecute(0, wide("open"), wide(path), wide(action), wide(moduleDir), windows.SW_SHOWNORMAL); err != nil {
		return fmt.Errorf("Windows 未能打开助手。如安全软件已拦截，请保留拦截。\n%w", err)
	}
	return nil
}
func windowProc(hwnd uintptr, event uint32, w, l uintptr) uintptr {
	switch event {
	case wmSetup:
		select {
		case update := <-updates:
			updateSetup(hwnd, update)
		default:
		}
		return 0
	case wmAccount:
		select {
		case a := <-accountQueue:
			showAccount(a)
		default:
		}
		return 0
	case wmUpdate:
		select {
		case r := <-updateQueue:
			handleUpdate(hwnd, r, launcherPath)
		default:
		}
		return 0
	case 0x111: // WM_COMMAND
		id := int(w & 0xffff)
		if updating {
			message(hwnd, "正在更新助手，请稍候。")
			return 0
		}
		if id == 1 {
			startSetup(hwnd)
			return 0
		}
		if setupCancel != nil && (id == 2 || id == 3) {
			message(hwnd, "请先完成或取消安装，再测试连接或恢复配置。")
			return 0
		}
		if id == accountButtonID {
			setText(accountLabel, "账户   正在刷新…")
			refreshAccount(hwnd)
			return 0
		}
		if id == buyButtonID {
			openAccountLink(account.BuyURL, "已在浏览器中打开兑换码购买页。买到兑换码后点「兑换充值」。")
			return 0
		}
		if id == redeemButtonID {
			openAccountLink(account.RedeemURL, "已在浏览器中打开兑换页，用注册邮箱登录后输入兑换码。")
			refreshAccount(hwnd)
			return 0
		}
		action := ""
		if id >= 1 && id <= len(buttonActions) {
			action = buttonActions[id-1]
		} else if id >= claudeButtonID && id < claudeButtonID+len(claudeActions) {
			action = claudeActions[id-claudeButtonID]
		}
		if action != "" {
			if err := run(action, openHelper); err != nil {
				message(hwnd, err.Error())
			} else {
				user32.NewProc("SetWindowTextW").Call(status, ptr(wide("终端已打开，请在终端中完成操作。")))
			}
		}
		return 0
	case 2: // WM_DESTROY
		if setupCancel != nil {
			setupCancel()
		}
		user32.NewProc("PostQuitMessage").Call(0)
		return 0
	}
	result, _, _ := defWindow.Call(hwnd, uintptr(event), w, l)
	return result
}
func main() {
	runtime.LockOSThread()
	exe, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	moduleDir = filepath.Dir(exe)
	launcherPath = exe
	instance, _, _ = kernel32.NewProc("GetModuleHandleW").Call(0)
	cursor, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
	font, _, _ = gdi32.NewProc("GetStockObject").Call(17)
	largeIcon := brandIcon(11, 12) // SM_CXICON, SM_CYICON
	smallIcon := brandIcon(49, 50) // SM_CXSMICON, SM_CYSMICON
	if largeIcon == 0 || smallIcon == 0 {
		os.Exit(1)
	}
	class := windowClass{Proc: syscall.NewCallback(windowProc), Instance: instance, Icon: largeIcon, Cursor: cursor, Background: 16, ClassName: wide("AIBJConnectWindow")}
	registered, _, _ := user32.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&class)))
	if registered == 0 {
		os.Exit(1)
	}
	hwnd, _, _ := createWindow.Call(0, ptr(class.ClassName), ptr(wide("AIBJ Connect")), 0xcA0000,
		0x80000000, 0x80000000, 505, 330, 0, 0, instance, 0)
	if hwnd == 0 {
		os.Exit(1)
	}
	const wmSetIcon, wmGetIcon = 0x80, 0x7f
	const iconSmall, iconBig = 0, 1
	sendMessage.Call(hwnd, wmSetIcon, iconSmall, smallIcon)
	sendMessage.Call(hwnd, wmSetIcon, iconBig, largeIcon)
	control(hwnd, "STATIC", "AIBJ Connect", 0, 24, 10, 200, 22, 0)
	endpoint := control(hwnd, "STATIC", "网关   z.aibj.me", 0, 250, 10, 216, 22, 0)
	accountLabel = control(hwnd, "STATIC", account.text(), 0, 24, 36, 442, 20, 0)
	refresh := control(hwnd, "BUTTON", "刷新余额", 0x10000, 24, 58, 140, 28, accountButtonID)
	buy := control(hwnd, "BUTTON", "购买兑换码", 0x10000, 175, 58, 140, 28, buyButtonID)
	redeem := control(hwnd, "BUTTON", "兑换充值", 0x10000, 326, 58, 140, 28, redeemButtonID)
	if accountLabel == 0 || refresh == 0 || buy == 0 || redeem == 0 {
		os.Exit(1)
	}
	control(hwnd, "STATIC", "Codex（ChatGPT 桌面版）", 0, 24, 96, 300, 20, 0)
	control(hwnd, "STATIC", "Claude 桌面版", 0, 24, 160, 300, 20, 0)
	for i, label := range []string{"安装并配置", "测试连接", "恢复配置"} {
		button := control(hwnd, "BUTTON", label, 0x10000, 24+uintptr(i*151), 118, 140, 34, uintptr(i+1))
		claude := control(hwnd, "BUTTON", label, 0x10000, 24+uintptr(i*151), 182, 140, 34, uintptr(claudeButtonID+i))
		if button == 0 || claude == 0 {
			os.Exit(1)
		}
		if i == 0 {
			setupButton = button
		}
	}
	status = control(hwnd, "STATIC", "未安装 ChatGPT 或 Claude 时，助手会下载官方安装包。Claude 可选 AIBJ 镜像。", 0, 24, 226, 445, 34, 0)
	windows.NewLazySystemDLL("comctl32.dll").NewProc("InitCommonControls").Call()
	progressBar = control(hwnd, "msctls_progress32", "", 1, 24, 264, 442, 12, 0)
	user32.NewProc("ShowWindow").Call(progressBar, 0)
	user32.NewProc("ShowWindow").Call(hwnd, 1)
	user32.NewProc("UpdateWindow").Call(hwnd)
	if len(os.Args) == 2 && os.Args[1] == "--self-test" {
		var opened string
		openBrowser = func(url string) error { opened = url; return nil }
		sendMessage.Call(redeem, 0xf5, 0, 0) // BM_CLICK
		var label [64]uint16
		sendMessage.Call(endpoint, 0x0d, uintptr(len(label)), uintptr(unsafe.Pointer(&label[0]))) // WM_GETTEXT
		if opened != "https://z.aibj.me/redeem" || windows.UTF16ToString(label[:]) != "网关   z.aibj.me" {
			os.Exit(4)
		}
		opened = ""
		sendMessage.Call(buy, 0xf5, 0, 0)
		if opened != account.BuyURL {
			os.Exit(4)
		}
		showAccount(accountView{Connected: true, Email: "ab***@qq.com", HasAmount: true, Label: "钱包余额", Balance: 1.5})
		var row [128]uint16
		sendMessage.Call(accountLabel, 0x0d, uintptr(len(row)), uintptr(unsafe.Pointer(&row[0])))
		if windows.UTF16ToString(row[:]) != "账户   ab***@qq.com    钱包余额 $1.50" {
			os.Exit(4)
		}
		gotSmall, _, _ := sendMessage.Call(hwnd, wmGetIcon, iconSmall, 0)
		gotLarge, _, _ := sendMessage.Call(hwnd, wmGetIcon, iconBig, 0)
		for _, action := range append(buttonActions[:], claudeActions[:]...) {
			called := false
			verify := func(path, verb string) error {
				called = true
				if !filepath.IsAbs(path) || filepath.Dir(path) != filepath.Join(moduleDir, "bin") || verb != action {
					return errors.New("unexpected native helper invocation")
				}
				return nil
			}
			if err := run(action, verify); err != nil || !called {
				os.Exit(2)
			}
		}
		if status == 0 || progressBar == 0 || setupButton == 0 || gotSmall != smallIcon || gotLarge != largeIcon {
			os.Exit(2)
		}
		updateSetup(hwnd, setupUpdate{percent: 42, text: "正在下载 ChatGPT"})
		if n, _, _ := sendMessage.Call(progressBar, 0x408, 0, 0); n != 42 { // PBM_GETPOS
			os.Exit(5)
		}
		return
	}
	refreshAccount(hwnd)
	checkForUpdate(hwnd, launcherPath)
	var m msg
	for {
		ret, _, _ := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		handled, _, _ := user32.NewProc("IsDialogMessageW").Call(hwnd, uintptr(unsafe.Pointer(&m)))
		if handled == 0 {
			user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&m)))
			user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
		}
	}
}
