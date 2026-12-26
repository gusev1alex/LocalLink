package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func wakeFixture() (displayPath, wakeEndpoint) {
	id := wakeEndpoint{[2]uint32{7, 9}, 2}
	return displayPath{
		source: displaySource{adapter: id.adapter, id: 1, mode: wakeNoMode},
		target: displayTarget{adapter: id.adapter, id: id.id, mode: wakeNoMode, available: 1, technology: 16},
	}, id
}

func TestVDDWakeHeadless(t *testing.T) {
	p, id := wakeFixture()
	cfg, err := planVDDWake([]displayPath{p}, nil, id, false)
	if err != nil || len(cfg.paths) != 1 || len(cfg.modes) != 0 {
		t.Fatalf("driver default: %+v %v", cfg, err)
	}
	next := cfg.paths[0]
	if next.flags != wakeActive || next.source.mode != wakeNoMode || next.target.mode != wakeNoMode || next.target.numerator != 0 {
		t.Fatalf("mode requested without approval: %+v", next)
	}
	cfg, err = planVDDWake([]displayPath{p}, nil, id, true)
	if err != nil || len(cfg.paths) != 1 || len(cfg.modes) != 1 {
		t.Fatalf("restore: %+v %v", cfg, err)
	}
	next = cfg.paths[0]
	r := displayConfigRoute(next, cfg.modes)
	if r.modeErr != nil || r.width != 2560 || r.height != 1440 || r.activeHz != 165 || next.target.mode != wakeNoMode ||
		cfg.modes[0].union[1] != 4 || cfg.modes[0].union[2] != 0 {
		t.Fatalf("unexpected headless mode: %+v %+v", cfg, r)
	}
	again, err := planVDDWake(cfg.paths, cfg.modes, id, true)
	if err != nil || len(again.paths) != 0 {
		t.Fatalf("already active: %+v %v", again, err)
	}
}

func TestVDDWakeExtend(t *testing.T) {
	p, id := wakeFixture()
	occupied := p
	occupied.source.id = 0
	active := occupied
	active.target.id = 9
	active.source.mode, active.target.mode = 0, 1
	active.flags = wakeActive
	const size = 1920 | uint64(1080)<<32
	top := int32(-200)
	modes := []displayMode{
		{kind: 1, adapter: active.source.adapter, id: active.source.id, union: [6]uint64{size, 4, uint64(uint32(top))}},
		{kind: 2, adapter: active.target.adapter, id: active.target.id, union: [6]uint64{2: 60 | uint64(1)<<32, 3: size}},
	}
	cfg, err := planVDDWake([]displayPath{active, occupied, p}, modes, id, true)
	if err != nil || len(cfg.paths) != 2 || cfg.paths[0] != active || len(cfg.modes) != 3 || !slices.Equal(cfg.modes[:2], modes) {
		t.Fatalf("existing display changed: %+v %v", cfg, err)
	}
	newMode := cfg.modes[2]
	if cfg.paths[1].source.id != p.source.id || newMode.union[1]>>32 != 1920 || int32(newMode.union[2]) != top {
		t.Fatalf("wrong source or position: %+v", cfg)
	}
	busy := p
	busy.target.available = 0
	incomplete := active
	incomplete.target.mode = wakeNoMode
	for _, paths := range [][]displayPath{{active, occupied}, {active, busy}, {active, active, p}, {incomplete, p}} {
		if _, err := planVDDWake(paths, modes, id, true); err == nil {
			t.Errorf("unsafe topology accepted: %+v", paths)
		}
	}
}

func TestVDDWakeIdentity(t *testing.T) {
	p, id := wakeFixture()
	other := p
	other.target.id++
	missing := p
	missing.target.available = 0
	a := virtualDisplayApproval{strings.Repeat("a", 64), strings.Repeat("b", 64), pinnedVDDCatalog}
	bad := a
	bad.CatalogSHA256 = strings.Repeat("c", 64)
	for _, tc := range []struct {
		paths            []displayPath
		approval         virtualDisplayApproval
		adapter, monitor string
		driverErr        error
		ok               bool
	}{
		{[]displayPath{p, p}, a, a.AdapterSHA256, a.MonitorSHA256, nil, true},
		{[]displayPath{p, other}, a, a.AdapterSHA256, a.MonitorSHA256, nil, false},
		{[]displayPath{missing}, a, a.AdapterSHA256, a.MonitorSHA256, nil, false},
		{[]displayPath{p}, bad, a.AdapterSHA256, a.MonitorSHA256, nil, false},
		{[]displayPath{p}, a, "", a.MonitorSHA256, nil, false},
		{[]displayPath{p}, a, a.AdapterSHA256, "", nil, false},
		{[]displayPath{p}, a, a.AdapterSHA256, a.MonitorSHA256, errors.New("untrusted"), false},
	} {
		checked := 0
		got, err := findWakeTarget(tc.paths, tc.approval, func(wakeEndpoint) (string, string, func() error) {
			return tc.adapter, tc.monitor, func() error { checked++; return tc.driverErr }
		})
		if (err == nil) != tc.ok || (tc.ok && (got != id || checked != 1)) {
			t.Fatalf("identity %+v: %v, %v", tc, got, err)
		}
	}
}

func TestVDDWakeRevalidate(t *testing.T) {
	for _, event := range []string{"ok", "cancel", "invalid", "changed", "revoked"} {
		t.Run(event, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			plans := 0
			var calls []bool
			err := runVDDWake(ctx, func() (wakeConfiguration, error) {
				plans++
				p, _ := wakeFixture()
				if plans == 2 && event == "changed" {
					p.target.id++
				}
				if plans == 2 && event == "revoked" {
					return wakeConfiguration{}, errors.New("revoked")
				}
				return wakeConfiguration{paths: []displayPath{p}}, nil
			}, func(cfg wakeConfiguration, apply bool) error {
				calls = append(calls, apply)
				switch event {
				case "cancel":
					cancel()
				case "invalid":
					return errors.New("invalid")
				}
				return nil
			})
			want := []bool{false}
			if event == "ok" {
				want = append(want, true)
			}
			if !slices.Equal(calls, want) || (err == nil) != (event == "ok") {
				t.Fatalf("calls=%v err=%v", calls, err)
			}
		})
	}
}
