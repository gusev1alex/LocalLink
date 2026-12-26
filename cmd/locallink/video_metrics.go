package main

import (
	"bytes"
	"fmt"
	"io"
	"locallink/internal/transfer"
	"strconv"
	"strings"
)

type stageHistogram struct {
	counts [4001]int
	n      int
}

func (h *stageHistogram) observe(us int) {
	if us < 0 {
		return
	}
	h.counts[min(us/50, len(h.counts)-1)]++
	h.n++
}

func (h *stageHistogram) percentile(percent int) string {
	if h.n == 0 {
		return "—"
	}
	left := (percent*h.n + 99) / 100
	for index, count := range h.counts {
		left -= count
		if left <= 0 {
			if index == len(h.counts)-1 {
				return "≥200"
			}
			return fmt.Sprintf("%.2f", float64(index)/20)
		}
	}
	return "—"
}
func (h *stageHistogram) pair() string {
	return fmt.Sprintf("%s/%s (n=%d)", h.percentile(50), h.percentile(95), h.n)
}

// Read the numeric diagnostics from the bundled helper only. A replacement
// FFmpeg may omit these lines. Never invent zero latency for a missing stage.
type captureMetrics struct {
	trace                   *transfer.Trace
	captureSeq, encodeSeq   uint64
	pending                 []byte
	tail                    io.Writer
	capture, filter, encode stageHistogram
	repeats, format         int
	dxgi, nvenc             string
}

func (m *captureMetrics) Write(p []byte) (int, error) {
	m.pending = append(m.pending, p...)
	for {
		n := bytes.IndexByte(m.pending, '\n')
		if n < 0 {
			break
		}
		line := m.pending[:n+1]
		if !m.process(string(line)) {
			_, _ = m.tail.Write(line)
		}
		m.pending = m.pending[n+1:]
	}
	if len(m.pending) > 4096 {
		_, _ = m.tail.Write(m.pending)
		m.pending = nil
	}
	return len(p), nil
}

func (m *captureMetrics) process(line string) bool {
	fields := strings.Fields(line)
	if len(fields) != 4 || fields[0] != "LL" {
		return false
	}
	if fields[1] == "DXGI" || fields[1] == "NVENC" {
		if len(fields[2]) != 16 || len(fields[3]) != 9 {
			return false
		}
		if _, err := strconv.ParseUint(fields[2], 16, 64); err != nil {
			return false
		}
		if fields[1] == "DXGI" {
			m.dxgi = fields[2] + " " + fields[3]
		} else {
			m.nvenc = fields[2] + " " + fields[3]
		}
		return true
	}
	v, err := strconv.Atoi(fields[2])
	w, err2 := strconv.Atoi(fields[3])
	if err != nil || err2 != nil {
		return false
	}
	switch fields[1] {
	case "capture":
		if m.trace != nil {
			m.captureSeq++
			m.trace.Record("dxgi_frame", m.captureSeq, int64(v), int64(w), 0)
		}
		if v == -1 {
			m.repeats++
		} else {
			m.capture.observe(v)
		}
		m.format = w
	case "stages":
		if m.trace != nil {
			m.encodeSeq++
			m.trace.Record("ffmpeg_frame", m.encodeSeq, int64(v), int64(w), 0)
		}
		m.filter.observe(v)
		m.encode.observe(w)
	default:
		return false
	}
	return true
}
func (m *captureMetrics) summary() string {
	if m.capture.n+m.repeats+m.encode.n == 0 {
		return "FFmpeg не вернул метрики кадров"
	}
	field := func(s string) string {
		if s == "" {
			return "—"
		}
		return s
	}
	return fmt.Sprintf("DXGI %s · формат %d · NVENC %s · повторы %d\r\nмс p50/p95 · захват %s · фильтр %s · кодирование %s", field(m.dxgi), m.format, field(m.nvenc), m.repeats, m.capture.pair(), m.filter.pair(), m.encode.pair())
}
