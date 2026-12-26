package transfer

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNoCopyPairing(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	left, e := OpenDevice(a)
	if e != nil {
		t.Fatal(e)
	}
	right, e := OpenDevice(b)
	if e != nil {
		t.Fatal(e)
	}
	dest := t.TempDir()
	got := make(chan PairRequest, 1)
	rx := right.Receiver(func(q PairRequest) { got <- q })
	life, stop := context.WithCancel(t.Context())
	defer stop()
	inv, done, e := startListener(life, "127.0.0.1:0", dest, 0, nil, rx)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { stop(); <-done }()
	if _, e := left.Check(t.Context(), inv.Endpoint); e == nil {
		t.Fatal("unpaired receiver accepted check")
	}
	if _, e := left.Pair(WithExpectedPeer(t.Context(), left.Pin), inv.Endpoint); e == nil || len(got) != 0 {
		t.Fatal("pairing hint did not bind TLS before POST")
	}
	pending, e := left.Pair(WithExpectedPeer(t.Context(), right.Pin), inv.Endpoint)
	if e != nil {
		t.Fatal(e)
	}
	q := <-got
	if q.Comparison != pending.Comparison || q.Pin != left.Pin || pending.Pin != right.Pin || pending.Already() {
		t.Fatal("pair fingerprint mismatch")
	}
	// A new connection with the correct certificate cannot send until the receiver commits.
	httpClient := connection(Invite{Endpoint: inv.Endpoint, Pin: right.Pin}, left, nil)
	req, _ := http.NewRequestWithContext(t.Context(), "GET", "https://"+inv.Endpoint+"/v2/pair", nil)
	res, e := httpClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	res.Body.Close()
	httpClient.CloseIdleConnections()
	if res.StatusCode != 202 {
		t.Fatal("remote approved without consent", res.StatusCode)
	}
	if e := rx.Approve(q.ID); e != nil {
		t.Fatal(e)
	}
	timeout, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if e := pending.Confirm(timeout); e != nil {
		t.Fatal(e)
	}
	leftReloaded, e := OpenDevice(a)
	if e != nil || leftReloaded.Pin != left.Pin {
		t.Fatal("identity did not survive restart", e)
	}
	if _, e := leftReloaded.Check(timeout, inv.Endpoint); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "проверка.txt")
	if e := os.WriteFile(path, []byte("trusted exchange"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := leftReloaded.Send(timeout, inv.Endpoint, []string{path}, nil); e != nil {
		t.Fatal(e)
	}
	expect(t, dest, "проверка.txt", []byte("trusted exchange"))
	if e := right.Forget(q.Endpoint); e != nil {
		t.Fatal(e)
	}
	if _, e := leftReloaded.Check(timeout, inv.Endpoint); e == nil {
		t.Fatal("revoked client accepted")
	}
}
