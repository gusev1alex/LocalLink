package main

import (
	"encoding/binary"
	"errors"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"locallink/internal/transfer"
)

func key(vk uint16, up bool) winInput {
	v := winInput{kind: 1}
	binary.LittleEndian.PutUint16(v.payload[0:2], vk)
	var flags uint32
	if up {
		flags |= 2
	}
	if vk >= 0x25 && vk <= 0x28 || vk == 0x2e {
		flags |= 1
	}
	binary.LittleEndian.PutUint32(v.payload[4:8], flags)
	return v
}

var sendInputProc = user32.NewProc("SendInput")
var asyncKeyProc = user32.NewProc("GetAsyncKeyState")

func inject(seq ...winInput) uint32 { return injectEvent(transfer.Input{}, seq...) }
func injectEvent(event transfer.Input, seq ...winInput) uint32 {
	if len(seq) == 0 || inputDesktopState() != "interactive" {
		return 0
	}
	fn := sendInputProc
	event.TraceDriver("sendinput_begin", int64(len(seq)), 0)
	n, _, _ := fn.Call(uintptr(len(seq)), uintptr(unsafe.Pointer(&seq[0])), unsafe.Sizeof(seq[0]))
	event.TraceDriver("sendinput_end", int64(n), int64(len(seq)))
	runtime.KeepAlive(seq)
	return uint32(n)
}

var injected = struct {
	sync.Mutex
	target      *captureOutput
	warned      time.Time
	held        map[uint16]bool
	left, right bool
	releasing   bool
}{held: make(map[uint16]bool)}

func deliverInput(e transfer.Input) error {
	if e.Kind == "probe" {
		ui(func() {
			logLine("Управление: тестовая команда получена. Системный ввод не использовался.")
		})
		return nil
	}
	injected.Lock()
	defer injected.Unlock()
	inject := func(seq ...winInput) uint32 { return injectEvent(e, seq...) }
	if e.Kind == "release" {
		releaseGamepad()
		releaseHeldInput()
		return nil
	}
	if primaryConfirmation.Load() {
		return skipTargetEvent(errors.New("подтверди смену дисплея на ПК"))
	}
	if injected.releasing {
		return errors.New("ожидается отпускание предыдущего ввода на Windows")
	}
	switch e.Kind {
	case "gamepad":
		if inputDesktopState() != "interactive" {
			releaseGamepad()
			return errors.New("геймпад требует активной сессии Windows")
		}
		e.TraceDriver("gamepad_submit", 0, 0)
		submitGamepad(e)
		return nil
	case "key-up":
		if injected.held[e.Key] {
			if inject(key(e.Key, true)) == 1 {
				delete(injected.held, e.Key)
			} else {
				releaseHeldInput()
				return errors.New("Windows не принял отпускание клавиши")
			}
		}
		return nil
	case "left-up":
		if injected.left {
			if inject(mouse(0, 0, 4, 0)) == 1 {
				injected.left = false
			} else {
				releaseHeldInput()
				return errors.New("Windows не принял отпускание кнопки")
			}
		}
		return nil
	case "right-up":
		if injected.right {
			if inject(mouse(0, 0, 16, 0)) == 1 {
				injected.right = false
			} else {
				releaseHeldInput()
				return errors.New("Windows не принял отпускание кнопки")
			}
		}
		return nil
	}
	// Releases above must remain possible when a monitor or foreground window
	// disappears. New presses are only valid against the current stream.
	defer enterPhysicalPixels()()
	view, err := currentInputView()
	if err != nil {
		releaseHeldInput()
		return skipTargetEvent(err)
	}
	switch e.Kind {
	case "key", "key-down", "switch-layout":
		if !view.foregroundVisible() {
			releaseHeldInput()
			return skipTargetEvent(errInputFocus)
		}
	}
	getKey := asyncKeyProc
	for _, vk := range []uintptr{0x11, 0x12, 0x5b, 0x5c} {
		state, _, _ := getKey.Call(vk)
		if state&0x8000 != 0 {
			return skipTargetEvent(errors.New("на Windows удерживается клавиша-модификатор"))
		}
	}
	switch e.Kind {
	case "switch-layout":
		if err := requestNextLayout(view); err != nil {
			return skipTargetEvent(err)
		}
		return nil
	case "key-down":
		if injected.held[e.Key] {
			return nil
		}
		if inject(key(e.Key, false)) != 1 {
			return skipTargetEvent(errors.New("Windows не принял клавишу"))
		}
		injected.held[e.Key] = true
		return nil
	case "key":
		tap := []winInput{key(e.Key, false), key(e.Key, true)}
		shift := e.Shift && !injected.held[0x10]
		if shift {
			tap = append([]winInput{key(0x10, false)}, tap...)
			tap = append(tap, key(0x10, true))
		}
		n := inject(tap...)
		if n != uint32(len(tap)) {
			if shift && n > 0 {
				injected.held[0x10] = true
			}
			if (!shift && n == 1) || (shift && n == 2) {
				injected.held[e.Key] = true
			}
			releaseHeldInput()
			return skipTargetEvent(errors.New("Windows не принял нажатие"))
		}
		return nil
	case "move-relative":
		return view.relativeMotion(mouse(int32(e.DX), int32(e.DY), 1, 0), inject)
	}

	seq, point, relative := view.mouseSequence(e)
	if len(seq) == 0 {
		return errors.New("unsupported input")
	}
	if relative {
		if !view.placePointerInView() {
			return skipTargetEvent(errInputCursor)
		}
	} else if !view.canMove(point) {
		return skipTargetEvent(errInputCursor)
	}
	n := inject(seq...)
	if n != uint32(len(seq)) {
		if n == 2 {
			switch e.Kind {
			case "left":
				injected.left = true
			case "right":
				injected.right = true
			}
			releaseHeldInput()
		}
		return skipTargetEvent(errors.New("Windows не принял действие мыши"))
	}
	if e.Kind == "left-down" {
		injected.left = true
	}
	if e.Kind == "right-down" {
		injected.right = true
	}
	return nil
}

// Caller holds injected.Mutex. Keep the ledger until Windows accepts each
// release. A locked/secure desktop is never used for injection.
func releaseHeldInput() {
	if releaseAcceptedInputs() || injected.releasing {
		return
	}
	injected.releasing = true
	go func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for range tick.C {
			injected.Lock()
			done := releaseAcceptedInputs()
			injected.releasing = !done
			injected.Unlock()
			if done {
				return
			}
		}
	}()
}

func releaseAcceptedInputs() bool {
	for vk := range injected.held {
		if inject(key(vk, true)) == 1 {
			delete(injected.held, vk)
		}
	}
	if injected.left && inject(mouse(0, 0, 4, 0)) == 1 {
		injected.left = false
	}
	if injected.right && inject(mouse(0, 0, 16, 0)) == 1 {
		injected.right = false
	}
	return len(injected.held) == 0 && !injected.left && !injected.right
}

// Request, never force, the next existing Windows layout on the focused window.
// No privileged shortcuts, installation of layouts or persistent change.
func requestNextLayout(view inputView) error {
	if state, _ := sessionFacts(); state != "interactive" {
		return errors.New("закрытый рабочий стол Windows")
	}
	var info struct {
		size, flags                                   uint32
		active, focus, capture, menu, moveSize, caret uintptr
		rect                                          [4]int32
	}
	info.size = uint32(unsafe.Sizeof(info))
	ok, _, _ := user32.NewProc("GetGUIThreadInfo").Call(0, uintptr(unsafe.Pointer(&info)))
	if ok == 0 || info.focus == 0 {
		return errors.New("нет активного поля ввода")
	}
	if !view.windowVisible(info.focus) {
		return errInputFocus
	}
	thread, _, _ := user32.NewProc("GetWindowThreadProcessId").Call(info.focus, 0)
	if thread == 0 {
		return errors.New("активное окно недоступно")
	}
	current, _, _ := user32.NewProc("GetKeyboardLayout").Call(thread)
	var layouts [128]uintptr
	n, _, _ := user32.NewProc("GetKeyboardLayoutList").Call(uintptr(len(layouts)), uintptr(unsafe.Pointer(&layouts[0])))
	if n < 2 || n > uintptr(len(layouts)) {
		return errors.New("нужны две установленные раскладки")
	}
	for i, layout := range layouts[:n] {
		if layout != current {
			continue
		}
		next := layouts[(i+1)%int(n)]
		ok, _, _ := postMessage.Call(info.focus, 0x0050, 0x0002, next) // WM_INPUTLANGCHANGEREQUEST
		if ok == 0 {
			return errors.New("Windows отклонил запрос")
		}
		return nil
	}
	return errors.New("неизвестная раскладка окна")
}
