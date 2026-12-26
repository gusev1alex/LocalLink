package transfer

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUnattendedNeverAcceptsUnpairedAndNeverReopensPairing(t *testing.T) {
	server, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	mac, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	another, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	for ip, pin := range map[string]string{"127.0.0.1:43134": mac.Pin, "127.0.0.2:43134": another.Pin} {
		if e = server.remember(ip, pin); e != nil {
			t.Fatal(e)
		}
	}
	rx := server.Receiver(nil)
	if e = rx.Restrict("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	check := func(d *Device, remoteAddr string) bool {
		req := httptest.NewRequest("GET", "https://127.0.0.1/v2/pair", nil)
		req.RemoteAddr = remoteAddr
		req.TLS.PeerCertificates = append(req.TLS.PeerCertificates, d.cert.Leaf)
		return rx.allowed(req)
	}
	if !check(mac, "127.0.0.1:50000") {
		t.Fatal("trusted peer lost access")
	}
	if check(another, "127.0.0.2:50000") || check(another, "127.0.0.1:50000") {
		t.Fatal("wrong peer acquired access")
	}
	mux := http.NewServeMux()
	rx.addRoutes(mux, "files")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/v2/pair", http.NoBody))
	if w.Code != 404 {
		t.Fatalf("new pairing still exposed: %d", w.Code)
	}
	if e = server.Forget("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	if check(mac, "127.0.0.1:50000") {
		t.Fatal("revocation not respected")
	}
}
func TestStandingControlStillRequiresPermissionAndScreen(t *testing.T) {
	called := 0
	ctl := NewControl(func(i Input) error { called++; return nil })
	if e := ctl.EnableTrusted("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	defer ctl.Stop()
	check := func(kind string) int {
		w := httptest.NewRecorder()
		// Reuse a reader to exercise the exact host protocol without injecting anything.
		req := httptest.NewRequest("POST", "/v2/control", strings.NewReader(`{"kind":"`+kind+`"}`))
		ctl.serve("127.0.0.1:43134", nil, w, req)
		return w.Code
	}
	if n := check("probe"); n != 204 {
		t.Fatal(n)
	}
	if n := check("left"); n != 403 {
		t.Fatalf("blind input allowed: %d", n)
	}
	ctl.Stop()
	if n := check("probe"); n != 403 || called != 1 {
		t.Fatalf("after stop: %d calls %d", n, called)
	}
}
