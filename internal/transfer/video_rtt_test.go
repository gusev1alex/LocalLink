package transfer

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestVideoRTTBoundToActiveCertificate(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	desktop := host.Receiver(nil)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	screen := NewScreenShare(func(ctx context.Context, w io.Writer) error {
		if _, err := w.Write([]byte("test")); err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}, nil)
	screen.EnableManaged()
	desktop.AllowVideo(screen)
	grant, err := host.Grant("127.0.0.1", AccessScreen)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := NewAccessPolicy([]DeviceAccess{grant})
	if err != nil {
		t.Fatal(err)
	}
	desktop.UseAccessPolicy(policy)
	v, end, c := settingsTLSListener(t, ctx, "desktop", "", desktop, peer)
	defer func() { stop(); <-end }()
	if d, status := oneVideoRTT(ctx, c, v.Endpoint); d != 0 || status != http.StatusForbidden {
		t.Fatalf("before: %s %d", d, status)
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+v.Endpoint+"/v2/screen", nil)
	response, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.Header.Get("X-LocalLink-RTT") != "1" {
		t.Fatal("missing RTT capability")
	}
	for !screen.IsStreaming() {
		select {
		case <-ctx.Done():
			t.Fatal("no session")
		case <-time.After(time.Millisecond):
		}
	}
	if d, status := oneVideoRTT(ctx, c, v.Endpoint); d <= 0 || status != http.StatusNoContent {
		t.Fatalf("live: %s %d", d, status)
	}
	deny, _ := NewAccessPolicy(nil)
	desktop.UseAccessPolicy(deny)
	if d, status := oneVideoRTT(ctx, c, v.Endpoint); d != 0 || status != http.StatusUnauthorized {
		t.Fatalf("revoked: %s %d", d, status)
	}
}
