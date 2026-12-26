package transfer

import (
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTraceOptInAndExport(t *testing.T) {
	dir := t.TempDir()
	if export := os.Getenv("LOCALLINK_TRACE_FIXTURE_DIR"); export != "" {
		dir = export
	}
	d := &Device{dir: dir}
	id := strings.Repeat("a", 32)
	if tr := d.trace(id, "host"); tr != nil {
		tr.Close()
		t.Fatal("host accepted a missing opt-in")
	}
	marker := filepath.Join(dir, "diagnostics-session")
	if e := os.WriteFile(marker, []byte(id+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	host, client := d.trace(id, "host"), d.trace(id, "mac-video")
	if host == nil || client == nil {
		t.Fatal("could not create trace")
	}
	// Two access units with a delimiter split across reads.
	first := []byte{0, 0, 1, 9, 16, 0, 0, 1, 5, 7, 0}
	second := []byte{0, 1, 9, 16, 0, 0, 1, 1, 7}
	tx, rx := traceAUD{}, traceAUD{}
	tx.feed(append(append([]byte{}, first...), second...), host, "video_tx_au")
	rx.feed(first, client, "video_rx_au")
	rx.feed(second, client, "video_rx_au")
	now := client.elapsed()
	client.clockSample(host.epoch, host.elapsed(), max(0, now-200000), now)
	if tx.seq != 2 || rx.seq != 2 || tx.previous != rx.previous || tx.previous != 10 {
		t.Fatalf("AUD ordinals or byte positions differ: %+v %+v", tx, rx)
	}
	host.Close()
	client.Close()
	paths, _ := filepath.Glob(filepath.Join(dir, "diagnostics", "*.gz"))
	if len(paths) != 2 {
		t.Fatalf("files %v", paths)
	}
	for _, p := range paths {
		f, e := os.Open(p)
		if e != nil {
			t.Fatal(e)
		}
		z, e := gzip.NewReader(f)
		if e != nil {
			f.Close()
			t.Fatal(e)
		}
		b, e := io.ReadAll(z)
		z.Close()
		f.Close()
		if e != nil || !strings.Contains(string(b), "log_dropped_total") {
			t.Fatalf("incomplete trace: %v", e)
		}
	}
}
