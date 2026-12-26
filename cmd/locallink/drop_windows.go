package main

import (
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// The registered target accepts CF_HDROP only. QueryGetData on hover reads no
// names. GetData is deferred until the drop, then uses the existing queue.
type dropObject struct {
	table   *[7]uintptr
	refs    atomic.Int32
	allowed bool
	start   time.Time
}

var target dropObject
var table [7]uintptr
var oleDrop = syscall.NewLazyDLL("ole32.dll")

type fileFormat struct {
	format                uint16
	device                uintptr
	aspect, index, medium uint32
}
type medium struct {
	tymed         uint32
	data, release uintptr
}

func ptrFromWord(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }
func dropQuery(self, iid, out uintptr) uintptr {
	if iid == 0 || out == 0 {
		return 0x80004003
	}
	id := *(*[16]byte)(ptrFromWord(iid))
	value := (*uintptr)(ptrFromWord(out))
	*value = 0
	if id != [16]byte{8: 0xc0, 15: 0x46} && id != [16]byte{0: 0x22, 1: 1, 8: 0xc0, 15: 0x46} {
		return 0x80004002
	}
	*value = self
	target.refs.Add(1)
	return 0
}
func dropEnter(self, object, keys, point, effect uintptr) uintptr {
	target.allowed = false
	target.start = time.Now()
	if object != 0 && w.page == pageFiles && !shell.advanced && !confirming && w.tx == nil {
		fmt := fileFormat{format: 15, aspect: 1, index: 0xffffffff, medium: 1}
		vt := *(**[6]uintptr)(ptrFromWord(object))
		result, _, _ := syscall.SyscallN(vt[5], object, uintptr(unsafe.Pointer(&fmt)))
		target.allowed = int32(result) == 0
	}
	return dropMove(self, keys, point, effect)
}
func dropMove(self, keys, point, effect uintptr) uintptr {
	if effect == 0 {
		return 0x80004003
	}
	e := (*uint32)(ptrFromWord(effect))
	if !target.allowed || confirming || *e&1 == 0 {
		*e = 0
		return 0
	}
	*e = 1
	phase := min(5, int(time.Since(target.start)/time.Millisecond/135))
	angle := [...]int{0, -7, 7, -4, 4, 0}[phase]
	if !shell.dragging || shell.angle != angle {
		shell.dragging = true
		shell.angle = angle
		redrawFront()
	}
	return 0
}
func dropLeave(self uintptr) uintptr {
	target.allowed = false
	shell.dragging = false
	shell.angle = 0
	redrawFront()
	return 0
}
func dropFiles(self, object, keys, point, effect uintptr) uintptr {
	defer dropLeave(self)
	if effect == 0 {
		return 0x80004003
	}
	e := (*uint32)(ptrFromWord(effect))
	copyAllowed := *e&1 != 0
	*e = 0
	if object == 0 || !target.allowed || !copyAllowed || confirming || w.tx != nil || w.page != pageFiles || shell.advanced {
		return 0
	}
	fmt := fileFormat{format: 15, aspect: 1, index: 0xffffffff, medium: 1}
	var m medium
	vt := *(**[6]uintptr)(ptrFromWord(object))
	result, _, _ := syscall.SyscallN(vt[3], object, uintptr(unsafe.Pointer(&fmt)), uintptr(unsafe.Pointer(&m)))
	if int32(result) != 0 {
		return 0
	}
	defer oleDrop.NewProc("ReleaseStgMedium").Call(uintptr(unsafe.Pointer(&m)))
	if m.tymed == 1 && m.data != 0 {
		before := len(w.selected)
		queueDrop(m.data)
		if len(w.selected) > before {
			*e = 1
		}
	}
	return 0
}
func startDrop() {
	table = [7]uintptr{syscall.NewCallback(dropQuery), syscall.NewCallback(func(self uintptr) uintptr { return uintptr(target.refs.Add(1)) }), syscall.NewCallback(func(self uintptr) uintptr { return uintptr(target.refs.Add(-1)) }), syscall.NewCallback(dropEnter), syscall.NewCallback(dropMove), syscall.NewCallback(dropLeave), syscall.NewCallback(dropFiles)}
	target.table = &table
	target.refs.Store(1)
	r, _, _ := oleDrop.NewProc("RegisterDragDrop").Call(w.hwnd, uintptr(unsafe.Pointer(&target)))
	if int32(r) != 0 {
		shell32.NewProc("DragAcceptFiles").Call(w.hwnd, 1)
	}
	runtime.KeepAlive(&target)
}
func endDrop() { oleDrop.NewProc("RevokeDragDrop").Call(w.hwnd) }
