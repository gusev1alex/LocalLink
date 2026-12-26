package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestCaptureMetrics(t *testing.T) {
	var tail bytes.Buffer
	m := captureMetrics{tail: &tail}
	for _, data := range []string{"LL DXGI 0000000000001234 10de:2206\r\nLL cap", "ture 1240 87\nLL capture -1 87\nLL stages -1 6200\r", "\nFFmpeg problem\nLL stages 52 9000\n"} {
		_, _ = m.Write([]byte(data))
	}
	if tail.String() != "FFmpeg problem\n" || m.capture.n != 1 || m.repeats != 1 || m.filter.n != 1 || m.encode.pair() != "6.20/9.00 (n=2)" || !strings.Contains(m.summary(), "NVENC —") {
		t.Fatal(tail.String(), m.summary())
	}
	m.encode.observe(250000)
	if m.encode.percentile(95) != "≥200" {
		t.Fatal(m.summary())
	}
}
