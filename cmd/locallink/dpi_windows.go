package main

import "runtime"

var threadDPIContext = user32.NewProc("SetThreadDpiAwarenessContext")

// A system-aware app on a 300% TV sees a 100% 1080p VDD as 5760x3240.
// Ask Windows for physical pixels both for DXGI and for pointer coordinates.
func enablePerMonitorDPI() {
	proc := user32.NewProc("SetProcessDpiAwarenessContext")
	if proc.Find() == nil {
		for _, mode := range []uintptr{^uintptr(3), ^uintptr(2)} { // per-monitor V2, then V1
			if ok, _, _ := proc.Call(mode); ok != 0 {
				return
			}
		}
	}
	user32.NewProc("SetProcessDPIAware").Call()
}

func enterPhysicalPixels() func() {
	runtime.LockOSThread()
	if threadDPIContext.Find() == nil {
		for _, mode := range []uintptr{^uintptr(3), ^uintptr(2)} {
			if before, _, _ := threadDPIContext.Call(mode); before != 0 {
				return func() {
					threadDPIContext.Call(before)
					runtime.UnlockOSThread()
				}
			}
		}
	}
	return runtime.UnlockOSThread
}
