//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The launcher follows the Windows app mode (Settings > Personalization >
// Colors) and repaints when it changes. The colors match the macOS launcher.

type role int

const (
	roleBg role = iota
	roleCard
	rolePill
	roleFg
	roleMuted
	roleAccent
)

type palette struct {
	bg, card, pill, fg, muted, accent        uint32
	border, accentLine, pillLine, ok         uint32
	primary, primaryText, secondary, secLine uint32
}

func (p palette) of(r role) uint32 {
	switch r {
	case roleCard:
		return p.card
	case rolePill:
		return p.pill
	case roleFg:
		return p.fg
	case roleMuted:
		return p.muted
	case roleAccent:
		return p.accent
	}
	return p.bg
}

type rect struct{ Left, Top, Right, Bottom int32 }

// A rounded rectangle painted on the window background, behind the controls.
type shape struct {
	x, y, w, h, radius int
	fill, line         func(palette) uint32
}

type buttonKind int

const (
	primaryButton buttonKind = iota
	secondaryButton
	iconButton
)

var (
	dwmapi       = windows.NewLazySystemDLL("dwmapi.dll")
	beginPaint   = user32.NewProc("BeginPaint")
	endPaint     = user32.NewProc("EndPaint")
	fillRect     = user32.NewProc("FillRect")
	drawText     = user32.NewProc("DrawTextW")
	getDC        = user32.NewProc("GetDC")
	releaseDC    = user32.NewProc("ReleaseDC")
	createBrush  = gdi32.NewProc("CreateSolidBrush")
	createPen    = gdi32.NewProc("CreatePen")
	selectObject = gdi32.NewProc("SelectObject")
	deleteObject = gdi32.NewProc("DeleteObject")
	roundRect    = gdi32.NewProc("RoundRect")
	setTextColor = gdi32.NewProc("SetTextColor")
	setBkColor   = gdi32.NewProc("SetBkColor")
	setBkMode    = gdi32.NewProc("SetBkMode")

	colors  palette
	dpi     = 96
	brushes = map[uint32]uintptr{}
	looks   = map[uintptr][2]role{}    // static control: text and background
	kinds   = map[uintptr]buttonKind{} // button ID: style
	glyphs  = map[uintptr]string{}     // icon button ID: Segoe MDL2 glyph
	shapes  []shape
	logo    uintptr
	tooltip uintptr
	fonts   struct{ text, small, title, heading, balance, mono, glyph uintptr }
)

// s scales a 96-DPI length to the system DPI; the manifest is system DPI aware.
func s(v int) int { return v * dpi / 96 }

// rgb turns 0xRRGGBB into a Win32 COLORREF.
func rgb(c uint32) uint32 { return (c>>16)&0xff | c&0xff00 | (c&0xff)<<16 }

func mix(a, b uint32, t float64) uint32 {
	var out uint32
	for shift := uint(0); shift < 24; shift += 8 {
		x, y := float64((a>>shift)&0xff), float64((b>>shift)&0xff)
		out |= uint32(x+(y-x)*t+0.5) << shift
	}
	return out
}

func systemDark() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && v == 0
}

func themePalette(dark bool) palette {
	p := palette{bg: rgb(0xF2F5F9), card: rgb(0xFFFFFF), border: rgb(0xD9E1EB), fg: rgb(0x101A29), muted: rgb(0x5B6B80),
		accent: rgb(0x0A8494), primary: rgb(0x0A8494), secondary: rgb(0xF2F5F9), secLine: rgb(0xCDD6E1), ok: rgb(0x1FA45A)}
	if dark {
		p = palette{bg: rgb(0x0A111C), card: rgb(0x101A29), border: rgb(0x1E2C40), fg: rgb(0xEAF0F8), muted: rgb(0x8A9AB0),
			accent: rgb(0x53E0EC), primary: rgb(0x13879A), secondary: rgb(0x16243A), secLine: rgb(0x2A3C55), ok: rgb(0x34C759)}
	}
	p.primaryText = rgb(0xFFFFFF)
	p.pill = mix(p.bg, p.accent, 0.10)
	p.pillLine = mix(p.bg, p.accent, 0.40)
	p.accentLine = mix(p.card, p.accent, 0.45)
	return p
}

func brush(c uint32) uintptr {
	if b, ok := brushes[c]; ok {
		return b
	}
	b, _, _ := createBrush.Call(uintptr(c))
	brushes[c] = b
	return b
}

func themeProgress() {
	if progressBar != 0 {
		sendMessage.Call(progressBar, 0x409, 0, uintptr(colors.accent))  // PBM_SETBARCOLOR
		sendMessage.Call(progressBar, 0x2001, 0, uintptr(colors.border)) // PBM_SETBKCOLOR
	}
}

// applyTheme reads the app mode, darkens the title bar to match and repaints.
func applyTheme(hwnd uintptr) {
	dark := systemDark()
	colors = themePalette(dark)
	for c, b := range brushes {
		deleteObject.Call(b)
		delete(brushes, c)
	}
	var on int32
	if dark {
		on = 1
	}
	if p := dwmapi.NewProc("DwmSetWindowAttribute"); p.Find() == nil {
		p.Call(hwnd, 20, uintptr(unsafe.Pointer(&on)), 4) // DWMWA_USE_IMMERSIVE_DARK_MODE
	}
	themeProgress()
	user32.NewProc("RedrawWindow").Call(hwnd, 0, 0, 0x1|0x4|0x80|0x100) // invalidate, erase, children, now
}

func newFont(px, weight int, face string) uintptr {
	height := -s(px)
	f, _, _ := gdi32.NewProc("CreateFontW").Call(uintptr(height), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, ptr(wide(face)))
	if f == 0 {
		f, _, _ = gdi32.NewProc("GetStockObject").Call(17)
	}
	return f
}

func measure(font uintptr, text string) int {
	dc, _, _ := getDC.Call(0)
	defer releaseDC.Call(0, dc)
	old, _, _ := selectObject.Call(dc, font)
	defer selectObject.Call(dc, old)
	u := windows.StringToUTF16(text)
	var size struct{ CX, CY int32 }
	gdi32.NewProc("GetTextExtentPoint32W").Call(dc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&size)))
	return int(size.CX)
}

func windowText(h uintptr) string {
	var buf [256]uint16
	user32.NewProc("GetWindowTextW").Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:])
}

func windowRect(h uintptr) rect {
	var r rect
	user32.NewProc("GetWindowRect").Call(h, uintptr(unsafe.Pointer(&r)))
	return r
}

func move(h uintptr, x, y, w, height int) {
	user32.NewProc("MoveWindow").Call(h, uintptr(x), uintptr(y), uintptr(w), uintptr(height), 1)
}

func child(parent uintptr, class, text string, style uintptr, x, y, w, h int, id, f uintptr) uintptr {
	handle, _, _ := createWindow.Call(0, ptr(wide(class)), ptr(wide(text)), 0x50000000|style,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h), parent, id, instance, 0)
	sendMessage.Call(handle, 0x30, f, 1)
	return handle
}

const (
	ssRight       = 0x2
	ssCenter      = 0x1
	ssNoPrefix    = 0x80
	ssCenterImage = 0x200 // vertically centers one line
	ssEllipsis    = 0x4000
)

func textLabel(parent uintptr, text string, style uintptr, x, y, w, h int, f uintptr, fg, bg role) uintptr {
	handle := child(parent, "STATIC", text, ssNoPrefix|style, x, y, w, h, 0, f)
	looks[handle] = [2]role{fg, bg}
	return handle
}

func button(parent uintptr, text string, kind buttonKind, x, y, w, h int, id uintptr) uintptr {
	handle := child(parent, "BUTTON", text, 0x10000|0xb, x, y, w, h, id, fonts.text) // WS_TABSTOP, BS_OWNERDRAW
	kinds[id] = kind
	return handle
}

func addTip(parent, tool uintptr, text string) {
	if tooltip == 0 {
		tooltip, _, _ = createWindow.Call(0x8, ptr(wide("tooltips_class32")), 0, 0x80000000|0x1|0x2,
			0x80000000, 0x80000000, 0x80000000, 0x80000000, parent, 0, instance, 0)
		if tooltip == 0 {
			return
		}
	}
	info := struct {
		Size, Flags uint32
		Window, ID  uintptr
		Rect        rect
		Instance    uintptr
		Text        *uint16
		Param       uintptr
	}{Flags: 0x11, Window: parent, ID: tool, Text: wide(text)} // TTF_IDISHWND | TTF_SUBCLASS
	info.Size = uint32(unsafe.Sizeof(info))
	sendMessage.Call(tooltip, 0x432, 0, uintptr(unsafe.Pointer(&info))) // TTM_ADDTOOLW
}

func drawShape(dc uintptr, r rect, radius int, fill, line uint32) {
	pen, _, _ := createPen.Call(0, 1, uintptr(line))
	oldPen, _, _ := selectObject.Call(dc, pen)
	oldBrush, _, _ := selectObject.Call(dc, brush(fill))
	roundRect.Call(dc, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right), uintptr(r.Bottom), uintptr(radius*2), uintptr(radius*2))
	selectObject.Call(dc, oldBrush)
	selectObject.Call(dc, oldPen)
	deleteObject.Call(pen)
}

type paintStruct struct {
	DC                 uintptr
	Erase              int32
	Paint              rect
	Restore, IncUpdate int32
	Reserved           [32]byte
}

func paint(hwnd uintptr) {
	var ps paintStruct
	dc, _, _ := beginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer endPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	var client rect
	user32.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&client)))
	fillRect.Call(dc, uintptr(unsafe.Pointer(&client)), brush(colors.bg))
	for _, sh := range shapes {
		r := rect{int32(sh.x), int32(sh.y), int32(sh.x + sh.w), int32(sh.y + sh.h)}
		drawShape(dc, r, sh.radius, sh.fill(colors), sh.line(colors))
	}
	if logo != 0 {
		user32.NewProc("DrawIconEx").Call(dc, uintptr(s(22)), uintptr(s(18)), logo, uintptr(s(40)), uintptr(s(40)), 0, 0, 3)
	}
}

func ctlColor(dc, h uintptr) (uintptr, bool) {
	look, ok := looks[h]
	if !ok {
		return 0, false
	}
	bg := colors.of(look[1])
	setTextColor.Call(dc, uintptr(colors.of(look[0])))
	setBkColor.Call(dc, uintptr(bg))
	return brush(bg), true
}

type drawItem struct {
	Type, ID, Item, Action, State uint32
	Window, DC                    uintptr
	Rect                          rect
	Data                          uintptr
}

func drawButton(l uintptr) bool {
	d := *(**drawItem)(unsafe.Pointer(&l))
	kind, ok := kinds[uintptr(d.ID)]
	if !ok || d.Type != 4 { // ODT_BUTTON
		return false
	}
	pressed, disabled := d.State&0x1 != 0, d.State&0x4 != 0
	focused := d.State&0x10 != 0 && d.State&0x200 == 0 // keyboard focus only
	fillRect.Call(d.DC, uintptr(unsafe.Pointer(&d.Rect)), brush(colors.card))
	text, textColor, f := windowText(d.Window), colors.fg, fonts.text
	switch kind {
	case primaryButton:
		fill := colors.primary
		if pressed {
			fill = mix(fill, 0, 0.18)
		}
		line := fill
		if focused {
			line = colors.accent
		}
		drawShape(d.DC, d.Rect, s(6), fill, line)
		textColor = colors.primaryText
	case secondaryButton:
		fill, line := colors.secondary, colors.secLine
		if pressed {
			fill = mix(fill, colors.accent, 0.18)
		}
		if focused {
			line = colors.accent
		}
		drawShape(d.DC, d.Rect, s(6), fill, line)
	case iconButton:
		if pressed || focused {
			tint := mix(colors.card, colors.accent, 0.15)
			drawShape(d.DC, d.Rect, s(6), tint, tint)
		}
		text, textColor, f = glyphs[uintptr(d.ID)], colors.accent, fonts.glyph
	}
	if disabled {
		textColor = colors.muted
	}
	setBkMode.Call(d.DC, 1) // TRANSPARENT
	setTextColor.Call(d.DC, uintptr(textColor))
	old, _, _ := selectObject.Call(d.DC, f)
	r := d.Rect
	drawText.Call(d.DC, ptr(wide(text)), ^uintptr(0), uintptr(unsafe.Pointer(&r)), 0x25) // center, vcenter, single line
	selectObject.Call(d.DC, old)
	return true
}
