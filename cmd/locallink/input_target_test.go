package main

import (
	"encoding/binary"
	"errors"
	"testing"

	"locallink/internal/transfer"
)

func captureForInputTest(box inputRect) captureOutput {
	var o captureOutput
	o.source = "DISPLAY2"
	o.monitor = 2
	o.Width = int(box.right - box.left)
	o.Height = int(box.bottom - box.top)
	return o
}

func TestInputTargetMapsFullRange(t *testing.T) {
	for _, tc := range []struct {
		name             string
		monitor, desktop inputRect
	}{
		{"single", inputRect{0, 0, 2560, 1440}, inputRect{0, 0, 2560, 1440}},
		{"physical_left", inputRect{0, 0, 3840, 2160}, inputRect{0, 0, 6400, 2160}},
		{"virtual_right", inputRect{3840, 0, 6400, 1440}, inputRect{0, 0, 6400, 2160}},
		{"wide_virtual_right", inputRect{3840, 0, 9600, 3240}, inputRect{0, 0, 9600, 3240}},
		{"virtual_left", inputRect{-2560, 720, 0, 2160}, inputRect{-2560, 0, 3840, 2160}},
		{"virtual_above", inputRect{640, -1440, 3200, 0}, inputRect{0, -1440, 3840, 2160}},
		{"physical_after_left", inputRect{0, 0, 3840, 2160}, inputRect{-2560, -240, 3840, 2160}},
		{"negative_both", inputRect{-2161, -3839, 0, 0}, inputRect{-2161, -3839, 3840, 2160}},
		{"wide", inputRect{-23000, -17000, 22100, 24781}, inputRect{-25000, -19892, 25000, 25231}},
		{"extreme", inputRect{-32768, -32768, -32767, -32767}, inputRect{-32768, -32768, 32768, 32768}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, d := tc.monitor, tc.desktop
			o := captureForInputTest(m)
			v, err := validateInputView(&o, "display2", m, d)
			if err != nil {
				t.Fatal(err)
			}
			if v.point(0, 0) != (inputPoint{m.left, m.top}) || v.point(65535, 65535) != (inputPoint{m.right - 1, m.bottom - 1}) {
				t.Fatal("extreme coordinates missed the captured screen")
			}
			if v.point(32768, 32768) != (inputPoint{m.left + (m.right-m.left)/2, m.top + (m.bottom-m.top)/2}) {
				t.Fatal("centre offset")
			}
			var lastX, lastY uint16
			for n := 0; n < 65536; n++ {
				p := v.point(uint16(n), uint16(65535-n))
				x, y := v.absolute(p)
				if n > 0 && (x < lastX || y > lastY) {
					t.Fatal("non-monotonic input")
				}
				lastX, lastY = x, y
				// Reconstruct the pixel SendInput addresses in the entire Windows desktop.
				q := inputPoint{d.left + int32(int64(x)*int64(d.right-d.left)>>16), d.top + int32(int64(y)*int64(d.bottom-d.top)>>16)}
				if p != q || !m.contains(q) {
					t.Fatalf("point %d requested %v, got %v", n, p, q)
				}
			}
		})
	}
}

func TestInputTargetRejectsStaleMapping(t *testing.T) {
	m, d := inputRect{3840, 0, 6400, 1440}, inputRect{0, 0, 6400, 2160}
	o := captureForInputTest(m)
	reject := func(out *captureOutput, name string, monitor, desktop inputRect) {
		t.Helper()
		if _, err := validateInputView(out, name, monitor, desktop); !errors.Is(err, errInputDisplayChanged) {
			t.Fatalf("invalid target accepted %+v %q %v %v", out, name, monitor, desktop)
		}
	}
	reject(nil, o.source, m, d)
	reject(&o, "DISPLAY1", m, d)
	reject(&o, "", m, d)
	reject(&o, o.source, inputRect{3840, 0, 6399, 1440}, d)
	reject(&o, o.source, inputRect{3840, 0, 6400, 1439}, d)
	reject(&o, o.source, inputRect{3840, 0, 3840, 1440}, d)
	reject(&o, o.source, m, inputRect{0, 0, 6399, 2160})
	reject(&o, o.source, m, inputRect{0, 1, 6400, 2160})
	reject(&o, o.source, m, inputRect{-64000, 0, 6400, 2160})
	reject(&o, o.source, m, inputRect{0, -64000, 6400, 2160})
	o.monitor = 0
	reject(&o, o.source, m, d)
}

func TestInputTargetWin32Events(t *testing.T) {
	v := inputView{output: inputRect{3840, 0, 6400, 1440}, desktop: inputRect{0, 0, 6400, 2160}}
	read := binary.LittleEndian.Uint32
	for _, tc := range []struct {
		kind     string
		x        uint16
		relative bool
		flags    []uint32
	}{
		{"move", 0, false, []uint32{0xc001}},
		{"left", 0, false, []uint32{0xc001, 2, 4}},
		{"right", 0, false, []uint32{0xc001, 8, 16}},
		{"left-down", 1, false, []uint32{0xc001, 2}},
		{"right-down", 1, false, []uint32{0xc001, 8}},
		{"wheel", 1, false, []uint32{0xc001, 0x800}},
		{"left-down", 0, true, []uint32{2}},
		{"right-down", 0, true, []uint32{8}},
		{"wheel", 0, true, []uint32{0x800}},
	} {
		e := transfer.Input{Kind: tc.kind, X: tc.x}
		if e.Kind == "wheel" {
			e.Wheel = -120
		}
		seq, p, relative := v.mouseSequence(e)
		if !e.Valid() || relative != tc.relative || len(seq) != len(tc.flags) {
			t.Fatalf("wrong sequence for %+v: %v", e, seq)
		}
		for i, m := range seq {
			if m.kind != 0 || read(m.payload[12:16]) != tc.flags[i] {
				t.Fatalf("wrong event %d for %+v: %v", i, e, m)
			}
		}
		if !relative && (p.x != 3840 || int64(read(seq[0].payload[:4]))*6400>>16 != 3840) {
			t.Fatalf("move lands on wrong display: %+v", e)
		}
		if e.Kind == "wheel" && int32(read(seq[len(seq)-1].payload[8:12])) != -120 {
			t.Fatal("wheel direction reversed")
		}
	}
	delta := mouse(-512, 511, 1, 0)
	if int32(read(delta.payload[0:4])) != -512 || read(delta.payload[4:8]) != 511 || read(delta.payload[12:16]) != 1 {
		t.Fatal("relative mouse lost signed delta")
	}
}

func TestInputTargetProtectsOtherDisplay(t *testing.T) {
	m, d := inputRect{-2560, 0, 0, 1440}, inputRect{-2560, 0, 3840, 2160}
	o := captureForInputTest(m)
	v, err := validateInputView(&o, o.source, m, d)
	if err != nil {
		t.Fatal(err)
	}
	if v.acceptsFocus(1) || v.acceptsFocus(0) || !v.acceptsFocus(o.monitor) {
		t.Fatal("bad keyboard focus policy")
	}
	p := v.point(32768, 32768)
	if v.reachable(p, inputRect{0, 0, 3840, 2160}) || v.reachable(p, inputRect{}) {
		t.Fatal("click redirected to hidden screen")
	}
	if !v.reachable(p, d) || !v.reachable(p, inputRect{-1450, 300, -1100, 800}) {
		t.Fatal("game clip on target should work")
	}
	if edge := m.clamp(inputPoint{0, 1440}); edge != (inputPoint{-1, 1439}) {
		t.Fatal("exclusive edge leaks into next monitor")
	}
	if edge := m.clamp(inputPoint{-3000, -50}); edge != (inputPoint{-2560, 0}) {
		t.Fatal("negative coordinates mishandled")
	}
}
