package transfer

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// LOCALLINK_LARGE_FILE=1 go test -count=1 -v ./internal/transfer -run '^TestGiBFileRoundTrip$'
// Uses three 1 GiB temporary files. Both transports are pinned TLS over net.Pipe.
// No listening sockets, discovery, configuration outside TempDir or user files.
func TestGiBFileRoundTrip(t *testing.T) {
	if os.Getenv("LOCALLINK_LARGE_FILE") != "1" {
		t.Skip("set LOCALLINK_LARGE_FILE=1 to run the 1 GiB round trip")
	}
	host, peer := pairedSettingsDevice(t)
	if err := peer.remember("127.0.0.1:43134", host.Pin); err != nil {
		t.Fatal(err)
	}
	const size = int64(1 << 30)
	name := "Синтетика 一 GiB.bin"
	input := filepath.Join(t.TempDir(), name)
	src, err := os.OpenFile(input, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	// A fixed seed makes SHA-256 reproducible without retaining data in memory.
	n, copyErr := io.CopyN(io.MultiWriter(src, h), rand.New(rand.NewSource(43134)), size)
	closeErr := src.Close()
	if copyErr != nil || closeErr != nil || n != size {
		t.Fatalf("fixture bytes=%d: %v %v", n, copyErr, closeErr)
	}
	want := hex.EncodeToString(h.Sum(nil))
	for i, pair := range [][2]*Device{{peer, host}, {host, peer}} {
		tx, rx := pair[0], pair[1]
		if err := rx.SetFileQuota("127.0.0.1", tx.Pin, 1024); err != nil {
			t.Fatal(err)
		}
		dest := t.TempDir()
		inv, c, stop := openFilePipe(t, rx, tx, dest)
		start := time.Now()
		var first, last sync.Once
		err = tx.sendPaired(t.Context(), c, inv, []string{input}, nil, nil, func(p FileProgress) {
			if p.Phase == "copy" && p.Bytes > 0 && p.Bytes < size {
				first.Do(func() { t.Logf("COPY_START %d %d", i+1, time.Now().UnixNano()) })
			}
			if p.Phase == "copy" && p.Bytes == size {
				last.Do(func() { t.Logf("COPY_END %d %d", i+1, time.Now().UnixNano()) })
			}
		})
		elapsed := time.Since(start)
		stop()
		if err != nil {
			t.Fatal(err)
		}
		paths, err := filepath.Glob(filepath.Join(dest, "LocalLink-*", name))
		if err != nil || len(paths) != 1 {
			t.Fatalf("unexpected output %v %v", paths, err)
		}
		input = paths[0]
		f, err := os.Open(input)
		if err != nil {
			t.Fatal(err)
		}
		h.Reset()
		n, copyErr = io.Copy(h, f)
		closeErr = f.Close()
		got := hex.EncodeToString(h.Sum(nil))
		if copyErr != nil || closeErr != nil || n != size || got != want {
			t.Fatalf("leg=%d bytes=%d SHA-256=%s expected=%s: %v %v", i+1, n, got, want, copyErr, closeErr)
		}
		ledger, err := rx.readQuotaLedger(tx.Pin)
		if err != nil || ledger.Charged != size || len(ledger.Pending) != 0 {
			t.Fatalf("quota %+v: %v", ledger, err)
		}
		for _, d := range [][2]*Device{{tx, rx}, {rx, tx}} {
			recs, err := d[0].FileHistory(d[1].Pin)
			if err != nil || len(recs) == 0 || recs[0].Size != n || recs[0].Hash != want {
				t.Fatalf("receipt %+v %v", recs, err)
			}
		}
		t.Logf("TLS net.Pipe leg=%d bytes=%d transfer=%v MiB/s=%.2f SHA256=%s", i+1, n, elapsed, float64(n>>20)/elapsed.Seconds(), got)
	}
}
