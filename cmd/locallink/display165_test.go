package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"
)

type switch165Event struct {
	mode  display165Mode
	flags uint32
}

type switch165Fixture struct {
	display165Session
	liveScreen display165Screen
	events     []switch165Event
}

func (f *switch165Fixture) reportMode(m display165Mode) {
	d := &f.liveScreen
	d.mode = m
	d.route.width, d.route.height = int(m.Width), int(m.Height)
	d.route.signalWidth, d.route.signalHeight = int(m.Width), int(m.Height)
	d.route.signalHz, d.route.activeHz = float64(m.Hz), float64(m.Hz)
	d.capture.Width, d.capture.Height = int(m.Width), int(m.Height)
}

func newSwitch165Fixture(t *testing.T) *switch165Fixture {
	t.Helper()
	f := new(switch165Fixture)
	f.approval = virtualDisplayApproval{strings.Repeat("a", 64), strings.Repeat("b", 64), pinnedVDDCatalog}
	d := &f.liveScreen
	d.depth, d.physical = 32, true
	d.route = displayRoute{
		technology: 17, source: "DISPLAY2", adapter: "IDD",
		sourceLUID: [2]uint32{1, 2}, targetLUID: [2]uint32{3, 4},
		adapterHash: f.approval.AdapterSHA256, monitorHash: f.approval.MonitorSHA256,
	}
	d.capture.luid, d.capture.vendor, d.capture.source = [2]uint32{5, 6}, 0x10de, d.route.source
	d.capture.Virtual, d.capture.Color = true, "sdr"
	f.reportMode(display165Mode{1280, 720, 30})
	f.initial = *d
	f.path = filepath.Join(t.TempDir(), "display165-rollback.json")
	f.read = func() (display165Screen, error) { return *d, nil }
	f.ask = func(string) bool { return true }
	f.keep = func() bool { return true }
	f.change = func(screen display165Screen, m display165Mode, flags uint32) error {
		if !screen.route.virtual() || screen.route.source != "DISPLAY2" {
			t.Fatalf("changed another display: %+v", screen)
		}
		f.events = append(f.events, switch165Event{m, flags})
		if flags != display165Test {
			if _, err := read165Backup(f.path, f.approval); err != nil {
				t.Fatalf("missing backup before change: %v", err)
			}
			f.reportMode(m)
		}
		return nil
	}
	return f
}

func TestDisplay165ApplyThenRestore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newSwitch165Fixture(t)
		start := f.initial.mode
		goal := display165Mode{2560, 1440, 165}
		f.keep = func() bool {
			if !f.liveScreen.matches(goal) {
				t.Fatal("confirmed the wrong mode")
			}
			f.liveScreen.capture.Index++ // DXGI enumeration order is not identity.
			return true
		}
		if err := f.apply(); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(f.events, []switch165Event{{start, display165Test}, {goal, display165Test}, {goal, display165Temporary}, {goal, display165Save}}) {
			t.Fatalf("unexpected sequence: %v", f.events)
		}
		if saved, err := read165Backup(f.path, f.approval); err != nil || saved != start {
			t.Fatalf("backup: %v %v", saved, err)
		}
		f.initial = f.liveScreen
		f.initial.physical = false
		f.initial.route.signalHz = 165000.0 / 1001.0
		f.events = nil
		if err := f.apply(); err != nil || len(f.events) != 0 {
			t.Fatalf("headless no-op: %v %v", err, f.events)
		}
		f.liveScreen.captureErr = errVirtualDXGI
		if err := f.restore(); err != nil || !f.liveScreen.matches(start) {
			t.Fatalf("restore: %v", err)
		}
		if _, err := os.Stat(f.path); !os.IsNotExist(err) {
			t.Fatalf("rollback file not archived: %v", err)
		}
	})
}

func TestDisplay165Rollback(t *testing.T) {
	for _, reason := range []string{"timeout", "lost fallback", "changed GPU", "bad signal", "save failed", "changed display"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newSwitch165Fixture(t)
				old := f.initial.mode
				change := f.change
				f.change = func(d display165Screen, m display165Mode, flags uint32) error {
					if reason == "save failed" && flags == display165Save && m.Hz == 165 {
						return errors.New("CDS_UPDATEREGISTRY rejected")
					}
					err := change(d, m, flags)
					if reason == "bad signal" && flags == display165Temporary {
						f.liveScreen.route.signalHz = 60
					}
					return err
				}
				f.keep = func() bool {
					switch reason {
					case "timeout":
						time.Sleep(20 * time.Second)
						return true // Delayed confirmation delivered after the deadline.
					case "lost fallback":
						f.liveScreen.physical = false
					case "changed GPU":
						f.liveScreen.capture.luid[0]++
					case "bad signal":
						t.Fatal("asked to keep an invalid mode")
					case "changed display":
						f.liveScreen.route.source = "DISPLAY5"
					}
					return true
				}
				if err := f.apply(); err == nil {
					t.Fatal("accepted unusable mode")
				}
				if reason == "changed display" {
					if _, err := read165Backup(f.path, f.approval); err != nil {
						t.Fatalf("snapshot lost: %v", err)
					}
					if len(f.events) != 3 {
						t.Fatal("redirected rollback to another source")
					}
					return
				}
				if !f.liveScreen.matches(old) || f.events[len(f.events)-1] != (switch165Event{old, display165Save}) {
					t.Fatalf("no rollback: %v", f.events)
				}
				if _, err := os.Stat(f.path); !os.IsNotExist(err) {
					t.Fatalf("backup not archived: %v", err)
				}
			})
		})
	}
}

func TestDisplay165RejectBeforeWrite(t *testing.T) {
	for _, reason := range []string{"no fallback", "unverified signal", "old backup", "DXGI mismatch", "declined", "remapped", "switch failed"} {
		t.Run(reason, func(t *testing.T) {
			f := newSwitch165Fixture(t)
			switch reason {
			case "no fallback":
				f.initial.physical = false
			case "unverified signal":
				f.initial.route.signalHz = 0
			case "old backup":
				other := f.approval
				other.MonitorSHA256 = strings.Repeat("c", 64)
				if err := write165Backup(f.path, display165Backup{other, f.initial.mode}); err != nil {
					t.Fatal(err)
				}
				if err := f.restore(); err == nil {
					t.Fatal("accepted another monitor's state")
				}
			case "DXGI mismatch":
				f.initial.capture.source = "DISPLAY3"
			case "declined":
				f.ask = func(string) bool { return false }
			case "remapped":
				f.ask = func(string) bool { f.liveScreen.route.targetLUID[0]++; return true }
			case "switch failed":
				change := f.change
				f.change = func(d display165Screen, m display165Mode, flags uint32) error {
					if flags == display165Temporary {
						return errors.New("rejected")
					}
					return change(d, m, flags)
				}
			}
			if err := f.apply(); err == nil {
				t.Fatal("unexpected success")
			}
			for _, e := range f.events {
				if e.flags != display165Test {
					t.Fatalf("unexpected mode change: %v", f.events)
				}
			}
			if _, err := os.Stat(f.path); os.IsNotExist(err) != (reason != "old backup") {
				t.Fatalf("unexpected backup state: %v", err)
			}
		})
	}
}

func TestDisplay165Fallback(t *testing.T) {
	selected := displayRoute{source: "DISPLAY2", technology: 17}
	physical := displayRoute{source: "DISPLAY1", technology: 5, width: 3840, height: 2160, activeHz: 30}
	if !hasPhysical165Fallback([]displayRoute{selected, physical}, selected) {
		t.Fatal("4K 30 Hz physical monitor missing")
	}
	for _, tech := range []uint32{16, 17} {
		other := physical
		other.technology = tech
		if hasPhysical165Fallback([]displayRoute{selected, other}, selected) {
			t.Fatal("accepted IDD as physical fallback")
		}
	}
	physical.source = selected.source
	if hasPhysical165Fallback([]displayRoute{selected, physical}, selected) {
		t.Fatal("accepted mirrored monitor")
	}
}

func TestDisplay165ModeABI(t *testing.T) {
	m := display165DevMode{size: 220, depth: 32, width: 2560, height: 1440, hz: 165}
	if unsafe.Sizeof(m) != 220 || unsafe.Offsetof(m.size) != 68 || unsafe.Offsetof(m.fields) != 72 ||
		unsafe.Offsetof(m.rotation) != 84 || unsafe.Offsetof(m.depth) != 168 || unsafe.Offsetof(m.width) != 172 ||
		unsafe.Offsetof(m.height) != 176 || unsafe.Offsetof(m.flags) != 180 || unsafe.Offsetof(m.hz) != 184 {
		t.Fatal("incompatible DEVMODEW layout")
	}
	if !m.progressive() || m.settings() != (display165Mode{2560, 1440, 165}) {
		t.Fatal("valid mode not recognized")
	}
	m.flags = 2
	if m.progressive() {
		t.Fatal("interlaced mode accepted")
	}
	m.flags, m.rotation = 0, 1
	if m.progressive() {
		t.Fatal("rotated mode accepted")
	}
}

func TestResumeConfirmedModeHeadless(t *testing.T) {
	for _, tc := range []string{"resume", "cancel", "display-changed", "revoked", "lost-renderer", "already-active"} {
		t.Run(tc, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				f := newSwitch165Fixture(t)
				old, goal := f.initial.mode, display165Mode{2560, 1440, 165}
				f.liveScreen.physical = false
				if tc == "already-active" {
					f.reportMode(goal)
				}
				f.initial = f.liveScreen
				if err := write165Backup(f.path, display165Backup{f.approval, old}); err != nil {
					t.Fatal(err)
				}
				change := f.change
				f.change = func(d display165Screen, m display165Mode, flags uint32) error {
					if flags == display165Save {
						t.Fatal("persisted remote change")
					}
					if err := change(d, m, flags); err != nil {
						return err
					}
					if flags == display165Temporary && m == goal {
						if tc == "cancel" {
							cancel()
						}
						if tc == "lost-renderer" {
							f.liveScreen.captureErr = errVirtualDXGI
						}
					}
					if flags == display165Test && tc == "display-changed" {
						f.liveScreen.route.source = "DISPLAY7"
					}
					return nil
				}
				err := f.resume(ctx, func() bool { return tc != "revoked" })
				if tc == "resume" || tc == "already-active" {
					if err != nil || !f.liveScreen.matches(goal) {
						t.Fatalf("resume: %v", err)
					}
					if tc == "already-active" && len(f.events) != 0 {
						t.Fatal("reapplied active mode")
					}
				} else if err == nil || !f.liveScreen.matches(old) {
					t.Fatalf("failed resume: %v, %v", err, f.liveScreen.mode)
				}
				if back, e := read165Backup(f.path, f.approval); e != nil || back != old {
					t.Fatalf("backup lost: %v %v", back, e)
				}
			})
		})
	}
}
