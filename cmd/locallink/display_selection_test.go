package main

import (
	"errors"
	"io"
	"math"
	"strings"
	"testing"
	"unsafe"

	"locallink/internal/transfer"
)

func TestVirtualDisplaySelection(t *testing.T) {
	approval := virtualDisplayApproval{strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)}
	approved := displayRoute{source: "DISPLAY3", technology: 17, adapterHash: approval.AdapterSHA256, monitorHash: approval.MonitorSHA256}
	physical := displayRoute{source: "DISPLAY1", technology: 5}
	untrusted := displayRoute{source: "DISPLAY2", technology: 17, adapterHash: approval.AdapterSHA256, monitorHash: approval.CatalogSHA256}
	if !approval.valid() || (virtualDisplayApproval{}).valid() {
		t.Fatal("invalid local approval handling")
	}
	if wantsVirtual(displayConfigured, []displayRoute{approved}) || wantsVirtual(displayAuto, []displayRoute{approved, physical}) {
		t.Fatal("changed the default physical display")
	}
	if !wantsVirtual(displayAuto, nil) || !wantsVirtual(displayVirtual, []displayRoute{physical, approved}) {
		t.Fatal("explicit selection or auto-headless was ignored")
	}
	if _, err := approvedVirtualRoute([]displayRoute{untrusted}, approval); !errors.Is(err, errVirtualMissing) {
		t.Fatalf("unapproved monitor: %v", err)
	}
	output, err := approvedVirtualRoute([]displayRoute{physical, untrusted, approved}, approval)
	if err != nil || output.source != approved.source {
		t.Fatalf("approved monitor: %v, %v", output, err)
	}
	physical.source = approved.source
	if _, err = approvedVirtualRoute([]displayRoute{physical, approved}, approval); err == nil {
		t.Fatal("mirrored physical and virtual displays were accepted")
	}
	if _, err = approvedVirtualRoute([]displayRoute{approved, approved}, approval); err == nil {
		t.Fatal("ambiguous virtual display was accepted")
	}
	approved.source = ""
	if _, err = approvedVirtualRoute([]displayRoute{approved}, approval); !errors.Is(err, errVirtualDXGI) {
		t.Fatalf("unmapped virtual display: %v", err)
	}
}

func TestVirtualDisplayMode(t *testing.T) {
	screen := transfer.DisplayOutput{Width: 2560, Height: 1440}
	mode := transfer.VideoProfile{Height: 1440, FPS: 165}
	if err := checkVirtualMode(mode, screen, 164.8); err != nil {
		t.Fatal(err)
	}
	if err := checkVirtualMode(mode, screen, 60); err == nil {
		t.Fatal("accepted a 60 Hz source for 165 fps")
	}
	screen.Width, screen.Height = 1920, 1080
	if err := checkVirtualMode(mode, screen, 165); err == nil {
		t.Fatal("accepted an undersized source")
	}
	mode.Height, mode.FPS = 1080, 60
	if err := checkVirtualMode(mode, screen, 59.94); err != nil {
		t.Fatal(err)
	}
}

func TestPhysicalHighRefreshRequiresEvidence(t *testing.T) {
	p := transfer.VideoProfile{Height: 1440, FPS: 165}
	d := transfer.DisplayOutput{Width: 2560, Height: 1440}
	for _, hz := range []float64{0, 60, 144} {
		if checkPhysicalMode(p, d, hz) == nil {
			t.Fatalf("accepted 165fps on %.2f", hz)
		}
	}
	if err := checkPhysicalMode(p, d, 164.8); err != nil {
		t.Fatal(err)
	}
	p.Height, p.FPS = 1080, 60
	if err := checkPhysicalMode(p, d, 0); err != nil {
		t.Fatal(err)
	}
}

func TestHDMIAndWiredRequirePinnedVDD(t *testing.T) {
	approval := virtualDisplayApproval{strings.Repeat("a", 64), strings.Repeat("b", 64), pinnedVDDCatalog}
	for _, tech := range []uint32{5, 16} {
		physical := displayRoute{source: "DISPLAY7", technology: tech, adapterHash: approval.AdapterSHA256, monitorHash: approval.MonitorSHA256}
		if physical.virtual() || !physical.physical() || wantsVirtual(displayAuto, []displayRoute{physical}) {
			t.Fatalf("ordinary connector %d classified as VDD", tech)
		}
		if _, err := approvedVirtualRoute([]displayRoute{physical}, approval); !errors.Is(err, errVirtualMissing) {
			t.Fatalf("physical connector %d matched approval solely by its hashes", tech)
		}
		for _, bad := range []struct {
			hash, signer string
			err          error
		}{
			{pinnedVDDCatalog, "", nil}, {strings.Repeat("0", 64), "test", nil}, {pinnedVDDCatalog, "test", errors.New("invalid signature")},
		} {
			r := physical
			r.verifyVDD(bad.hash, bad.signer, bad.err)
			if r.virtual() || r.physical() || r.driverErr == nil {
				t.Fatalf("MttVDD with failed verification was selectable on %d", tech)
			}
			if _, err := approvedVirtualRoute([]displayRoute{r}, approval); err == nil {
				t.Fatalf("unverified catalog accepted for %d", tech)
			}
		}
		vdd := physical
		vdd.verifyVDD(strings.ToUpper(pinnedVDDCatalog), "test signer", nil)
		if !vdd.virtual() || vdd.physical() || !wantsVirtual(displayAuto, []displayRoute{vdd}) || wantsVirtual(displayAuto, []displayRoute{physical, vdd}) {
			t.Fatalf("bad display policy for signed VDD on %d", tech)
		}
		if _, err := approvedVirtualRoute([]displayRoute{vdd}, approval); err != nil {
			t.Fatal(err)
		}
		if _, err := approvedVirtualRoute([]displayRoute{vdd, physical}, approval); err == nil {
			t.Fatal("allowed physical mirror")
		}
	}
}

func TestDisplayModeABI(t *testing.T) {
	if unsafe.Sizeof(displaySource{}) != 20 || unsafe.Sizeof(displayTarget{}) != 48 || unsafe.Sizeof(displayPath{}) != 72 || unsafe.Sizeof(displayMode{}) != 64 || unsafe.Offsetof(displayMode{}.union) != 16 {
		t.Fatal("layout is incompatible with QueryDisplayConfig")
	}
}

func displayModeFixture() (displayPath, []displayMode, captureOutput) {
	path := displayPath{
		source: displaySource{adapter: [2]uint32{11, 0}, id: 47, mode: 1},
		target: displayTarget{adapter: [2]uint32{12, 0}, id: 93, mode: 0, technology: 17, numerator: 165, denominator: 1, scan: 1, available: 1},
		flags:  1,
	}
	const size = 1440<<32 | 2560
	modes := []displayMode{
		{kind: 2, id: path.target.id, adapter: path.target.adapter, union: [6]uint64{2: 1001<<32 | 165000, 3: size, 5: 1 << 32}},
		{kind: 1, id: path.source.id, adapter: path.source.adapter, union: [6]uint64{0: size}},
	}
	output := captureOutput{DisplayOutput: transfer.DisplayOutput{Index: 3, Width: 2560, Height: 1440}, source: "DISPLAY1", luid: [2]uint32{0x101, 0xdeadbeef}}
	return path, modes, output
}

func TestActiveVirtualSignal(t *testing.T) {
	p := transfer.VideoProfile{Height: 1440, FPS: 165}
	path, modes, output := displayModeFixture()
	d := displayConfigRoute(path, modes)
	if err := d.checkVirtualOutput(p, output); err != nil || math.Abs(d.activeHz-165000.0/1001) > 1e-8 {
		t.Fatalf("valid mode with distinct source, target and render adapters: %+v %v", d, err)
	}
	for name, modify := range map[string]func(*displayPath, []displayMode, *captureOutput){
		"wrong source adapter": func(_ *displayPath, m []displayMode, _ *captureOutput) { m[1].adapter[0]++ },
		"wrong target adapter": func(_ *displayPath, m []displayMode, _ *captureOutput) { m[0].adapter[0]++ },
		"wrong target ID":      func(_ *displayPath, m []displayMode, _ *captureOutput) { m[0].id++ },
		"wrong source ID":      func(_ *displayPath, m []displayMode, _ *captureOutput) { m[1].id++ },
		"wrong kind":           func(_ *displayPath, m []displayMode, _ *captureOutput) { m[0].kind = 1 },
		"out of range":         func(path *displayPath, _ []displayMode, _ *captureOutput) { path.source.mode = 30 },
		"missing source":       func(path *displayPath, _ []displayMode, _ *captureOutput) { path.source.mode = ^uint32(0) },
		"missing target":       func(path *displayPath, _ []displayMode, _ *captureOutput) { path.target.mode = ^uint32(0) },
		"zero signal rate":     func(_ *displayPath, m []displayMode, _ *captureOutput) { m[0].union[2] = 0 },
		"no signal size":       func(_ *displayPath, m []displayMode, _ *captureOutput) { m[0].union[3] = 0 },
		"60 Hz desktop":        func(path *displayPath, _ []displayMode, _ *captureOutput) { path.target.numerator = 60 },
		"60 Hz signal":         func(_ *displayPath, m []displayMode, _ *captureOutput) { m[0].union[2] = 1<<32 | 60 },
		"interlaced":           func(_ *displayPath, m []displayMode, _ *captureOutput) { m[0].union[5] = 2 << 32 },
		"full HD scan":         func(_ *displayPath, m []displayMode, _ *captureOutput) { m[0].union[3] = 1080<<32 | 1920 },
		"4K desktop":           func(_ *displayPath, m []displayMode, _ *captureOutput) { m[1].union[0] = 2160<<32 | 3840 },
		"different DXGI":       func(_ *displayPath, _ []displayMode, out *captureOutput) { out.Width = 3840 },
	} {
		t.Run(name, func(t *testing.T) {
			path, modes, out := displayModeFixture()
			modify(&path, modes, &out)
			d := displayConfigRoute(path, modes)
			if err := d.checkVirtualOutput(p, out); err == nil {
				t.Fatalf("accepted inconsistent signal %+v", d)
			}
		})
	}
	path.source.mode, path.target.mode = ^uint32(0), ^uint32(0)
	path.target.numerator, path.target.denominator = 60000, 1001
	if err := displayConfigRoute(path, nil).checkVirtualOutput(transfer.VideoProfile{Height: 1080, FPS: 60}, output); err != nil {
		t.Fatalf("legacy 59.94 Hz path: %v", err)
	}
}

func TestDXGIOutputRoute(t *testing.T) {
	_, _, out := displayModeFixture()
	fast := displayRoute{source: "display1", sourceLUID: out.luid, technology: 5, activeHz: 165}
	slow := fast
	slow.activeHz = 60
	if hz, err := out.refreshRate([]displayRoute{fast, slow}, false); err != nil || hz != 60 {
		t.Fatalf("mirror %v %v", hz, err)
	}
	slow.activeHz = 0
	if hz, err := out.refreshRate([]displayRoute{slow, fast}, false); err != nil || hz != 0 {
		t.Fatalf("unknown mirror %v %v", hz, err)
	}
	slow.sourceLUID[0]++
	if _, err := out.refreshRate([]displayRoute{slow}, false); err == nil {
		t.Fatal("different physical adapter accepted")
	}
	fast.verifyVDD(pinnedVDDCatalog, "test signer", nil)
	if fast.verifiedHz() != 0 {
		t.Fatal("advertised a high virtual refresh rate without a verified signal")
	}
	fast.width, fast.height = out.Width, out.Height
	fast.signalWidth, fast.signalHeight, fast.signalHz = out.Width, out.Height, 165
	if _, err := out.refreshRate([]displayRoute{fast}, false); err == nil {
		t.Fatal("signed VDD accessible using saved physical DXGI index")
	}
	if hz, err := out.refreshRate([]displayRoute{fast}, true); err != nil || hz != 165 {
		t.Fatalf("missing virtual refresh %v %v", hz, err)
	}
}

func TestCaptureAdapterIdentity(t *testing.T) {
	_, _, out := displayModeFixture()
	metrics := captureMetrics{tail: io.Discard}
	for _, s := range []string{"LL DXGI deadbeef00000101 10de:2206\r\nLL NVE", "NC DEADBEEF00000101 10de:2206\n"} {
		_, _ = metrics.Write([]byte(s))
		if err := out.checkAdapter(metrics.dxgi, metrics.nvenc); err != nil {
			t.Fatal(err)
		}
	}
	other := "deadbeef00000102 10de:2206"
	if metrics.dxgi == "" || metrics.nvenc == "" || out.checkAdapter(other, metrics.nvenc) == nil || out.checkAdapter(metrics.dxgi, other) == nil {
		t.Fatal("failed to distinguish GPUs with identical PCI IDs")
	}
	if err := out.checkAdapter("", ""); err != nil {
		t.Fatalf("legacy helper rejected %v", err)
	}
}
