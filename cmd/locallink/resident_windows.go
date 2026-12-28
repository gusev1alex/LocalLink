package main

import (
	_ "embed"
	"encoding/binary"
	"os"
	"runtime"
	"syscall"
	"unsafe"
)

//go:embed LocalLink.ico
var brandIcon []byte

//go:embed LocalLink-ink.ico
var inkIcon []byte

//go:embed LocalLink-light.ico
var lightIcon []byte

const trayCallback = 0x8000 + 234

type notifyData struct {
	size               uint32
	hwnd               uintptr
	id, flags, message uint32
	icon               uintptr
	tip                [128]uint16
	state, mask        uint32
	info               [256]uint16
	timeout            uint32
	title              [64]uint16
	options            uint32
	guid               [16]byte
	balloon            uintptr
}

var tray struct {
	data                  notifyData
	created, large, small uintptr
	present               bool
}

func loadMark(blob []byte, size int) uintptr {
	selected, best := 0, 10000
	for i := 0; i < int(binary.LittleEndian.Uint16(blob[4:])); i++ {
		e := 6 + 16*i
		w := int(blob[e])
		if w == 0 {
			w = 256
		}
		score := w - size
		if score < 0 {
			score = -score * 2
		}
		if score < best {
			best = score
			selected = e
		}
	}
	n := binary.LittleEndian.Uint32(blob[selected+8:])
	offset := binary.LittleEndian.Uint32(blob[selected+12:])
	h, _, _ := user32.NewProc("CreateIconFromResourceEx").Call(uintptr(unsafe.Pointer(&blob[offset])), uintptr(n), 1, 0x30000, uintptr(size), uintptr(size), 0)
	runtime.KeepAlive(blob)
	return h
}
func usesLight(system bool) bool {
	path, _ := syscall.UTF16PtrFromString("Software\\Microsoft\\Windows\\CurrentVersion\\Themes\\Personalize")
	label := "AppsUseLightTheme"
	if system {
		label = "SystemUsesLightTheme"
	}
	name, _ := syscall.UTF16PtrFromString(label)
	var value uint32
	size := uint32(4)
	r, _, _ := syscall.NewLazyDLL("advapi32.dll").NewProc("RegGetValueW").Call(0x80000001, uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(name)), 0x10, 0, uintptr(unsafe.Pointer(&value)), uintptr(unsafe.Pointer(&size)))
	runtime.KeepAlive(path)
	runtime.KeepAlive(name)
	return r == 0 && value != 0
}
func initTray() {
	label, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	tray.created, _, _ = user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(label)))
	runtime.KeepAlive(label)
	tray.large = loadMark(brandIcon, w.dp(32))
	tray.small = loadMark(brandIcon, w.dp(16))
	sendMessage.Call(w.hwnd, 0x80, 1, tray.large)
	sendMessage.Call(w.hwnd, 0x80, 0, tray.small)
	tray.data = notifyData{size: uint32(unsafe.Sizeof(notifyData{})), hwnd: w.hwnd, id: 1, flags: 7, message: trayCallback}
	copy(tray.data.tip[:], syscall.StringToUTF16("LocalLink · открыть или настроить"))
	ensureTray()
}
func notify(action uintptr) bool {
	r, _, _ := shell32.NewProc("Shell_NotifyIconW").Call(action, uintptr(unsafe.Pointer(&tray.data)))
	return r != 0
}
func ensureTray() {
	if tray.data.hwnd == 0 {
		return
	}
	old := tray.data.icon
	b := lightIcon
	if usesLight(true) {
		b = inkIcon
	}
	tray.data.icon = loadMark(b, max(16, w.dp(16)))
	if tray.data.icon == 0 {
		tray.data.icon = tray.small
	}
	tray.present = (tray.present && notify(1)) || notify(0) || notify(1)
	if old != 0 && old != tray.small {
		user32.NewProc("DestroyIcon").Call(old)
	}
	if !tray.present {
		user32.NewProc("ShowWindow").Call(w.hwnd, 5)
	}
}
func closeTray() {
	if tray.present {
		notify(2)
	}
	if tray.data.icon != 0 && tray.data.icon != tray.small {
		user32.NewProc("DestroyIcon").Call(tray.data.icon)
	}
	for _, ico := range []uintptr{tray.large, tray.small} {
		if ico != 0 {
			user32.NewProc("DestroyIcon").Call(ico)
		}
	}
	tray.data.hwnd = 0
	tray.present = false
}
func bringForward(hwnd uintptr) {
	user32.NewProc("ShowWindow").Call(hwnd, 9)
	// State updates while hidden deliberately skip rasterization. WM_PAINT
	// only blits cached pixels, so refresh them on every tray restore.
	if hwnd == w.hwnd {
		redrawFront()
	}
	user32.NewProc("SetForegroundWindow").Call(hwnd)
}
func trayMenu() {
	menu, _, _ := user32.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		return
	}
	defer user32.NewProc("DestroyMenu").Call(menu)
	add := func(id uintptr, title string) {
		flags := uintptr(0)
		if id == 0 {
			flags = 1
		}
		label, _ := syscall.UTF16PtrFromString(title)
		user32.NewProc("AppendMenuW").Call(menu, flags, id, uintptr(unsafe.Pointer(label)))
		runtime.KeepAlive(label)
	}
	add(0, get(w.hostState))
	add(1, "Открыть LocalLink")
	add(2, "Настройки…")
	add(3, "Остановить сеанс и передачи")
	add(4, "Проверить обновления")
	add(5, "Выйти")
	var point winPoint
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&point)))
	user32.NewProc("SetForegroundWindow").Call(w.hwnd)
	id, _, _ := user32.NewProc("TrackPopupMenu").Call(menu, 0x102, uintptr(point.x), uintptr(point.y), 0, w.hwnd, 0)
	postMessage.Call(w.hwnd, 0, 0, 0)
	switch id {
	case 1:
		bringForward(w.hwnd)
	case 2:
		bringForward(w.hwnd)
		openFront(pageSettings)
	case 3:
		if !ongoing() || yesNo("Остановить сеанс и передачи LocalLink?") {
			command(152)
		}
	case 4:
		bringForward(w.hwnd)
		showAdvanced(pageSettings)
		if !releaseBusy {
			startReleaseCheck(true)
		}
	case 5:
		if ongoing() {
			bringForward(w.hwnd)
			if !yesNo("Остановить открытые подключения и передачи и выйти из LocalLink?") {
				return
			}
		}
		user32.NewProc("DestroyWindow").Call(w.hwnd)
	}
}
func ongoing() bool {
	return w.tx != nil || w.rx != nil || w.pairing || w.incoming.ID != "" || (w.video != nil && w.video.IsViewing())
}
func takeWindowSlot() uintptr {
	name, _ := syscall.UTF16PtrFromString("Local\\LocalLink.ClientWindow")
	h, _, e := kernel32.NewProc("CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(name)))
	runtime.KeepAlive(name)
	if e == syscall.ERROR_ALREADY_EXISTS || h == 0 {
		if h != 0 {
			kernel32.NewProc("CloseHandle").Call(h)
		}
		class, _ := syscall.UTF16PtrFromString("LocalLinkV1Window")
		hwnd, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), 0)
		runtime.KeepAlive(class)
		if hwnd != 0 && os.Getenv("LOCALLINK_SETUP_WINDOW_ONLY") == "" {
			bringForward(hwnd)
		}
		return 0
	}
	return h
}
