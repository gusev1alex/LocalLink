package transfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func pairedSettingsDevice(t *testing.T) (*Device, *Device) {
	t.Helper()
	host, err := OpenDevice(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	peer, err := OpenDevice(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = host.remember("127.0.0.1:43134", peer.Pin); err != nil {
		t.Fatal(err)
	}
	return host, peer
}

func TestDevicePreferencesFollowCertificateAndPersist(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	const ip = "127.0.0.1"
	rates := FileSettings{SendKiB: 300, ReceiveKiB: 8192}
	host.rememberName(peer.Pin, decodeDeviceName("V2luZG93cy1QQw"))
	if err := host.SetDeviceAlias(ip, peer.Pin, "  Office\u202e PC\t "); err != nil {
		t.Fatal(err)
	}
	if err := host.SetFileSettings(ip, peer.Pin, rates); err != nil {
		t.Fatal(err)
	}
	if err := host.SetReceiveFiles(ip, peer.Pin, false); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenDevice(host.dir)
	if err != nil {
		t.Fatal(err)
	}
	devices := reopened.Devices()
	if len(devices) != 1 || devices[0] != (DeviceSettings{Host: ip, CurrentIP: ip, SendFiles: true, Pin: peer.Pin,
		Alias: "Office PC", Hint: "Windows-PC", FileSettings: rates}) {
		t.Fatalf("stored devices: %+v", devices)
	}
	for _, tc := range []struct {
		kib, want int64
		desktop   bool
	}{{0, 0, false}, {0, 6144, true}, {8192, 6144, true}, {300, 300, true}, {8192, 8192, false}} {
		if got := EffectiveRate(tc.kib, tc.desktop); got != tc.want*1024 {
			t.Fatalf("EffectiveRate(%d, %t) = %d", tc.kib, tc.desktop, got)
		}
	}
	if err = reopened.SetFileSettings(ip, peer.Pin, FileSettings{SendKiB: -1}); err == nil {
		t.Fatal("invalid rate was saved")
	}
	replacement, err := OpenDevice(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = reopened.ForgetDevice(ip, peer.Pin); err != nil {
		t.Fatal(err)
	}
	if err = reopened.remember("127.0.0.1:43134", replacement.Pin); err != nil {
		t.Fatal(err)
	}
	if err = reopened.SetReceiveFiles(ip, peer.Pin, false); err == nil {
		t.Fatal("stale settings selection was saved")
	}
	devices = reopened.Devices()
	if len(devices) != 1 || devices[0] != (DeviceSettings{Host: ip, CurrentIP: ip, SendFiles: true, Pin: replacement.Pin, ReceiveFiles: true}) {
		t.Fatalf("replacement inherited settings: %+v", devices)
	}
}

func settingsRequest(peer *Device, method, route, body string) *http.Request {
	r := httptest.NewRequest(method, "https://127.0.0.1"+route, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:56210"
	r.TLS.PeerCertificates = append(r.TLS.PeerCertificates, peer.cert.Leaf)
	return r
}

func TestVideoProfileProbeAndLegacyStreaming(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	receiver := host.Receiver(nil)
	screen := NewScreenShare(func(ctx context.Context, w io.Writer) error {
		_, err := io.WriteString(w, "legacy frame")
		return err
	}, nil)
	screen.EnableManaged()
	grant, err := host.Grant("127.0.0.1", AccessScreen)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := NewAccessPolicy([]DeviceAccess{grant})
	if err != nil {
		t.Fatal(err)
	}
	receiver.UseAccessPolicy(policy)
	receiver.AllowVideo(screen)
	mux := http.NewServeMux()
	receiver.addRoutes(mux, "desktop")
	display := 1
	want := VideoProfile{Height: 1440, FPS: 120, Color: ColorNative, Mbps: 30, Encoder: "nvenc", Output: &display}
	profileRoute := "/v3/video-profile?profile="
	saved, _ := json.Marshal(want)
	encoded := url.QueryEscape(string(saved))
	request := func(method, route string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, settingsRequest(peer, method, route, ""))
		return w
	}
	if w := request("POST", profileRoute+encoded); w.Code != http.StatusNotImplemented {
		t.Fatalf("host without custom profiles: %d", w.Code)
	}
	screen.CaptureProfiles(func(ctx context.Context, p VideoProfile, w io.Writer) error {
		if p.Height != want.Height || p.FPS != want.FPS || p.Color != want.Color ||
			p.Mbps != want.Mbps || p.Encoder != want.Encoder || p.Output == nil || *p.Output != display {
			t.Fatalf("capture received %+v", p)
		}
		w.(interface{ Label(string) }).Label("TEST-NATIVE10")
		_, err := io.WriteString(w, "private frame")
		return err
	})
	if w := request("POST", profileRoute+encoded); w.Code != 200 || w.Body.String() != "{\"pipeline\":\"TEST-NATIVE10\"}\n" {
		t.Fatalf("probe: %d %q", w.Code, w.Body.String())
	}
	if w := request("GET", "/v3/screen?profile="+encoded); w.Code != 200 ||
		w.Header().Get("Content-Type") != "video/h265" || w.Body.String() != "private frame" {
		t.Fatalf("custom screen: %d %q %q", w.Code, w.Header(), w.Body.String())
	}
	if w := request("GET", "/v2/screen?mode=1080p60"); w.Code != 200 ||
		w.Header().Get("Content-Type") != "video/h264" || w.Body.String() != "legacy frame" {
		t.Fatalf("legacy screen: %d %q %q", w.Code, w.Header(), w.Body.String())
	}
	bad, _ := json.Marshal(VideoProfile{Height: 1440, FPS: 120, Color: ColorNative, Mbps: 30, Encoder: "cpu"})
	if w := request("POST", profileRoute+url.QueryEscape(string(bad))); w.Code != http.StatusBadRequest {
		t.Fatalf("unsupported CPU profile: %d", w.Code)
	}
	screen.CaptureProfiles(func(_ context.Context, _ VideoProfile, _ io.Writer) error {
		return errors.New("requested output format unavailable")
	})
	if w := request("POST", profileRoute+encoded); w.Code != 503 || !strings.Contains(w.Body.String(), "no 8-bit fallback") {
		t.Fatalf("native Main 10 rejection: %d %q", w.Code, w.Body.String())
	}
}

func waitForSettingsEvent(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for session event")
	}
}

func TestManagedPolicyRevokesOnlyAffectedActiveRequests(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	desktop := host.Receiver(nil)
	files := host.Receiver(nil)
	policy := func(rights Access) *AccessPolicy {
		t.Helper()
		p, err := NewAccessPolicy([]DeviceAccess{{Host: "127.0.0.1", Pin: peer.Pin, Rights: rights}})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	desktop.UseAccessPolicy(policy(AccessFull))
	files.UseAccessPolicy(policy(AccessFull))
	session := func(ready chan struct{}) Capture {
		return func(ctx context.Context, w io.Writer) error {
			if _, err := io.WriteString(w, "synthetic"); err != nil {
				return err
			}
			close(ready)
			<-ctx.Done()
			return ctx.Err()
		}
	}
	videoReady, audioReady, fileReady := make(chan struct{}), make(chan struct{}), make(chan struct{})
	screen := NewScreenShare(session(videoReady), nil)
	screen.EnableManaged()
	audio := NewAudioShare(session(audioReady), nil)
	audio.EnableManaged()
	released := make(chan struct{})
	control := NewControl(func(event Input) error {
		if event.Kind == "release" {
			close(released)
		}
		return nil
	})
	control.EnableManaged()
	defer control.Stop()
	screen.OnEnd(control.Release)
	desktop.AllowVideo(screen)
	desktop.AllowAudio(audio)
	desktop.AllowControl(control)
	mux := http.NewServeMux()
	desktop.addRoutes(mux, "desktop")
	fileHandler := files.withAccess(AccessFiles, func(_ http.ResponseWriter, r *http.Request) {
		close(fileReady)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	start := func(handler http.Handler, route, method string) <-chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			r := settingsRequest(peer, method, route, "").WithContext(ctx)
			handler.ServeHTTP(httptest.NewRecorder(), r)
		}()
		return done
	}
	videoDone := start(mux, "/v2/screen", "GET")
	audioDone := start(mux, "/v2/audio", "GET")
	fileDone := start(fileHandler, "/v1/file", "POST")
	for _, started := range []chan struct{}{videoReady, audioReady, fileReady} {
		waitForSettingsEvent(t, started)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, settingsRequest(peer, "POST", "/v2/control", `{"kind":"key-down","key":65}`))
	if w.Code != 204 {
		t.Fatalf("initial input: %d %q", w.Code, w.Body.String())
	}

	updated := policy(AccessScreen | AccessAudio | AccessFiles)
	desktop.UseAccessPolicy(updated)
	files.UseAccessPolicy(updated)
	waitForSettingsEvent(t, released)
	if !screen.IsViewing() {
		t.Fatal("input-only revocation stopped the viewer")
	}
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, settingsRequest(peer, "POST", "/v2/control", `{"kind":"probe"}`))
	if w.Code != 401 {
		t.Fatalf("input after revocation: %d", w.Code)
	}

	updated = policy(AccessAudio | AccessFiles)
	desktop.UseAccessPolicy(updated)
	files.UseAccessPolicy(updated)
	waitForSettingsEvent(t, videoDone)
	for kind, done := range map[string]<-chan struct{}{"audio": audioDone, "files": fileDone} {
		select {
		case <-done:
			t.Fatalf("screen revocation stopped %s", kind)
		default:
		}
	}
	updated = policy(AccessAudio)
	desktop.UseAccessPolicy(updated)
	files.UseAccessPolicy(updated)
	waitForSettingsEvent(t, fileDone)
	select {
	case <-audioDone:
		t.Fatal("file revocation stopped audio")
	default:
	}
	cancel()
	waitForSettingsEvent(t, audioDone)
}

// Run the real HTTP/TLS listeners and pinned clients over a memory pipe.
type settingsPipe struct {
	port      int
	conns     chan net.Conn
	closed    chan struct{}
	closeOnce sync.Once
}

type settingsPipeConn struct {
	net.Conn
	remote net.Addr
}

func (c settingsPipeConn) RemoteAddr() net.Addr { return c.remote }

func (p *settingsPipe) Accept() (net.Conn, error) {
	select {
	case conn := <-p.conns:
		return conn, nil
	case <-p.closed:
		return nil, net.ErrClosed
	}
}
func (p *settingsPipe) Close() error {
	p.closeOnce.Do(func() { close(p.closed) })
	return nil
}
func (p *settingsPipe) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: p.port}
}
func (p *settingsPipe) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if network != "tcp" || address != p.Addr().String() {
		return nil, errors.New("unexpected test endpoint")
	}
	client, server := net.Pipe()
	select {
	case p.conns <- settingsPipeConn{server, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 56210}}:
		return settingsPipeConn{client, p.Addr()}, nil
	case <-p.closed:
	case <-ctx.Done():
	}
	client.Close()
	server.Close()
	return nil, errors.New("test listener unavailable")
}

func settingsTLSListener(t *testing.T, ctx context.Context, scope, root string, rx *PairReceiver, peer *Device) (Invite, <-chan error, *http.Client) {
	t.Helper()
	port := Port
	if scope == "desktop" {
		port = DesktopPort
	}
	local := &settingsPipe{port: port, conns: make(chan net.Conn), closed: make(chan struct{})}
	invite, stopped, err := startScopedOn(ctx, func() (net.Listener, error) { return local, nil }, root, 0, nil, rx, scope)
	if err != nil {
		t.Fatal(err)
	}
	client := connection(invite, peer, nil)
	client.Transport.(*http.Transport).DialContext = local.dial
	t.Cleanup(client.CloseIdleConnections)
	return invite, stopped, client
}

func TestLiveMacReceiveRevocationStopsClassicAndResume(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	rx := host.Receiver(nil)
	root := t.TempDir()
	progress := make(chan FileProgress, 8)
	rx.ConfigureFiles(nil, true, func(update FileProgress) {
		if update.Phase == "copy" && update.Bytes > 0 {
			progress <- update
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	invite, stopped, client := settingsTLSListener(t, ctx, "files", root, rx, peer)
	defer func() { cancel(); <-stopped }()

	for _, route := range []string{"/v1/file", "/v3/resume"} {
		t.Run(route, func(t *testing.T) {
			const payload = "synthetic file bytes"
			const batch = "0123456789abcdefabcd"
			name := map[string]string{"/v1/file": "classic.txt", "/v3/resume": "resume.txt"}[route]
			source, sink := io.Pipe()
			defer sink.Close()
			req, err := http.NewRequestWithContext(ctx, "POST", "https://"+invite.Endpoint+route, source)
			if err != nil {
				t.Fatal(err)
			}
			req.ContentLength = int64(len(payload))
			resumeHeaders(req, invite, batch, name, fingerprint([]byte(payload)), req.ContentLength)
			req.Header.Set("X-LocalLink-Offset", "0")
			result := make(chan error, 1)
			go func() {
				response, err := client.Do(req)
				if err == nil {
					response.Body.Close()
					if response.StatusCode < 400 {
						err = errors.New("revoked transfer succeeded")
					}
				}
				result <- err
			}()
			if _, err = io.WriteString(sink, payload[:4]); err != nil {
				t.Fatal(err)
			}
			select {
			case update := <-progress:
				if update.Name != name || update.Bytes != 4 {
					t.Fatalf("progress was %+v", update)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if err = rx.SetReceiveFiles("127.0.0.1", peer.Pin, false); err != nil {
				t.Fatal(err)
			}
			select {
			case err = <-result:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("revocation left the body open")
			}
			if _, err = os.Stat(filepath.Join(root, "LocalLink-"+batch, name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("revoked file published: %v", err)
			}
			if !rx.Listening() {
				t.Fatal("revocation closed the listener")
			}
			if err = rx.SetReceiveFiles("127.0.0.1", peer.Pin, true); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFileRoutesApplyTheSameLiveRate(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	if err := host.SetFileSettings("127.0.0.1", peer.Pin, FileSettings{ReceiveKiB: 1}); err != nil {
		t.Fatal(err)
	}
	rx := host.Receiver(nil)
	rx.ConfigureFiles(nil, false, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	invite, stopped, client := settingsTLSListener(t, ctx, "files", t.TempDir(), rx, peer)
	defer func() { cancel(); <-stopped }()
	for route, name := range map[string]string{"/v1/file": "classic.txt", "/v3/resume": "resume.txt"} {
		payload := bytes.Repeat([]byte{1}, 512)
		req, err := http.NewRequestWithContext(ctx, "POST", "https://"+invite.Endpoint+route, bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		resumeHeaders(req, invite, "0123456789abcdefabcd", name, fingerprint(payload), req.ContentLength)
		req.Header.Set("X-LocalLink-Offset", "0")
		start := time.Now()
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		elapsed := time.Since(start)
		if response.StatusCode != 200 || elapsed < 450*time.Millisecond {
			t.Fatalf("%s status=%d time=%v, expected at least 450 ms for 512 B at 1 KiB/s", route, response.StatusCode, elapsed)
		}
	}
}

func TestAuthenticatedFilesAndDesktopListenersStayIndependent(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	grant, err := host.Grant("127.0.0.1", AccessAudio|AccessFiles)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := NewAccessPolicy([]DeviceAccess{grant})
	if err != nil {
		t.Fatal(err)
	}
	files, desktop := host.Receiver(nil), host.Receiver(nil)
	files.UseAccessPolicy(policy)
	desktop.UseAccessPolicy(policy)
	const pcm = "LLPCM 1 48000 2\n"
	audio := NewAudioShare(func(_ context.Context, dst io.Writer) error {
		_, err := io.WriteString(dst, pcm)
		return err
	}, nil)
	audio.EnableManaged()
	desktop.AllowAudio(audio)
	deskCtx, stopDesk := context.WithCancel(t.Context())
	defer stopDesk()
	desk, deskDone, deskClient := settingsTLSListener(t, deskCtx, "desktop", "", desktop, peer)
	defer func() { stopDesk(); <-deskDone }()
	firstCtx, stopFirst := context.WithCancel(t.Context())
	defer stopFirst()
	_, firstDone, _ := settingsTLSListener(t, firstCtx, "files", t.TempDir(), files, peer)
	stopFirst()
	<-firstDone
	response, err := deskClient.Get("https://" + desk.Endpoint + "/v2/audio")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || string(data) != pcm {
		t.Fatalf("audio after files closed: %d %q %v", response.StatusCode, data, err)
	}

	secondCtx, stopSecond := context.WithCancel(t.Context())
	defer stopSecond()
	file, secondDone, fileClient := settingsTLSListener(t, secondCtx, "files", t.TempDir(), files, peer)
	defer func() { stopSecond(); <-secondDone }()
	stopDesk()
	<-deskDone
	payload := bytes.Repeat([]byte{42}, 65536)
	response, err = fileClient.Post("https://"+file.Endpoint+"/v1/check", "application/octet-stream", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	data, err = io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || !bytes.Equal(data, payload) ||
		response.Header.Get("X-LocalLink-Hash") != fingerprint(payload) {
		t.Fatalf("files after desktop closed: %d %d bytes %v", response.StatusCode, len(data), err)
	}
}
