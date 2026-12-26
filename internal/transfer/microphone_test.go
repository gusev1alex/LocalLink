package transfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestPeripheralsGranularTLS(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	rx := host.Receiver(nil)
	ctx, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	change := func(rights Access) {
		t.Helper()
		grant, err := host.Grant("127.0.0.1", rights)
		if err != nil {
			t.Fatal(err)
		}
		policy, err := NewAccessPolicy([]DeviceAccess{grant})
		if err != nil {
			t.Fatal(err)
		}
		rx.UseAccessPolicy(policy)
	}
	events := make(chan Input, 20)
	control := NewControl(func(e Input) error { events <- e; return nil })
	control.EnableManaged()
	defer control.Stop()
	ready := make(chan struct{})
	screen := NewScreenShare(func(ctx context.Context, w io.Writer) error {
		if _, err := io.WriteString(w, "key frame"); err != nil {
			return err
		}
		close(ready)
		<-ctx.Done()
		return ctx.Err()
	}, nil)
	screen.EnableManaged()
	screen.OnEnd(control.Release)
	defer screen.Stop()
	rx.AllowVideo(screen)
	rx.AllowControl(control)
	got := make(chan []byte, 4)
	chunks := make(chan struct{}, 4)
	rx.AllowMicrophone(NewMicrophone(func(ctx context.Context, r io.Reader) error {
		var pcm bytes.Buffer
		buf := make([]byte, 1920)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				if pcm.Len() == 0 {
					chunks <- struct{}{}
				}
				pcm.Write(buf[:n])
			}
			if err != nil {
				got <- pcm.Bytes()
				if err == io.EOF {
					return nil
				}
				return err
			}
		}
	}))
	change(AccessAll)
	v, stopped, client := settingsTLSListener(t, ctx, "desktop", "", rx, peer)
	defer func() { stop(); <-stopped }()
	packet := bytes.Repeat([]byte{0x49, 0x04}, 48000)
	send := func(body io.Reader) error { return sendMicrophone(ctx, v, client, body) }
	if err := send(bytes.NewReader(nil)); !errors.Is(err, ErrMediaDenied) {
		t.Fatalf("no viewer: %v", err)
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+v.Endpoint+"/v2/screen", nil)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	waitForSettingsEvent(t, ready)
	input := InputClient{v, client}
	key := Input{Kind: "key-down", Key: 'W'}
	mouse := Input{Kind: "left-down"}
	pad := Input{Kind: "gamepad", Key: 0x1000, Wheel: -1, DX: -32768, DY: 32767}
	expect := func(want Input) {
		t.Helper()
		select {
		case e := <-events:
			if e != want {
				t.Fatalf("got %+v want %+v", e, want)
			}
		case <-time.After(time.Second):
			t.Fatalf("event not received: %+v", want)
		}
	}
	allow := func(i Input) {
		t.Helper()
		if err := input.Send(ctx, i); err != nil {
			t.Fatal(err)
		}
		expect(i)
	}
	deny := func(i Input) {
		t.Helper()
		if err := input.Send(ctx, i); !errors.Is(err, ErrInputDisabled) {
			t.Fatalf("denied event %+v: %v", i, err)
		}
	}
	change(AccessFull)
	if err := send(bytes.NewReader(nil)); !errors.Is(err, ErrMediaDenied) {
		t.Fatalf("legacy mic: %v", err)
	}
	deny(pad)
	allow(key)
	allow(mouse)
	change(AccessScreen | AccessKeyboard)
	expect(Input{Kind: "release"})
	deny(mouse)
	deny(pad)
	allow(Input{Kind: "switch-layout"})
	allow(key)
	change(AccessScreen | AccessMouse)
	expect(Input{Kind: "release"})
	deny(key)
	deny(Input{Kind: "switch-layout"})
	allow(mouse)
	change(AccessScreen | AccessGamepad)
	expect(Input{Kind: "release"})
	deny(key)
	deny(mouse)
	allow(pad)
	change(AccessAll &^ AccessGamepad)
	expect(Input{Kind: "release"})
	if (Input{Kind: "gamepad", Key: 0x400}).Valid() {
		t.Fatal("Guide accepted")
	}
	if err := send(bytes.NewReader(packet)); err != nil {
		t.Fatalf("mic transfer: %v", err)
	}
	waitForSettingsEvent(t, chunks)
	if !bytes.Equal(<-got, packet) {
		t.Fatal("PCM changed")
	}
	reader, writer := io.Pipe()
	defer writer.Close()
	result := make(chan error, 1)
	go func() { result <- send(reader) }()
	if _, err := writer.Write(packet[:960]); err != nil {
		t.Fatal(err)
	}
	waitForSettingsEvent(t, chunks)
	allow(key)
	begin := time.Now()
	change(AccessScreen | AccessKeyboard)
	select {
	case b := <-got:
		if !bytes.Equal(b, packet[:960]) {
			t.Fatal("PCM after revocation")
		}
	case <-time.After(time.Second):
		t.Fatal("microphone did not stop on revoke")
	}
	t.Logf("synthetic 48 kHz mono S16, %d bytes equal, revoke after %v; TLS net.Pipe", len(packet), time.Since(begin))
	writer.Close()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("revocation reported as success")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("microphone helper stalled")
	}
	allow(Input{Kind: "key-up", Key: 'W'})
	if _, err := NewAccessPolicy([]DeviceAccess{{"127.0.0.1", peer.Pin, AccessMicrophone}}); err == nil {
		t.Fatal("microphone needs a live viewing grant")
	}
	change(AccessAll)
	stream, source := io.Pipe()
	defer source.Close()
	go func() { result <- send(stream) }()
	if _, err := source.Write(packet[:960]); err != nil {
		t.Fatal(err)
	}
	waitForSettingsEvent(t, chunks)
	allow(pad)
	change(AccessAudio | AccessFiles)
	expect(Input{Kind: "release"})
	select {
	case b := <-got:
		if !bytes.Equal(b, packet[:960]) {
			t.Fatal("PCM changed at screen revocation")
		}
	case <-time.After(time.Second):
		t.Fatal("removing screen access left microphone running")
	}
	source.Close()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("microphone succeeded after screen revocation")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("microphone stalled after screen revocation")
	}
}

// A delayed, already authorized POST may finish after a local release or a
// policy change. It must not reactivate the held key or a virtual controller.
func TestPeripheralsInFlightRelease(t *testing.T) {
	for _, kind := range []string{"focus", "replace-screen", "revoke-keyboard", "stop-and-reenable", "forget"} {
		t.Run(kind, func(t *testing.T) {
			host, peer := pairedSettingsDevice(t)
			rx := host.Receiver(nil)
			apply := func(rights Access) {
				t.Helper()
				p, err := NewAccessPolicy([]DeviceAccess{{"127.0.0.1", peer.Pin, rights}})
				if err != nil {
					t.Fatal(err)
				}
				rx.UseAccessPolicy(p)
			}
			apply(AccessAll)
			events := make(chan Input, 8)
			control := NewControl(func(i Input) error { events <- i; return nil })
			control.EnableManaged()
			defer control.Stop()
			live := make(chan struct{}, 2)
			screen := NewScreenShare(func(ctx context.Context, w io.Writer) error {
				if _, err := io.WriteString(w, "synthetic"); err != nil {
					return err
				}
				live <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			}, nil)
			screen.EnableManaged()
			screen.OnEnd(control.Release)
			rx.AllowVideo(screen)
			rx.AllowControl(control)
			mux := http.NewServeMux()
			rx.addRoutes(mux, "desktop")
			start := func() func() {
				view, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() {
					defer close(done)
					mux.ServeHTTP(httptest.NewRecorder(), settingsRequest(peer, "GET", "/v2/screen", "").WithContext(view))
				}()
				waitForSettingsEvent(t, live)
				return func() { cancel(); waitForSettingsEvent(t, done) }
			}
			closeViewer := start()
			defer func() { closeViewer() }()
			action := `{"kind":"key-down","key":87}`
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, settingsRequest(peer, "POST", "/v2/control", action))
			if w.Code != 204 || (<-events).Kind != "key-down" {
				t.Fatal("initial key")
			}
			r := settingsRequest(peer, "POST", "/v2/control", "")
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			r.Body = reader
			r.ContentLength = -1
			delayed := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); mux.ServeHTTP(delayed, r) }()
			if _, err := io.WriteString(writer, action[:5]); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "focus":
				control.Release()
			case "replace-screen":
				apply(AccessAudio)
				closeViewer()
				apply(AccessAll)
				closeViewer = start()
			case "revoke-keyboard":
				apply(AccessScreen | AccessMouse)
			case "stop-and-reenable":
				control.Stop()
				control.EnableManaged()
			case "forget":
				if err := rx.ForgetDevice("127.0.0.1", peer.Pin); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := io.WriteString(writer, action[5:]); err != nil {
				t.Fatal(err)
			}
			writer.Close()
			waitForSettingsEvent(t, done)
			if delayed.Code != http.StatusForbidden {
				t.Fatalf("status %d: %s", delayed.Code, delayed.Body.String())
			}
			select {
			case got := <-events:
				if got.Kind != "release" {
					t.Fatalf("got %s", got.Kind)
				}
			case <-time.After(time.Second):
				t.Fatal("no release")
			}
			select {
			case extra := <-events:
				t.Fatalf("late event %+v", extra)
			default:
			}
		})
	}
}
