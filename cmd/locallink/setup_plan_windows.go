package main

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

type setupPlan struct {
	startup, vdd, boot bool
	driverArchive      string // populated only if an approved device is absent
	ready              func(uint32)
}

type setupOptions struct {
	previousStartup bool
	vddAvailable    bool
	vddNote         string
	bootAvailable   bool
	bootNote        string
	trusted         bool
}

const (
	setupStartup = 101
	setupVDD     = 102
	setupBoot    = 103
)

var setupDialogProc = syscall.NewCallback(handleSetupDialog)

func askSetupPlan(options setupOptions, version string) (setupPlan, bool) {
	// Native controls use the system appearance. Optional machine-wide
	// operations start unchecked. Keep the existing HKCU setting by default.
	t := []uint16{0x0ac0, 0x80c8, 0, 0, 9, 0, 0, 330, 224, 0, 0}
	addString := func(s string) {
		text, _ := syscall.UTF16FromString(s)
		t = append(t, text...)
	}
	addString("LocalLink · установка " + version)
	t = append(t, 10)
	addString("Segoe UI")
	control := func(style uint32, x, y, width, height, id, class uint16, label string) {
		if len(t)%2 != 0 {
			t = append(t, 0)
		}
		t = append(t, uint16(style), uint16(style>>16), 0, 0, x, y, width, height, id, 0xffff, class)
		addString(label)
		t = append(t, 0)
	}
	const label = 0x50000000
	const checkbox = 0x50010003
	checkboxStyle := func(available bool) uint32 {
		if !available {
			return checkbox | 0x08000000 // WS_DISABLED
		}
		return checkbox
	}
	access := "Установить и проверить хост в текущем сеансе. Доступ Mac подтверждается отдельно при сопряжении."
	if options.trusted {
		access = "Заменить хост и проверить оба порта. Пара и права сохранятся. Подключение кратко прервётся."
	}
	control(label, 12, 10, 306, 30, 110, 0x82, access)
	control(checkbox, 12, 43, 306, 15, setupStartup, 0x80, "Запускать хост после входа в Windows")
	control(checkboxStyle(options.vddAvailable), 12, 65, 306, 16, setupVDD, 0x80, "Подготовить одобренный VDD и проверить 1440p165")
	control(label, 25, 82, 290, 31, 111, 0x82, options.vddNote)
	control(checkboxStyle(options.bootAvailable), 12, 116, 306, 16, setupBoot, 0x80, "Установить службу статуса до входа")
	control(label, 25, 133, 290, 28, 112, 0x82, options.bootNote)
	control(label, 12, 165, 306, 22, 113, 0x82, "Windows запросит UAC только для выбранных действий, которым нужны права администратора.")
	control(0x50010000, 157, 194, 73, 20, 2, 0x80, "Отмена")
	control(0x50010001, 239, 194, 79, 20, 1, 0x80, "Установить")
	initial := uintptr(0)
	if options.previousStartup {
		initial = 1
	}
	instance, _, _ := kernel32.NewProc("GetModuleHandleW").Call(0)
	result, _, _ := user32.NewProc("DialogBoxIndirectParamW").Call(instance, uintptr(unsafe.Pointer(&t[0])), 0, setupDialogProc, initial)
	runtime.KeepAlive(t)
	if result < 16 || result > 23 {
		return setupPlan{}, false
	}
	return setupPlan{
		startup: result&1 != 0,
		vdd:     options.vddAvailable && result&2 != 0,
		boot:    options.bootAvailable && result&4 != 0,
	}, true
}

func handleSetupDialog(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	end := user32.NewProc("EndDialog")
	switch msg {
	case 0x0110: // WM_INITDIALOG
		user32.NewProc("CheckDlgButton").Call(hwnd, setupStartup, lp&1)
		return 1
	case wmCommand:
		switch wp & 0xffff {
		case 1:
			result := uintptr(16)
			for i, id := range []uintptr{setupStartup, setupVDD, setupBoot} {
				if checked, _, _ := user32.NewProc("IsDlgButtonChecked").Call(hwnd, id); checked == 1 {
					result |= 1 << i
				}
			}
			end.Call(hwnd, result)
			return 1
		case 2:
			end.Call(hwnd, 0)
			return 1
		}
	case 0x0010: // WM_CLOSE
		end.Call(hwnd, 0)
		return 1
	}
	return 0
}

func setupFailure(operation string, err error) error {
	return fmt.Errorf("%s · %w", operation, err)
}
