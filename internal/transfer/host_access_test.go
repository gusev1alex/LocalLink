package transfer

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHomeOwnerSaveRestartAndRotation(t *testing.T) {
	dir := t.TempDir()
	host, err := OpenDevice(dir)
	if err != nil {
		t.Fatal(err)
	}
	old, _ := OpenDevice(t.TempDir())
	next, _ := OpenDevice(t.TempDir())
	another, _ := OpenDevice(t.TempDir())
	const endpoint = "127.0.0.1:43134"
	const second = "127.0.0.2:43134"
	if err := host.remember(endpoint, old.Pin); err != nil {
		t.Fatal(err)
	}
	if err := host.remember(second, another.Pin); err != nil {
		t.Fatal(err)
	}
	oldGrant := DeviceAccess{endpoint, old.Pin, AccessScreen}
	otherGrant := DeviceAccess{second, another.Pin, AccessFiles}
	selected := VerifiedDevice{endpoint, old.Pin}
	rotated := VerifiedDevice{endpoint, next.Pin}

	var legacy struct {
		Peer string
		HostAccess
	}
	if err := json.Unmarshal([]byte(`{"peer":"127.0.0.1"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	policy, err := legacy.Policy()
	if err != nil || legacy.Active() || policy.permits(host, old.Pin, 0) || legacy.Owner != nil {
		t.Fatal("address-only upgrade granted access")
	}

	settings := HostAccess{Devices: []DeviceAccess{oldGrant, otherGrant}}
	if err := settings.AssignOwner(host, rotated); err == nil {
		t.Fatal("unverified certificate assigned")
	}
	if err := settings.SetHome(host, true); err == nil {
		t.Fatal("home enabled without owner")
	}
	if err := settings.AssignOwner(host, selected); err != nil {
		t.Fatal(err)
	}
	policy, _ = settings.Policy()
	if policy.permits(host, old.Pin, 0) || !policy.permits(host, another.Pin, AccessFiles) {
		t.Fatal("assigning owner should await home mode and preserve other grants")
	}
	if err := settings.SetHome(host, true); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	profilePath := filepath.Join(dir, "host-fixture.json")
	if err = os.WriteFile(profilePath, data, 0600); err != nil {
		t.Fatal(err)
	}

	restarted, err := OpenDevice(dir)
	if err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	var saved HostAccess
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	policy, err = saved.Policy()
	if err != nil || !saved.Active() || !policy.permits(restarted, old.Pin, AccessFull) ||
		policy.permits(restarted, next.Pin, 0) || policy.permits(restarted, another.Pin, AccessScreen) {
		t.Fatal("restart changed certificate policy")
	}
	rx := restarted.Receiver(nil)
	rx.UseAccessPolicy(policy)
	req := httptest.NewRequest("GET", "https://127.0.0.1/v2/screen", nil)
	req.TLS.PeerCertificates = append(req.TLS.PeerCertificates, old.cert.Leaf)
	req.RemoteAddr = "127.0.0.4:54321"
	if !rx.permits(req, AccessFull) {
		t.Fatal("owner access depends on source IP")
	}

	if err := restarted.Forget(endpoint); err != nil {
		t.Fatal(err)
	}
	if err := restarted.remember(endpoint, next.Pin); err != nil {
		t.Fatal(err)
	}
	if policy.permits(restarted, old.Pin, 0) || policy.permits(restarted, next.Pin, 0) {
		t.Fatal("forgotten owner or new certificate on same IP inherited access")
	}
	if err := saved.AssignOwner(restarted, rotated); err != nil {
		t.Fatal(err)
	}
	policy, _ = saved.Policy()
	if !policy.permits(restarted, next.Pin, AccessFull) || policy.permits(restarted, old.Pin, 0) {
		t.Fatal("owner rotation policy incorrect")
	}
	if err := saved.SetHome(restarted, false); err != nil {
		t.Fatal(err)
	}
	policy, _ = saved.Policy()
	if policy.permits(restarted, next.Pin, 0) || !policy.permits(restarted, another.Pin, AccessFiles) {
		t.Fatal("turning off home did not revoke only owner access")
	}
	if err := saved.SetHome(restarted, true); err != nil {
		t.Fatal(err)
	}
	saved.RemoveDevice(next.Pin)
	policy, _ = saved.Policy()
	if saved.Owner != nil || saved.Home || policy.permits(restarted, next.Pin, 0) {
		t.Fatal("local owner removal left residual access")
	}
	var fresh HostAccess
	disabled := false
	fresh.Standing = &disabled
	if err := fresh.AssignOwner(restarted, rotated); err != nil {
		t.Fatal(err)
	}
	if err := fresh.SetHome(restarted, true); err != nil || !fresh.Active() {
		t.Fatal("home did not enable fresh host")
	}
	if err := fresh.SetHome(restarted, false); err != nil || fresh.Active() {
		t.Fatal("fresh host did not return to manual")
	}
}

func TestOwnerAndManualFilesStatusOverTLS(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	rx := host.Receiver(nil)
	rx.DescribeHost(func() HostDetails { return HostDetails{Listeners: &HostListeners{Files: rx.Listening()}} })
	root := t.TempDir()
	rx.ConfigureFiles(nil, true, nil)
	rx.LimitHostFiles()
	grant, err := host.Grant("127.0.0.1", AccessFiles)
	if err != nil {
		t.Fatal(err)
	}
	manual, _ := NewAccessPolicy([]DeviceAccess{grant})
	rx.UseManualAccessPolicy(manual)
	ctx, stop := context.WithCancel(t.Context())
	invite, stopped, client := settingsTLSListener(t, ctx, "files", root, rx, peer)
	defer func() { stop(); <-stopped }()
	checkStatus := func(standing, home, owner, files bool) {
		t.Helper()
		data, err := hostStatusAt(ctx, invite, client)
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Standing bool        `json:"standing_access"`
			Home     bool        `json:"home_mode"`
			Owner    bool        `json:"owner"`
			Files    bool        `json:"files"`
			Screen   bool        `json:"screen"`
			Audio    bool        `json:"audio"`
			Details  HostDetails `json:"details"`
		}
		if err := json.Unmarshal(data, &result); err != nil {
			t.Fatal(err)
		}
		if result.Standing != standing || result.Home != home || result.Owner != owner ||
			result.Files != files || result.Screen || result.Audio || result.Details.Listeners == nil ||
			!result.Details.Listeners.Files || result.Details.Listeners.Desktop {
			t.Fatalf("unexpected status: %s", data)
		}
	}
	checkStatus(false, false, false, true)
	if line, err := check(ctx, client, invite); err != nil || !strings.Contains(line, "SHA-256 совпал") {
		t.Fatalf("manual self-check: %q, %v", line, err)
	}

	if err := host.SetReceiveFiles(grant.Host, grant.Pin, false); err != nil {
		t.Fatal(err)
	}
	access := HostAccess{}
	if err := access.AssignOwner(host, VerifiedDevice{grant.Host, grant.Pin}); err != nil {
		t.Fatal(err)
	}
	if err := access.SetHome(host, true); err != nil {
		t.Fatal(err)
	}
	policy, _ := access.Policy()
	rx.UseAccessPolicy(policy)
	checkStatus(true, true, true, true)
	payload := bytes.Repeat([]byte{0xab}, 65536)
	const batch = "0123456789abcdefabcd"
	for _, route := range []string{"/v1/file", "/v3/resume"} {
		name := strings.TrimPrefix(route, "/")
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+invite.Endpoint+route, bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		resumeHeaders(req, invite, batch, name, fingerprint(payload), int64(len(payload)))
		req.Header.Set("X-LocalLink-Offset", "0")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var receipt Receipt
		err = json.NewDecoder(resp.Body).Decode(&receipt)
		resp.Body.Close()
		if resp.StatusCode != 200 || err != nil || receipt.Hash != fingerprint(payload) {
			t.Fatalf("%s: status=%d receipt=%+v err=%v", route, resp.StatusCode, receipt, err)
		}
	}
	stranger, _ := OpenDevice(t.TempDir())
	foreign := connection(invite, stranger, nil)
	foreign.Transport.(*http.Transport).DialContext = client.Transport.(*http.Transport).DialContext
	defer foreign.CloseIdleConnections()
	if _, err := check(ctx, foreign, invite); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("unpaired files request: %v", err)
	}
	if err := access.SetHome(host, false); err != nil {
		t.Fatal(err)
	}
	policy, _ = access.Policy()
	rx.UseAccessPolicy(policy)
	if _, err := check(ctx, client, invite); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("owner access after home off: %v", err)
	}
	closed, _ := NewAccessPolicy(nil)
	rx.UseManualAccessPolicy(closed)
	checkStatus(false, false, false, false)
}

func TestHostReceiveQuota(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	budget := &hostFileBudget{root: root, slots: make(chan struct{}, 3), reservedBytes: make(map[string]int64)}
	w := httptest.NewRecorder()
	if _, ok := budget.reserve(w, "large", HostMaxFileBytes+1); ok || w.Code != 413 {
		t.Fatal("oversize admission did not fail before writing")
	}
	if err := root.Mkdir(partialDirectory, 0700); err != nil {
		t.Fatal(err)
	}
	f, err := root.Create(partialDirectory + "/previous.part")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(f, "synthetic partial"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	closeA, ok := budget.reserve(httptest.NewRecorder(), "a", HostMaxFileBytes)
	if !ok {
		t.Fatal("first reservation refused")
	}
	defer closeA()
	w = httptest.NewRecorder()
	if _, ok := budget.reserve(w, "b", HostMaxFileBytes); ok || w.Code != 507 {
		t.Fatal("concurrent staging quota ignored existing partial")
	}
	resume, ok := budget.reserve(httptest.NewRecorder(), partialDirectory+"/previous.part", HostMaxFileBytes)
	if !ok {
		t.Fatal("resumed part counted twice")
	}
	resume()
	for i := 0; i < cap(budget.slots); i++ {
		putBack, ok := budget.admit(httptest.NewRecorder())
		if !ok {
			t.Fatal("used slot below limit")
		}
		defer putBack()
	}
	w = httptest.NewRecorder()
	if _, ok := budget.admit(w); ok || w.Code != 429 {
		t.Fatal("concurrency bound ignored")
	}
}

func TestHomeOwnerMediaAndInputRevocationOverTLS(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	rx := host.Receiver(nil)
	rx.UseCertificateDesktop()
	inputs := make(chan Input, 8)
	control := NewControl(func(event Input) error { inputs <- event; return nil })
	control.EnableManaged()
	defer control.Stop()
	streaming := make(chan struct{})
	screen := NewScreenShare(func(ctx context.Context, w io.Writer) error {
		if _, err := io.WriteString(w, "synthetic frame"); err != nil {
			return err
		}
		close(streaming)
		<-ctx.Done()
		return ctx.Err()
	}, nil)
	screen.EnableManaged()
	screen.OnEnd(control.Release)
	audio := NewAudioShare(func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, "LLPCM 1 48000 2\n")
		return err
	}, nil)
	audio.EnableManaged()
	rx.AllowControl(control)
	rx.AllowVideo(screen)
	rx.AllowAudio(audio)

	ordinary, err := OpenDevice(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const otherHost = "127.0.0.2:43134"
	if err := host.remember(otherHost, ordinary.Pin); err != nil {
		t.Fatal(err)
	}
	access := HostAccess{Devices: []DeviceAccess{{otherHost, ordinary.Pin, AccessAudio}}}
	if err := access.AssignOwner(host, VerifiedDevice{"127.0.0.1", peer.Pin}); err != nil {
		t.Fatal(err)
	}
	if err := access.SetHome(host, true); err != nil {
		t.Fatal(err)
	}
	apply := func() {
		t.Helper()
		policy, err := access.Policy()
		if err != nil {
			t.Fatal(err)
		}
		rx.UseAccessPolicy(policy)
	}
	apply()

	ctx, stop := context.WithCancel(t.Context())
	invite, stopped, client := settingsTLSListener(t, ctx, "desktop", "", rx, peer)
	defer func() { stop(); <-stopped }()
	do := func(method, route, body string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, "https://"+invite.Endpoint+route, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	view := do("GET", "/v2/screen", "")
	defer view.Body.Close()
	if view.StatusCode != 200 {
		t.Fatalf("screen %d", view.StatusCode)
	}
	frame := make([]byte, len("synthetic frame"))
	if _, err := io.ReadFull(view.Body, frame); err != nil || string(frame) != "synthetic frame" {
		t.Fatalf("frame %q, err=%v", frame, err)
	}
	waitForSettingsEvent(t, streaming)
	press := do("POST", "/v2/control", `{"kind":"key-down","key":27}`)
	press.Body.Close()
	if press.StatusCode != 204 {
		t.Fatalf("Escape rejected: %d", press.StatusCode)
	}
	select {
	case event := <-inputs:
		if event.Kind != "key-down" || event.Key != 0x1b {
			t.Fatalf("Escape delivery %+v", event)
		}
	default:
		t.Fatal("no synthetic Escape delivery")
	}
	access.RemoveDevice(ordinary.Pin)
	apply()
	sound := do("GET", "/v2/audio", "")
	sound.Body.Close()
	if sound.StatusCode != 200 || !screen.ViewingDevice(peer.Pin) {
		t.Fatal("ordinary revoke interfered with active owner")
	}
	select {
	case event := <-inputs:
		t.Fatalf("ordinary revoke released owner input: %+v", event)
	default:
	}
	if err := access.SetHome(host, false); err != nil {
		t.Fatal(err)
	}
	apply()
	select {
	case event := <-inputs:
		if event.Kind != "release" {
			t.Fatalf("wrong revocation event: %+v", event)
		}
	default:
		t.Fatal("owner revocation did not release held input")
	}
	if _, err := io.ReadAll(view.Body); err != nil {
		t.Fatal(err)
	}
	if view.Trailer.Get(mediaEndHeader) != "revoked" {
		t.Fatalf("owner screen ended with trailer %+v", view.Trailer)
	}
	denied := do("POST", "/v2/control", `{"kind":"key-up","key":27}`)
	denied.Body.Close()
	if denied.StatusCode != 401 {
		t.Fatalf("old owner input accepted: %d", denied.StatusCode)
	}
}
