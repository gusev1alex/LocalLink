package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
)

const (
	wakeActive = 1 // DISPLAYCONFIG_PATH_ACTIVE
	wakeNoMode = ^uint32(0)
)

var errVDDValidation = errors.New("проверка включения VDD")

type wakeEndpoint struct {
	adapter [2]uint32
	id      uint32
}

type wakeConfiguration struct {
	paths []displayPath
	modes []displayMode
}

func (cfg wakeConfiguration) same(other wakeConfiguration) bool {
	return slices.Equal(cfg.paths, other.paths) && slices.Equal(cfg.modes, other.modes)
}

// QDC_ALL_PATHS can contain several valid source choices for one monitor.
// Preserve every active path and its exact timing, in priority order, then
// append only the approved target on a free source. Never clone the desktop.
// An empty configuration means that the target is active already.
func planVDDWake(paths []displayPath, modes []displayMode, approved wakeEndpoint, restore165 bool) (wakeConfiguration, error) {
	var cfg wakeConfiguration
	occupied := make(map[wakeEndpoint]bool)
	alreadyActive := false
	var x, y int64
	for _, p := range paths {
		if p.flags&wakeActive == 0 {
			continue
		}
		src := wakeEndpoint{p.source.adapter, p.source.id}
		if occupied[src] {
			return wakeConfiguration{}, errors.New("Обнаружено дублирование экранов. Для автоматического включения VDD выбери «Расширить эти экраны».")
		}
		occupied[src] = true
		if (wakeEndpoint{p.target.adapter, p.target.id}) == approved {
			alreadyActive = true
		}
		cfg.paths = append(cfg.paths, p)
	}
	if alreadyActive {
		return wakeConfiguration{}, nil
	}
	for i, p := range cfg.paths {
		// Missing indexes would let SetDisplayConfig pick a different mode on
		// a pre-existing screen. Reject an incomplete hotplug snapshot.
		if p.source.mode == wakeNoMode || p.target.mode == wakeNoMode || p.target.available == 0 {
			return wakeConfiguration{}, errors.New("Windows ещё меняет активные экраны. Повтори подключение.")
		}
		r := displayConfigRoute(p, modes)
		if r.modeErr != nil {
			return wakeConfiguration{}, r.modeErr
		}
		// DISPLAYCONFIG_SOURCE_MODE has pixelFormat at offset 8, POINTL at 12.
		// Attach at the right edge, touching the rightmost display even if its
		// top is above the primary. Keep all existing coordinates untouched.
		m := modes[p.source.mode]
		right := int64(int32(m.union[1]>>32)) + int64(r.width)
		if i == 0 || right > x {
			x = right
			y = int64(int32(m.union[2]))
		}
	}
	var next displayPath
	found := false
	for _, p := range paths {
		if p.flags&wakeActive != 0 || p.target.available == 0 || p.target.adapter != approved.adapter || p.target.id != approved.id {
			continue
		}
		src := wakeEndpoint{p.source.adapter, p.source.id}
		if !occupied[src] && src.adapter != [2]uint32{} && src.id != wakeNoMode {
			next = p
			found = true
			break
		}
	}
	if !found {
		return wakeConfiguration{}, errors.New("Нет отдельного источника для VDD. Проверь «Расширить эти экраны» в Windows.")
	}
	cfg.modes = slices.Clone(modes)
	next.flags = wakeActive
	next.source.mode, next.target.mode = wakeNoMode, wakeNoMode
	next.target.rotation = 1  // DISPLAYCONFIG_ROTATION_IDENTITY
	next.target.scaling = 128 // DISPLAYCONFIG_SCALING_PREFERRED
	next.target.numerator, next.target.denominator, next.target.scan = 0, 0, 0
	if restore165 {
		if x < 0 || x > math.MaxInt32-2560 || y > math.MaxInt32-1440 {
			return wakeConfiguration{}, errors.New("Не удалось безопасно расположить виртуальный экран.")
		}
		// Set a source and refresh, leaving target timing to the Windows driver.
		// Never synthesize a physical clock or reuse an old adapter's mode index.
		mode := displayMode{kind: 1, id: next.source.id, adapter: next.source.adapter}
		mode.union[0] = 2560 | uint64(1440)<<32
		mode.union[1] = 4 | uint64(uint32(x))<<32 // DISPLAYCONFIG_PIXELFORMAT_32BPP
		mode.union[2] = uint64(uint32(y))
		next.source.mode = uint32(len(cfg.modes))
		cfg.modes = append(cfg.modes, mode)
		next.target.scaling = 1 // DISPLAYCONFIG_SCALING_IDENTITY
		next.target.numerator, next.target.denominator, next.target.scan = 165, 1, 1
	}
	cfg.paths = append(cfg.paths, next)
	return cfg, nil
}

// Re-query the live binding after validation. A hotplug or a change to the
// approved output must never remove an existing screen or wake another one.
func runVDDWake(ctx context.Context, plan func() (wakeConfiguration, error), set func(wakeConfiguration, bool) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg, err := plan()
	if err != nil || len(cfg.paths) == 0 {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = set(cfg, false); err != nil {
		return fmt.Errorf("%w: %w", errVDDValidation, err)
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	fresh, err := plan()
	if err != nil {
		return err
	}
	if !cfg.same(fresh) {
		return errors.New("За время проверки изменились дисплеи. Повтори подключение.")
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = set(fresh, true); err != nil {
		return fmt.Errorf("Не удалось включить VDD: %w", err)
	}
	return nil
}

// An available target can have multiple inactive source/target pairings.
// A matching certificate or adapter alone is never an activation request.
type wakeIdentity func(wakeEndpoint) (adapterHash, monitorHash string, verify func() error)

func findWakeTarget(paths []displayPath, approval virtualDisplayApproval, identity wakeIdentity) (wakeEndpoint, error) {
	var selected wakeEndpoint
	if !same165Binding(approval, approval) {
		return selected, errors.New("Нужна привязка официального VDD 26.12.3 x64 на ПК.")
	}
	seen := make(map[wakeEndpoint]bool)
	for _, p := range paths {
		id := wakeEndpoint{p.target.adapter, p.target.id}
		if p.target.available == 0 || id.adapter == [2]uint32{} || id.id == wakeNoMode || seen[id] {
			continue
		}
		seen[id] = true
		adapter, monitor, verify := identity(id)
		if !same165Binding(approval, virtualDisplayApproval{adapter, monitor, pinnedVDDCatalog}) {
			continue
		}
		if selected != (wakeEndpoint{}) {
			return wakeEndpoint{}, errors.New("Два выхода совпали с привязкой VDD. Проверь дисплеи на ПК.")
		}
		if err := verify(); err != nil {
			return wakeEndpoint{}, fmt.Errorf("Подпись установленного VDD: %w", err)
		}
		selected = id
	}
	if selected == (wakeEndpoint{}) {
		return selected, fmt.Errorf("%w Windows не видит подключённый выход с этой привязкой. Проверь устройство VDD на ПК.", errVirtualMissing)
	}
	return selected, nil
}
