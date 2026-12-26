package main

import (
	"runtime"
	"syscall"
	"unsafe"
)

func chromeHit(hwnd, lp uintptr) uintptr {
	var point = winPoint{x: int32(int16(lp)), y: int32(int16(lp >> 16))}
	user32.NewProc("ScreenToClient").Call(hwnd, uintptr(unsafe.Pointer(&point)))
	var r winRect
	user32.NewProc("GetClientRect").Call(hwnd, uintptr(unsafe.Pointer(&r)))
	gap := int32(w.dp(5))
	left, right, top, bottom := point.x < gap, point.x >= r.right-gap, point.y < gap, point.y >= r.bottom-gap
	switch {
	case top && left:
		return 13
	case top && right:
		return 14
	case bottom && left:
		return 16
	case bottom && right:
		return 17
	case top:
		return 12
	case bottom:
		return 15
	case left:
		return 10
	case right:
		return 11
	case point.y < int32(w.dp(74)):
		if shell.advanced {
			if point.y >= int32(w.dp(18)) {
				return 1
			}
		} else {
			for _, b := range shell.buttons {
				if b.hit.ID != "" && int(point.x) >= b.x && int(point.x) < b.x+b.width && int(point.y) >= b.y && int(point.y) < b.y+b.height {
					return 1
				}
			}
		}
		return 2
	}
	return 1
}

var confirming, answered, accepted, deferredUpdates bool
var yesBtn, noBtn, questionText uintptr

func routeConfirm(hwnd uintptr, msg uint32, wp, lp uintptr) bool {
	switch msg {
	case wmCommand:
		if wp>>16 == 0 && (lp == yesBtn || lp == noBtn) && lp != 0 {
			accepted = lp == yesBtn
			answered = true
		}
		return true
	case wmDispatch:
		deferredUpdates = true
		return true
	case wmIdleUpdate, wmTimer, trayCallback, 0x214, 0x2e0, 0x1c:
		return true
	case wmDrop:
		shell32.NewProc("DragFinish").Call(wp)
		return true
	case 0x10:
		answered = true
		return true
	}
	return false
}
func paintConfirm(dc uintptr) {
	var r winRect
	user32.NewProc("GetClientRect").Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	fill(dc, r, w.theme.brush(w.theme.canvas))
	center := r.right / 2
	pane := winRect{center - int32(w.dp(275)), int32(w.dp(66)), center + int32(w.dp(275)), int32(w.dp(481))}
	rounded(dc, pane, w.theme.brush(w.theme.card), w.dp(35))
	pane.left += int32(w.dp(24))
	pane.top += int32(w.dp(22))
	drawText(dc, w.theme.title, w.theme.ink, pane, "Подтверждение", 0x820)
}

// A modal decision inside the existing top-level window. Defer asynchronous
// mutations until the visible identity and action have been accepted/rejected.
func yesNo(text string) bool {
	if confirming || w.hwnd == 0 {
		return false
	}
	bringForward(w.hwnd)
	var prior []uintptr
	for _, c := range w.theme.controls {
		prior = append(prior, c.handle)
	}
	for _, b := range shell.buttons {
		prior = append(prior, b.hwnd)
	}
	for i, h := range prior {
		v, _, _ := user32.NewProc("IsWindowVisible").Call(h)
		if v == 0 {
			prior[i] = 0
			continue
		}
		visible(h, false)
	}
	confirming = true
	answered = false
	accepted = false
	var r winRect
	user32.NewProc("GetClientRect").Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	makeChild := func(kind, label string, x, y, ww, hh int, style, id uintptr) uintptr {
		k, _ := syscall.UTF16PtrFromString(kind)
		v, _ := syscall.UTF16PtrFromString(label)
		h, _, _ := createWindow.Call(0, uintptr(unsafe.Pointer(k)), uintptr(unsafe.Pointer(v)), 0x50000000|style, uintptr(int(r.right)/2+w.dp(x)), uintptr(w.dp(y)), uintptr(w.dp(ww)), uintptr(w.dp(hh)), w.hwnd, id, w.instance, 0)
		runtime.KeepAlive(k)
		runtime.KeepAlive(v)
		sendMessage.Call(h, wmSetFont, w.font, 1)
		return h
	}
	questionText = makeChild("EDIT", text, -249, 145, 498, 232, 0x00200844, 503)
	noBtn = makeChild("BUTTON", "Отмена", -249, 405, 224, 42, tab|11, 501)
	yesBtn = makeChild("BUTTON", "Подтвердить", 12, 405, 237, 42, tab|11, 502)
	w.repaint()
	user32.NewProc("SetFocus").Call(noBtn)
	var m message
	for !answered && yesBtn != 0 && noBtn != 0 && questionText != 0 {
		v, _, _ := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(v) <= 0 {
			user32.NewProc("PostQuitMessage").Call(0)
			break
		}
		if m.message == 0x100 && m.wparam == 27 {
			break
		}
		if handled, _, _ := user32.NewProc("IsDialogMessageW").Call(w.hwnd, uintptr(unsafe.Pointer(&m))); handled != 0 {
			continue
		}
		user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&m)))
		user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
	}
	for _, h := range []uintptr{yesBtn, noBtn, questionText} {
		if h != 0 {
			user32.NewProc("DestroyWindow").Call(h)
		}
	}
	yesBtn, noBtn, questionText = 0, 0, 0
	confirming = false
	for _, h := range prior {
		if h != 0 {
			visible(h, true)
		}
	}
	if deferredUpdates {
		postMessage.Call(w.hwnd, wmDispatch, 0, 0)
		deferredUpdates = false
	}
	w.repaint()
	return answered && accepted
}
