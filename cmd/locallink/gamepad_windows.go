package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"locallink/internal/transfer"
)

// Public ViGEmBus XUSB protocol v1. Use only a present local bus with a
// Windows-verified driver catalog. No DLL, driver or updater is installed.
// https://github.com/nefarius/ViGEmClient/blob/master/include/ViGEm/km/BusShared.h
var gamepadBusClass = syscall.GUID{Data1: 0x96e42b22, Data2: 0xf5e9, Data3: 0x42f8, Data4: [8]byte{0xb0, 0x43, 0xed, 0x0f, 0x93, 0x2f, 0x01, 0x4f}}

func gamepadBusPath() (string, error) {
	var system [260]uint16
	n, _, _ := kernel32.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&system[0])), uintptr(len(system)))
	if n == 0 || n >= uintptr(len(system)) {
		return "", errors.New("нет системной папки Windows")
	}
	path, err := localC(filepath.Join(syscall.UTF16ToString(system[:n]), "cfgmgr32.dll"))
	if err != nil {
		return "", err
	}
	list := syscall.NewLazyDLL(path).NewProc("CM_Get_Device_Interface_ListW")
	if err = list.Find(); err != nil {
		return "", err
	}
	var buf [8192]uint16
	result, _, _ := list.Call(uintptr(unsafe.Pointer(&gamepadBusClass)), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0)
	if result != 0 || buf[0] == 0 {
		return "", errors.New("нужен ранее установленный подписанный ViGEmBus")
	}
	end := 0
	for end < len(buf) && buf[end] != 0 {
		end++
	}
	if end+1 >= len(buf) || buf[end+1] != 0 {
		return "", errors.New("неоднозначный виртуальный контроллер Windows")
	}
	device := syscall.UTF16ToString(buf[:end])
	if !strings.HasPrefix(device, `\\?\`) || !strings.HasSuffix(strings.ToLower(device), "#{96e42b22-f5e9-42f8-b043-ed0f932f014f}") {
		return "", errors.New("некорректный интерфейс виртуального геймпада")
	}
	hash, signer, err := driverCatalog(device)
	if err != nil || hash == "" || signer == "" {
		return "", errors.New("Windows не подтвердил подпись каталога виртуального геймпада")
	}
	return device, nil
}

type gamepadBus struct {
	file  syscall.Handle
	event syscall.Handle
	slot  uint32
}

// FILE_DEVICE_BUS_EXTENDER, FILE_WRITE_DATA, METHOD_BUFFERED.
const (
	gamepadIO  uint32 = 0x2a<<16 | 2<<14 | 0x801<<2
	padPlug           = gamepadIO
	padUnplug         = gamepadIO + 1<<2
	padVersion        = gamepadIO + 2<<2
	padReady          = gamepadIO + 3<<2
	padUpdate         = gamepadIO + 0x201<<2
)

func (b *gamepadBus) command(code uint32, payload []byte, timeout uint32) error {
	var transferred uint32
	op := &syscall.Overlapped{HEvent: b.event}
	kernel32.NewProc("ResetEvent").Call(uintptr(b.event))
	err := syscall.DeviceIoControl(b.file, code, &payload[0], uint32(len(payload)), nil, 0, &transferred, op)
	if err != syscall.ERROR_IO_PENDING {
		return err
	}
	wait, waitErr := syscall.WaitForSingleObject(b.event, timeout)
	if waitErr != nil || wait != syscall.WAIT_OBJECT_0 {
		_ = syscall.CancelIoEx(b.file, op)
	}
	ok, _, err := kernel32.NewProc("GetOverlappedResult").Call(uintptr(b.file), uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(&transferred)), 1)
	runtime.KeepAlive(payload)
	if ok == 0 {
		return err
	}
	return nil
}

func (b *gamepadBus) attach() error {
	device, err := gamepadBusPath()
	if err != nil {
		return err
	}
	name, err := syscall.UTF16PtrFromString(device)
	if err != nil {
		return err
	}
	file, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OVERLAPPED, 0)
	if err != nil {
		return err
	}
	b.file = file
	handle, _, err := kernel32.NewProc("CreateEventW").Call(0, 1, 0, 0)
	if handle == 0 {
		return err
	}
	b.event = syscall.Handle(handle)
	if err = b.command(padVersion, []byte{8, 0, 0, 0, 1, 0, 0, 0}, 500); err != nil {
		return fmt.Errorf("несовместимая версия ViGEmBus: %w", err)
	}
	for slot := byte(1); slot <= 4; slot++ {
		var plug [16]byte
		plug[0], plug[4] = 16, slot // target type 0 (X360), default VID/PID.
		if err = b.command(padPlug, plug[:], 500); err != nil {
			continue
		}
		b.slot = uint32(slot)
		return b.command(padReady, []byte{8, 0, 0, 0, slot, 0, 0, 0}, 4000)
	}
	return errors.New("нет свободного места для геймпада")
}

func (b *gamepadBus) close() {
	if b.slot != 0 {
		_ = b.write(transfer.Input{})
		_ = b.command(padUnplug, []byte{8, 0, 0, 0, byte(b.slot), 0, 0, 0}, 400)
	}
	if b.event != 0 {
		_ = syscall.CloseHandle(b.event)
	}
	if b.file != 0 {
		_ = syscall.CloseHandle(b.file)
	}
}

func (b *gamepadBus) write(event transfer.Input) error {
	var report [20]byte
	binary.LittleEndian.PutUint32(report[:4], uint32(len(report)))
	binary.LittleEndian.PutUint32(report[4:8], b.slot)
	for i, v := range [...]uint16{event.Key, uint16(event.Wheel), event.X, event.Y, uint16(event.DX), uint16(event.DY)} {
		binary.LittleEndian.PutUint16(report[8+i*2:], v)
	}
	return b.command(padUpdate, report[:], 150)
}

type padEvent struct {
	value    transfer.Input
	received time.Time
}
type virtualGamepad struct {
	queue chan padEvent
	stop  chan struct{}
	done  chan struct{}
}

// Controller enumeration and startup must never stall keyboard or mouse input.
// All lifecycle changes below are serialized by injected.Mutex.
var currentGamepad *virtualGamepad
var gamepadRetry time.Time

func submitGamepad(event transfer.Input) {
	if currentGamepad != nil {
		select {
		case <-currentGamepad.done:
			currentGamepad = nil
			gamepadRetry = time.Now().Add(5 * time.Second)
		default:
		}
	}
	if currentGamepad == nil {
		if time.Now().Before(gamepadRetry) {
			return
		}
		currentGamepad = &virtualGamepad{make(chan padEvent, 8), make(chan struct{}), make(chan struct{})}
		go currentGamepad.run()
	}
	p := currentGamepad
	select {
	case p.queue <- padEvent{event, time.Now()}:
	default:
		// Reports are full state. Discard old reports during bus startup.
		for len(p.queue) > 0 {
			select {
			case <-p.queue:
			default:
			}
		}
		p.queue <- padEvent{event, time.Now()}
	}
}

func releaseGamepad() {
	if currentGamepad != nil {
		close(currentGamepad.stop)
		currentGamepad = nil
	}
}

func (p *virtualGamepad) run() {
	defer close(p.done)
	var bus gamepadBus
	defer bus.close()
	if err := bus.attach(); err != nil {
		ui(func() { logLine("Геймпад: " + err.Error()) })
		return
	}
	ticker := time.NewTicker(120 * time.Millisecond)
	defer ticker.Stop()
	last := time.Now()
	for {
		select {
		case <-p.stop:
			return
		case <-ticker.C:
			if time.Since(last) > time.Second || inputDesktopState() != "interactive" {
				return
			}
		case e := <-p.queue:
			select {
			case <-p.stop:
				return
			default:
			}
			if time.Since(e.received) > 150*time.Millisecond {
				continue
			}
			if inputDesktopState() != "interactive" {
				return
			}
			if err := bus.write(e.value); err != nil {
				ui(func() { logLine("Геймпад: " + err.Error()) })
				return
			}
			last = e.received
		}
	}
}
