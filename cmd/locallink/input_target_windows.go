package main

import (
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"locallink/internal/transfer"
)

var (
	inputMonitorInfo   = user32.NewProc("GetMonitorInfoW")
	inputMetrics       = user32.NewProc("GetSystemMetrics")
	inputCursor        = user32.NewProc("GetPhysicalCursorPos")
	inputClip          = user32.NewProc("GetClipCursor")
	inputWindowMonitor = user32.NewProc("MonitorFromWindow")
	inputForeground    = user32.NewProc("GetForegroundWindow")
)

type inputMonitorInfoEx struct {
	size          uint32
	monitor, work inputRect
	flags         uint32
	name          [32]uint16
}

// Called once per capture. ScreenShare reserves its single viewer slot until
// capture and input release finish. The pointer also guards against late cleanup.
func bindCaptureInput(target captureOutput) func() {
	injected.Lock()
	injected.target = &target
	injected.warned = time.Time{}
	injected.Unlock()
	return func() {
		injected.Lock()
		defer injected.Unlock()
		if injected.target == &target {
			injected.target = nil
			releaseHeldInput()
		}
	}
}

// Validated under injected.Mutex. The host uses per-monitor DPI awareness.
// A monitor may be moved at runtime, so read its position for each event.
func currentInputView() (inputView, error) {
	target := injected.target
	if target == nil || target.monitor == 0 {
		return inputView{}, errInputDisplayChanged
	}
	var info inputMonitorInfoEx
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, _ := inputMonitorInfo.Call(target.monitor, uintptr(unsafe.Pointer(&info)))
	if ok == 0 {
		return inputView{}, errInputDisplayChanged
	}
	metric := func(id uintptr) int32 { v, _, _ := inputMetrics.Call(id); return int32(v) }
	left, top := metric(76), metric(77) // SM_XVIRTUALSCREEN, SM_YVIRTUALSCREEN
	desktop := inputRect{left, top, left + metric(78), top + metric(79)}
	return validateInputView(target, syscall.UTF16ToString(info.name[:]), info.monitor, desktop)
}

func (v inputView) windowVisible(hwnd uintptr) bool {
	if v.output == v.desktop {
		return true
	}
	monitor, _, _ := inputWindowMonitor.Call(hwnd, 0) // MONITOR_DEFAULTTONULL
	return hwnd != 0 && v.acceptsFocus(monitor)
}

func (v inputView) foregroundVisible() bool {
	if v.output == v.desktop {
		return true
	}
	hwnd, _, _ := inputForeground.Call()
	return v.windowVisible(hwnd)
}

var errInputFocus = errors.New("сначала щёлкни по окну на транслируемом экране")
var errInputCursor = errors.New("курсор за пределами транслируемого экрана. Перемести мышь в окно просмотра")

// A transient focus/geometry change must not kill the Mac's entire input
// helper. The next valid mouse action may be needed to bring focus back.
func skipTargetEvent(reason error) error {
	if time.Since(injected.warned) > 3*time.Second && w.ui != nil {
		injected.warned = time.Now()
		select {
		case w.ui <- func() { logLine("Управление: " + reason.Error()) }:
			postMessage.Call(w.hwnd, wmDispatch, 0, 0)
		default:
		}
	}
	return fmt.Errorf("%w: %w", transfer.ErrInputDisabled, reason)
}

func currentPointer() (inputPoint, bool) {
	var pos inputPoint
	ok, _, _ := inputCursor.Call(uintptr(unsafe.Pointer(&pos)))
	return pos, ok != 0
}

func (v inputView) canMove(p inputPoint) bool {
	if v.output == v.desktop {
		return true
	}
	var clip inputRect
	ok, _, _ := inputClip.Call(uintptr(unsafe.Pointer(&clip)))
	return ok != 0 && v.reachable(p, clip)
}

func (v inputView) placePointerInView() bool {
	if v.output == v.desktop {
		return true
	}
	p, ok := currentPointer()
	if !ok {
		return false
	}
	if v.output.contains(p) {
		return true
	}
	center := v.point(32768, 32768)
	if !v.canMove(center) || inject(v.mouseMove(center)) != 1 {
		return false
	}
	p, ok = currentPointer()
	return ok && v.output.contains(p)
}

func (v inputView) relativeMotion(delta winInput, inject func(...winInput) uint32) error {
	if !v.placePointerInView() {
		return skipTargetEvent(errInputCursor)
	}
	// Keep signed relative motion for games. Do not grab the local user's cursor
	// with ClipCursor, even temporarily.
	if inject(delta) != 1 {
		return skipTargetEvent(errors.New("Windows не приняла движение мыши"))
	}
	if v.output != v.desktop {
		// Acceleration can carry the pointer past a screen edge. Correct it only
		// if it actually left the image, never synthesize an off-screen click.
		if p, ok := currentPointer(); ok && !v.output.contains(p) {
			edge := v.output.clamp(p)
			if v.canMove(edge) {
				inject(v.mouseMove(edge))
			}
		}
	}
	return nil
}
