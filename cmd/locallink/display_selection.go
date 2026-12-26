package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"

	"locallink/internal/transfer"
)

type displayPreference string

const (
	displayConfigured displayPreference = ""
	displayVirtual    displayPreference = "virtual"
	displayAuto       displayPreference = "auto"
	pinnedVDDCatalog                    = "ee3501e3120210e16cf198b57cac55b23f4ad41a58f597199d99c47d6a5f5ac8"
)

func (p displayPreference) valid() bool {
	return p == displayConfigured || p == displayVirtual || p == displayAuto
}

type virtualDisplayApproval struct {
	AdapterSHA256 string `json:"adapter_sha256"`
	MonitorSHA256 string `json:"monitor_sha256"`
	CatalogSHA256 string `json:"catalog_sha256"`
}

func (a virtualDisplayApproval) valid() bool {
	for _, hash := range []string{a.AdapterSHA256, a.MonitorSHA256, a.CatalogSHA256} {
		raw, err := hex.DecodeString(hash)
		if len(raw) != 32 || err != nil {
			return false
		}
	}
	return true
}

// Win32 DISPLAYCONFIG_PATH_INFO and MODE_INFO. QDC_ONLY_ACTIVE_PATHS
// without virtual-mode awareness uses full 32-bit modeInfoIdx values.
type displaySource struct {
	adapter          [2]uint32
	id, mode, status uint32
}
type displayTarget struct {
	adapter                                         [2]uint32
	id, mode, technology, rotation, scaling         uint32
	numerator, denominator, scan, available, status uint32
}
type displayPath struct {
	source displaySource
	target displayTarget
	flags  uint32
}
type displayMode struct {
	kind, id uint32
	adapter  [2]uint32
	union    [6]uint64
}

type captureOutput struct {
	transfer.DisplayOutput
	source      string
	adapterName string
	monitor     uintptr
	luid        [2]uint32
	vendor      uint32
}

type displayRoute struct {
	source, adapter           string
	adapterHash, monitorHash  string
	activeHz                  float64
	technology                uint32
	sourceLUID, targetLUID    [2]uint32
	width, height             int
	x, y                      int32
	positionKnown             bool
	signalWidth, signalHeight int
	signalHz                  float64
	modeErr, driverErr        error
	signedVDD                 bool
}

func (d displayRoute) physical() bool {
	return !d.virtual() && d.driverErr == nil && (d.technology <= 14 || d.technology == 16 || d.technology == 18 || d.technology == 0x80000000)
}

// MttVDD can advertise HDMI or indirect wired. Neither connector proves
// a virtual monitor. Technology 17 keeps the explicit legacy approval path.
func (d displayRoute) ambiguousConnector() bool { return d.technology == 5 || d.technology == 16 }
func (d displayRoute) virtual() bool {
	return d.technology == 17 || (d.ambiguousConnector() && d.signedVDD)
}

func (d *displayRoute) verifyVDD(hash, signer string, err error) {
	d.signedVDD = err == nil && signer != "" && strings.EqualFold(hash, pinnedVDDCatalog)
	if !d.signedVDD {
		if err == nil {
			err = errors.New("требуется подписанный каталог VDD 26.12.3 x64")
		}
		d.driverErr = fmt.Errorf("Проверка драйвера виртуального дисплея: %w", err)
	}
}

func displayHz(n, denom uint32) float64 {
	if denom != 0 {
		if hz := float64(n) / float64(denom); hz <= 1000 {
			return hz
		}
	}
	return 0
}

// Each mode index belongs to the source/target's own adapter and ID.
// Neither the path ID nor the index is a DXGI EnumOutputs index.
func displayConfigRoute(path displayPath, modes []displayMode) displayRoute {
	s, t := path.source, path.target
	d := displayRoute{technology: t.technology, sourceLUID: s.adapter, targetLUID: t.adapter}
	const invalid = ^uint32(0)
	if s.mode != invalid {
		if s.mode >= uint32(len(modes)) || modes[s.mode].kind != 1 || modes[s.mode].id != s.id || modes[s.mode].adapter != s.adapter {
			d.modeErr = errors.New("Режим источника DisplayConfig не совпадает с адаптером или выходом Windows.")
			return d
		}
		// The Win32 structures use little-endian pairs of UINT32s.
		source := modes[s.mode].union
		size := source[0]
		d.x, d.y, d.positionKnown = int32(source[1]>>32), int32(source[2]), true
		d.width, d.height = int(uint32(size)), int(size>>32)
		if d.width == 0 || d.height == 0 {
			d.modeErr = errors.New("Windows сообщает пустой режим рабочего стола.")
			return d
		}
	}
	hz := displayHz(t.numerator, t.denominator)
	scan := uint32(0)
	if t.mode != invalid {
		if t.mode >= uint32(len(modes)) || modes[t.mode].kind != 2 || modes[t.mode].id != t.id || modes[t.mode].adapter != t.adapter {
			d.modeErr = errors.New("Режим дисплея DisplayConfig не совпадает с адаптером или выходом Windows.")
			return d
		}
		// DISPLAYCONFIG_VIDEO_SIGNAL_INFO: vSyncFreq, activeSize, scanLineOrdering.
		signal := modes[t.mode].union
		d.signalHz = displayHz(uint32(signal[2]), uint32(signal[2]>>32))
		d.signalWidth, d.signalHeight = int(uint32(signal[3])), int(signal[3]>>32)
		if t.rotation == 2 || t.rotation == 4 {
			d.signalWidth, d.signalHeight = d.signalHeight, d.signalWidth
		}
		scan = uint32(signal[5] >> 32)
		if hz > 0 && d.signalHz > 0 && math.Abs(hz-d.signalHz) > 0.6 {
			d.modeErr = fmt.Errorf("Частота пути Windows %.2f Гц расходится с частотой сигнала %.2f Гц. Проверь режим дисплея.", hz, d.signalHz)
			return d
		}
		if d.signalHz > 0 {
			hz = d.signalHz
		}
	}
	if t.scan > 1 || scan > 1 {
		d.modeErr = errors.New("Для захвата выбери режим дисплея с прогрессивной развёрткой.")
		return d
	}
	d.activeHz = hz
	return d
}

func (d displayRoute) checkOutput(out captureOutput) error {
	if d.driverErr != nil {
		return d.driverErr
	}
	if d.modeErr != nil {
		return d.modeErr
	}
	// The IDD's display adapter is distinct from its render adapter.
	// Compare LUIDs directly only for ordinary, directly connected outputs.
	if !d.virtual() && d.technology != 16 && d.sourceLUID != out.luid {
		return fmt.Errorf("Выход DXGI %d и источник Windows принадлежат разным адаптерам.", out.Index)
	}
	if d.width != 0 && (out.Width != d.width || out.Height != d.height) {
		return fmt.Errorf("Размер выхода DXGI %d (%d×%d) расходится с рабочим столом Windows (%d×%d).", out.Index, out.Width, out.Height, d.width, d.height)
	}
	if d.virtual() && (d.signalWidth != 0 || d.signalHeight != 0) && (out.Width != d.signalWidth || out.Height != d.signalHeight) {
		return fmt.Errorf("Рабочий стол DXGI %d×%d расходится с сигналом виртуального дисплея %d×%d.", out.Width, out.Height, d.signalWidth, d.signalHeight)
	}
	return nil
}

func (d displayRoute) checkVirtualOutput(p transfer.VideoProfile, out captureOutput) error {
	if err := d.checkOutput(out); err != nil {
		return err
	}
	if p.FPS > 60 && !d.hasSignalMode() {
		return fmt.Errorf("Windows не подтвердил размер и частоту сигнала виртуального дисплея для %d Гц. Проверь активный режим дисплея.", p.FPS)
	}
	return checkVirtualMode(p, out.DisplayOutput, d.activeHz)
}

func (d displayRoute) hasSignalMode() bool {
	return d.width > 0 && d.signalWidth > 0 && d.signalHeight > 0 && d.signalHz > 0
}

func (d displayRoute) verifiedHz() float64 {
	if d.modeErr != nil || d.driverErr != nil || (d.virtual() && d.activeHz > 60.6 && !d.hasSignalMode()) {
		return 0
	}
	return d.activeHz
}

// A mirrored physical desktop is limited by the slowest target. Do not
// advertise a verified rate if one target is unknown. A VDD must be unique.
func (out captureOutput) refreshRate(routes []displayRoute, virtual bool) (float64, error) {
	matches, hz := 0, float64(0)
	for _, d := range routes {
		if out.source == "" || !strings.EqualFold(out.source, d.source) {
			continue
		}
		if err := d.checkOutput(out); err != nil {
			return 0, err
		}
		if virtual && (matches > 0 || !d.virtual()) {
			return 0, errors.New("Виртуальный выход дублирует другой дисплей.")
		}
		if !virtual && !d.physical() {
			return 0, errors.New("Выход требует локального выбора одобренного виртуального дисплея.")
		}
		if rate := d.verifiedHz(); matches == 0 || rate < hz {
			hz = rate
		}
		matches++
	}
	if matches == 0 {
		return 0, fmt.Errorf("Для выхода DXGI %d не найден активный источник Windows.", out.Index)
	}
	return hz, nil
}

func (out captureOutput) checkAdapter(dxgi, nvenc string) error {
	expected := fmt.Sprintf("%08x%08x", out.luid[1], out.luid[0])
	for _, record := range []struct{ name, data string }{{"DXGI", dxgi}, {"NVENC", nvenc}} {
		// Earlier helpers can omit the adapter diagnostics.
		if record.data == "" {
			continue
		}
		actual, _, _ := strings.Cut(record.data, " ")
		if !strings.EqualFold(actual, expected) {
			return fmt.Errorf("Адаптер %s в FFmpeg не совпадает с адаптером выбранного выхода DXGI %d. Проверь основной GPU в Windows.", record.name, out.Index)
		}
	}
	return nil
}

var (
	errVirtualMissing = errors.New("Одобренный виртуальный дисплей пока не активен. Проверь подписанный драйвер и наличие выхода после входа в Windows.")
	errVirtualDXGI    = errors.New("Виртуальный дисплей активен, но недоступен на основном адаптере DXGI (0). Проверь адаптер отрисовки VDD и поддержку Desktop Duplication.")
)

func wantsVirtual(pref displayPreference, routes []displayRoute) bool {
	if pref == displayAuto {
		for _, route := range routes {
			if route.physical() {
				return false
			}
		}
		return true
	}
	return pref == displayVirtual
}

func approvedVirtualRoute(routes []displayRoute, approval virtualDisplayApproval) (displayRoute, error) {
	var chosen displayRoute
	matches := 0
	for _, r := range routes {
		if r.driverErr != nil && strings.EqualFold(r.adapterHash, approval.AdapterSHA256) {
			return displayRoute{}, r.driverErr
		}
		if r.virtual() && strings.EqualFold(r.adapterHash, approval.AdapterSHA256) &&
			strings.EqualFold(r.monitorHash, approval.MonitorSHA256) {
			chosen, matches = r, matches+1
		}
	}
	if matches == 0 {
		return displayRoute{}, errVirtualMissing
	}
	if matches > 1 {
		return displayRoute{}, errors.New("Найдено несколько совпадений виртуального выхода. Проверь топологию Windows.")
	}
	if chosen.source == "" {
		return displayRoute{}, errVirtualDXGI
	}
	sources := 0
	for _, r := range routes {
		if strings.EqualFold(r.source, chosen.source) {
			sources++
		}
	}
	if sources != 1 {
		return displayRoute{}, errors.New("Виртуальный выход дублирует другой дисплей. Выбери отдельный рабочий стол в Windows.")
	}
	return chosen, nil
}

func checkVirtualMode(p transfer.VideoProfile, output transfer.DisplayOutput, hz float64) error {
	// Accept fractional equivalents such as 59.94 Hz. Keep the requested
	// codec and frame rate on the wire, and require an appropriate source.
	if output.Width < p.Width() || output.Height < p.Height || hz < float64(p.FPS)-0.6 {
		return fmt.Errorf("Виртуальный выход работает в %d×%d, частота %s. Выбери подходящий профиль на Mac или режим дисплея в Windows (для запроса нужно %d×%d %d Гц).",
			output.Width, output.Height, displayRate(hz), p.Width(), p.Height, p.FPS)
	}
	return nil
}

// A physical monitor may report an unknown refresh rate. Allow the ordinary
// profiles in that case, but do not claim a high-refresh measurement.
func checkPhysicalMode(p transfer.VideoProfile, output transfer.DisplayOutput, hz float64) error {
	if output.Width < p.Width() || output.Height < p.Height || (hz > 0 && hz < float64(p.FPS)-0.6) || (hz == 0 && p.FPS > 60) {
		return fmt.Errorf("Выход DXGI %d работает в %d×%d, частота %s. Требуется %d×%d %d Гц.", output.Index, output.Width, output.Height, displayRate(hz), p.Width(), p.Height, p.FPS)
	}
	return nil
}

func displayRate(hz float64) string {
	if hz <= 0 {
		return "неизвестна"
	}
	return fmt.Sprintf("%.2f Гц", hz)
}
