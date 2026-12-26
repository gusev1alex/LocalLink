package main

import (
	"runtime"
	"syscall"
	"unsafe"
)

const (
	hostWindowStyle = 0x02CF0000 // overlapped, resizable, clip native children
	clientWidth     = 732
	clientHeight    = 565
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
	user32.NewProc("SetWindowPos").Call(hwnd, 0, 0, 0, uintptr(r.right-r.left), uintptr(r.bottom-r.top), 0x16)
}

func setMinClient(hwnd, ptr uintptr) {
	info := (*struct{ reserved, maximumSize, maximumPosition, minimumTrack, maximumTrack winPoint })(*(*unsafe.Pointer)(unsafe.Pointer(&ptr)))
	r := clientFrame(windowDPI(hwnd))
	info.minimumTrack = winPoint{r.right - r.left, r.bottom - r.top}
}

func gdiFont(size, weight int) uintptr {
	face, _ := syscall.UTF16PtrFromString("Segoe UI")
	font, _, _ := gdi32.NewProc("CreateFontW").Call(uintptr(-size), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
	runtime.KeepAlive(face)
	return font
}

func (s *windowState) installTheme() {
	s.theme.dpi = windowDPI(s.hwnd)
	s.font = gdiFont(s.dp(15), 400)
	s.theme.title = gdiFont(s.dp(27), 600)
	s.theme.strong = gdiFont(s.dp(19), 600)
	s.updatePalette()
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
	var contrast struct {
		size, flags uint32
		scheme      uintptr
	}
	contrast.size = uint32(unsafe.Sizeof(contrast))
	if ok, _, _ := user32.NewProc("SystemParametersInfoW").Call(0x42, uintptr(contrast.size), uintptr(unsafe.Pointer(&contrast)), 0); ok != 0 && contrast.flags&1 != 0 {
		system := func(index uintptr) uintptr { value, _, _ := user32.NewProc("GetSysColor").Call(index); return value }
		t.canvas, t.card, t.rail, t.border = system(5), system(5), system(15), system(8)
		t.ink, t.muted, t.accent, t.onAccent = system(8), system(8), system(13), system(14)
	}
}

func (s *windowState) closeTheme() {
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
	s.theme.origin = max(0, (int(client.right)-s.dp(clientWidth))/2)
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
	fill(dc, winRect{0, 0, rect(0, 0, 161, 0).right, client.bottom}, t.brush(t.rail))
	drawText(dc, t.strong, t.ink, rect(20, 25, 148, 59), "LocalLink", 0x824)
	titles := [...]string{"Главная", "Передача файлов", "Устройства", "Доступ", "Звук Windows", "Видео и дисплей", "Диагностика", "Настройки", "Файлы и лимиты"}
	drawText(dc, t.title, t.ink, rect(174, 24, 711, 62), titles[s.page], 0x824)
	card := func(l, top, r, b int) {
		bounds := rect(l, top, r, b)
		fill(dc, bounds, t.brush(t.card))
		user32.NewProc("FrameRect").Call(dc, uintptr(unsafe.Pointer(&bounds)), t.brush(t.border))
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
	fill(dc, rect(173, 511, 712, 512), t.brush(t.border))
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
	fill(item.dc, item.rect, t.brush(bg))
	user32.NewProc("FrameRect").Call(item.dc, uintptr(unsafe.Pointer(&item.rect)), t.brush(t.border))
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
