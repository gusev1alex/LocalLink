package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const vddDeviceINF = `C:\VirtualDisplayDriver\MttVDD.inf`

// SP_DEVINFO_DATA. Reserved is ULONG_PTR, not DWORD.
type vddDeviceData struct {
	size     uint32
	class    syscall.GUID
	instance uint32
	reserved uintptr
}

type vddWindowsSession struct {
	api    *syscall.LazyDLL
	driver *syscall.LazyProc
	set    uintptr
	device vddDeviceData
}

func vddDevicePresent() (bool, error) {
	s := vddWindowsSession{api: setupAPI()}
	ids, err := s.matches()
	return len(ids) != 0, err
}

func vddInstanceID(api *syscall.LazyDLL, set uintptr, d *vddDeviceData) (string, error) {
	var id [200]uint16 // MAX_DEVICE_ID_LEN
	ok, _, err := api.NewProc("SetupDiGetDeviceInstanceIdW").Call(set, uintptr(unsafe.Pointer(d)),
		uintptr(unsafe.Pointer(&id[0])), uintptr(len(id)), 0)
	if ok == 0 {
		return "", fmt.Errorf("SetupDiGetDeviceInstanceIdW: %w", err)
	}
	return syscall.UTF16ToString(id[:]), nil
}

func (s *vddWindowsSession) matches() ([]string, error) {
	if s.api == nil {
		return nil, errors.New("SetupAPI недоступен")
	}
	devs := s.api.NewProc("SetupDiGetClassDevsW")
	if err := devs.Find(); err != nil {
		return nil, err
	}
	// No DIGCF_PRESENT, DIGCF_PROFILE or class/driver filter. Even an
	// unconfigured root node is enough to prevent a duplicate installation.
	const allClasses = 4
	set, _, err := devs.Call(0, 0, 0, allClasses)
	if set == ^uintptr(0) {
		return nil, fmt.Errorf("SetupDiGetClassDevsW: %w", err)
	}
	defer s.api.NewProc("SetupDiDestroyDeviceInfoList").Call(set)

	// DEVPKEY_Device_HardwareIds. Unlike SPDRP_HARDWAREID, the property
	// API distinguishes absent data from invalid data.
	key := struct {
		format syscall.GUID
		pid    uint32
	}{syscall.GUID{Data1: 0xa45c254e, Data2: 0xdf1c, Data3: 0x4efd, Data4: [8]byte{0x80, 0x20, 0x67, 0xd1, 0x46, 0xa8, 0x50, 0xe0}}, 3}
	const (
		noMoreItems = syscall.Errno(259)
		notFound    = syscall.Errno(1168)
		stringList  = 0x2012
	)
	enum := s.api.NewProc("SetupDiEnumDeviceInfo")
	get := s.api.NewProc("SetupDiGetDevicePropertyW")
	var ids []string
	var buf [64*200 + 1]uint16 // At most 64 hardware IDs plus final NUL.
	for index := uintptr(0); ; index++ {
		var d vddDeviceData
		d.size = uint32(unsafe.Sizeof(d))
		ok, _, err := enum.Call(set, index, uintptr(unsafe.Pointer(&d)))
		if ok == 0 {
			if err == noMoreItems {
				return ids, nil
			}
			return nil, fmt.Errorf("SetupDiEnumDeviceInfo: %w", err)
		}
		var kind, bytes uint32
		ok, _, err = get.Call(set, uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&kind)),
			uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&bytes)), 0)
		if ok == 0 {
			if err == notFound {
				continue
			}
			return nil, fmt.Errorf("SetupDiGetDevicePropertyW (HardwareIds): %w", err)
		}
		if kind != stringList || bytes%2 != 0 || bytes > uint32(unsafe.Sizeof(buf)) {
			return nil, errors.New("некорректный формат аппаратных ID в Windows")
		}
		found, err := vddHardwareIDs(buf[:bytes/2])
		if err != nil {
			return nil, err
		}
		if found {
			id, err := vddInstanceID(s.api, set, &d)
			if err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
	}
}

// Hold the directory and all signed inputs against replacement during the
// verification and Windows publisher dialogs. Never follow a reparse point.
func pinVDDInputs() (func(), error) {
	var held []syscall.Handle
	release := func() {
		for _, h := range held {
			syscall.CloseHandle(h)
		}
	}
	dir := filepath.Dir(vddDeviceINF)
	for i, path := range []string{dir, vddDeviceINF, filepath.Join(dir, "MttVDD.cat"), filepath.Join(dir, "MttVDD.dll"), filepath.Join(dir, "vdd_settings.xml")} {
		name, _ := syscall.UTF16PtrFromString(path)
		h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING,
			syscall.FILE_FLAG_OPEN_REPARSE_POINT|syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			release()
			return nil, fmt.Errorf("не удалось защитить %s от замены: %w", path, err)
		}
		held = append(held, h)
		var info syscall.ByHandleFileInformation
		if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
			release()
			return nil, err
		}
		if info.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
			(info.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0) != (i == 0) {
			release()
			return nil, errors.New("пакет VDD содержит ссылку или неожиданный тип файла")
		}
	}
	return release, nil
}

func vddElevated() bool {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer token.Close()
	var elevated, size uint32
	const bytes = uint32(unsafe.Sizeof(elevated))
	if err := syscall.GetTokenInformation(token, syscall.TokenElevation, (*byte)(unsafe.Pointer(&elevated)), bytes, &size); err != nil || size != bytes || elevated == 0 {
		return false
	}
	// Require enabled local Administrators membership on the effective token.
	// The SID may exist as deny-only on the filtered token before UAC.
	admins, err := syscall.StringToSid("S-1-5-32-544")
	if err != nil {
		return false
	}
	check := syscall.NewLazyDLL("advapi32.dll").NewProc("CheckTokenMembership")
	if err := check.Find(); err != nil {
		return false
	}
	var enabled int32
	ok, _, _ := check.Call(0, uintptr(unsafe.Pointer(admins)), uintptr(unsafe.Pointer(&enabled)))
	return ok != 0 && enabled != 0
}

func installVerifiedVDD() (rebootRequired bool, err error) {
	if runtime.GOARCH != "amd64" {
		return false, errors.New("установка VDD доступна только в Windows x64")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !vddElevated() {
		return false, errors.New("для установки VDD подтверди запуск от имени администратора в UAC")
	}

	// Hold a unique kernel object until completion across LocalLink sessions.
	name, _ := syscall.UTF16PtrFromString(`Global\LocalLink-MttVDD-Install`)
	mutex, _, err := kernel32.NewProc("CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(name)))
	if mutex == 0 {
		return false, fmt.Errorf("CreateMutexW: %w", err)
	}
	defer syscall.CloseHandle(syscall.Handle(mutex))
	if err == syscall.ERROR_ALREADY_EXISTS {
		return false, errors.New("установка VDD уже выполняется")
	}

	release, err := pinVDDInputs()
	if err != nil {
		return false, err
	}
	defer release()
	signer, err := verifyStagedVDD(vddDeviceINF)
	if err != nil {
		return false, err
	}
	if !strings.EqualFold(signer, vddPublisher) {
		return false, errors.New("неожиданный издатель пакета VDD")
	}

	api := setupAPI()
	if api == nil {
		return false, errors.New("SetupAPI недоступен")
	}
	newdev := syscall.NewLazyDLL(filepath.Join(filepath.Dir(api.Name), "newdev.dll"))
	s := &vddWindowsSession{api: api, driver: newdev.NewProc("UpdateDriverForPlugAndPlayDevicesW")}
	if err := s.driver.Find(); err != nil {
		return false, err
	}
	defer func() {
		if s.set != 0 && s.set != ^uintptr(0) {
			api.NewProc("SetupDiDestroyDeviceInfoList").Call(s.set)
		}
	}()
	return registerAndInstallVDD(s)
}

func (s *vddWindowsSession) register() error {
	// The package is pinned. Also require the Windows Display setup class.
	display := syscall.GUID{Data1: 0x4d36e968, Data2: 0xe325, Data3: 0x11ce, Data4: [8]byte{0xbf, 0xc1, 0x08, 0x00, 0x2b, 0xe1, 0x03, 0x18}}
	var class syscall.GUID
	var className [32]uint16
	inf, _ := syscall.UTF16PtrFromString(vddDeviceINF)
	ok, _, err := s.api.NewProc("SetupDiGetINFClassW").Call(uintptr(unsafe.Pointer(inf)), uintptr(unsafe.Pointer(&class)),
		uintptr(unsafe.Pointer(&className[0])), uintptr(len(className)), 0)
	if ok == 0 {
		return fmt.Errorf("SetupDiGetINFClassW: %w", err)
	}
	if class != display {
		return errors.New("INF не относится к классу видеоадаптеров Windows")
	}
	s.set, _, err = s.api.NewProc("SetupDiCreateDeviceInfoList").Call(uintptr(unsafe.Pointer(&class)), 0)
	if s.set == ^uintptr(0) {
		return fmt.Errorf("SetupDiCreateDeviceInfoList: %w", err)
	}
	const generateID = 1 // DICD_GENERATE_ID takes the device ID without Root\.
	name, _ := syscall.UTF16PtrFromString("MttVDD")
	s.device.size = uint32(unsafe.Sizeof(s.device))
	ok, _, err = s.api.NewProc("SetupDiCreateDeviceInfoW").Call(s.set, uintptr(unsafe.Pointer(name)),
		uintptr(unsafe.Pointer(&class)), 0, 0, generateID, uintptr(unsafe.Pointer(&s.device)))
	if ok == 0 {
		return fmt.Errorf("SetupDiCreateDeviceInfoW: %w", err)
	}
	hardware, _ := syscall.UTF16FromString(vddDeviceID)
	hardware = append(hardware, 0) // REG_MULTI_SZ needs two NULs.
	const hardwareID = 1           // SPDRP_HARDWAREID
	ok, _, err = s.api.NewProc("SetupDiSetDeviceRegistryPropertyW").Call(s.set, uintptr(unsafe.Pointer(&s.device)),
		hardwareID, uintptr(unsafe.Pointer(&hardware[0])), uintptr(len(hardware)*2))
	if ok == 0 {
		return fmt.Errorf("SetupDiSetDeviceRegistryPropertyW: %w", err)
	}
	return s.callInstaller(0x19) // DIF_REGISTERDEVICE
}

func (s *vddWindowsSession) createdID() (string, error) {
	return vddInstanceID(s.api, s.set, &s.device)
}

func (s *vddWindowsSession) callInstaller(action uintptr) error {
	ok, _, err := s.api.NewProc("SetupDiCallClassInstaller").Call(action, s.set, uintptr(unsafe.Pointer(&s.device)))
	if ok == 0 {
		return fmt.Errorf("SetupDiCallClassInstaller (0x%x): %w", action, err)
	}
	return nil
}

func (s *vddWindowsSession) removeCreated() error {
	return s.callInstaller(0x05) // DIF_REMOVE, same set and element as DIF_REGISTERDEVICE.
}

func (s *vddWindowsSession) restartNeeded() (bool, error) {
	var params struct { // SP_DEVINSTALL_PARAMS_W
		size, flags, flagsEx                           uint32
		parent, handler, context, queue, classReserved uintptr
		reserved                                       uint32
		path                                           [260]uint16
	}
	params.size = uint32(unsafe.Sizeof(params))
	ok, _, err := s.api.NewProc("SetupDiGetDeviceInstallParamsW").Call(s.set, uintptr(unsafe.Pointer(&s.device)), uintptr(unsafe.Pointer(&params)))
	if ok == 0 {
		return false, fmt.Errorf("SetupDiGetDeviceInstallParamsW: %w", err)
	}
	return params.flags&(0x80|0x100) != 0, nil // DI_NEEDRESTART | DI_NEEDREBOOT
}

func (s *vddWindowsSession) update() (bool, error) {
	hardware, _ := syscall.UTF16PtrFromString(vddDeviceID)
	inf, _ := syscall.UTF16PtrFromString(vddDeviceINF)
	var reboot int32 // BOOL
	// Zero flags preserve driver ranking and Windows dialogs. A non-NULL
	// reboot output leaves prompting to the caller. Never initiate a restart.
	ok, _, err := s.driver.Call(0, uintptr(unsafe.Pointer(hardware)), uintptr(unsafe.Pointer(inf)), 0, uintptr(unsafe.Pointer(&reboot)))
	if ok == 0 {
		return reboot != 0, fmt.Errorf("Windows не установила драйвер VDD (UpdateDriverForPlugAndPlayDevicesW): %w", err)
	}
	return reboot != 0, nil
}
