package transfer

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestManagedAccessMatrix(t *testing.T) {
	host, err := OpenDevice(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ips := []string{"127.0.0.1", "127.0.0.2", "127.0.0.3", "127.0.0.4", "127.0.0.5", "127.0.0.6", "127.0.0.7"}
	peers := make([]*Device, len(ips))
	rights := []Access{AccessScreen, AccessScreen | AccessInput, AccessFull, 0, AccessAudio, AccessFiles, AccessScreen | AccessAudio}
	var grants []DeviceAccess
	for i, ip := range ips {
		d, e := OpenDevice(t.TempDir())
		if e != nil {
			t.Fatal(e)
		}
		peers[i] = d
		if e = host.remember(ip+":43134", d.Pin); e != nil {
			t.Fatal(e)
		}
		if rights[i] != 0 {
			grant, e := host.Grant(ip, rights[i])
			if e != nil {
				t.Fatal(e)
			}
			grants = append(grants, grant)
		}
	}
	policy, e := NewAccessPolicy(grants)
	if e != nil {
		t.Fatal(e)
	}
	rx := host.Receiver(nil)
	rx.UseAccessPolicy(policy)
	ctl := NewControl(func(Input) error { return nil })
	ctl.EnableManaged()
	defer ctl.Stop()
	video := NewScreenShare(func(_ context.Context, w io.Writer) error { _, e := io.WriteString(w, "synthetic"); return e }, nil)
	video.EnableManaged()
	defer video.Stop()
	audio := NewAudioShare(func(_ context.Context, w io.Writer) error { _, e := io.WriteString(w, "LLPCM 1 48000 2\n"); return e }, nil)
	audio.EnableManaged()
	defer audio.Stop()
	rx.AllowControl(ctl)
	rx.AllowVideo(video)
	rx.AllowAudio(audio)
	mux := http.NewServeMux()
	rx.addRoutes(mux, "desktop")
	request := func(addr int, cert int, method, path, body string) *http.Request {
		r := httptest.NewRequest(method, "https://127.0.0.1"+path, strings.NewReader(body))
		r.RemoteAddr = ips[addr] + ":50000"
		r.TLS.PeerCertificates = append(r.TLS.PeerCertificates, peers[cert].cert.Leaf)
		return r
	}
	for i := range ips {
		for _, tc := range []struct {
			method, path, body string
			right              Access
			ok                 int
		}{
			{"GET", "/v2/screen", "", AccessScreen, 200},
			{"POST", "/v2/control", `{"kind":"probe"}`, AccessInput, 204},
			{"GET", "/v2/audio", "", AccessAudio, 200},
		} {
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, request(i, i, tc.method, tc.path, tc.body))
			want := 401
			if rights[i]&tc.right != 0 {
				want = tc.ok
			}
			if w.Code != want {
				t.Fatalf("%s %s: got %d want %d", ips[i], tc.path, w.Code, want)
			}
		}
		if rx.permits(request(i, i, "POST", "/v1/file", ""), AccessFiles) != (rights[i]&AccessFiles != 0) {
			t.Fatalf("file ACL: %s", ips[i])
		}
	}
	rx.DescribeHost(func() HostDetails { return HostDetails{ActiveDisplays: 1, InConsole: true, Encoder: "nvenc"} })
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, request(0, 0, "GET", "/v3/host", ""))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"details":{"active_displays":1,"active_console":true`) ||
		!strings.Contains(w.Body.String(), `"screen":true,"input":false,"audio":false,"files":false`) {
		t.Fatalf("status: %d %s", w.Code, w.Body.String())
	}
	files := http.NewServeMux()
	rx.addRoutes(files, "files")
	w = httptest.NewRecorder()
	files.ServeHTTP(w, request(4, 4, "GET", "/v3/host", ""))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"permissions":{"screen":false,"input":false,"audio":true,"files":false}`) {
		t.Fatalf("audio-only status via files listener: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, request(3, 3, "GET", "/v3/host", ""))
	if w.Code != 401 || strings.Contains(w.Body.String(), "active_displays") {
		t.Fatal("host status exposed without a grant")
	}
	if rx.permits(request(2, 1, "POST", "/v1/file", ""), AccessFiles) {
		t.Fatal("wrong certificate accepted")
	}
	if !rx.permits(request(3, 2, "POST", "/v1/file", ""), AccessFiles) {
		t.Fatal("own certificate stopped working after IP changed")
	}
	if e = host.Forget(ips[2]); e != nil {
		t.Fatal(e)
	}
	if rx.permits(request(2, 2, "POST", "/v1/file", ""), AccessFiles) {
		t.Fatal("forgotten cert accepted")
	}
	if _, e = NewAccessPolicy([]DeviceAccess{{ips[0], peers[0].Pin, AccessInput}}); e == nil {
		t.Fatal("blind input policy accepted")
	}
}
