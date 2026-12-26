package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"locallink/internal/transfer"
)

var headlessPreference atomic.Pointer[displayPreference]
var setupAPI = sync.OnceValue(func() *syscall.LazyDLL {
	var dir [260]uint16
	n, _, _ := kernel32.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&dir[0])), uintptr(len(dir)))
	if n == 0 || n >= uintptr(len(dir)) {
		return nil
	}
	return syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(dir[:n]), "setupapi.dll"))
})

func displayPolicy() displayPreference {
	if p := headlessPreference.Load(); p != nil {
		return *p
	}
	return displayConfigured
}

func setDisplayPolicy(pref displayPreference) { headlessPreference.Store(&pref) }

func displayPolicyText(pref displayPreference) string {
	switch pref {
	case displayVirtual:
		return "Дисплей · одобренный виртуальный"
	case displayAuto:
		return "Дисплей · виртуальный при отсутствии физического"
	default:
		return "Дисплей · сохранённый физический выход DXGI"
	}
}

func readVirtualApproval() (virtualDisplayApproval, error) {
	var approval virtualDisplayApproval
	profile, err := cProfilePath()
	if err != nil {
		return approval, err
	}
	path, err := localC(filepath.Join(filepath.Dir(profile), "verified-virtual-display.json"))
	if err != nil {
		return approval, err
	}
	file, err := os.Open(path)
	if err != nil {
		return approval, errors.New("Нужно локальное одобрение подписанного драйвера и выхода. Проверь verified-virtual-display.json в настройках LocalLink.")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil || len(data) > 4096 || json.Unmarshal(data, &approval) != nil || !approval.valid() {
		return approval, errors.New("Некорректное локальное одобрение виртуального дисплея. Проверь три SHA-256 в verified-virtual-display.json.")
	}
	return approval, nil
}

type displayDeviceHeader struct {
	kind, size uint32
	adapter    [2]uint32
	id         uint32
}

func activeDisplayRoutes() ([]displayRoute, error) {
	paths, modes, err := queryDisplayPaths()
	if err != nil {
		return nil, err
	}
	query := user32.NewProc("DisplayConfigGetDeviceInfo")
	routes := make([]displayRoute, 0, len(paths))
	for _, path := range paths {
		if path.flags&1 == 0 {
			continue
		}
		source := struct {
			header displayDeviceHeader
			name   [32]uint16
		}{}
		source.header = displayDeviceHeader{1, uint32(unsafe.Sizeof(source)), path.source.adapter, path.source.id}
		route := displayConfigRoute(path, modes)
		if ret, _, _ := query.Call(uintptr(unsafe.Pointer(&source))); ret == 0 {
			route.source = syscall.UTF16ToString(source.name[:])
		}
		if path.target.available != 0 {
			adapter, monitor := wakeVDDNames(wakeEndpoint{path.target.adapter, path.target.id})
			route.adapter, route.adapterHash, route.monitorHash = adapter, displayPathHash(adapter), displayPathHash(monitor)
		}
		if route.ambiguousConnector() && !strings.HasPrefix(strings.ToUpper(route.adapter), `\\?\PCI#`) {
			// A real HDMI GPU or USB dock is not a virtual display. The
			// root-enumerated MttVDD cannot be a PCI device. The
			// original INF name only filters candidates. Trust requires
			// SetupVerifyInfFile and the exact installed catalog below.
			inf, e := driverStoreINF(route.adapter)
			if e != nil {
				route.driverErr = fmt.Errorf("Windows не определил драйвер выхода %s: %w", route.source, e)
			} else if strings.EqualFold(filepath.Base(inf), "MttVDD.inf") {
				route.verifyVDD(driverCatalogForINF(inf))
			}
		}
		routes = append(routes, route)
	}
	return routes, nil
}

func displayPathHash(path string) string {
	if path == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.ToUpper(path)))
	return hex.EncodeToString(sum[:])
}

func driverStoreINF(adapter string) (string, error) {
	var err error
	dll := setupAPI()
	if dll == nil {
		return "", errors.New("SetupAPI недоступен")
	}
	create := dll.NewProc("SetupDiCreateDeviceInfoList")
	if err = create.Find(); err != nil {
		return "", err
	}
	set, _, callErr := create.Call(0, 0)
	if set == ^uintptr(0) {
		return "", callErr
	}
	defer dll.NewProc("SetupDiDestroyDeviceInfoList").Call(set)
	type deviceInfo struct {
		size  uint32
		class syscall.GUID
		id    uint32
		data  uintptr
	}
	var iface, device deviceInfo // SP_DEVICE_INTERFACE_DATA and SP_DEVINFO_DATA
	iface.size, device.size = uint32(unsafe.Sizeof(iface)), uint32(unsafe.Sizeof(device))
	path, err := syscall.UTF16PtrFromString(adapter)
	if err != nil || adapter == "" {
		return "", errors.New("неизвестный адаптер виртуального дисплея")
	}
	result, _, callErr := dll.NewProc("SetupDiOpenDeviceInterfaceW").Call(set, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&iface)))
	if result == 0 {
		return "", callErr
	}
	// The documented size-only call still returns SP_DEVINFO_DATA.
	var needed uint32
	_, _, callErr = dll.NewProc("SetupDiGetDeviceInterfaceDetailW").Call(set, uintptr(unsafe.Pointer(&iface)),
		0, 0, uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&device)))
	if callErr != syscall.ERROR_INSUFFICIENT_BUFFER {
		return "", callErr
	}
	infKey := struct {
		format syscall.GUID
		id     uint32
	}{syscall.GUID{Data1: 0xa8b865dd, Data2: 0x2e3d, Data3: 0x4094, Data4: [8]byte{0xad, 0x97, 0xe5, 0x93, 0xa7, 0x0c, 0x75, 0xd6}}, 5}
	var inf, store [260]uint16
	var kind, size uint32
	result, _, callErr = dll.NewProc("SetupDiGetDevicePropertyW").Call(set, uintptr(unsafe.Pointer(&device)),
		uintptr(unsafe.Pointer(&infKey)), uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&inf[0])), unsafe.Sizeof(inf),
		uintptr(unsafe.Pointer(&size)), 0)
	if result == 0 {
		return "", callErr
	}
	if kind != 0x12 || inf[0] == 0 { // DEVPROP_TYPE_STRING
		return "", errors.New("Windows не сообщил INF установленного адаптера")
	}
	result, _, callErr = dll.NewProc("SetupGetInfDriverStoreLocationW").Call(uintptr(unsafe.Pointer(&inf[0])), 0, 0,
		uintptr(unsafe.Pointer(&store[0])), uintptr(len(store)), 0)
	if result == 0 {
		return "", callErr
	}
	return localC(syscall.UTF16ToString(store[:]))
}

func driverCatalog(adapter string) (hash, signer string, err error) {
	inf, err := driverStoreINF(adapter)
	if err != nil {
		return "", "", err
	}
	return driverCatalogForINF(inf)
}

func driverCatalogForINF(inf string) (hash, signer string, err error) {
	if strings.EqualFold(filepath.Base(inf), "MttVDD.inf") {
		signer, err := verifyPinnedVDD(inf, true)
		if err != nil {
			return "", "", err
		}
		return pinnedVDDCatalog, signer, nil
	}
	catalog, signer, err := setupINFSigner(inf, false)
	if err != nil {
		return "", "", err
	}
	f, err := os.Open(catalog)
	if err != nil {
		return "", "", errors.New("подписанный каталог драйвера недоступен для чтения")
	}
	defer f.Close()
	const maxCatalogSize = 32 << 20
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(f, maxCatalogSize+1))
	if err != nil || n == 0 || n > maxCatalogSize {
		return "", "", errors.New("не удалось прочитать подписанный каталог драйвера")
	}
	return hex.EncodeToString(digest.Sum(nil)), signer, nil
}

func resolveCaptureOutput(ctx context.Context, p transfer.VideoProfile, pref displayPreference) (captureOutput, *displayRoute, error) {
	return resolveSessionOutput(ctx, p, pref, false)
}

func resolveSessionOutput(ctx context.Context, p transfer.VideoProfile, pref displayPreference, live bool) (captureOutput, *displayRoute, error) {
	// Only the watch request may wake a previously approved VDD. Pin that
	// choice while enumerating, even if a monitor reconnects mid-request.
	var waking, resumed bool
	var binding virtualDisplayApproval
	var wakeErr error
	wait := time.NewTimer(7 * time.Second)
	defer wait.Stop()
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	for {
		routes, err := activeDisplayRoutes()
		if err != nil {
			return captureOutput{}, nil, fmt.Errorf("Топология дисплеев Windows недоступна: %w", err)
		}
		if p.Output == nil && !binding.valid() {
			if preferred := preferredPrimary(); preferred != "" {
				if d, ok := selectedDisplayRoute(routes, preferred); ok && d.physical() {
					output, e := configuredSource(d, routes)
					return output, nil, e
				}
				// A disconnected physical preference reserves the approved VDD.
				// A preferred VDD is also reactivated by its signed binding.
				pref = displayVirtual
			}
		}
		if pref == displayConfigured || (pref == displayAuto && (p.Output != nil || !wantsVirtual(pref, routes))) {
			index := int(dxgiOutput.Load())
			if p.Output != nil {
				index = *p.Output
			}
			output, physicalErr := resolveConfiguredOutput(index, routes)
			if pref == displayConfigured || p.Output != nil {
				return output, nil, physicalErr
			}
			if physicalErr == nil {
				physicalErr = checkPhysicalMode(p, output.DisplayOutput, output.RefreshHz)
			}
			// In Auto, prefer the physical display only when it can deliver
			// this profile. Use the approved VDD for 1080p on a 1280x1024 panel.
			if physicalErr == nil {
				return output, nil, nil
			}
			if approval, e := readVirtualApproval(); e != nil || !same165Binding(approval, approval) {
				return output, nil, physicalErr
			}
		}
		approval, err := readVirtualApproval()
		if err != nil {
			return captureOutput{}, nil, err
		}
		pref = displayVirtual
		if binding.valid() && binding != approval {
			return captureOutput{}, nil, errors.New("За время подключения изменилась привязка дисплея.")
		}
		binding = approval
		route, err := approvedVirtualRoute(routes, approval)
		if live && p.Output == nil && !waking && errors.Is(err, errVirtualMissing) && same165Binding(approval, approval) {
			wakeErr = wakeApprovedVDD(ctx, approval)
			if wakeErr == nil {
				waking = true
				continue
			}
			if !errors.Is(wakeErr, errVirtualMissing) {
				return captureOutput{}, nil, wakeErr
			}
		}
		if err == nil && live && !resumed && p.Output == nil && p.Height == 1440 && p.FPS == 165 &&
			(route.width != 2560 || route.height != 1440 || route.verifiedHz() < 164.4) && wasApproved165(approval) {
			if _, err = validateVirtualOutput(route, transfer.VideoProfile{}); err == nil {
				if e := resumeApproved165(ctx, approval); e != nil {
					return captureOutput{}, nil, e
				}
				resumed = true
				continue
			}
		}
		if err == nil {
			var output captureOutput
			output, err = validateVirtualOutput(route, p)
			if err == nil {
				hash, _, verifyErr := driverCatalog(route.adapter)
				if verifyErr != nil {
					return captureOutput{}, nil, fmt.Errorf("Проверка подписи драйвера виртуального дисплея: %w", verifyErr)
				}
				if !strings.EqualFold(hash, approval.CatalogSHA256) {
					return captureOutput{}, nil, errors.New("Каталог драйвера виртуального дисплея изменился. Требуется повторное локальное одобрение.")
				}
				if err = virtualRouteStillActive(route, p, output); err == nil {
					return output, &route, nil
				}
			}
		}
		if !errors.Is(err, errVirtualMissing) && !errors.Is(err, errVirtualDXGI) {
			return captureOutput{}, nil, err
		}
		select {
		case <-ctx.Done():
			return captureOutput{}, nil, ctx.Err()
		case <-wait.C:
			if wakeErr != nil && errors.Is(err, errVirtualMissing) {
				err = wakeErr
			}
			return captureOutput{}, nil, err
		case <-poll.C:
		}
	}
}

func virtualRouteStillActive(route displayRoute, p transfer.VideoProfile, previous captureOutput) error {
	routes, err := activeDisplayRoutes()
	if err != nil {
		return errors.New("Не удалось повторно проверить топологию виртуального дисплея.")
	}
	live, err := approvedVirtualRoute(routes, virtualDisplayApproval{
		AdapterSHA256: route.adapterHash, MonitorSHA256: route.monitorHash,
	})
	if err != nil {
		return err
	}
	if !strings.EqualFold(live.source, route.source) || live.sourceLUID != route.sourceLUID || live.targetLUID != route.targetLUID {
		return errors.New("Изменился источник или адаптер виртуального дисплея. Подключись снова.")
	}
	output, err := validateVirtualOutput(live, p)
	if err != nil {
		return err
	}
	if output.Index != previous.Index || output.luid != previous.luid || output.Width != previous.Width || output.Height != previous.Height || output.Color != previous.Color {
		return errors.New("Изменился выход DXGI, адаптер захвата или режим виртуального дисплея. Подключись снова.")
	}
	return nil
}

func resolveConfiguredOutput(index int, routes []displayRoute) (captureOutput, error) {
	if len(routes) == 0 {
		return captureOutput{}, errors.New("Нет активного дисплея Windows. Подключи монитор или включи одобренный виртуальный выход в настройках LocalLink.")
	}
	outputs, err := attachedCaptureOutputs()
	if err != nil {
		return captureOutput{}, err
	}
	for _, output := range outputs {
		if output.Index != index || output.source == "" {
			continue
		}
		output.RefreshHz, err = output.refreshRate(routes, false)
		if d, ok := uniqueSource(routes, output.source); ok {
			output.DisplayID = displayID(d)
		}
		return output, err
	}
	return captureOutput{}, fmt.Errorf("Выход DXGI %d недоступен. Проверь сохранённый индекс физического дисплея.", index)
}

func validateVirtualOutput(route displayRoute, p transfer.VideoProfile) (captureOutput, error) {
	outputs, err := attachedCaptureOutputs()
	if err != nil {
		return captureOutput{}, errVirtualDXGI
	}
	for _, output := range outputs {
		if strings.EqualFold(output.source, route.source) {
			if p.Output != nil && *p.Output != output.Index {
				return captureOutput{}, errors.New("Для виртуального дисплея выбери выход «По умолчанию хоста» в профиле Mac.")
			}
			output.RefreshHz, output.Virtual = route.verifiedHz(), true
			output.DisplayID = displayID(route)
			return output, route.checkVirtualOutput(p, output)
		}
	}
	return captureOutput{}, errVirtualDXGI
}

// The fast path binds only the installed catalog in the independently pinned
// x64 archive. Other versions keep the existing explicit approval workflow.
func approveInstalledVirtual() error {
	approval, signer, e := installedVDDBinding()
	if e != nil {
		return e
	}
	if current, e := readVirtualApproval(); e == nil && current == approval {
		logLine("Этот виртуальный выход уже одобрен.")
		return nil
	}
	if !yesNo("Привязать выход к LocalLink и разрешить его включение при подключении?\n\nVirtualDrivers 26.12.3 x64 · " + signer + "\nSHA-256 каталога: " + approval.CatalogSHA256 + "\n\nФизический дисплей останется доступен.") {
		return errors.New("Привязка отменена. Выход захвата оставлен без изменений.")
	}
	return saveVirtualApproval(approval)
}

func saveVirtualApproval(approval virtualDisplayApproval) error {
	if current, err := readVirtualApproval(); err == nil && current == approval {
		return nil
	}
	profile, e := cProfilePath()
	if e != nil {
		return e
	}
	dir := filepath.Dir(profile)
	target, e := localC(filepath.Join(dir, "verified-virtual-display.json"))
	if e != nil {
		return e
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".virtual-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = errors.Join(json.NewEncoder(f).Encode(approval), f.Sync(), f.Close()); e != nil {
		return e
	}
	if e = os.Link(f.Name(), target); e != nil {
		return fmt.Errorf("Старое одобрение не заменено. Проверь verified-virtual-display.json: %w", e)
	}
	logLine("Виртуальный выход проверен. Теперь выбери его или «Авто без монитора».")
	return nil
}

// QDC_ALL_PATHS can identify a connected but inactive monitor without
// touching desktop settings. Each adapter is verified once per enumeration.
func installedVDDBinding() (virtualDisplayApproval, string, error) {
	paths, _, err := queryDisplayPathsWithFlags(1)
	if err != nil {
		return virtualDisplayApproval{}, "", err
	}
	seen := make(map[wakeEndpoint]bool)
	type verified struct{ catalog, signer string }
	checked := make(map[string]verified)
	var approval virtualDisplayApproval
	var signer string
	var trustErr error
	for _, path := range paths {
		id := wakeEndpoint{path.target.adapter, path.target.id}
		if path.target.available == 0 || seen[id] {
			continue
		}
		seen[id] = true
		adapter, monitor := wakeVDDNames(id)
		if monitor == "" || adapter == "" || strings.HasPrefix(strings.ToUpper(adapter), `\\?\PCI#`) {
			continue
		}
		v, ok := checked[adapter]
		if !ok {
			inf, e := driverStoreINF(adapter)
			if e == nil && display165INF.MatchString(inf) {
				v.catalog, v.signer, e = driverCatalogForINF(inf)
				if e != nil {
					trustErr = e
				}
			}
			checked[adapter] = v
		}
		if !strings.EqualFold(v.catalog, pinnedVDDCatalog) || v.signer == "" {
			continue
		}
		if approval.valid() {
			return virtualDisplayApproval{}, "", errors.New("Найдено несколько выходов VDD. Оставь один виртуальный монитор для привязки.")
		}
		approval = virtualDisplayApproval{displayPathHash(adapter), displayPathHash(monitor), v.catalog}
		signer = v.signer
	}
	if !approval.valid() {
		return approval, "", errors.Join(errors.New("Windows не показала доступный выход подписанного VDD 26.12.3 x64. Проверь устройство и его состояние."), trustErr)
	}
	return approval, signer, nil
}

func uniqueSource(routes []displayRoute, source string) (displayRoute, bool) {
	var match displayRoute
	count := 0
	for _, d := range routes {
		if source != "" && strings.EqualFold(d.source, source) {
			match = d
			count++
		}
	}
	return match, count == 1
}

func configuredSource(d displayRoute, routes []displayRoute) (captureOutput, error) {
	outputs, err := attachedCaptureOutputs()
	if err != nil {
		return captureOutput{}, err
	}
	for _, out := range outputs {
		if strings.EqualFold(out.source, d.source) {
			out.DisplayID = displayID(d)
			out.RefreshHz, err = out.refreshRate(routes, false)
			return out, err
		}
	}
	return captureOutput{}, errors.New("Основной физический экран не доступен на адаптере захвата DXGI.")
}
