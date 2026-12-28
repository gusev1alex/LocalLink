package main

import (
	"locallink/internal/canvas"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	hostWindowStyle = 0x82080000 // WS_POPUP | WS_CLIPCHILDREN | WS_SYSMENU
	clientWidth     = 912
	clientHeight    = 570
)

type winRect struct{ left, top, right, bottom int32 }
type winPoint struct{ x, y int32 }
type paintStruct struct {
	dc              uintptr
	erase           int32
	rect            winRect
	restore, update int32
	reserved        [32]byte
}
type drawItem struct {
	controlType, controlID, itemID, action, state uint32
	item, dc                                      uintptr
	rect                                          winRect
	data                                          uintptr
}

type nativeControl struct {
	handle              uintptr
	x, y, width, height int
}

type nativeTheme struct {
	dpi                                                      int
	origin                                                   int
	controls                                                 []nativeControl
	title, strong                                            uintptr
	canvas, card, rail, border, ink, muted, accent, onAccent uintptr
	brushes                                                  map[uintptr]uintptr
}

func (s *windowState) dp(n int) int {
	dpi := s.theme.dpi
	if dpi == 0 {
		dpi = 96
	}
	return (n*dpi + 48) / 96
}

func windowDPI(hwnd uintptr) int {
	dpi, _, _ := user32.NewProc("GetDpiForWindow").Call(hwnd)
	if dpi == 0 {
		return 96
	}
	return int(dpi)
}

func clientFrame(dpi int) winRect {
	r := winRect{right: int32(clientWidth * dpi / 96), bottom: int32(clientHeight * dpi / 96)}
	user32.NewProc("AdjustWindowRectExForDpi").Call(uintptr(unsafe.Pointer(&r)), hostWindowStyle, 0, 0, uintptr(dpi))
	return r
}

func sizeHostWindow(hwnd uintptr) {
	r := clientFrame(windowDPI(hwnd))
	var area winRect
	user32.NewProc("SystemParametersInfoW").Call(48, 0, uintptr(unsafe.Pointer(&area)), 0)
	width := min(r.right-r.left, area.right-area.left, (area.bottom-area.top)*8/5)
	if width <= 0 {
		width = 912
	}
	height := width * 5 / 8
	user32.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(area.left+(area.right-area.left-width)/2), uintptr(area.top+(area.bottom-area.top-height)/2), uintptr(width), uintptr(height), 0x14)
	pref := uint32(2)
	syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute").Call(hwnd, 33, uintptr(unsafe.Pointer(&pref)), 4)
}

func setMinClient(hwnd, ptr uintptr) {
	info := (*struct{ reserved, maximumSize, maximumPosition, minimumTrack, maximumTrack winPoint })(*(*unsafe.Pointer)(unsafe.Pointer(&ptr)))
	r := clientFrame(windowDPI(hwnd))
	info.minimumTrack = winPoint{r.right - r.left, r.bottom - r.top}
}

func gdiFont(size, weight int) uintptr {
	face, _ := syscall.UTF16PtrFromString("PT Serif")
	font, _, _ := gdi32.NewProc("CreateFontW").Call(uintptr(-size), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	runtime.KeepAlive(face)
	return font
}

var fontHandles []uintptr

func (s *windowState) installTheme() {
	for _, data := range canvas.DesktopFonts() {
		var count uint32
		handle, _, _ := gdi32.NewProc("AddFontMemResourceEx").Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 0, uintptr(unsafe.Pointer(&count)))
		runtime.KeepAlive(data)
		if handle != 0 {
			fontHandles = append(fontHandles, handle)
		}
	}
	readAppearance()
	s.theme.dpi = windowDPI(s.hwnd)
	s.refreshFonts()
	s.updatePalette()
}

func (s *windowState) refreshFonts() {
	old := []uintptr{s.font, s.theme.title, s.theme.strong}
	s.font = gdiFont(s.dp(15), 400)
	s.theme.title = gdiFont(s.dp(27), 700)
	s.theme.strong = gdiFont(s.dp(19), 700)
	for _, c := range s.theme.controls {
		face := s.font
		if c.handle == s.hostState {
			face = s.theme.strong
		}
		sendMessage.Call(c.handle, wmSetFont, face, 0)
	}
	for _, handle := range old {
		if handle != 0 {
			gdi32.NewProc("DeleteObject").Call(handle)
		}
	}
}

func color(rgb uintptr) uintptr { return (rgb&0xff)<<16 | rgb&0xff00 | (rgb>>16)&0xff }

func (s *windowState) updatePalette() {
	t := &s.theme
	for _, brush := range t.brushes {
		gdi32.NewProc("DeleteObject").Call(brush)
	}
	t.brushes = make(map[uintptr]uintptr)
	t.canvas, t.card, t.rail, t.border = color(0xf8f7f4), color(0xfffefc), color(0xefece6), color(0xdfdad0)
	t.ink, t.muted, t.accent, t.onAccent = color(0x292620), color(0x555047), color(0x4c473f), color(0xffffff)
	deskPalette(t)
	var contrast struct {
		size, flags uint32
		scheme      uintptr
	}
	contrast.size = uint32(unsafe.Sizeof(contrast))
	shell.contrast = false
	if ok, _, _ := user32.NewProc("SystemParametersInfoW").Call(0x42, uintptr(contrast.size), uintptr(unsafe.Pointer(&contrast)), 0); ok != 0 && contrast.flags&1 != 0 {
		shell.contrast = true
		system := func(index uintptr) uintptr { value, _, _ := user32.NewProc("GetSysColor").Call(index); return value }
		t.canvas, t.card, t.rail, t.border = system(5), system(5), system(15), system(8)
		t.ink, t.muted, t.accent, t.onAccent = system(8), system(8), system(13), system(14)
	}
}

func (s *windowState) closeTheme() {
	defer func() {
		for _, h := range fontHandles {
			gdi32.NewProc("RemoveFontMemResourceEx").Call(h)
		}
		fontHandles = nil
	}()
	for _, brush := range s.theme.brushes {
		gdi32.NewProc("DeleteObject").Call(brush)
	}
	for _, font := range []uintptr{s.font, s.theme.title, s.theme.strong} {
		if font != 0 {
			gdi32.NewProc("DeleteObject").Call(font)
		}
	}
}

func (s *windowState) emphasize(h uintptr) {
	sendMessage.Call(h, wmSetFont, s.theme.strong, 1)
}

func (s *windowState) layout() {
	var client winRect
	user32.NewProc("GetClientRect").Call(s.hwnd, uintptr(unsafe.Pointer(&client)))
	s.theme.origin = max(0, (int(client.right)-s.dp(582))/2) - s.dp(152)
	for _, control := range s.theme.controls {
		user32.NewProc("MoveWindow").Call(control.handle, uintptr(s.theme.origin+s.dp(control.x)), uintptr(s.dp(control.y)), uintptr(s.dp(control.width)), uintptr(s.dp(control.height)), 1)
	}
	s.repaint()
}

func (s *windowState) repaint() {
	user32.NewProc("RedrawWindow").Call(s.hwnd, 0, 0, 0x81)
}

func (t *nativeTheme) brush(c uintptr) uintptr {
	if h, ok := t.brushes[c]; ok {
		return h
	}
	if t.brushes == nil {
		return 0
	}
	h, _, _ := gdi32.NewProc("CreateSolidBrush").Call(c)
	t.brushes[c] = h
	return h
}

func fill(dc uintptr, rect winRect, brush uintptr) {
	user32.NewProc("FillRect").Call(dc, uintptr(unsafe.Pointer(&rect)), brush)
}

func drawText(dc, font, fg uintptr, rect winRect, title string, flags uintptr) {
	old, _, _ := gdi32.NewProc("SelectObject").Call(dc, font)
	gdi32.NewProc("SetBkMode").Call(dc, 1)
	gdi32.NewProc("SetTextColor").Call(dc, fg)
	chars, err := syscall.UTF16FromString(title)
	if err == nil {
		user32.NewProc("DrawTextW").Call(dc, uintptr(unsafe.Pointer(&chars[0])), ^uintptr(0), uintptr(unsafe.Pointer(&rect)), flags)
		runtime.KeepAlive(chars)
	}
	gdi32.NewProc("SelectObject").Call(dc, old)
}

func (s *windowState) paint(hwnd uintptr) uintptr {
	var ps paintStruct
	dc, _, _ := user32.NewProc("BeginPaint").Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer user32.NewProc("EndPaint").Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	if confirming {
		paintConfirm(dc)
		return 0
	}
	if shell.ready && !shell.advanced {
		blitFront(dc, 0, 0)
		return 0
	}
	s.drawShell(hwnd, dc)
	return 0
}

func (s *windowState) drawShell(hwnd, dc uintptr) {
	t := &s.theme
	if t.brushes == nil {
		return
	}
	var client winRect
	user32.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&client)))
	fill(dc, client, t.brush(t.canvas))
	rect := func(l, top, r, b int) winRect {
		return winRect{int32(t.origin + s.dp(l)), int32(s.dp(top)), int32(t.origin + s.dp(r)), int32(s.dp(b))}
	}
	// Subtle deterministic grain, stable across repaints.
	dot := gdi32.NewProc("SetPixelV")
	seed := uint32(7181)
	ink := mixColor(t.canvas, t.ink, 3)
	for i := 0; i < 680; i++ {
		seed = 1664525*seed + 1013904223
		dot.Call(dc, uintptr(seed>>16)%uintptr(max(1, client.right)), uintptr(seed&65535)%uintptr(max(1, client.bottom)), ink)
	}
	card := func(l, top, r, b int) {
		bounds := rect(l, top, r, b)
		rounded(dc, bounds, t.brush(t.card), s.dp(29))
	}
	switch s.page {
	case pageHost:
		card(173, 76, 712, 172)
		card(173, 180, 712, 320)
		card(173, 337, 712, 506)
	case pageFiles:
		card(173, 76, 712, 172)
		card(173, 179, 712, 305)
		card(173, 313, 712, 500)
	case pagePair:
		card(173, 137, 712, 282)
		card(173, 299, 712, 451)
	case pageSettings:
		card(173, 86, 440, 202)
		card(444, 86, 712, 202)
		card(173, 205, 440, 312)
		card(444, 205, 712, 312)
		card(173, 340, 712, 501)
	case pageAccess, pageLimits:
		card(173, 76, 712, 172)
		card(173, 179, 712, 301)
		card(173, 305, 712, 499)
	default:
		card(173, 84, 712, 501)
	}

}

func (s *windowState) paintLabel(dc, control uintptr) uintptr {
	t := &s.theme
	bg, fg := t.card, t.ink
	switch control {
	case s.notice, s.pairIntro:
		bg, fg = t.canvas, t.muted
	case s.deviceAddress, s.hostDetail, s.readinessLabel, s.receivingLabel, s.accessNote:
		fg = t.muted
	}
	gdi32.NewProc("SetBkColor").Call(dc, bg)
	gdi32.NewProc("SetTextColor").Call(dc, fg)
	return t.brush(bg)
}

func (s *windowState) paintButton(ptr uintptr) uintptr {
	item := (*drawItem)(*(*unsafe.Pointer)(unsafe.Pointer(&ptr)))
	if item.controlID >= 400 && item.controlID < 500 {
		return drawFrontButton(int(item.controlID-400), item)
	}
	if item.controlType != 4 {
		return 0
	}
	t := &s.theme
	bg, fg := t.card, t.ink
	activeNav := (item.controlID == 114 && s.page == pageHost) || (item.controlID == 113 && s.page == pageFiles) ||
		(item.controlID == 138 && s.page == pagePair) || (item.controlID == 151 && s.page >= pageAccess)
	primary := item.controlID == 139 || item.controlID == 104 || item.controlID == 146
	if item.state&4 != 0 {
		bg, fg = t.canvas, t.muted
	} else if primary || activeNav {
		bg, fg = t.accent, t.onAccent
	}
	if item.state&1 != 0 {
		bg, fg = t.rail, t.ink
	}
	nav := item.rect.bottom-item.rect.top > 0 && (item.controlID == 114 || item.controlID == 138 || item.controlID == 151 || item.controlID == 150 || item.item == fileTab)
	if item.controlID == 113 && item.item != fileTab {
		activeNav = false
		bg = t.rail
		fg = t.ink
	}
	background := t.card
	if nav {
		background = t.canvas
	}
	fill(item.dc, item.rect, t.brush(background))
	if nav && !activeNav {
		bg = t.canvas
	} else if !nav && !primary && item.state&1 == 0 {
		bg = t.rail
	}
	if activeNav {
		shadow := item.rect
		shadow.top += 3
		shadow.left += 3
		rounded(item.dc, shadow, t.brush(t.border), s.dp(26))
		bg = t.card
		fg = t.ink
	}
	if scheme >= 4 && primary && item.state&4 == 0 {
		bg = color(0x486657)
		fg = 0xffffff
	}
	inner := item.rect
	inner.right -= 2
	inner.bottom -= 2
	rounded(item.dc, inner, t.brush(bg), s.dp(24))
	if item.controlID == 151 {
		gear(item.dc, inner, fg)
		return 1
	}
	flags := uintptr(0x8025) // center, vcenter, single line, end ellipsis
	if item.state&0x100 != 0 {
		flags |= 0x100000
	} // DT_HIDEPREFIX
	drawText(item.dc, s.font, fg, item.rect, get(item.item), flags)
	if item.state&0x10 != 0 && item.state&0x200 == 0 {
		r := item.rect
		user32.NewProc("InflateRect").Call(uintptr(unsafe.Pointer(&r)), ^uintptr(2), ^uintptr(2))
		user32.NewProc("DrawFocusRect").Call(item.dc, uintptr(unsafe.Pointer(&r)))
	}
	return 1
}
