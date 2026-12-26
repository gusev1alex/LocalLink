package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"locallink/internal/transfer"
)

// Only the separately packaged, manually launched installer has an embedded FS.
// The portable host and the file receiver do not contain this payload.
var updateFiles fs.FS
var updateNames = []string{"LocalLink-Windows-x64.exe", "helpers/ffmpeg.exe", "helpers/locallink-audio.exe"}

func hasVerifiedAccess(p *hostPreferences, d *transfer.Device) bool {
	if p == nil || d == nil || !p.Active() {
		return false
	}
	if p.Home && p.VerifiedOwner(d) {
		return true
	}
	for _, grant := range p.Devices {
		if g, e := d.Grant(grant.Host, 0); e == nil && g.Pin == grant.Pin && grant.Rights != 0 {
			return true
		}
	}
	return false
}

func verifyUpdateFiles(dir string) error {
	for _, name := range updateNames {
		expected, err := fs.ReadFile(updateFiles, name)
		if err != nil {
			return err
		}
		path, err := localC(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			return err
		}
		actual, err := fileDigest(path)
		if err != nil {
			return err
		}
		if len(expected) == 0 || fmt.Sprintf("%x", sha256.Sum256(expected)) != actual {
			return fmt.Errorf("Ошибка проверки файла %s", name)
		}
	}
	return nil
}

func manualUpdate() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if vddElevated() {
		return errors.New("Открой обновление в обычной учётной записи, без прав администратора.")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if _, err = localC(exe); err != nil {
		return err
	}
	parent, err := localC(os.Getenv("LOCALAPPDATA"))
	if err != nil {
		return err
	}
	prior, err := loadPreferences()
	if err != nil {
		return err
	}
	dev, err := transfer.DeviceForUser()
	if err != nil {
		return err
	}
	startup, err := startupPath()
	if err != nil {
		return err
	}
	options := setupOptions{
		previousStartup: startup != "",
		trusted:         hasVerifiedAccess(prior, dev),
		bootAvailable:   bootServiceMissing(),
		bootNote:        "Существующая служба и её правило сохраняются.",
		vddNote:         "Нужен существующий поддерживаемый VDD или оригинальный ZIP в папке приёма.",
	}
	if options.bootAvailable {
		options.bootNote = "LocalService и отдельное правило UDP 43136, только Private и LocalSubnet."
	}
	var archive string
	if present, e := vddDevicePresent(); e == nil {
		if present {
			options.vddAvailable = true
			options.vddNote = "Подпись установленного драйвера будет проверена. Новую развёртку нужно подтвердить после переключения."
		} else {
			folder := filepath.Join(os.Getenv("USERPROFILE"), "Downloads")
			if prior != nil && prior.Folder != "" {
				folder = prior.Folder
			}
			path := filepath.Join(folder, vddZIPName)
			if _, e = localC(path); e == nil {
				if _, e = loadVDDArchive(path); e == nil {
					options.vddAvailable = true
					options.vddNote = "Установка проверенного VirtualDrivers 26.12.3 x64 из оригинального ZIP. Потребуется UAC."
					archive = path
				}
			}
		}
	}
	plan, approved := askSetupPlan(options, transfer.Version)
	if !approved {
		return nil
	}
	if plan.vdd {
		plan.driverArchive = archive
	}
	plan.ready = func(pid uint32) {
		code, err := applySetupPrivileges(plan)
		if err != nil {
			showSetup("Хост установлен. " + err.Error())
			return
		}
		if plan.boot && code&setupBootFailed == 0 {
			postSetupAction(pid, 192)
		}
		if code&setupDriverRestart != 0 {
			showSetup("Хост установлен. Windows запросила перезагрузку для драйвера. После следующего входа настрой виртуальный дисплей в LocalLink.")
		} else if plan.vdd && code&setupDriverFailed == 0 {
			if !postSetupAction(pid, 191) {
				showSetup("Хост установлен. Для VDD открой «Видео и дисплей → Настроить 1440p165».")
			}
		}
	}
	dir, err := os.MkdirTemp(parent, "LocalLink-update-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err = os.Mkdir(filepath.Join(dir, "helpers"), 0700); err != nil {
		return err
	}
	for _, name := range updateNames {
		b, e := fs.ReadFile(updateFiles, name)
		if e != nil {
			return e
		}
		if e = os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), b, 0600); e != nil {
			return e
		}
	}
	return installHost("", dir, &plan)
}

// The packaged installer sends its chosen, already approved continuation
// only after the new host has confirmed readiness and committed the update.
func postSetupAction(pid uint32, action uintptr) bool {
	name, _ := syscall.UTF16PtrFromString("LocalLinkV1Window")
	window, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(name)), 0)
	if window == 0 {
		return false
	}
	var owner uint32
	user32.NewProc("GetWindowThreadProcessId").Call(window, uintptr(unsafe.Pointer(&owner)))
	if owner != pid {
		return false
	}
	ok, _, _ := postMessage.Call(window, wmCommand, action, 0)
	return ok != 0
}
