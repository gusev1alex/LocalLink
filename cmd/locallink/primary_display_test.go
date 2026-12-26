package main

import (
	"slices"
	"testing"
)

func TestPrimaryLayoutPreservesSignalsAndRelativePosition(t *testing.T) {
	makePath := func(a [2]uint32, mode uint32, x, y int32, width, height, hz uint64) (displayPath, [2]displayMode) {
		id := mode + 1
		return displayPath{
			source: displaySource{adapter: a, id: id, mode: mode},
			target: displayTarget{adapter: a, id: id + 20, mode: mode + 1, rotation: 1, scaling: 1, available: 1, numerator: uint32(hz), denominator: 1},
			flags:  wakeActive,
		}, [2]displayMode{
			{kind: 1, adapter: a, id: id, union: [6]uint64{width | height<<32, 4 | uint64(uint32(x))<<32, uint64(uint32(y))}},
			{kind: 2, adapter: a, id: id + 20, union: [6]uint64{2: hz | 1<<32, 3: width | height<<32}},
		}
	}

	tv, tvModes := makePath([2]uint32{1, 0}, 0, 0, 0, 1280, 1024, 75)
	vdd, vddModes := makePath([2]uint32{2, 0}, 2, -2560, -180, 2560, 1440, 165)
	old := wakeConfiguration{[]displayPath{tv, vdd}, append(tvModes[:], vddModes[:]...)}
	next, err := primaryLayout(old, wakeEndpoint{vdd.source.adapter, vdd.source.id})
	if err != nil {
		t.Fatal(err)
	}
	d := displayConfigRoute(next.paths[1], next.modes)
	tvAfter := displayConfigRoute(next.paths[0], next.modes)
	if d.x != 0 || d.y != 0 || tvAfter.x != 2560 || tvAfter.y != 180 {
		t.Fatalf("coordinates changed unexpectedly: %+v %+v", d, tvAfter)
	}
	if !slices.Equal(old.paths, next.paths) || !samePrimaryLayout(old, next, false) || samePrimaryLayout(old, next, true) ||
		old.modes[0] != tvModes[0] || old.modes[2] != vddModes[0] {
		t.Fatal("translation changed original or signal")
	}
	next.paths = next.paths[:1]
	if samePrimaryTargets(old, next) {
		t.Fatal("rollback accepted a disconnected display")
	}
	clone := vdd
	clone.source = tv.source
	old.paths[1] = clone
	if _, err := primaryLayout(old, wakeEndpoint{tv.source.adapter, tv.source.id}); err == nil {
		t.Fatal("clone accepted as an extended desktop")
	}
}
