package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	display165Timeout   = 20 * time.Second
	display165Temporary = 0
	display165Save      = 1 // CDS_UPDATEREGISTRY for the current user
	display165Test      = 2 // CDS_TEST
)

type display165Mode struct {
	Width  uint32 `json:"width"`
	Height uint32 `json:"height"`
	Hz     uint32 `json:"hz"`
}

func (m display165Mode) valid() bool {
	return m.Width > 0 && m.Width < 100000 && m.Height > 0 && m.Height < 100000 && m.Hz > 1 && m.Hz <= 1000
}

func (m display165Mode) String() string {
	return fmt.Sprintf("%d×%d, %d Гц", m.Width, m.Height, m.Hz)
}

// DEVMODEW, preserving every field returned by EnumDisplaySettingsExW.
type display165DevMode struct {
	header                          [68]byte
	size, extra                     uint16
	fields                          uint32
	position                        [2]int32
	rotation                        uint32
	reserved                        [80]byte
	depth, width, height, flags, hz uint32
	tail                            [32]byte
}

func (d display165DevMode) settings() display165Mode { return display165Mode{d.width, d.height, d.hz} }

func (d display165DevMode) progressive() bool {
	return d.size == 220 && d.extra == 0 && d.depth != 0 && d.rotation == 0 && d.flags&2 == 0 && d.settings().valid()
}

// Keep the existing scripts/Display165.ps1 backup format and location.
type display165Backup struct {
	virtualDisplayApproval
	display165Mode
}

func same165Binding(a, b virtualDisplayApproval) bool {
	return a.valid() && strings.EqualFold(a.CatalogSHA256, pinnedVDDCatalog) &&
		strings.EqualFold(b.CatalogSHA256, pinnedVDDCatalog) &&
		strings.EqualFold(a.AdapterSHA256, b.AdapterSHA256) && strings.EqualFold(a.MonitorSHA256, b.MonitorSHA256)
}

func read165Backup(path string, approval virtualDisplayApproval) (display165Mode, error) {
	var b display165Backup
	if st, err := os.Lstat(path); err != nil {
		return display165Mode{}, fmt.Errorf("Не удалось открыть снимок режима: %w", err)
	} else if !st.Mode().IsRegular() {
		return display165Mode{}, errors.New("Снимок режима должен быть обычным файлом.")
	}
	f, err := os.Open(path)
	if err != nil {
		return display165Mode{}, fmt.Errorf("Не удалось открыть снимок режима: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &b) != nil || !b.display165Mode.valid() || !same165Binding(b.virtualDisplayApproval, approval) {
		return display165Mode{}, errors.New("Снимок режима повреждён или принадлежит другому виртуальному дисплею.")
	}
	return b.display165Mode, nil
}

func write165Backup(path string, b display165Backup) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".display165-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = errors.Join(json.NewEncoder(f).Encode(b), f.Sync(), f.Close()); err != nil {
		return err
	}
	// Publish a complete snapshot without replacing any pre-existing one.
	return os.Link(f.Name(), path)
}

type display165Screen struct {
	route      displayRoute
	mode       display165Mode
	depth      uint32
	physical   bool
	capture    captureOutput
	captureErr error
}

func (s display165Screen) matches(mode display165Mode) bool {
	r := s.route
	return mode.valid() && s.mode == mode && r.modeErr == nil && r.hasSignalMode() &&
		r.width == int(mode.Width) && r.height == int(mode.Height) && r.signalWidth == r.width && r.signalHeight == r.height &&
		math.Abs(r.activeHz-float64(mode.Hz)) <= 0.6 && math.Abs(r.signalHz-float64(mode.Hz)) <= 0.6
}

func (s display165Screen) sameOutput(other display165Screen) bool {
	a, b := s.route, other.route
	return s.depth == other.depth && a.sourceLUID == b.sourceLUID && a.targetLUID == b.targetLUID &&
		strings.EqualFold(a.source, b.source) && strings.EqualFold(a.adapter, b.adapter) &&
		strings.EqualFold(a.monitorHash, b.monitorHash) && strings.EqualFold(a.adapterHash, b.adapterHash)
}

// The IDD's display adapter and the NVIDIA render adapter have separate
// LUIDs. Keep each stable across the change. DXGI indexes can be reordered.
func (s display165Screen) checkCapture(initial display165Screen) error {
	if s.captureErr != nil {
		return s.captureErr
	}
	c := s.capture
	if !c.Virtual || !strings.EqualFold(c.source, s.route.source) ||
		c.Width != int(s.mode.Width) || c.Height != int(s.mode.Height) {
		return errVirtualDXGI
	}
	if c.vendor != 0x10de || c.luid == [2]uint32{} || c.luid != initial.capture.luid {
		return errors.New("Для 1440p165 нужен стабильный выход VDD на основном адаптере NVIDIA.")
	}
	if c.Color == "advanced" {
		return errors.New("Выключи HDR на виртуальном дисплее Windows и повтори настройку.")
	}
	return nil
}

func hasPhysical165Fallback(routes []displayRoute, selected displayRoute) bool {
	for _, d := range routes {
		// A second IDD is not a fallback monitor. Require a distinct
		// active desktop on a direct output with known dimensions.
		if d.physical() && d.technology != 16 && d.source != "" && !strings.EqualFold(d.source, selected.source) &&
			d.modeErr == nil && d.width > 0 && d.height > 0 && d.activeHz > 0 {
			return true
		}
	}
	return false
}

type display165Session struct {
	path      string
	approval  virtualDisplayApproval
	initial   display165Screen
	read      func() (display165Screen, error)
	change    func(display165Screen, display165Mode, uint32) error
	ask       func(string) bool
	keep      func() bool
	temporary bool
}

// Re-resolve the binding before every test and every write. Never redirect a
// change to whatever device currently happens to own an old DISPLAY number.
func (s *display165Session) live() (display165Screen, error) {
	d, err := s.read()
	if err != nil {
		return display165Screen{}, err
	}
	if !s.initial.sameOutput(d) {
		return display165Screen{}, errors.New("Изменился адаптер или источник виртуального экрана. Повтори проверку дисплея.")
	}
	return d, nil
}

func (s *display165Session) set(mode display165Mode, flags uint32, expected *display165Mode) error {
	d, err := s.live()
	if err != nil {
		return err
	}
	if expected != nil {
		if !d.physical || !d.matches(*expected) {
			return errors.New("Изменился режим VDD или пропал физический монитор. Проверь расширенный рабочий стол.")
		}
		if err = d.checkCapture(s.initial); err != nil {
			return err
		}
	}
	if err = s.change(d, mode, flags); err != nil || flags == display165Test {
		return err
	}
	if flags == display165Temporary {
		s.temporary = true
	}
	for range 20 {
		time.Sleep(150 * time.Millisecond)
		live, e := s.live()
		if e == nil && live.matches(mode) {
			// Restoring the old mode must work without the renderer.
			if expected == nil {
				return nil
			}
			if !live.physical {
				return errors.New("Физический монитор отключился до подтверждения режима VDD.")
			}
			if e = live.checkCapture(s.initial); e == nil {
				return nil
			}
		}
		err = e
	}
	return errors.Join(fmt.Errorf("Windows не подтвердил режим %s на виртуальном дисплее.", mode), err)
}

func (s *display165Session) rollback(old display165Mode) error {
	if err := s.set(old, display165Test, nil); err != nil {
		return err
	}
	if err := s.set(old, display165Save, nil); err != nil {
		return err
	}
	s.temporary = false
	return s.archiveBackup(old)
}

func (s *display165Session) archiveBackup(old display165Mode) error {
	if saved, err := read165Backup(s.path, s.approval); err != nil || saved != old {
		return errors.New("Файл снимка изменился. Оставил его на месте.")
	}
	return os.Rename(s.path, s.path+".restored-"+rand.Text())
}

func (s *display165Session) restore() error {
	old, err := read165Backup(s.path, s.approval)
	if err != nil {
		return err
	}
	if err = s.set(old, display165Test, nil); err != nil {
		return err
	}
	if !s.ask(fmt.Sprintf("Вернуть виртуальный дисплей %s к режиму %s из сохранённого снимка?", s.initial.route.source, old)) {
		return errors.New("Возврат отменён. Режим дисплея не изменён.")
	}
	return s.rollback(old)
}

func (s *display165Session) apply() (err error) {
	goal := display165Mode{2560, 1440, 165}
	if err = s.initial.checkCapture(s.initial); err != nil {
		return err
	}
	if s.initial.matches(goal) {
		return nil
	}
	if !s.initial.physical {
		return errors.New("Для первой смены оставь физический монитор включённым и выбери «Расширить эти экраны» в Windows.")
	}
	old := s.initial.mode
	if !s.initial.matches(old) {
		return errors.New("Windows не подтвердил исходный размер и частоту сигнала VDD. Нельзя гарантировать возврат.")
	}
	if _, e := os.Lstat(s.path); !os.IsNotExist(e) {
		if e != nil {
			return e
		}
		return errors.New("Уже есть снимок режима. Сначала верни прежний режим виртуального дисплея.")
	}
	for _, mode := range []display165Mode{old, goal} {
		if err = s.set(mode, display165Test, &old); err != nil {
			return err
		}
	}
	if !s.ask(fmt.Sprintf("Временно переключить виртуальный дисплей %s с %s на %s?\n\nОставь физический монитор включённым. Если за 20 секунд не подтвердить новый режим, LocalLink вернёт прежний.", s.initial.route.source, old, goal)) {
		return errors.New("Изменение отменено. Прежний режим сохранён.")
	}
	d, err := s.live()
	if err != nil {
		return err
	}
	if !d.physical || !d.matches(old) {
		return errors.New("После подтверждения изменилась конфигурация экранов. Проверь режим «Расширить».")
	}
	if err = write165Backup(s.path, display165Backup{s.approval, old}); err != nil {
		return fmt.Errorf("Не удалось сохранить снимок режима: %w", err)
	}
	saved := false
	defer func() {
		if saved {
			return
		}
		// If the temporary switch never took place, do not persist a
		// registry change on an unrelated failure or topology race.
		if !s.temporary {
			err = errors.Join(err, s.archiveBackup(old))
			return
		}
		if e := s.rollback(old); e != nil {
			err = errors.Join(err, fmt.Errorf("Проверь прежний режим %s. Автоматический возврат не завершён: %w. Снимок: %s", old, e, s.path))
		} else {
			err = errors.Join(err, fmt.Errorf("Возвращён прежний режим %s.", old))
		}
	}()
	if err = s.set(goal, display165Temporary, &old); err != nil {
		return err
	}
	started := time.Now()
	if !s.keep() || time.Since(started) >= display165Timeout {
		return errors.New("Новый режим не подтверждён.")
	}
	if err = s.set(goal, display165Save, &goal); err != nil {
		return err
	}
	s.temporary = false
	saved = true
	return nil
}

// Resume only a locally confirmed mode. Do not write to the registry or
// replace the original rollback snapshot during a remote session.
func (s *display165Session) resume(ctx context.Context, allowed func() bool) (err error) {
	goal := display165Mode{2560, 1440, 165}
	old := s.initial.mode
	if err = s.initial.checkCapture(s.initial); err != nil {
		return err
	}
	if s.initial.matches(goal) {
		return nil
	}
	check := func() (display165Screen, error) {
		d, e := s.live()
		if e != nil {
			return d, e
		}
		if e = ctx.Err(); e != nil {
			return d, e
		}
		if !allowed() || !d.matches(old) {
			return d, errors.New("Изменились режим VDD, разрешение на восстановление или сеанс Windows.")
		}
		return d, d.checkCapture(s.initial)
	}
	for _, m := range []display165Mode{old, goal} {
		d, e := check()
		if e != nil {
			return e
		}
		if e = s.change(d, m, display165Test); e != nil {
			return e
		}
	}
	d, err := check()
	if err != nil {
		return err
	}
	if err = s.change(d, goal, display165Temporary); err != nil {
		return err
	}
	defer func() {
		if err == nil {
			return
		}
		// Recheck the binding and identity even on cancellation.
		if e := s.set(old, display165Temporary, nil); e != nil {
			err = errors.Join(err, fmt.Errorf("Не удалось вернуть режим %s: %w", old, e))
		}
	}()
	for range 20 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
		d, err = s.live()
		if err == nil && d.matches(goal) {
			if err = d.checkCapture(s.initial); err == nil {
				return nil
			}
		}
	}
	return errors.Join(errors.New("Windows не подтвердила возврат к 1440p165."), err)
}
