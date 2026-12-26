package transfer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestControlRequiresPairAndConsent(t *testing.T) {
	a, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	b, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	touched := make(chan Input, 5)
	rx := b.Receiver(nil)
	c := NewControl(func(i Input) error { touched <- i; return nil })
	defer c.Stop()
	rx.AllowControl(c)
	ctx, stop := context.WithCancel(t.Context())
	inv, done, e := startListener(ctx, "127.0.0.1:0", t.TempDir(), 0, nil, rx)
	if e != nil {
		stop()
		t.Fatal(e)
	}
	defer func() { stop(); <-done }()
	if e = a.remember(inv.Endpoint, b.Pin); e != nil {
		t.Fatal(e)
	}
	request, e := a.OpenControl(inv.Endpoint)
	if e != nil {
		t.Fatal(e)
	}
	defer request.Close()
	if e = c.Enable("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	if e = request.Send(t.Context(), Input{Kind: "probe"}); e == nil {
		t.Fatal("unpaired client could control")
	}
	if e = b.remember("127.0.0.1:43134", a.Pin); e != nil {
		t.Fatal(e)
	}
	c.Stop()
	if e = request.Send(t.Context(), Input{Kind: "probe"}); e == nil {
		t.Fatal("pair without consent could control")
	}
	if e = c.Enable("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	if e = request.Send(t.Context(), Input{Kind: "left", X: 100, Y: 100}); e == nil {
		t.Fatal("blind click without video")
	}
	if e = request.Send(t.Context(), Input{Kind: "probe"}); e != nil {
		t.Fatal(e)
	}
	if p := <-touched; p.Kind != "probe" {
		t.Fatal(p)
	}
	c.mu.Lock()
	c.legacyUntil = time.Now().Add(-1 * time.Second)
	c.mu.Unlock()
	if e = request.Send(t.Context(), Input{Kind: "probe"}); e == nil {
		t.Fatal("expired permission allowed")
	}
	if (Input{Kind: "key", Key: 0x5b}).Valid() {
		t.Fatal("Windows modifier allowed")
	}
	if (Input{Kind: "command", Key: 0x5a}).Valid() {
		t.Fatal("command allowed")
	}
	select {
	case i := <-touched:
		t.Fatalf("unexpected operation %#v", i)
	default:
	}
}
func TestClicksDuringVideo(t *testing.T) {
	streaming := make(chan struct{})
	watch := NewScreenShare(func(ctx context.Context, w io.Writer) error {
		if _, e := w.Write([]byte("video")); e != nil {
			return e
		}
		close(streaming)
		<-ctx.Done()
		return ctx.Err()
	}, nil)
	if e := watch.Enable("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	got := make(chan Input, 1)
	c := NewControl(func(i Input) error { got <- i; return nil })
	defer c.Stop()
	if e := c.Enable("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	w := &videoRecorder{header: make(http.Header), first: make(chan struct{}, 1)}
	r, _ := http.NewRequestWithContext(t.Context(), "GET", "https://127.0.0.1/video", nil)
	done := make(chan struct{})
	go func() { watch.serve("127.0.0.1:43134", w, r, false); close(done) }()
	defer func() { watch.Stop(); <-done }()
	select {
	case <-streaming:
	case <-time.After(time.Second):
		t.Fatal("no frame")
	}
	out := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v2/control", strings.NewReader(`{"kind":"left","x":100,"y":500}`))
	c.serve("127.0.0.1:43134", watch, out, req)
	if out.Code != 204 {
		t.Fatal(out.Code, out.Body.String())
	}
	if e := <-got; e.X != 100 || e.Y != 500 {
		t.Fatal(e)
	}
}

func TestHeldInputReleasesOnWatchdogAndViewerExit(t *testing.T) {
	releases := make(chan Input, 4)
	ctl := NewControl(func(i Input) error { releases <- i; return nil })
	if e := ctl.Enable("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	ctl.mu.Lock()
	ctl.armed = true
	ctl.lastInput = time.Now().Add(-1700 * time.Millisecond)
	ctl.mu.Unlock()
	select {
	case got := <-releases:
		if got.Kind != "release" {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("missing watchdog release")
	}
	streaming := make(chan struct{})
	watch := NewScreenShare(func(ctx context.Context, w io.Writer) error {
		if _, e := w.Write([]byte("video")); e != nil {
			return e
		}
		close(streaming)
		<-ctx.Done()
		return ctx.Err()
	}, nil)
	watch.OnEnd(ctl.Release)
	if e := watch.Enable("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	w := &videoRecorder{header: make(http.Header), first: make(chan struct{}, 1)}
	r, _ := http.NewRequestWithContext(t.Context(), "GET", "https://127.0.0.1/video", nil)
	done := make(chan struct{})
	go func() { watch.serve("127.0.0.1:43134", w, r, false); close(done) }()
	defer ctl.Stop()
	select {
	case <-streaming:
	case <-time.After(time.Second):
		watch.Stop()
		t.Fatal("viewer did not start")
	}
	out := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/v2/control", strings.NewReader(`{"kind":"key-down","key":87}`))
	ctl.serve("127.0.0.1:43134", watch, out, req)
	if out.Code != 204 {
		watch.Stop()
		t.Fatal(out.Code, out.Body.String())
	}
	if got := <-releases; got.Kind != "key-down" {
		watch.Stop()
		t.Fatal(got)
	}
	watch.Stop()
	<-done
	select {
	case got := <-releases:
		if got.Kind != "release" {
			t.Fatal(got)
		}
	default:
		t.Fatal("viewer ended without releasing input")
	}
}

func TestCertificateControlSurvivesLongSession(t *testing.T) {
	for _, owner := range []bool{false, true} {
		name := "manual"
		if owner {
			name = "owner"
		}
		t.Run(name, func(t *testing.T) {
			host, mac := pairedSettingsDevice(t)
			rx := host.Receiver(nil)
			rx.UseCertificateDesktop()
			events := make(chan Input, 16)
			control := NewControl(func(event Input) error { events <- event; return nil })
			var elapsed atomic.Int64
			start := time.Now()
			control.now = func() time.Time { return start.Add(time.Duration(elapsed.Load())) }
			defer control.Stop()

			ready := make(chan struct{})
			viewer := NewScreenShare(func(ctx context.Context, w io.Writer) error {
				if _, err := io.WriteString(w, "frame"); err != nil {
					return err
				}
				close(ready)
				<-ctx.Done()
				return ctx.Err()
			}, nil)
			viewer.OnEnd(control.Release)
			rx.AllowVideo(viewer)
			rx.AllowControl(control)
			if owner {
				var access HostAccess
				if err := access.AssignOwner(host, VerifiedDevice{"127.0.0.1", mac.Pin}); err != nil {
					t.Fatal(err)
				}
				if err := access.SetHome(host, true); err != nil {
					t.Fatal(err)
				}
				policy, err := access.Policy()
				if err != nil {
					t.Fatal(err)
				}
				rx.UseAccessPolicy(policy)
				viewer.EnableManaged()
			} else {
				viewer.EnableCertificate(mac.Pin)
			}
			ctx, stop := context.WithCancel(t.Context())
			invite, stopped, client := settingsTLSListener(t, ctx, "desktop", "", rx, mac)
			defer func() { stop(); <-stopped }()
			input := InputClient{invite, client}
			view, closeView := context.WithCancel(ctx)
			defer closeView()
			req, err := http.NewRequestWithContext(view, "GET", "https://"+invite.Endpoint+"/v2/screen", nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("view status = %d", resp.StatusCode)
			}
			waitForSettingsEvent(t, ready)
			press := Input{Kind: "key-down", Key: 'W'}
			if err = input.Send(ctx, press); !errors.Is(err, ErrMediaDenied) {
				t.Fatalf("screen without locally enabled input: %v", err)
			}
			enable := func() {
				if owner {
					control.EnableManaged()
				} else {
					control.EnableCertificate(mac.Pin)
				}
			}
			enable()
			seq := control.watchSeq
			foreign, err := OpenDevice(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			unauthorized := connection(invite, foreign, nil)
			defer unauthorized.CloseIdleConnections()
			unauthorized.Transport.(*http.Transport).DialContext = client.Transport.(*http.Transport).DialContext
			if err := (&InputClient{invite, unauthorized}).Send(ctx, press); !errors.Is(err, ErrMediaDenied) {
				t.Fatalf("another certificate on the same address got input: %v", err)
			}
			send := func(event Input) {
				t.Helper()
				if err := input.Send(ctx, event); err != nil {
					t.Fatal(err)
				}
			}
			expect := func(kind string) {
				t.Helper()
				select {
				case event := <-events:
					if event.Kind != kind {
						t.Fatalf("got %s, want %s", event.Kind, kind)
					}
				case <-time.After(time.Second):
					t.Fatalf("missing %s", kind)
				}
			}
			send(press)
			expect("key-down")
			for second := 1; second <= 8*60*60; second++ {
				elapsed.Add(int64(time.Second))
				if !control.checkWatchdog(seq) {
					t.Fatalf("control ended at simulated second %d", second)
				}
				// Exercise the live input handler with the authorized viewer at each tick.
				// Check pinned TLS end to end at the old limit and after eight hours.
				ping := httptest.NewRequest("POST", "/v2/control", strings.NewReader(`{"kind":"ping"}`))
				out := httptest.NewRecorder()
				control.serve(mac.Pin, viewer, out, ping)
				if out.Code != http.StatusNoContent {
					t.Fatalf("ping at simulated second %d: %s", second, out.Body.String())
				}
				if second == 5*60+1 || second == 15*60+1 || second == 30*60+1 || second == 8*60*60 {
					send(Input{Kind: "key-down", Key: 'A'})
					expect("key-down")
				}
			}
			elapsed.Add(int64(inputKeepaliveLimit))
			control.checkWatchdog(seq)
			expect("release")
			send(press)
			expect("key-down")
			send(Input{Kind: "release"})
			expect("release")
			send(press)
			expect("key-down")
			control.Stop()
			expect("release")
			if err = input.Send(ctx, press); !errors.Is(err, ErrMediaDenied) {
				t.Fatalf("revoked input: %v", err)
			}
			enable()
			send(press)
			expect("key-down")
			closeView()
			expect("release")
			if err = input.Send(ctx, press); !errors.Is(err, ErrMediaDenied) {
				t.Fatalf("input after viewer disconnect: %v", err)
			}
		})
	}
}
