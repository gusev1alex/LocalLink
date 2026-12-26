package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"locallink/internal/transfer"
)

var filesListener, desktopListener atomic.Pointer[transfer.PairReceiver]
var wtsAPI = sync.OnceValue(func() *syscall.LazyDLL {
	var dir [260]uint16
	n, _, _ := kernel32.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&dir[0])), uintptr(len(dir)))
	if n == 0 || n >= uintptr(len(dir)) {
		return nil
	}
	return syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(dir[:n]), "wtsapi32.dll"))
})

func displayFacts() transfer.HostDetails {
	n, _, _ := user32.NewProc("GetSystemMetrics").Call(80)
	output := int(dxgiOutput.Load())
	result := transfer.HostDetails{
		ActiveDisplays: int(n), DXGIOutput: &output,
		DisplayState:  "unknown",
		DisplayPolicy: string(displayPolicy()),
		Listeners: &transfer.HostListeners{
			Files: filesListener.Load().Listening(), Desktop: desktopListener.Load().Listening(),
		},
	}
	if source := capturingDisplay.Load(); source != nil {
		result.ActiveSource = *source
	}
	result.PreferredPrimary = preferredPrimary()
	result.SessionState, result.InConsole = sessionFacts()
	if a, err := readVirtualApproval(); err == nil && same165Binding(a, a) {
		result.VirtualApproved = true
		result.Virtual165Confirmed = wasApproved165(a)
		result.VDDColorSettings = vddColorSettings()
	}
	routes, topologyErr := activeDisplayRoutes()
	if result.SessionState == "interactive" {
		if outputs, err := attachedDXGIOutputs(routes); err == nil {
			result.DXGIOutputs = &outputs
		}
	}
	_, encoderErr := captureBinary()
	result.VideoProfiles = encoderErr == nil
	if softwareVideo.Load() {
		result.Encoder = "cpu"
	} else {
		result.Encoder = "nvenc"
	}
	if topologyErr == nil {
		active, indirect, maxRate := displayPathStats(routes)
		result.IndirectDisplays = &indirect
		result.MaxIndirectHz = maxRate
		switch {
		case indirect > 0:
			result.DisplayState = "active_indirect"
		case active > 0:
			result.DisplayState = "active_other"
		default:
			result.DisplayState = "none"
		}
	}
	return result
}

// Media helpers are scoped to the interactive local session. End them on
// lock, logoff or session switch even if no next frame or audio packet arrives.
func interactiveMediaContext(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if state, _ := sessionFacts(); state != "interactive" {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, cancel
}

func sessionFacts() (string, bool) {
	active, _, _ := kernel32.NewProc("WTSGetActiveConsoleSessionId").Call()
	var own uint32
	ok, _, _ := kernel32.NewProc("ProcessIdToSessionId").Call(uintptr(os.Getpid()), uintptr(unsafe.Pointer(&own)))
	switch {
	case ok == 0:
		return "unknown", false
	case own == 0:
		return "session_zero", false
	case uint32(active) == 0xffffffff:
		return "no_console", false
	case own != uint32(active):
		return "other_session", false
	}
	var state *uint32
	var size uint32
	wts := wtsAPI()
	if wts == nil || wts.Load() != nil {
		return "unknown", true
	}
	ok, _, _ = wts.NewProc("WTSQuerySessionInformationW").Call(0, uintptr(own), 8, // WTSConnectState
		uintptr(unsafe.Pointer(&state)), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || state == nil {
		return "unknown", true
	}
	defer wts.NewProc("WTSFreeMemory").Call(uintptr(unsafe.Pointer(state)))
	if size < 4 {
		return "unknown", true
	}
	if *state != 0 { // WTSActive
		return "console_inactive", true
	}
	return inputDesktopState(), true
}

// Query the desktop name without opening it for capture or input.
func inputDesktopState() string {
	desktop, _, _ := user32.NewProc("OpenInputDesktop").Call(0, 0, 0x0001) // DESKTOP_READOBJECTS
	if desktop == 0 {
		return "desktop_inaccessible"
	}
	defer user32.NewProc("CloseDesktop").Call(desktop)
	var name [256]uint16
	var needed uint32
	ok, _, _ := user32.NewProc("GetUserObjectInformationW").Call(desktop, 2, uintptr(unsafe.Pointer(&name[0])), unsafe.Sizeof(name), uintptr(unsafe.Pointer(&needed))) // UOI_NAME
	if ok == 0 {
		return "desktop_inaccessible"
	}
	if syscall.UTF16ToString(name[:]) != "Default" {
		return "other_desktop"
	}
	return "interactive"
}

func displayPathStats(routes []displayRoute) (int, int, float64) {
	indirect, hz := 0, float64(0)
	for _, route := range routes {
		if route.technology == 16 || route.virtual() {
			indirect++
			hz = max(hz, route.verifiedHz())
		}
	}
	return len(routes), indirect, hz
}

func queryDisplayPaths() ([]displayPath, []displayMode, error) {
	return queryDisplayPathsWithFlags(2) // QDC_ONLY_ACTIVE_PATHS
}

func queryDisplayPathsWithFlags(active uintptr) ([]displayPath, []displayMode, error) {
	for range 3 {
		var paths, modes uint32
		ret, _, _ := user32.NewProc("GetDisplayConfigBufferSizes").Call(active, uintptr(unsafe.Pointer(&paths)), uintptr(unsafe.Pointer(&modes)))
		if ret != 0 {
			return nil, nil, fmt.Errorf("display topology status %d", ret)
		}
		if paths == 0 {
			return nil, nil, nil
		}
		if paths > 2048 || modes > 4096 {
			return nil, nil, fmt.Errorf("unexpected display topology size")
		}
		p := make([]displayPath, paths)
		m := make([]displayMode, max(modes, 1))
		ret, _, _ = user32.NewProc("QueryDisplayConfig").Call(active, uintptr(unsafe.Pointer(&paths)), uintptr(unsafe.Pointer(&p[0])),
			uintptr(unsafe.Pointer(&modes)), uintptr(unsafe.Pointer(&m[0])), 0)
		if ret == 122 {
			continue
		}
		if ret != 0 || paths > uint32(len(p)) || modes > uint32(len(m)) {
			return nil, nil, fmt.Errorf("display topology status %d", ret)
		}
		return p[:paths], m[:modes], nil
	}
	return nil, nil, fmt.Errorf("display topology changed during query")
}
