package main

import (
	"errors"
	"strings"
)

// Win32 RECT, with exclusive right/bottom and a signed virtual desktop origin.
type inputRect struct{ left, top, right, bottom int32 }
type inputPoint struct{ x, y int32 }

func (r inputRect) contains(p inputPoint) bool {
	return p.x >= r.left && p.x < r.right && p.y >= r.top && p.y < r.bottom
}

func (r inputRect) clamp(p inputPoint) inputPoint {
	return inputPoint{max(r.left, min(p.x, r.right-1)), max(r.top, min(p.y, r.bottom-1))}
}

type inputView struct {
	output, desktop inputRect
	monitor         uintptr
}

var errInputDisplayChanged = errors.New("экран захвата изменился. Переподключись к ПК")

// Bind the HMONITOR and device name returned for this stream, never the saved
// DXGI index. A stale handle must not silently redirect input to the primary.
func validateInputView(out *captureOutput, name string, screen, desktop inputRect) (inputView, error) {
	if out == nil || out.monitor == 0 || name == "" || !strings.EqualFold(name, out.source) ||
		screen.left >= screen.right || screen.top >= screen.bottom ||
		screen.left < desktop.left || screen.top < desktop.top || screen.right > desktop.right || screen.bottom > desktop.bottom ||
		int64(desktop.right)-int64(desktop.left) > 65536 || int64(desktop.bottom)-int64(desktop.top) > 65536 ||
		int(screen.right-screen.left) != out.Width || int(screen.bottom-screen.top) != out.Height {
		return inputView{}, errInputDisplayChanged
	}
	return inputView{screen, desktop, out.monitor}, nil
}

// First select a pixel within the actual captured monitor. The framebuffer
// may have been resized to fit a smaller video stream on the wire.
func (v inputView) point(x, y uint16) inputPoint {
	r := v.output
	return inputPoint{
		r.left + int32(int64(x)*int64(r.right-r.left)>>16),
		r.top + int32(int64(y)*int64(r.bottom-r.top)>>16),
	}
}

// Aim at the centre of each pixel's interval in SendInput's 16-bit space,
// including both sides of any seam between monitors.
func (v inputView) absolute(p inputPoint) (uint16, uint16) {
	unit := func(pixel, origin, end int32) uint16 {
		n := int64(end - origin)
		// Round to nearest, breaking ties down. Even a desktop 65536
		// pixels wide must hit the lower-inclusive pixel interval.
		return uint16((int64(pixel-origin)*65536 + 32768 + (n-1)/2) / n)
	}
	d := v.desktop
	return unit(p.x, d.left, d.right), unit(p.y, d.top, d.bottom)
}

// A game can restrict the cursor to a sub-rectangle. Never undo that clip
// globally or send a mouse button to a cursor constrained to a hidden monitor.
func (v inputView) reachable(p inputPoint, clip inputRect) bool {
	return clip.left < clip.right && clip.top < clip.bottom && v.output.contains(clip.clamp(p))
}

func (v inputView) acceptsFocus(foreground uintptr) bool {
	return v.output == v.desktop || foreground == v.monitor
}
