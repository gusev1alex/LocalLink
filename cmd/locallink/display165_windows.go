package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"locallink/internal/transfer"
)

var (
	display165Lock   sync.Mutex
	display165INF    = regexp.MustCompile(`(?i)^C:\\Windows\\System32\\DriverStore\\FileRepository\\mttvdd\.inf_amd64_[0-9a-f]+\\mttvdd\.inf$`)
	display165Source = regexp.MustCompile(`(?i)^\\\\\.\\DISPLAY[0-9]+$`)
)

func applyApproved165() error   { return runApproved165(false, true) }
func restoreApproved165() error { return runApproved165(true, false) }

func runApproved165(restore, priorConsent bool) error {
	if !display165Lock.TryLock() {
		return errors.New("Смена режима дисплея уже выполняется.")
	}
	defer display165Lock.Unlock()
	if runtime.GOARCH != "amd64" || !strings.EqualFold(os.Getenv("SystemRoot"), `C:\Windows`) || !strings.EqualFold(os.Getenv("PROCESSOR_ARCHITECTURE"), "AMD64") {
		return errors.New("Требуется Windows x64 на C: и 64-разрядный LocalLink.")
	}
	if state, _ := sessionFacts(); state != "interactive" || w.hwnd == 0 {
		return errors.New("Открой LocalLink на разблокированном рабочем столе Windows.")
	}
	profile, err := cProfilePath()
	if err != nil {
		return err
	}
	path, err := localC(filepath.Join(filepath.Dir(profile), "display165-rollback.json"))
	if err != nil {
		return err
	}
	binding, err := readVirtualApproval()
	if err != nil {
		return err
	}
	if !same165Binding(binding, binding) {
		return errors.New("Нужна привязка VDD 26.12.3 x64 с проверенным каталогом.")
	}
	s := display165Session{path: path, approval: binding, change: change165Mode, ask: yesNo, keep: confirm165Mode}
	if priorConsent && !restore {
		s.ask = func(string) bool { return true }
	}
	s.read = func() (display165Screen, error) { return read165Screen(binding) }
	s.initial, err = s.read()
	if err != nil {
		return err
	}
	if restore {
		if err = s.restore(); err != nil {
			return err
		}
		return forgetApproved165()
	}
	primaryConfirmation.Store(true)
	defer primaryConfirmation.Store(false)
	if w.control != nil {
		w.control.Release()
	}
	return s.apply()
}

func read165Screen(binding virtualDisplayApproval) (display165Screen, error) {
	current, err := readVirtualApproval()
	if err != nil {
		return display165Screen{}, err
	}
	if !same165Binding(binding, current) {
		return display165Screen{}, errors.New("Локальная привязка VDD изменилась.")
	}
	routes, err := activeDisplayRoutes()
	if err != nil {
		return display165Screen{}, err
	}
	for _, r := range routes {
		if !display165Source.MatchString(r.source) {
			return display165Screen{}, errors.New("Windows не определил источник одного из активных дисплеев.")
		}
	}
	d, err := approvedVirtualRoute(routes, binding)
	if err != nil {
		return display165Screen{}, err
	}
	if d.adapter == "" || d.targetLUID == [2]uint32{} || d.sourceLUID == [2]uint32{} || !strings.EqualFold(displayPathHash(d.adapter), binding.AdapterSHA256) {
		return display165Screen{}, errors.New("Не удалось однозначно определить адаптер VDD.")
	}
	if err = verify165Driver(d.adapter); err != nil {
		return display165Screen{}, err
	}
	currentMode, ok := enum165Mode(d.source, ^uint32(0)) // ENUM_CURRENT_SETTINGS
	if !ok || !currentMode.progressive() {
		return display165Screen{}, errors.New("Нужен активный виртуальный дисплей без поворота, с прогрессивной развёрткой.")
	}
	// Only check identity, geometry and signal here. The old mode can be
	// smaller than a streaming profile. DXGI failures must not block rollback.
	out, captureErr := validateVirtualOutput(d, transfer.VideoProfile{})
	return display165Screen{
		route: d, mode: currentMode.settings(), depth: currentMode.depth, physical: hasPhysical165Fallback(routes, d),
		capture: out, captureErr: captureErr,
	}, nil
}

func verify165Driver(adapter string) error {
	inf, err := driverStoreINF(adapter)
	if err != nil {
		return err
	}
	if !display165INF.MatchString(inf) {
		return errors.New("Путь установленного MttVDD.inf не соответствует пакету x64 в DriverStore.")
	}
	// The installed-package verifier checks the exact INF, DLL, catalog,
	// Authenticode chain and SetupAPI result against the same release pins.
	_, err = verifyPinnedVDD(inf, true)
	return err
}

func enum165Mode(source string, index uint32) (display165DevMode, bool) {
	name, err := syscall.UTF16PtrFromString(source)
	if err != nil {
		return display165DevMode{}, false
	}
	m := display165DevMode{size: uint16(unsafe.Sizeof(display165DevMode{}))}
	ok, _, _ := user32.NewProc("EnumDisplaySettingsExW").Call(uintptr(unsafe.Pointer(name)), uintptr(index), uintptr(unsafe.Pointer(&m)), 0)
	return m, ok != 0
}

func change165Mode(screen display165Screen, requested display165Mode, flags uint32) error {
	if flags > display165Test || !requested.valid() || !display165Source.MatchString(screen.route.source) {
		return errors.New("Недопустимый режим или источник дисплея.")
	}
	name, err := syscall.UTF16PtrFromString(screen.route.source)
	if err != nil {
		return err
	}
	for i := range uint32(8192) {
		m, ok := enum165Mode(screen.route.source, i)
		if !ok {
			break
		}
		if !m.progressive() || m.depth != screen.depth || m.settings() != requested {
			continue
		}
		m.fields = 0x00580000 // DM_PELSWIDTH | DM_PELSHEIGHT | DM_DISPLAYFREQUENCY
		result, _, _ := user32.NewProc("ChangeDisplaySettingsExW").Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&m)), 0, uintptr(flags), 0)
		if int32(result) != 0 {
			return fmt.Errorf("Windows отклонил режим %s для %s. Код ChangeDisplaySettingsExW %d.", requested, screen.route.source, int32(result))
		}
		return nil
	}
	return fmt.Errorf("Одобренный VDD не предлагает режим %s с текущей глубиной цвета.", requested)
}

func resumeApproved165(ctx context.Context, a virtualDisplayApproval) error {
	if !display165Lock.TryLock() {
		return errors.New("Уже идёт настройка VDD. Повтори подключение после её завершения.")
	}
	defer display165Lock.Unlock()
	if !wasApproved165(a) {
		return errors.New("Для 165 Гц требуется подтверждение режима на ПК.")
	}
	s := display165Session{approval: a, change: change165Mode}
	s.read = func() (display165Screen, error) { return read165Screen(a) }
	var err error
	if s.initial, err = s.read(); err != nil {
		return err
	}
	return s.resume(ctx, func() bool {
		state, console := sessionFacts()
		return state == "interactive" && console && wasApproved165(a)
	})
}
