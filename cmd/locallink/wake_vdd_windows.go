package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// These names are available before there is a source desktop or DXGI index.
// Use exactly the device paths used by activeDisplayRoutes for local approval.
func wakeVDDNames(id wakeEndpoint) (adapterPath, monitorPath string) {
	query := user32.NewProc("DisplayConfigGetDeviceInfo")
	adapter := struct {
		header displayDeviceHeader
		path   [128]uint16
	}{}
	target := struct {
		header        displayDeviceHeader
		flags, tech   uint32
		makeID, model uint16
		connector     uint32
		friendly      [64]uint16
		path          [128]uint16
	}{}
	adapter.header = displayDeviceHeader{4, uint32(unsafe.Sizeof(adapter)), id.adapter, 0}
	target.header = displayDeviceHeader{2, uint32(unsafe.Sizeof(target)), id.adapter, id.id}
	if ret, _, _ := query.Call(uintptr(unsafe.Pointer(&adapter))); ret == 0 {
		adapterPath = syscall.UTF16ToString(adapter.path[:])
	}
	if ret, _, _ := query.Call(uintptr(unsafe.Pointer(&target))); ret == 0 {
		monitorPath = syscall.UTF16ToString(target.path[:])
	}
	return adapterPath, monitorPath
}

func planApprovedVDD(approval virtualDisplayApproval, highRefresh bool) (wakeConfiguration, error) {
	if state, ok := sessionFacts(); !ok || state != "interactive" {
		return wakeConfiguration{}, errors.New("Для включения VDD нужен разблокированный локальный сеанс Windows.")
	}
	current, err := readVirtualApproval()
	if err != nil {
		return wakeConfiguration{}, err
	}
	if !same165Binding(current, approval) {
		return wakeConfiguration{}, errors.New("Изменилась привязка VDD. Проверь дисплей в настройках LocalLink на ПК.")
	}
	paths, modes, err := queryDisplayPathsWithFlags(1) // QDC_ALL_PATHS
	if err != nil {
		return wakeConfiguration{}, err
	}
	selected, err := findWakeTarget(paths, approval, func(id wakeEndpoint) (adapterHash, monitorHash string, check func() error) {
		adapter, monitor := wakeVDDNames(id)
		return displayPathHash(adapter), displayPathHash(monitor), func() error { return verify165Driver(adapter) }
	})
	if err != nil {
		return wakeConfiguration{}, err
	}
	return planVDDWake(paths, modes, selected, highRefresh)
}

func setWakeVDD(cfg wakeConfiguration, apply bool) error {
	// Use the supplied topology. Do not persist it or relax the timing
	// requirements of any existing output.
	const useSupplied = 0x20
	flags := uintptr(useSupplied | 0x40) // SDC_VALIDATE
	if apply {
		flags = useSupplied | 0x80 // SDC_APPLY
	}
	if len(cfg.paths) == 0 {
		return errVirtualMissing
	}
	// In the headless case the only path is the newly added, verified VDD.
	// Let Windows choose its primary origin and preferred timing when no
	// mode was supplied. With any other active output keep strict validation.
	if len(cfg.paths) == 1 && cfg.paths[0].source.mode == wakeNoMode && cfg.paths[0].target.mode == wakeNoMode {
		flags |= 0x400 // SDC_ALLOW_CHANGES
	}
	var mode *displayMode
	if len(cfg.modes) > 0 {
		mode = &cfg.modes[0]
	}
	ret, _, _ := user32.NewProc("SetDisplayConfig").Call(uintptr(len(cfg.paths)), uintptr(unsafe.Pointer(&cfg.paths[0])), uintptr(len(cfg.modes)), uintptr(unsafe.Pointer(mode)), flags)
	switch ret {
	case 0:
		return nil
	case 5:
		return errors.New("Windows отказала в доступе к дисплею. Проверь локальный вход, блокировку и окна UAC на ПК.")
	default:
		return fmt.Errorf("SetDisplayConfig, код %d. Проверь режим «Расширить эти экраны» на ПК: %w", ret, syscall.Errno(ret))
	}
}

// Only the authenticated capture path may request activation. A status
// check, discovery packet, or profile read never calls SetDisplayConfig.
// The caller re-resolves the active route and DXGI mode before capture.
func wakeApprovedVDD(ctx context.Context, approval virtualDisplayApproval) error {
	if !display165Lock.TryLock() {
		return errors.New("Смена режима дисплея уже выполняется. Повтори подключение.")
	}
	defer display165Lock.Unlock()
	if wasApproved165(approval) {
		err := runVDDWake(ctx, func() (wakeConfiguration, error) { return planApprovedVDD(approval, true) }, setWakeVDD)
		if err == nil || !errors.Is(err, errVDDValidation) {
			return err
		}
		// If Windows declines the confirmed timing on activation, try
		// the preferred driver mode. The stream still verifies the actual signal.
	}
	return runVDDWake(ctx, func() (wakeConfiguration, error) { return planApprovedVDD(approval, false) }, setWakeVDD)
}

func approved165Path() (string, error) {
	file, err := cProfilePath()
	if err != nil {
		return "", err
	}
	return localC(filepath.Join(filepath.Dir(file), "display165-confirmed.json"))
}

// Successful 0.11.2 bindings alone did not mean the user accepted a refresh
// rate. Require a separate, local confirmation for requesting 165 on wake.
func wasApproved165(a virtualDisplayApproval) bool {
	path, err := approved165Path()
	if err != nil {
		return false
	}
	m, err := read165Backup(path, a)
	return err == nil && m == (display165Mode{2560, 1440, 165})
}

func rememberApproved165() error {
	a, err := readVirtualApproval()
	if err != nil {
		return err
	}
	d, err := read165Screen(a)
	if err != nil {
		return err
	}
	goal := display165Mode{2560, 1440, 165}
	if !d.matches(goal) {
		return errors.New("Windows не подтвердила 2560×1440, 165 Гц. Режим включения не сохранён.")
	}
	if err = d.checkCapture(d); err != nil {
		return err
	}
	if wasApproved165(a) {
		return nil
	}
	path, err := approved165Path()
	if err != nil {
		return err
	}
	// A different local approval must not carry over to another adapter.
	if err = write165Backup(path, display165Backup{a, goal}); err != nil {
		return fmt.Errorf("Не удалось сохранить режим включения VDD: %w", err)
	}
	return nil
}

func forgetApproved165() error {
	path, err := approved165Path()
	if err != nil {
		return err
	}
	if err = os.Remove(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
