//go:build windows

package main

import (
	"context"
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

// launcherVersion is the release tag, set by build.sh; local builds leave it empty.
var launcherVersion string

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
	case 0xf: // WM_PAINT
		paint(hwnd)
		return 0
	case 0x14: // WM_ERASEBKGND: WM_PAINT fills the whole client area.
		return 1
	case 0x138: // WM_CTLCOLORSTATIC
		if b, ok := ctlColor(w, l); ok {
			return b
		}
	case 0x2b: // WM_DRAWITEM
		if drawButton(l) {
			return 1
		}
	case 0x1a: // WM_SETTINGCHANGE: the app mode changed in Settings.
		if l != 0 && windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&l))) == "ImmersiveColorSet" {
			applyTheme(hwnd)
		}
	case 0x10: // WM_CLOSE
		if !confirmClose(hwnd) {
			return 0
		}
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
			refreshing = true
			setText(accountNote, "正在刷新…")
			refreshAccount(hwnd)
			return 0
		}
		if id == usageButtonID {
			openAccountLink(usageURL, "已在浏览器中打开使用记录，用注册邮箱登录后可查看每次请求的模型和费用。")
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
	pinLauncher(exe)
	instance, _, _ = kernel32.NewProc("GetModuleHandleW").Call(0)
	cursor, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
	largeIcon := brandIcon(11, 12) // SM_CXICON, SM_CYICON
	smallIcon := brandIcon(49, 50) // SM_CXSMICON, SM_CYSMICON
	if largeIcon == 0 || smallIcon == 0 {
		os.Exit(1)
	}
	dc, _, _ := getDC.Call(0)
	if v, _, _ := gdi32.NewProc("GetDeviceCaps").Call(dc, 88); v > 0 { // LOGPIXELSX
		dpi = int(v)
	}
	releaseDC.Call(0, dc)
	logo, _, _ = loadImage.Call(instance, 1, 1, uintptr(s(40)), uintptr(s(40)), 0)
	const ui = "Microsoft YaHei UI"
	fonts.text = newFont(13, 400, ui)
	fonts.small = newFont(12, 400, ui)
	fonts.title = newFont(20, 600, ui)
	fonts.heading = newFont(14, 600, ui)
	fonts.balance = newFont(26, 600, "Segoe UI")
	fonts.mono = newFont(12, 400, "Consolas")
	fonts.glyph = newFont(16, 400, "Segoe MDL2 Assets")
	colors = themePalette(systemDark())
	class := windowClass{Proc: syscall.NewCallback(windowProc), Instance: instance, Icon: largeIcon, Cursor: cursor, ClassName: wide("AIBJConnectWindow")}
	registered, _, _ := user32.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&class)))
	if registered == 0 {
		os.Exit(1)
	}
	const style = 0xca0000 | 0x2000000 // caption, system menu, minimize box, clip children
	frame := rect{0, 0, int32(s(520)), int32(s(448))}
	user32.NewProc("AdjustWindowRectEx").Call(uintptr(unsafe.Pointer(&frame)), style, 0, 0)
	hwnd, _, _ := createWindow.Call(0, ptr(class.ClassName), ptr(wide("AIBJ Connect")), style,
		0x80000000, 0x80000000, uintptr(frame.Right-frame.Left), uintptr(frame.Bottom-frame.Top), 0, 0, instance, 0)
	if hwnd == 0 {
		os.Exit(1)
	}
	const wmSetIcon, wmGetIcon = 0x80, 0x7f
	const iconSmall, iconBig = 0, 1
	sendMessage.Call(hwnd, wmSetIcon, iconSmall, smallIcon)
	sendMessage.Call(hwnd, wmSetIcon, iconBig, largeIcon)
	windows.NewLazySystemDLL("comctl32.dll").NewProc("InitCommonControls").Call()
	card := func(p palette) uint32 { return p.card }
	border := func(p palette) uint32 { return p.border }

	// Header: brand, helper version and gateway.
	titleWidth := measure(fonts.title, "AIBJ Connect") + s(4)
	textLabel(hwnd, "AIBJ Connect", ssCenterImage, s(72), s(14), titleWidth, s(28), fonts.title, roleFg, roleBg)
	versionText := launcherVersion
	if versionText == "" {
		versionText = "开发版"
	}
	vx, vw := s(72)+titleWidth+s(6), measure(fonts.mono, versionText)+s(16)
	shapes = append(shapes, shape{vx, s(19), vw, s(19), s(9), func(p palette) uint32 { return p.pill }, func(p palette) uint32 { return p.pillLine }})
	version := textLabel(hwnd, versionText, ssCenter|ssCenterImage, vx+s(2), s(20), vw-s(4), s(17), fonts.mono, roleAccent, rolePill)
	textLabel(hwnd, "AI 上手助手 · 一键接好 Codex 与 Claude", ssCenterImage, s(72), s(42), s(300), s(18), fonts.small, roleMuted, roleBg)
	const gatewayText = "网关   z.aibj.me"
	gw := measure(fonts.mono, gatewayText) + s(34)
	gx := s(500) - gw
	shapes = append(shapes, shape{gx, s(18), gw, s(24), s(12), card, border},
		shape{gx + s(11), s(26), s(8), s(8), s(4), func(p palette) uint32 { return p.ok }, func(p palette) uint32 { return p.ok }})
	endpoint := textLabel(hwnd, gatewayText, ssCenterImage, gx+s(25), s(20), gw-s(31), s(20), fonts.mono, roleMuted, roleCard)

	// Account: balance, usage records, refresh, buy and redeem.
	shapes = append(shapes, shape{s(20), s(76), s(480), s(98), s(12), card, func(p palette) uint32 { return p.accentLine }})
	balanceCaption = textLabel(hwnd, "账户", ssCenterImage, s(36), s(86), s(200), s(18), fonts.small, roleMuted, roleCard)
	accountNote = textLabel(hwnd, "", ssRight|ssCenterImage|ssEllipsis, s(240), s(86), s(244), s(18), fonts.small, roleMuted, roleCard)
	balanceValue = textLabel(hwnd, "", ssCenterImage, s(36), s(112), s(120), s(42), fonts.balance, roleAccent, roleCard)
	usage := button(hwnd, "使用记录", iconButton, s(160), s(121), s(26), s(26), usageButtonID)
	refresh := button(hwnd, "刷新余额", iconButton, s(190), s(121), s(26), s(26), accountButtonID)
	glyphs[usageButtonID], glyphs[accountButtonID] = "\ue81c", "\ue72c" // History, Refresh
	addTip(hwnd, usage, "使用记录")
	addTip(hwnd, refresh, "刷新余额")
	buy := button(hwnd, "购买兑换码", secondaryButton, s(266), s(118), s(106), s(34), buyButtonID)
	redeem := button(hwnd, "兑换充值", secondaryButton, s(378), s(118), s(106), s(34), redeemButtonID)
	if balanceValue == 0 || usage == 0 || refresh == 0 || buy == 0 || redeem == 0 {
		os.Exit(1)
	}
	showAccount(accountResult{view: account, ok: true})

	// One card per desktop app.
	for row, app := range [][2]string{{"Codex", "ChatGPT 桌面版"}, {"Claude", "Claude 桌面版"}} {
		top := s(184 + 94*row)
		shapes = append(shapes, shape{s(20), top, s(480), s(86), s(12), card, border},
			shape{s(472), top + s(16), s(12), s(3), s(1), func(p palette) uint32 { return p.accent }, func(p palette) uint32 { return p.accent }})
		nameWidth := measure(fonts.heading, app[0]) + s(4)
		textLabel(hwnd, app[0], ssCenterImage, s(36), top+s(10), nameWidth, s(22), fonts.heading, roleFg, roleCard)
		textLabel(hwnd, app[1], ssCenterImage, s(36)+nameWidth+s(8), top+s(11), s(200), s(20), fonts.small, roleMuted, roleCard)
		if row == 0 {
			// WS_TABSTOP | BS_AUTOCHECKBOX, visible only during a new installation.
			cleanupCheck = child(hwnd, "BUTTON", "安装后清理安装包", 0x10003, s(332), top+s(10), s(132), s(22), cleanupCheckID, fonts.small)
			looks[cleanupCheck] = [2]role{roleMuted, roleCard}
			user32.NewProc("ShowWindow").Call(cleanupCheck, 0)
		}
		ids := [...]uintptr{1, 2, 3}
		if row == 1 {
			ids = [...]uintptr{claudeButtonID, claudeButtonID + 1, claudeButtonID + 2}
		}
		for i, text := range []string{"安装并配置", "测试连接", "恢复配置"} {
			kind := secondaryButton
			if i == 0 {
				kind = primaryButton
			}
			b := button(hwnd, text, kind, s(32+152*i), top+s(42), s(150), s(34), ids[i])
			if b == 0 {
				os.Exit(1)
			}
			if row == 0 && i == 0 {
				setupButton = b
			}
		}
	}
	status = textLabel(hwnd, "未安装 ChatGPT 或 Claude 时，助手会下载官方安装包。Claude 可选 AIBJ 镜像。", 0, s(24), s(372), s(472), s(40), fonts.small, roleMuted, roleBg)
	progressBar = child(hwnd, "msctls_progress32", "", 1, s(24), s(420), s(472), s(6), 0, 0)
	user32.NewProc("ShowWindow").Call(progressBar, 0)
	applyTheme(hwnd)
	user32.NewProc("ShowWindow").Call(hwnd, 1)
	user32.NewProc("UpdateWindow").Call(hwnd)
	if len(os.Args) == 2 && os.Args[1] == "--self-test" {
		var opened string
		openBrowser = func(url string) error { opened = url; return nil }
		sendMessage.Call(redeem, 0xf5, 0, 0) // BM_CLICK
		if opened != "https://z.aibj.me/redeem" || windowText(endpoint) != "网关   z.aibj.me" {
			os.Exit(4)
		}
		opened = ""
		sendMessage.Call(buy, 0xf5, 0, 0)
		if opened != account.BuyURL {
			os.Exit(4)
		}
		sendMessage.Call(usage, 0xf5, 0, 0)
		if opened != "https://z.aibj.me/usage" {
			os.Exit(4)
		}
		showAccount(accountResult{view: accountView{Connected: true, Email: "ab***@qq.com", HasAmount: true, Label: "钱包余额", Balance: 1.5}, ok: true})
		if windowText(balanceValue) != "$1.50" || windowText(balanceCaption) != "钱包余额" || windowText(accountNote) != "ab***@qq.com" {
			os.Exit(4)
		}
		// The icons follow the amount and must stay left of the buy button.
		if v, u, r, b := windowRect(balanceValue), windowRect(usage), windowRect(refresh), windowRect(buy); u.Left < v.Right || r.Left < u.Right || r.Right > b.Left {
			os.Exit(4)
		}
		if windowText(version) == "" || (launcherVersion != "" && !strings.HasPrefix(windowText(version), "v")) {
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
		ctx, cancel := context.WithCancel(context.Background())
		// Check the control's own WS_VISIBLE bit. In a noninteractive test
		// session Windows may keep the entire parent window hidden.
		const gwlStyle = ^uintptr(15) // GWL_STYLE = -16
		if style, _, _ := user32.NewProc("GetWindowLongW").Call(cleanupCheck, gwlStyle); style&0x10000000 == 0 || cleanupChoice(ctx) != "0" {
			os.Exit(5)
		}
		sendMessage.Call(cleanupCheck, 0xf5, 0, 0) // BM_CLICK
		if cleanupChoice(ctx) != "1" {
			os.Exit(5)
		}
		cancel()
		if cleanupChoice(ctx) != "0" {
			os.Exit(5)
		}
		// Update progress reaches the bar, and the launcher knows its own file.
		p, text, ok := parseProgress("37\t正在下载 v9.9.9… 37%")
		applying = true
		handleUpdate(hwnd, updateResult{progress: true, percent: p, text: text}, launcherPath)
		applying = false
		if n, _, _ := sendMessage.Call(progressBar, 0x408, 0, 0); !ok || n != 37 || windowText(status) != "正在下载 v9.9.9… 37%" {
			os.Exit(6)
		}
		if _, _, ok := parseProgress("更新包校验失败"); ok || launcherStat == nil || launcherReplaced() || !confirmClose(hwnd) {
			os.Exit(6)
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
