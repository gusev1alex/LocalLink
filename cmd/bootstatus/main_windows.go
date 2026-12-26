// LocalLinkBoot is an optional LocalService status responder. No desktop,
// shell, session management, transfer handler, or interactive token access.
package main

import (
	"context"
	"runtime"
	"syscall"
	"unsafe"

	"locallink/internal/presence"
)

var scm = syscall.NewLazyDLL("advapi32.dll")
var name, _ = syscall.UTF16PtrFromString("LocalLinkBoot")

func serviceMain(argc, argv uintptr) uintptr {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handler := syscall.NewCallback(func(control uintptr) uintptr {
		if control == 1 || control == 5 {
			cancel()
			return 0
		}
		if control == 4 {
			return 0
		}
		return 120
	})
	h, _, _ := scm.NewProc("RegisterServiceCtrlHandlerW").Call(uintptr(unsafe.Pointer(name)), handler)
	if h == 0 {
		return 0
	}
	status := func(state, accepted, code uint32) {
		values := [7]uint32{0x10, state, accepted, code, 0, 0, 0}
		scm.NewProc("SetServiceStatus").Call(h, uintptr(unsafe.Pointer(&values)))
		runtime.KeepAlive(&values)
	}
	status(4, 5, 0)
	err := presence.Serve(ctx, presence.Boot, presence.ReadGrants)
	if ctx.Err() == nil && err != nil {
		status(1, 0, 1064)
	} else {
		status(1, 0, 0)
	}
	return 0
}

func main() {
	entries := [2]struct {
		name *uint16
		proc uintptr
	}{{name, syscall.NewCallback(serviceMain)}, {}}
	scm.NewProc("StartServiceCtrlDispatcherW").Call(uintptr(unsafe.Pointer(&entries[0])))
	runtime.KeepAlive(entries)
}
