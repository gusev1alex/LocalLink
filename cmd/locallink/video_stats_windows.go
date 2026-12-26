package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Maximum busy engine per group for this helper PID, sampled every second.
// Never use system load or a zero in place of a missing process counter.
// https://learn.microsoft.com/windows/win32/api/pdh/nf-pdh-pdhgetformattedcounterarrayw
type engineUsage struct {
	sum   float64
	count int
}

func (u *engineUsage) record(v float64) {
	if v >= 0 {
		u.sum += v
		u.count++
	}
}
func (u engineUsage) String() string {
	if u.count == 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f%% (%d)", u.sum/float64(u.count), u.count)
}
func startEngineStats(pid int) func() string {
	stop := make(chan struct{})
	result := make(chan string, 1)
	go func() {
		var encode, filter engineUsage
		defer func() { result <- fmt.Sprintf("Video Encode %s · Video Processing %s", encode, filter) }()
		path, err := localC(filepath.Join(os.Getenv("SystemRoot"), "System32", "pdh.dll"))
		if err != nil {
			return
		}
		pdh := syscall.NewLazyDLL(path)
		open, closeQuery := pdh.NewProc("PdhOpenQueryW"), pdh.NewProc("PdhCloseQuery")
		add, collect, array := pdh.NewProc("PdhAddEnglishCounterW"), pdh.NewProc("PdhCollectQueryData"), pdh.NewProc("PdhGetFormattedCounterArrayW")
		for _, proc := range []*syscall.LazyProc{open, closeQuery, add, collect, array} {
			if proc.Find() != nil {
				return
			}
		}
		var query, counter uintptr
		if code, _, _ := open.Call(0, 0, uintptr(unsafe.Pointer(&query))); code != 0 {
			return
		}
		defer closeQuery.Call(query)
		name, _ := syscall.UTF16PtrFromString(`\GPU Engine(*)\Utilization Percentage`)
		if code, _, _ := add.Call(query, uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&counter))); code != 0 {
			return
		}
		prefix := fmt.Sprintf("pid_%d_", pid)
		collect.Call(query)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
			}
			if code, _, _ := collect.Call(query); code != 0 {
				continue
			}
			var size, n uint32
			const asDouble = 0x200
			if code, _, _ := array.Call(counter, asDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), 0); uint32(code) != 0x800007d2 || size == 0 || size > 16<<20 {
				continue
			}
			buf := make([]byte, size)
			base := unsafe.Pointer(&buf[0])
			if code, _, _ := array.Call(counter, asDouble, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), uintptr(base)); code != 0 {
				continue
			}
			type item struct {
				name   uintptr
				status uint32
				_      uint32
				value  float64
			}
			if uintptr(n) > uintptr(len(buf))/unsafe.Sizeof(item{}) {
				continue
			}
			peakEncode, peakFilter := -1., -1.
			for _, v := range unsafe.Slice((*item)(base), n) {
				offset := v.name - uintptr(base)
				if offset >= uintptr(len(buf)) || offset%2 != 0 || v.status > 1 || math.IsNaN(v.value) || v.value > 100 {
					continue
				}
				label := strings.ToLower(syscall.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Add(base, offset)), min(512, (uintptr(len(buf))-offset)/2))))
				if !strings.HasPrefix(label, prefix) {
					continue
				}
				if strings.Contains(label, "_engtype_videoencode") {
					peakEncode = max(peakEncode, v.value)
				}
				if strings.Contains(label, "_engtype_videoprocessing") {
					peakFilter = max(peakFilter, v.value)
				}
			}
			runtime.KeepAlive(buf)
			encode.record(peakEncode)
			filter.record(peakFilter)
		}
	}()
	return func() string {
		close(stop)
		select {
		case s := <-result:
			return s
		case <-time.After(150 * time.Millisecond):
			return "—"
		}
	}
}
