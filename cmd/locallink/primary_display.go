package main

import (
	"errors"
	"math"
	"slices"
)

var errPrimaryLayout = errors.New("Для выбора основного дисплея нужен неизменный расширенный рабочий стол Windows.")

func primaryLayout(old wakeConfiguration, source wakeEndpoint) (wakeConfiguration, error) {
	next := wakeConfiguration{paths: slices.Clone(old.paths), modes: slices.Clone(old.modes)}
	var origin displayRoute
	found := false
	seen := make(map[wakeEndpoint]bool)
	for _, p := range next.paths {
		key := wakeEndpoint{p.source.adapter, p.source.id}
		route := displayConfigRoute(p, next.modes)
		if seen[key] || p.target.available == 0 || !route.positionKnown || !route.hasSignalMode() || route.modeErr != nil {
			return wakeConfiguration{}, errPrimaryLayout
		}
		seen[key] = true
		if key == source {
			found, origin = true, route
		}
	}
	if !found {
		return wakeConfiguration{}, errPrimaryLayout
	}
	for _, p := range next.paths {
		m := &next.modes[p.source.mode]
		x := int64(int32(m.union[1]>>32)) - int64(origin.x)
		y := int64(int32(m.union[2])) - int64(origin.y)
		if x < math.MinInt32 || x > math.MaxInt32 || y < math.MinInt32 || y > math.MaxInt32 {
			return wakeConfiguration{}, errPrimaryLayout
		}
		m.union[1] = uint64(uint32(m.union[1])) | uint64(uint32(int32(x)))<<32
		m.union[2] = m.union[2]&0xffffffff00000000 | uint64(uint32(int32(y)))
	}
	return next, nil
}

type layoutPath struct {
	source, target    wakeEndpoint
	rotation, scaling uint32
	width, height     int
	x, y              int32
	signal            [6]uint64
}

func (cfg wakeConfiguration) layoutPaths() map[wakeEndpoint]layoutPath {
	result := make(map[wakeEndpoint]layoutPath)
	for _, p := range cfg.paths {
		d := displayConfigRoute(p, cfg.modes)
		if d.modeErr != nil || !d.positionKnown || !d.hasSignalMode() || p.target.mode >= uint32(len(cfg.modes)) {
			return nil
		}
		source := wakeEndpoint{p.source.adapter, p.source.id}
		target := wakeEndpoint{p.target.adapter, p.target.id}
		if _, exists := result[target]; exists {
			return nil
		}
		result[target] = layoutPath{source, target, p.target.rotation, p.target.scaling, d.width, d.height, d.x, d.y, cfg.modes[p.target.mode].union}
	}
	return result
}

// Compare modes and path identity independently of QueryDisplayConfig table indices.
func samePrimaryLayout(a, b wakeConfiguration, positions bool) bool {
	aa, bb := a.layoutPaths(), b.layoutPaths()
	if len(aa) == 0 || len(aa) != len(bb) {
		return false
	}
	for k, x := range aa {
		y, ok := bb[k]
		if !positions {
			x.x, x.y, y.x, y.y = 0, 0, 0, 0
		}
		if !ok || x != y {
			return false
		}
	}
	return true
}

// Permit rollback after an unexpected timing change only while the same
// source and target paths are attached. A hotplug requires a new snapshot.
func samePrimaryTargets(a, b wakeConfiguration) bool {
	endpoints := func(cfg wakeConfiguration) map[wakeEndpoint]wakeEndpoint {
		result := make(map[wakeEndpoint]wakeEndpoint)
		for _, path := range cfg.paths {
			result[wakeEndpoint{path.target.adapter, path.target.id}] = wakeEndpoint{path.source.adapter, path.source.id}
		}
		return result
	}
	aa, bb := endpoints(a), endpoints(b)
	if len(aa) == 0 || len(aa) != len(a.paths) || len(bb) != len(b.paths) || len(aa) != len(bb) {
		return false
	}
	for target, source := range aa {
		if other, ok := bb[target]; !ok || source != other {
			return false
		}
	}
	return true
}
