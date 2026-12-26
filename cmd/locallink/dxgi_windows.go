package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"locallink/internal/transfer"
)

const (
	dxgiRelease        = 2
	dxgiQueryInterface = 0
	dxgiEnumAdapters1  = 12
	dxgiEnumOutputs    = 7
	dxgiAdapterGetDesc = 8
	dxgiGetDesc        = 7
	dxgiGetDesc1       = 27
	dxgiNotFound       = 0x887a0002
)

var (
	factoryIID = syscall.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	output6IID = syscall.GUID{Data1: 0x068346e8, Data2: 0xaaec, Data3: 0x4b84, Data4: [8]byte{0xad, 0xd7, 0x13, 0x7f, 0x51, 0x3f, 0x77, 0xa1}}
	dxgiAPI    = sync.OnceValue(func() *syscall.LazyProc {
		var dir [260]uint16
		n, _, _ := kernel32.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&dir[0])), uintptr(len(dir)))
		if n == 0 || n >= uintptr(len(dir)) {
			return nil
		}
		return syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(dir[:n]), "dxgi.dll")).NewProc("CreateDXGIFactory1")
	})
)

type dxgiObject struct {
	table *[29]uintptr
}

func (o *dxgiObject) release() {
	syscall.SyscallN(o.table[dxgiRelease], uintptr(unsafe.Pointer(o)))
}

type dxgiDesc struct {
	name                     [32]uint16
	left, top, right, bottom int32
	attached, rotation       uint32
	monitor                  uintptr
}

type dxgiDesc1 struct {
	dxgiDesc
	bits, colorSpace           uint32
	chromaticitiesAndLuminance [11]float32
}

// DXGI_ADAPTER_DESC, including SIZE_T memory fields before AdapterLuid.
type dxgiAdapterDesc struct {
	description                             [128]uint16
	vendor, device, subsystem, revision     uint32
	videoMemory, systemMemory, sharedMemory uintptr
	luid                                    [2]uint32
}

func attachedCaptureOutputs() ([]captureOutput, error) {
	defer enterPhysicalPixels()()
	create := dxgiAPI()
	if create == nil || create.Find() != nil {
		return nil, errors.New("DXGI недоступен")
	}
	var factory *dxgiObject
	hr, _, _ := create.Call(uintptr(unsafe.Pointer(&factoryIID)), uintptr(unsafe.Pointer(&factory)))
	if uint32(hr) != 0 || factory == nil {
		return nil, fmt.Errorf("CreateDXGIFactory1: %#x", uint32(hr))
	}
	defer factory.release()
	// ddagrab uses D3D11CreateDevice with the default hardware adapter,
	// which Microsoft defines as the first adapter enumerated by DXGI.
	var adapter *dxgiObject
	hr, _, _ = syscall.SyscallN(factory.table[dxgiEnumAdapters1], uintptr(unsafe.Pointer(factory)), 0, uintptr(unsafe.Pointer(&adapter)))
	if uint32(hr) != 0 || adapter == nil {
		return nil, fmt.Errorf("EnumAdapters1: %#x", uint32(hr))
	}
	defer adapter.release()
	var desc dxgiAdapterDesc
	hr, _, _ = syscall.SyscallN(adapter.table[dxgiAdapterGetDesc], uintptr(unsafe.Pointer(adapter)), uintptr(unsafe.Pointer(&desc)))
	if uint32(hr) != 0 {
		return nil, fmt.Errorf("DXGI: не удалось проверить адаптер захвата (%#x)", uint32(hr))
	}

	outputs := make([]captureOutput, 0)
	for index := range transfer.MaxDXGIOutput + 1 {
		var output *dxgiObject
		hr, _, _ = syscall.SyscallN(adapter.table[dxgiEnumOutputs], uintptr(unsafe.Pointer(adapter)), uintptr(index), uintptr(unsafe.Pointer(&output)))
		if uint32(hr) == dxgiNotFound {
			break
		}
		if uint32(hr) != 0 || output == nil {
			return nil, fmt.Errorf("EnumOutputs: %#x", uint32(hr))
		}
		info, attached := dxgiOutputInfo(output, index)
		output.release()
		if attached {
			info.luid, info.vendor = desc.luid, desc.vendor
			info.adapterName = syscall.UTF16ToString(desc.description[:])
			outputs = append(outputs, info)
		}
	}
	return outputs, nil
}

func dxgiOutputInfo(output *dxgiObject, index int) (captureOutput, bool) {
	var base dxgiDesc
	raw := uintptr(unsafe.Pointer(output))
	hr, _, _ := syscall.SyscallN(output.table[dxgiGetDesc], raw, uintptr(unsafe.Pointer(&base)))
	if uint32(hr) != 0 || base.attached == 0 {
		return captureOutput{}, false
	}
	info := captureOutput{
		DisplayOutput: transfer.DisplayOutput{Index: index, Width: int(base.right - base.left), Height: int(base.bottom - base.top), Color: "unknown"},
		source:        syscall.UTF16ToString(base.name[:]),
		monitor:       base.monitor,
	}
	var modern *dxgiObject
	hr, _, _ = syscall.SyscallN(output.table[dxgiQueryInterface], raw, uintptr(unsafe.Pointer(&output6IID)), uintptr(unsafe.Pointer(&modern)))
	if uint32(hr) != 0 || modern == nil {
		return info, true
	}
	defer modern.release()
	var full dxgiDesc1
	hr, _, _ = syscall.SyscallN(modern.table[dxgiGetDesc1], uintptr(unsafe.Pointer(modern)), uintptr(unsafe.Pointer(&full)))
	if uint32(hr) == 0 {
		info.Bits = int(full.bits)
		info.Color = "advanced"
		if full.colorSpace == 0 { // DXGI_COLOR_SPACE_RGB_FULL_G22_NONE_P709
			info.Color = "sdr"
		}
	}
	return info, true
}

func attachedDXGIOutputs(routes []displayRoute) ([]transfer.DisplayOutput, error) {
	outputs, err := attachedCaptureOutputs()
	if err != nil {
		return nil, err
	}
	result := make([]transfer.DisplayOutput, 0, len(outputs))
	for _, output := range outputs {
		for _, route := range routes {
			if output.source != "" && strings.EqualFold(output.source, route.source) && route.virtual() {
				output.Virtual = true
			}
		}
		if route, ok := uniqueSource(routes, output.source); ok {
			output.DisplayID = displayID(route)
			output.Primary = route.positionKnown && route.x == 0 && route.y == 0
			output.Selectable = output.DisplayID != "" && usablePrimaryRoute(route, nil)
		}
		if hz, e := output.refreshRate(routes, output.Virtual); e == nil {
			output.RefreshHz = hz
		}
		result = append(result, output.DisplayOutput)
	}
	return result, nil
}
