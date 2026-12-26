package main

import (
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

// DialogBoxIndirectParamW keeps the GUI message pump running. A deadline
// in addition to WM_TIMER rejects clicks delayed in the Windows queue.
var (
	display165Deadline   time.Time // guarded by display165Lock on the GUI thread
	displayConfirmText   string
	display165DialogProc = syscall.NewCallback(handle165Dialog)
)

func confirm165Mode() bool {
	return confirmDisplay("Сохранить режим 2560×1440, 165 Гц на виртуальном дисплее?", "Сохранить 165 Гц")
}

func confirmDisplay(question, button string) bool {
	displayConfirmText = question
	// Standard DLGTEMPLATE with a static label and two push buttons.
	// Each DLGITEMTEMPLATE begins on a DWORD boundary. The first tab stop
	// and default button always restore the old settings.
	template := []uint16{0x0ac0, 0x80c8, 0, 0, 3, 0, 0, 292, 91, 0, 0}
	addString := func(s string) {
		v, _ := syscall.UTF16FromString(s)
		template = append(template, v...)
	}
	addString("LocalLink · виртуальный дисплей")
	template = append(template, 10)
	addString("Segoe UI")
	addControl := func(style uint32, x, y, width, height, id, class uint16, label string) {
		if len(template)%2 != 0 {
			template = append(template, 0)
		}
		template = append(template, uint16(style), uint16(style>>16), 0, 0, x, y, width, height, id, 0xffff, class)
		addString(label)
		template = append(template, 0)
	}
	addControl(0x50000000, 12, 10, 268, 42, 100, 0x82, "")
	addControl(0x50010001, 46, 59, 105, 22, 7, 0x80, "Вернуть прежний")
	addControl(0x50010000, 160, 59, 120, 22, 6, 0x80, button)
	display165Deadline = time.Now().Add(display165Timeout)
	answer, _, _ := user32.NewProc("DialogBoxIndirectParamW").Call(w.instance, uintptr(unsafe.Pointer(&template[0])), w.hwnd, display165DialogProc, 0)
	runtime.KeepAlive(template)
	return answer == 6 && time.Now().Before(display165Deadline)
}

func handle165Dialog(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	end := func(id uintptr) {
		user32.NewProc("KillTimer").Call(hwnd, 1)
		user32.NewProc("EndDialog").Call(hwnd, id)
	}
	switch msg {
	case 0x0110: // WM_INITDIALOG
		if id, _, _ := user32.NewProc("SetTimer").Call(hwnd, 1, 200, 0); id == 0 {
			end(7)
			return 1
		}
		fallthrough
	case wmTimer:
		left := time.Until(display165Deadline)
		if left <= 0 {
			end(7)
			return 1
		}
		seconds := (left + time.Second - 1) / time.Second
		label, _ := syscall.UTF16PtrFromString(fmt.Sprintf("%s\r\nАвтоматический возврат через %d с.", displayConfirmText, seconds))
		if ok, _, _ := user32.NewProc("SetDlgItemTextW").Call(hwnd, 100, uintptr(unsafe.Pointer(label))); ok == 0 {
			end(7)
		}
		return 1
	case wmCommand:
		switch wp & 0xffff {
		case 6, 7, 2: // IDYES, IDNO or Escape
			end(wp & 0xffff)
			return 1
		}
	case 0x0010: // WM_CLOSE
		end(7)
		return 1
	}
	return 0
}
