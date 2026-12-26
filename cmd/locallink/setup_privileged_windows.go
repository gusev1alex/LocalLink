package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	setupDriverFailed = 1 << iota
	setupBootFailed
	setupDriverRestart
	setupPrivilegeInvalid
)

func localUserSID() (string, error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return "", err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String()
}

func bootServiceMissing() bool {
	key, _ := syscall.UTF16PtrFromString(`SYSTEM\CurrentControlSet\Services\LocalLinkBoot`)
	name, _ := syscall.UTF16PtrFromString("ImagePath")
	var size uint32
	ret, _, _ := syscall.NewLazyDLL(`C:\Windows\System32\advapi32.dll`).NewProc("RegGetValueW").Call(0x80000002,
		uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(name)), 0x6, 0, 0, uintptr(unsafe.Pointer(&size)))
	return ret == 2 // service or named value does not exist
}

func runSetupPrivileged(args []string) int {
	if len(args) != 4 || updateFiles == nil || !vddElevated() {
		return setupPrivilegeInvalid
	}
	sid, err := localUserSID()
	if err != nil || args[1] != sid || (args[2] != "boot" && args[2] != "-") ||
		(args[2] == "-" && args[3] == "-") {
		return setupPrivilegeInvalid
	}
	var code int
	var failures []error
	if archive := args[3]; archive != "-" {
		present, err := vddDevicePresent()
		if err == nil && !present {
			err = prepareVDD(archive, true)
			if err == nil {
				var restart bool
				restart, err = installVerifiedVDD()
				if restart {
					code |= setupDriverRestart
				}
			}
		}
		if err != nil {
			code |= setupDriverFailed
			failures = append(failures, setupFailure("Подписанный VDD", err))
		}
	}
	if args[2] == "boot" {
		if err := installEmbeddedBoot(); err != nil {
			code |= setupBootFailed
			failures = append(failures, err)
		}
	}
	if err := errors.Join(failures...); err != nil {
		showSetup(err.Error())
	}
	return code
}

func applySetupPrivileges(plan setupPlan) (uint32, error) {
	if plan.driverArchive != "" {
		present, err := vddDevicePresent()
		if err != nil {
			return 0, setupFailure("Проверка VDD", err)
		}
		if present {
			plan.driverArchive = ""
		}
	}
	if plan.boot && !bootServiceMissing() {
		plan.boot = false
	}
	if plan.driverArchive == "" && !plan.boot {
		return 0, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	if exe, err = localC(exe); err != nil {
		return 0, err
	}
	sid, err := localUserSID()
	if err != nil {
		return 0, err
	}
	boot, driver := "-", "-"
	if plan.boot {
		boot = "boot"
	}
	if plan.driverArchive != "" {
		driver = plan.driverArchive
	}
	var s displayShellExec
	s.size = uint32(unsafe.Sizeof(s))
	s.mask = 0x40 | 0x100
	s.verb, _ = syscall.UTF16PtrFromString("runas")
	s.file, _ = syscall.UTF16PtrFromString(exe)
	s.args, err = syscall.UTF16PtrFromString("--setup-privileged " + syscall.EscapeArg(sid) + " " + boot + " " + syscall.EscapeArg(driver))
	if err != nil {
		return 0, err
	}
	s.workDir, _ = syscall.UTF16PtrFromString(`C:\Windows\System32`)
	s.show = 1
	ok, _, callErr := shell32.NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&s)))
	if ok == 0 || s.process == 0 {
		return 0, fmt.Errorf("Дополнительные действия Windows не подтверждены: %w", callErr)
	}
	handle := syscall.Handle(s.process)
	defer syscall.CloseHandle(handle)
	done, err := syscall.WaitForSingleObject(handle, syscall.INFINITE)
	if err != nil || done != syscall.WAIT_OBJECT_0 {
		return 0, errors.New("Не удалось проверить результат системной части установки.")
	}
	var code uint32
	if err = syscall.GetExitCodeProcess(handle, &code); err != nil {
		return 0, err
	}
	if code&setupPrivilegeInvalid != 0 || code > 7 {
		return code, errors.New("Для UAC нужна та же учётная запись Windows, из которой запущен установщик.")
	}
	return code, nil
}
