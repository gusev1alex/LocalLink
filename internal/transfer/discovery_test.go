package transfer

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"locallink/internal/presence"
)

func TestVerifiedRouteUpdateLoopback(t *testing.T) {
	host, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	client, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	receiver := host.Receiver(nil)
	receiver.SetPairingOpen(false)
	receiver.ConfigureFiles(nil, true, nil)
	inv, done, e := startListener(ctx, "127.0.0.1:0", t.TempDir(), 0, nil, receiver)
	if e != nil {
		t.Fatal(e)
	}
	defer func() { cancel(); <-done }()
	_, port, _ := net.SplitHostPort(inv.Endpoint)
	old := "127.0.0.2:" + port
	if e = host.remember("127.0.0.3:43134", client.Pin); e != nil {
		t.Fatal(e)
	}
	if e = client.remember(old, host.Pin); e != nil {
		t.Fatal(e)
	}
	if _, e = client.Locate(ctx, old, host.Pin, "8.8.8.8", false); e == nil {
		t.Fatal("public address")
	}
	if _, e = client.Locate(ctx, old, strings.Repeat("a", 64), "127.0.0.1", false); e == nil {
		t.Fatal("wrong selection")
	}
	if ip, e := client.Locate(ctx, old, host.Pin, "127.0.0.1", false); e != nil || ip != "127.0.0.1" {
		t.Fatal(ip, e)
	}
	client, e = OpenDevice(client.dir)
	if e != nil {
		t.Fatal(e)
	}
	if client.CurrentIP(host.Pin, "") != "127.0.0.1" || host.CurrentIP(client.Pin, "") != "127.0.0.1" {
		t.Fatal("routing hints did not survive")
	}
	if client.presenceKey(host.Pin, "remote-boot", false).String() != host.BootKey(client.Pin) || client.presenceKey(host.Pin, "remote-lan", false) == (presence.Key{}) {
		t.Fatal("missing separate presence keys")
	}
	if _, e = client.Check(ctx, old); e != nil {
		t.Fatal(e)
	}
	if e = host.SetReceiveFiles("127.0.0.3", client.Pin, false); e != nil {
		t.Fatal(e)
	}
	if _, e = client.Check(ctx, old); e == nil {
		t.Fatal("revocation ignored on new route")
	}
	if e = host.Forget("127.0.0.3"); e != nil {
		t.Fatal(e)
	}
	if _, e = client.Locate(ctx, old, host.Pin, "127.0.0.1", false); e == nil {
		t.Fatal("forgotten pair refreshed discovery")
	}
	if host.presenceKey(client.Pin, "serve-boot", false) != (presence.Key{}) {
		t.Fatal("boot key retained")
	}
}

func TestOwnerDevicePermissionsAndPresence(t *testing.T) {
	h, c := pairedSettingsDevice(t)
	d := h.Devices()[0]
	rights := AccessKeyboard | AccessScreen
	p := HostAccess{Owner: &VerifiedDevice{d.Host, d.Pin}, Home: true, OwnerRights: &rights}
	data, _ := json.Marshal(p)
	var restart HostAccess
	if e := json.Unmarshal(data, &restart); e != nil {
		t.Fatal(e)
	}
	policy, e := restart.Policy()
	if e != nil || !policy.permits(h, d.Pin, AccessScreen|AccessKeyboard) || policy.permits(h, d.Pin, AccessMouse) || policy.permits(h, d.Pin, AccessMicrophone) {
		t.Fatal("owner rights changed", e)
	}
	*restart.OwnerRights = AccessAll
	if policy.permits(h, d.Pin, AccessMicrophone) {
		t.Fatal("owner rights not snapshotted")
	}
	receiver := h.Receiver(nil)
	receiver.UseAccessPolicy(policy)
	mux := http.NewServeMux()
	receiver.addRoutes(mux, "files")
	for _, trusted := range []bool{false, true} {
		r := httptest.NewRequest("GET", "https://127.0.0.1/v2/pair", nil)
		r.RemoteAddr = "127.0.0.8:4567"
		if trusted {
			r.TLS.PeerCertificates = append(r.TLS.PeerCertificates, c.cert.Leaf)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		for _, header := range []string{bootHeader, discoveryHeader} {
			if _, ok := presence.Parse(w.Header().Get(header)); ok != trusted {
				t.Fatal("discovery key authorization", trusted, w.Code)
			}
		}
	}
	if e = h.SavePending(d.Pin, []string{"C:\\test.dat"}); e != nil {
		t.Fatal(e)
	}
	if len(h.PendingPaths(d.Pin)) != 1 {
		t.Fatal("pending not restored")
	}
	if e = h.Forget(d.Host); e != nil || len(h.PendingPaths(d.Pin)) != 0 || policy.permits(h, d.Pin, AccessKeyboard) {
		t.Fatal("forgotten cert remains trusted")
	}
}
