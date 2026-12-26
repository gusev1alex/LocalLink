package transfer

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func openFilePipe(t *testing.T, host, peer *Device, dest string) (Invite, *http.Client, func()) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 45*time.Second)
	rx := host.Receiver(nil)
	rx.ConfigureFiles(nil, true, nil)
	rx.LimitHostFiles()
	inv, stopped, c := settingsTLSListener(t, ctx, "files", dest, rx, peer)
	closePipe := sync.OnceFunc(func() { c.CloseIdleConnections(); stop(); <-stopped })
	t.Cleanup(closePipe)
	return inv, c, closePipe
}

func TestVerifiedFileRoundTripAfterRestart(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	const addr = "127.0.0.1:43134"
	if err := peer.remember(addr, host.Pin); err != nil {
		t.Fatal(err)
	}
	const mib = 64
	const cut = 13 << 20
	payload := bytes.Repeat([]byte{0x91, 0x04, 0xa0, 0x3f}, mib<<18)
	sum := fingerprint(payload)
	if err := host.SetFileQuota(addr, peer.Pin, mib); err != nil {
		t.Fatal(err)
	}
	src, dst, back := t.TempDir(), t.TempDir(), t.TempDir()
	folder := filepath.Join(src, "Музыка 世")
	large := put(t, folder, "игра.bin", payload)
	_ = put(t, folder, "零.txt", nil)
	if err := os.MkdirAll(filepath.Join(folder, "пусто", "子"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := peer.SavePending(host.Pin, []string{folder}); err != nil {
		t.Fatal(err)
	}
	tree, err := collect(t.Context(), []string{folder})
	if err != nil || len(tree) != 3 {
		t.Fatalf("tree: %v %v", tree, err)
	}
	inv, client, stop := openFilePipe(t, host, peer, dst)
	batch, err := stableBatch(inv, tree)
	if err != nil {
		t.Fatal(err)
	}
	unrouted := inv
	unrouted.Endpoint = "127.0.0.2:43134"
	afterDHCP, err := stableBatch(unrouted, []source{tree[1], tree[0], tree[2]})
	if err != nil || afterDHCP != batch {
		t.Fatalf("manifest lost after address/order change: %s %s %v", batch, afterDHCP, err)
	}
	const name = "Музыка 世/игра.bin"
	request, err := http.NewRequestWithContext(t.Context(), "POST", "https://"+inv.Endpoint+"/v3/resume", bytes.NewReader(payload[:cut]))
	if err != nil {
		t.Fatal(err)
	}
	request.ContentLength = int64(len(payload))
	resumeHeaders(request, inv, batch, name, sum, int64(len(payload)))
	request.Header.Set("X-LocalLink-Offset", "0")
	if res, err := client.Do(request); err == nil {
		res.Body.Close()
		if res.StatusCode < 400 {
			t.Fatal("short payload accepted")
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		ledger, err := host.readQuotaLedger(peer.Pin)
		if err == nil && ledger.Charged == cut && len(ledger.Pending) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("partial ledger %+v %v", ledger, err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	out := filepath.Join(dst, "LocalLink-"+batch, name)
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("interrupted payload published")
	}
	stop()
	host, err = OpenDevice(host.dir)
	if err != nil {
		t.Fatal(err)
	}
	peer, err = OpenDevice(peer.dir)
	if err != nil {
		t.Fatal(err)
	}
	inv, client, stop = openFilePipe(t, host, peer, dst)
	var resumeLine string
	start := time.Now()
	restored := peer.PendingPaths(host.Pin)
	if len(restored) != 1 || restored[0] != folder || len(peer.PendingPaths(peer.Pin)) > 0 {
		t.Fatal("queue restored for wrong peer")
	}
	if err = peer.sendPaired(t.Context(), client, inv, restored, func(s string) {
		if strings.HasPrefix(s, "Продолжаю ") {
			resumeLine = s
		}
	}, nil, nil); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	if !strings.Contains(resumeLine, strconv.Itoa(cut)) {
		t.Fatalf("wrong offset %q", resumeLine)
	}
	verify := func(file string) {
		data, e := os.ReadFile(file)
		if e != nil || fingerprint(data) != sum {
			t.Fatalf("bad digest %s %v", file, e)
		}
	}
	verify(out)
	expect(t, dst, "Музыка 世/零.txt", nil)
	if info, err := os.Stat(filepath.Join(dst, "LocalLink-"+batch, "Музыка 世", "пусто", "子")); err != nil || !info.IsDir() {
		t.Fatalf("directory: %v %v", info, err)
	}
	t.Logf("TLS net.Pipe restart: resumed=%d remaining=%d elapsed=%v SHA256=%s", cut, len(payload)-cut, elapsed, sum)
	ledger, err := host.readQuotaLedger(peer.Pin)
	if err != nil || ledger.Charged != int64(len(payload)) {
		t.Fatalf("double accounting: %+v %v", ledger, err)
	}
	// Re-acknowledging the same batch uses a verified HEAD with no debit.
	if err := send(t.Context(), client, inv, []string{folder}, nil); err != nil {
		t.Fatal(err)
	}
	extra := put(t, src, "ещё.bin", []byte{7})
	if err := send(t.Context(), client, inv, []string{extra}, nil); err == nil || !strings.Contains(err.Error(), "квот") {
		t.Fatalf("quota ignored: %v", err)
	}
	for _, route := range []string{"/v1/file", "/v3/resume"} {
		req, _ := http.NewRequestWithContext(t.Context(), "POST", "https://"+inv.Endpoint+route, strings.NewReader("q"))
		resumeHeaders(req, inv, batch, "лишний.txt", fingerprint([]byte("q")), 1)
		req.Header.Set("X-LocalLink-Offset", "0")
		res, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
		if res.StatusCode != 507 {
			t.Fatalf("quota bypass %s: %d", route, res.StatusCode)
		}
	}
	if err := host.SetFileQuota(addr, peer.Pin, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := send(t.Context(), client, inv, []string{folder}, nil); err == nil {
		t.Fatal("overwritten output")
	}
	if current, _ := os.ReadFile(out); string(current) != "existing" {
		t.Fatal("name conflict altered destination")
	}
	stop()
	other, otherClient, _ := openFilePipe(t, peer, host, back)
	start = time.Now()
	if err := host.sendPaired(t.Context(), otherClient, other, []string{large}, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	elapsed = time.Since(start)
	expect(t, back, "игра.bin", payload)
	t.Logf("TLS net.Pipe reverse: bytes=%d elapsed=%v SHA256=%s", len(payload), elapsed, sum)
	for _, pair := range [][2]*Device{{peer, host}, {host, peer}} {
		reopened, err := OpenDevice(pair[0].dir)
		if err != nil {
			t.Fatal(err)
		}
		records, err := reopened.FileHistory(pair[1].Pin)
		if err != nil || len(records) != 3 {
			t.Fatalf("history: %v %v", records, err)
		}
		directions := map[string]bool{}
		for _, v := range records {
			if v.Size > 0 && v.Hash != sum {
				t.Fatalf("receipt %+v", v)
			}
			if filepath.IsAbs(v.Name) || v.At <= 0 {
				t.Fatal("unexpected history field")
			}
			directions[v.Direction] = true
		}
		if !directions["send"] || !directions["receive"] {
			t.Fatal("missing history direction")
		}
	}
}

func TestQuotaIsolationAndInterruptedReservation(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	const addr = "127.0.0.1"
	if err := host.SetFileQuota(addr, peer.Pin, 1); err != nil {
		t.Fatal(err)
	}
	for _, amount := range []int64{-1, MaxQuotaMiB + 1} {
		if err := host.SetFileQuota(addr, peer.Pin, amount); err == nil {
			t.Fatal("bad quota saved")
		}
	}
	if err := host.SetFileQuota(addr, host.Pin, 1); err == nil {
		t.Fatal("stale quota selection saved")
	}
	if err := host.SetSendFiles(addr, peer.Pin, false); err != nil {
		t.Fatal(err)
	}
	if d := host.Devices()[0]; d.SendFiles || !d.ReceiveFiles || d.QuotaMiB != 1 {
		t.Fatalf("settings: %+v", d)
	}
	if err := host.SendFiles(t.Context(), addr, nil, nil, nil, nil); !errors.Is(err, errSendRevoked) {
		t.Fatalf("send allowed: %v", err)
	}
	accept := func(d, p *Device, key string, n, off int64) (func(int64), bool) {
		req := settingsRequest(p, "POST", "/v3/resume", "")
		req.ContentLength = n
		return d.reserveUpload(httptest.NewRecorder(), req, key, off, nil)
	}
	// Simulate an interrupted process by abandoning its finish callback.
	if _, ok := accept(host, peer, "one", 1<<20, 0); !ok {
		t.Fatal("initial debit refused")
	}
	if _, ok := accept(host, peer, "two", 1, 0); ok {
		t.Fatal("concurrent quota bypass")
	}
	reopened, err := OpenDevice(host.dir)
	if err != nil {
		t.Fatal(err)
	}
	finish, ok := accept(reopened, peer, "one", 1<<19, 1<<19)
	if !ok {
		t.Fatal("partial charged twice after crash")
	}
	finish(1 << 19)
	another, err := OpenDevice(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = host.remember("127.0.0.2:43134", another.Pin); err != nil {
		t.Fatal(err)
	}
	if err = host.SetFileQuota("127.0.0.2", another.Pin, 1); err != nil {
		t.Fatal(err)
	}
	finish, ok = accept(host, another, "isolated", 1<<20, 0)
	if !ok {
		t.Fatal("peer inherited quota")
	}
	finish(1)
	if err = host.writeSetting(peer.Pin, "usage", quotaLedger{Day: "2020-01-01", Charged: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	finish, ok = accept(host, peer, "today", 1<<20, 0)
	if !ok {
		t.Fatal("daily reset failed")
	}
	finish(1)
	if _, err := host.FileHistory("../outside"); err == nil {
		t.Fatal("history path traversal")
	}
}

func TestFileTLSAndHardLinkProtection(t *testing.T) {
	now := time.Now()
	for _, stamp := range []time.Time{now.Add(-time.Hour), now.Add(time.Hour)} {
		cs := tls.ConnectionState{PeerCertificates: []*x509.Certificate{{NotBefore: stamp, NotAfter: stamp.Add(time.Minute)}}}
		if !errors.Is(validPeerCertificate(cs), ErrMediaDenied) {
			t.Fatal("bad validity accepted")
		}
	}
	host, peer := pairedSettingsDevice(t)
	base := t.TempDir()
	root, err := os.OpenRoot(base)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = root.Mkdir(partialDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	const batch = "0123456789abcdef0123"
	req := settingsRequest(peer, "POST", "/v3/resume", "-extra")
	resumeHeaders(req, Invite{}, batch, "test", fingerprint([]byte("original-extra")), 14)
	req.Header.Set("X-LocalLink-Offset", "8")
	m, err := readResumeMeta(req)
	if err != nil {
		t.Fatal(err)
	}
	orig := put(t, base, "original", []byte("original"))
	if err = root.Link("original", m.part); err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	rx := newResumeReceiver(root, host.Receiver(nil).allowed, nil, nil, nil)
	rx.serve(res, req)
	if res.Code != 409 {
		t.Fatalf("hardlinked staging: %d", res.Code)
	}
	if b, _ := os.ReadFile(orig); string(b) != "original" {
		t.Fatal("hardlink modified")
	}
	for _, name := range []string{"../bad", "aux.txt", "CONOUT$", "one\u202etwo", "C:evil", "a/../b", "x:y"} {
		if safeRelative(name) {
			t.Fatalf("invalid path accepted %q", name)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(base, "link")); err == nil {
		if _, err = collect(t.Context(), []string{filepath.Join(base, "link")}); err == nil {
			t.Fatal("symbolic source accepted")
		}
	}
	inv, c, _ := openFilePipe(t, host, peer, base)
	unpaired := client(inv)
	unpaired.Transport.(*http.Transport).DialContext = c.Transport.(*http.Transport).DialContext
	defer unpaired.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	q, _ := http.NewRequestWithContext(ctx, "GET", "https://"+inv.Endpoint+"/v2/pair", http.NoBody)
	if resp, e := unpaired.Do(q); e == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		t.Fatal("paired listener accepted anonymous TLS")
	}
}

type loseFileAck struct {
	http.RoundTripper
	posts int
}

func (l *loseFileAck) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := l.RoundTripper.RoundTrip(req)
	if err == nil && req.Method == http.MethodPost && req.URL.Path == "/v3/resume" {
		l.posts++
		if l.posts == 1 && resp.StatusCode == 200 {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			return nil, io.ErrUnexpectedEOF
		}
	}
	return resp, err
}

func TestAutomaticRetryLostReceiptAndLiveSendRevocation(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	const addr = "127.0.0.1"
	if err := peer.remember(addr+":43134", host.Pin); err != nil {
		t.Fatal(err)
	}
	if err := host.SetFileQuota(addr, peer.Pin, 4); err != nil {
		t.Fatal(err)
	}
	if err := peer.SetFileSettings(addr, host.Pin, FileSettings{SendKiB: 1024}); err != nil {
		t.Fatal(err)
	}
	dest, src := t.TempDir(), t.TempDir()
	inv, c, _ := openFilePipe(t, host, peer, dest)
	lose := &loseFileAck{RoundTripper: c.Transport}
	c.Transport = lose
	defer lose.RoundTripper.(*http.Transport).CloseIdleConnections()
	data := bytes.Repeat([]byte{27}, 256<<10)
	small := put(t, src, "неповтор.bin", data)
	var speed int64
	if err := peer.sendPaired(t.Context(), c, inv, []string{small}, nil, nil, func(p FileProgress) {
		if p.BytesPerSecond > 0 {
			speed = p.BytesPerSecond
		}
	}); err != nil {
		t.Fatal(err)
	}
	if speed <= 0 || lose.posts != 1 {
		t.Fatalf("speed=%d uploads=%d", speed, lose.posts)
	}
	ledger, err := host.readQuotaLedger(peer.Pin)
	if err != nil || ledger.Charged != int64(len(data)) {
		t.Fatalf("lost ack affected quota: %+v %v", ledger, err)
	}
	expect(t, dest, "неповтор.bin", data)
	t.Logf("lost receipt recovery: uploads=%d bytes/sec=%d cap=1048576", lose.posts, speed)
	large := put(t, src, "отзыв.bin", bytes.Repeat([]byte{42}, 2<<20))
	ready := make(chan struct{})
	var once sync.Once
	done := make(chan error, 1)
	go func() {
		done <- peer.sendPaired(t.Context(), c, inv, []string{large}, nil, nil, func(p FileProgress) {
			if p.Phase == "copy" && p.Bytes > 0 {
				once.Do(func() { close(ready) })
			}
		})
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("send ended before revocation: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("upload did not start")
	}
	if err := peer.SetSendFiles(addr, host.Pin, false); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, errSendRevoked) {
			t.Fatalf("wrong revocation: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("send did not stop")
	}
	if found, _ := filepath.Glob(filepath.Join(dest, "LocalLink-*", "отзыв.bin")); len(found) != 0 {
		t.Fatal("revoked file published")
	}
}

func TestNewPairingOverMutualTLS(t *testing.T) {
	host, err := OpenDevice(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	peer, err := OpenDevice(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan PairRequest, 1)
	rx := host.Receiver(func(q PairRequest) { requests <- q })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	inv, stop, c := settingsTLSListener(t, ctx, "files", t.TempDir(), rx, peer)
	defer func() { cancel(); <-stop }()
	if _, err := check(ctx, c, inv); err == nil {
		t.Fatal("unknown cert had file access")
	}
	res, err := c.Post("https://"+inv.Endpoint+"/v2/pair", "application/octet-stream", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 202 {
		t.Fatalf("pair request: %d", res.StatusCode)
	}
	req := <-requests
	if req.Pin != peer.Pin || req.Comparison != compare(host.Pin, peer.Pin) {
		t.Fatal("incorrect pairing code")
	}
	if err := rx.Approve(req.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := check(ctx, c, inv); err != nil {
		t.Fatal(err)
	}
}

func TestSlowReceiverConfirmationWait(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	if err := host.SetFileSettings("127.0.0.1", peer.Pin, FileSettings{ReceiveKiB: 1}); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	inv, c, _ := openFilePipe(t, host, peer, dest)
	// The last reader chunk takes 250 ms. A short header timeout should
	// still apply to HEAD, but allow the limited POST time to finish.
	c.Transport.(*http.Transport).ResponseHeaderTimeout = 150 * time.Millisecond
	data := bytes.Repeat([]byte{27}, 1024)
	file := put(t, t.TempDir(), "slow.bin", data)
	attempts := 0
	if err := send(t.Context(), c, inv, []string{file}, func(line string) {
		if strings.HasPrefix(line, "Повтор ") {
			attempts++
		}
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 {
		t.Fatal("intentional receive pacing was mistaken for a network drop")
	}
	expect(t, dest, "slow.bin", data)
}
