package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const bootRule = "LocalLinkBoot-Private-43136"

var bootSCM = syscall.NewLazyDLL(`C:\Windows\System32\advapi32.dll`)

func runSetupSystem(exe string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(`C:\Windows\System32`, exe), args...)
	cmd.Dir = `C:\Windows\System32`
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	var output boundedLog
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s · %w\n%s", exe, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func installEmbeddedBoot() (err error) {
	const serviceName = "LocalLinkBoot"
	dir, err := localC(`C:\Program Files\LocalLink Boot`)
	if err != nil {
		return err
	}
	exe := filepath.Join(dir, "LocalLinkBoot.exe")
	grants := filepath.Join(dir, "Grants")
	rule := "name=" + bootRule
	if !bootServiceMissing() || runSetupSystem("netsh.exe", "advfirewall", "firewall", "show", "rule", rule) == nil {
		return errors.New("Служба LocalLinkBoot или её правило уже существуют. Текущая конфигурация сохранена.")
	}
	helper, err := fs.ReadFile(updateFiles, "helpers/LocalLinkBoot.exe")
	if err != nil {
		return err
	}
	sid, err := localUserSID()
	if err != nil {
		return err
	}
	if err = os.Mkdir(dir, 0700); err != nil {
		return fmt.Errorf("Папка LocalLink Boot: %w", err)
	}
	var service uintptr
	ruleAdded, started, installed := false, false, false
	closeHandle := bootSCM.NewProc("CloseServiceHandle")
	defer func() {
		serviceRemoved := service == 0
		if !installed {
			if started {
				var status [7]uint32 // SERVICE_STATUS
				bootSCM.NewProc("ControlService").Call(service, 1, uintptr(unsafe.Pointer(&status)))
			}
			if ruleAdded {
				err = errors.Join(err, runSetupSystem("netsh.exe", "advfirewall", "firewall", "delete", "rule", rule,
					"dir=in", "profile=private", "program="+exe))
			}
			if service != 0 {
				if ok, _, e := bootSCM.NewProc("DeleteService").Call(service); ok == 0 {
					err = errors.Join(err, fmt.Errorf("Откат службы: %w", e))
				} else {
					serviceRemoved = true
				}
			}
		}
		if service != 0 {
			closeHandle.Call(service)
		}
		if !installed && serviceRemoved {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	if err = os.WriteFile(exe, helper, 0600); err != nil {
		return err
	}
	if err = os.Mkdir(grants, 0700); err != nil {
		return err
	}
	if err = runSetupSystem("icacls.exe", grants, "/inheritance:r", "/grant:r",
		"*S-1-5-18:(OI)(CI)F", "*S-1-5-32-544:(OI)(CI)F", "*S-1-5-19:(OI)(CI)RX", "*"+sid+":(OI)(CI)M"); err != nil {
		return err
	}
	manager, _, apiErr := bootSCM.NewProc("OpenSCManagerW").Call(0, 0, 3) // CONNECT | CREATE_SERVICE
	if manager == 0 {
		return fmt.Errorf("Диспетчер служб: %w", apiErr)
	}
	defer closeHandle.Call(manager)
	name, _ := syscall.UTF16PtrFromString(serviceName)
	label, _ := syscall.UTF16PtrFromString("LocalLink Boot")
	image, _ := syscall.UTF16PtrFromString(`"` + exe + `"`)
	account, _ := syscall.UTF16PtrFromString(`NT AUTHORITY\LocalService`)
	const access = 0x10000 | 0x4 | 0x10 | 0x20 // DELETE | QUERY_STATUS | START | STOP
	service, _, apiErr = bootSCM.NewProc("CreateServiceW").Call(manager,
		uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(label)), access,
		0x10, 2, 1, uintptr(unsafe.Pointer(image)), 0, 0, 0, uintptr(unsafe.Pointer(account)), 0)
	runtime.KeepAlive(name)
	runtime.KeepAlive(label)
	runtime.KeepAlive(image)
	runtime.KeepAlive(account)
	if service == 0 {
		return fmt.Errorf("Регистрация LocalService: %w", apiErr)
	}
	if err = runSetupSystem("netsh.exe", "advfirewall", "firewall", "add", "rule", rule,
		"dir=in", "action=allow", "protocol=UDP", "localport=43136", "program="+exe,
		"service="+serviceName, "remoteip=LocalSubnet", "profile=private", "edge=no", "enable=yes"); err != nil {
		return err
	}
	ruleAdded = true
	if ok, _, e := bootSCM.NewProc("StartServiceW").Call(service, 0, 0); ok == 0 {
		return fmt.Errorf("Запуск LocalService: %w", e)
	}
	started = true
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(150 * time.Millisecond) {
		var status [7]uint32
		if ok, _, e := bootSCM.NewProc("QueryServiceStatus").Call(service, uintptr(unsafe.Pointer(&status))); ok == 0 {
			return e
		}
		switch status[1] {
		case 4: // SERVICE_RUNNING
			installed = true
			return nil
		case 1: // SERVICE_STOPPED
			return fmt.Errorf("Служба остановилась с кодом %d.", status[3])
		}
	}
	return errors.New("Служба не подтвердила запуск.")
}
