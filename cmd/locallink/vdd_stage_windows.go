package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

const vddDir = `C:\VirtualDisplayDriver`

func checkVDDMachine() error {
	var system [260]uint16
	n, _, _ := kernel32.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&system[0])), uintptr(len(system)))
	if runtime.GOARCH != "amd64" || n == 0 || n >= uintptr(len(system)) || !strings.EqualFold(syscall.UTF16ToString(system[:]), `C:\Windows\System32`) {
		return errors.New("Требуется Windows x64 на C:.")
	}
	key, _ := syscall.UTF16PtrFromString(`SOFTWARE\MikeTheTech\VirtualDisplayDriver`)
	name, _ := syscall.UTF16PtrFromString("VDDPATH")
	var buf [512]uint16
	size := uint32(unsafe.Sizeof(buf))
	ret, _, _ := syscall.NewLazyDLL(`C:\Windows\System32\advapi32.dll`).NewProc("RegGetValueW").Call(0x80000002, uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(name)), 2, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ret != 2 && ret != 0 {
		return fmt.Errorf("Проверка VDDPATH: %w", syscall.Errno(ret))
	}
	if s := syscall.UTF16ToString(buf[:]); ret == 0 && s != "" && !strings.EqualFold(s, vddDir) {
		return errors.New("Обнаружен другой VDDPATH. Текущая установка сохранена.")
	}
	if _, err := localC(vddDir); err != nil {
		return err
	}
	outputs, err := attachedCaptureOutputs()
	if err != nil {
		return err
	}
	for _, out := range outputs {
		if out.vendor == 0x10de && strings.EqualFold(strings.TrimSpace(out.adapterName), vddGPU) {
			return nil
		}
	}
	return errors.New("Подключи физический экран к NVIDIA GeForce RTX 3080 и выбери её основным адаптером. Другие GPU этот мастер не настраивает.")
}

func loadVDDArchive(path string) (map[string][]byte, error) {
	if filepath.Clean(path) != path || !strings.EqualFold(filepath.Base(path), vddZIPName) {
		return nil, errors.New("Укажи неизменённый " + vddZIPName + " в папке приёма LocalLink.")
	}
	if _, err := localC(path); err != nil {
		return nil, err
	}
	f, err := openVDDFile(path, vddZIPSHA)
	if err != nil {
		return nil, fmt.Errorf("Проверь ZIP в папке приёма: %w", err)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, vddMaxBytes+1))
	if err != nil {
		return nil, err
	}
	return readDriverArchive(b)
}

// After a declined PnP dialog, allow a retry only from a byte-for-byte
// identical staging directory. Never merge, erase or replace other files.
func exactVDDStage(files map[string][]byte) error {
	if _, err := localC(vddDir); err != nil {
		return err
	}
	entries, err := os.ReadDir(vddDir)
	if err != nil {
		return err
	}
	mismatch := errors.New("В C:\\VirtualDisplayDriver уже есть другие файлы. Они оставлены без изменений.")
	if len(entries) != len(files) {
		return mismatch
	}
	for name, want := range files {
		path, err := localC(filepath.Join(vddDir, name))
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		b, readErr := io.ReadAll(io.LimitReader(f, int64(len(want)+1)))
		if err = errors.Join(readErr, f.Close()); err != nil {
			return err
		}
		if !bytes.Equal(b, want) {
			return mismatch
		}
	}
	return nil
}

// Use a fresh directory, never write into an existing driver directory. The
// elevated copy inherits Program Files ACLs. MoveFileW won't replace a target.
func prepareVDD(path string, install bool) error {
	if err := checkVDDMachine(); err != nil {
		return err
	}
	files, err := loadVDDArchive(path)
	if err != nil {
		return err
	}
	parent := os.Getenv("LOCALAPPDATA")
	if install {
		parent = `C:\Program Files`
	}
	if _, err = localC(parent); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, "LocalLink-VDD-")
	if err != nil {
		return err
	}
	moved := false
	defer func() {
		if !moved {
			_ = os.RemoveAll(tmp)
		}
	}()
	for name, b := range files {
		f, e := os.OpenFile(filepath.Join(tmp, name), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		_, e = f.Write(b)
		if e = errors.Join(e, f.Sync(), f.Close()); e != nil {
			return e
		}
	}
	signer, err := verifyStagedVDD(filepath.Join(tmp, "MttVDD.inf"))
	if err != nil {
		return err
	}
	if signer != vddPublisher {
		return errors.New("Не подтверждён издатель драйвера.")
	}
	if !install {
		return nil
	}
	if !vddElevated() {
		return errors.New("Отсутствует подтверждение UAC.")
	}
	if exists, e := vddDevicePresent(); e != nil {
		return e
	} else if exists {
		return errors.New("VDD уже установлен. Проверь диспетчер устройств.")
	}
	if !yesNo("Установить VirtualDrivers 26.12.3 x64 для NVIDIA GeForce RTX 3080?\n\nПодпись проверена Windows. Издатель " + signer + ".\nПапка " + vddDir + "\n\nСистема может дополнительно запросить разрешение на установку устройства. Автоматической перезагрузки не будет.") {
		return errors.New("Установка отменена.")
	}
	if _, e := os.Lstat(vddDir); e == nil {
		return exactVDDStage(files)
	} else if !os.IsNotExist(e) {
		return e
	}
	from, _ := syscall.UTF16PtrFromString(tmp)
	to, _ := syscall.UTF16PtrFromString(vddDir)
	if err = syscall.MoveFile(from, to); err != nil {
		return fmt.Errorf("Не удалось создать %s. Существующую папку мастер не заменяет. %w", vddDir, err)
	}
	moved = true
	return nil
}

// This child performs no network, pairing, shell, or input operations. Never
// elevate the listening host and never start a program from the incoming ZIP.
func runElevatedDisplayInstall(path string) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if !vddElevated() {
		showSetup("Windows не подтвердила повышение прав.")
		os.Exit(1)
	}
	if err := prepareVDD(path, true); err != nil {
		showSetup(err.Error())
		os.Exit(1)
	}
	reboot, err := installVerifiedVDD()
	if err != nil {
		msg := "Windows не завершила установку. " + err.Error() + "\n\nПапка " + vddDir + " сохранена для проверки и отката."
		if reboot {
			msg += "\nWindows запросила перезагрузку. Сохрани свою работу."
		}
		showSetup(msg)
		os.Exit(1)
	}
	if reboot {
		os.Exit(2)
	}
}

type displayShellExec struct {
	size, mask                 uint32
	owner                      uintptr
	verb, file, args, workDir  *uint16
	show                       int32
	instance, list, class, key uintptr
	hotkey                     uint32
	icon, process              uintptr
}

func elevateVDD(path string) (syscall.Handle, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	if _, err = localC(exe); err != nil {
		return 0, err
	}
	if !strings.EqualFold(filepath.Base(exe), "LocalLink-Windows-x64.exe") || vddElevated() {
		return 0, errors.New("Запусти LocalLink-Windows-x64.exe без повышения прав.")
	}
	if len(path) > 240 {
		return 0, errors.New("Сократи путь к ZIP на C:.")
	}
	var s displayShellExec
	s.size = uint32(unsafe.Sizeof(s))
	s.mask = 0x40 | 0x100 // SEE_MASK_NOCLOSEPROCESS | SEE_MASK_NOASYNC
	s.owner = w.hwnd
	s.verb, _ = syscall.UTF16PtrFromString("runas")
	s.file, _ = syscall.UTF16PtrFromString(exe)
	s.args, err = syscall.UTF16PtrFromString("--install-display " + syscall.EscapeArg(path))
	if err != nil {
		return 0, err
	}
	s.workDir, _ = syscall.UTF16PtrFromString(`C:\Windows\System32`)
	s.show = 1
	ok, _, callErr := shell32.NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&s)))
	if ok == 0 || s.process == 0 {
		return 0, fmt.Errorf("Windows не запустила мастер UAC: %w", callErr)
	}
	return syscall.Handle(s.process), nil
}

func waitVDD(handle syscall.Handle) error {
	defer syscall.CloseHandle(handle)
	result, err := syscall.WaitForSingleObject(handle, syscall.INFINITE)
	if err != nil {
		return err
	}
	if result != syscall.WAIT_OBJECT_0 {
		return errors.New("Не удалось дождаться мастера установки.")
	}
	var code uint32
	if err = syscall.GetExitCodeProcess(handle, &code); err != nil {
		return err
	}
	switch code {
	case 0:
		return nil
	case 2:
		return errors.New("Windows запросила перезагрузку. Сохрани работу, затем после входа снова нажми «Настроить 1440p165».")
	default:
		return errors.New("Установка VDD не завершена. Проверь сообщение Windows. Физический экран оставь подключённым.")
	}
}
