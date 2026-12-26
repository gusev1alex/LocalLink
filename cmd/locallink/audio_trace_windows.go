package main

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"locallink/internal/transfer"
)

var (
	audioKernel    = syscall.NewLazyDLL("kernel32.dll")
	audioCounter   = audioKernel.NewProc("QueryPerformanceCounter")
	audioFrequency = audioKernel.NewProc("QueryPerformanceFrequency")
)

type audioTraceLog struct {
	trace     *transfer.Trace
	link      uint64
	pending   []byte
	tail      io.Writer
	frequency int64
}

func audioHelperLog(ctx context.Context, command *exec.Cmd, tail io.Writer) io.Writer {
	trace := transfer.TraceFrom(ctx)
	if trace == nil {
		return tail
	}
	var frequency int64
	ok, _, _ := audioFrequency.Call(uintptr(unsafe.Pointer(&frequency)))
	if ok == 0 || frequency <= 0 {
		return tail
	}
	command.Env = append(command.Environ(), "LOCALLINK_WASAPI_TRACE=1")
	return &audioTraceLog{trace: trace, link: transfer.TraceStreamLink(ctx), tail: tail, frequency: frequency}
}

func (l *audioTraceLog) Write(p []byte) (int, error) {
	l.pending = append(l.pending, p...)
	for {
		end := bytes.IndexByte(l.pending, '\n')
		if end < 0 {
			break
		}
		line := l.pending[:end+1]
		if !l.record(string(line)) {
			_, _ = l.tail.Write(line)
		}
		l.pending = l.pending[end+1:]
	}
	if len(l.pending) > 1024 {
		_, _ = l.tail.Write(l.pending)
		l.pending = nil
	}
	return len(p), nil
}

func (l *audioTraceLog) record(line string) bool {
	if !strings.HasPrefix(line, "LLA ") {
		return false
	}
	fields := strings.Fields(line)
	if len(fields) != 6 {
		return true
	}
	event := "wasapi_loopback_acquired"
	switch fields[1] {
	case "loopback":
	case "mic":
		event = "wasapi_mic_released"
	default:
		return true
	}
	var values [4]int64
	for i := range values {
		n, err := strconv.ParseInt(fields[i+2], 10, 64)
		if err != nil || n < 0 {
			return true
		}
		values[i] = n
	}
	var ticks int64
	ok, _, _ := audioCounter.Call(uintptr(unsafe.Pointer(&ticks)))
	now := ticks/l.frequency*1e9 + ticks%l.frequency*1e9/l.frequency
	delay := now - values[0]
	if ok != 0 && delay >= 0 && delay < int64(10*time.Second) {
		l.trace.RecordDelayed(l.link, event, uint64(values[1]), values[2], values[3], delay, time.Duration(delay))
	}
	return true
}
