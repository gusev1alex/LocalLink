package transfer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRapidInputRequiresActiveViewerAndPreservesMotion(t *testing.T) {
	var got []Input
	c := NewControl(func(e Input) error { got = append(got, e); return nil })
	c.managed = true
	c.now = func() time.Time { return time.Unix(42, 0) }
	s := &ScreenShare{viewer: "client", streaming: true, viewing: context.Background()}
	send := func(client, body string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		c.serve(client, s, w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		if w.Code != want {
			t.Fatalf("%s: %d %q", body, w.Code, w.Body.String())
		}
		return w.Header().Get("X-LocalLink-Input")
	}
	send("wrong", `{"kind":"move-relative","dx":4}`, http.StatusForbidden)
	s.streaming = false
	if status := send("client", `{"kind":"move-relative","dx":4}`, http.StatusForbidden); status != "viewer-not-ready" {
		t.Fatalf("expected temporary failure for reserved viewer, got %q", status)
	}
	s.streaming = true
	send("client", `{"kind":"move-relative","dx":4}`, 204)
	send("client", `{"kind":"move-relative","dx":7}`, 204)
	send("client", `{"kind":"move","x":7}`, 204)
	send("client", `{"kind":"move","x":23}`, 204)
	send("client", `{"kind":"left-down","x":23}`, 204)
	send("client", `{"kind":"left-up","x":23}`, 204)
	if len(got) != 6 || got[0].DX+got[1].DX != 11 || got[3].X != 23 || got[5].Kind != "left-up" {
		t.Fatalf("missing motion/release: %+v", got)
	}
}

func TestOnlyLiveVideoCanWakeScreen(t *testing.T) {
	isLive := func(w any) bool { v, ok := w.(interface{ LiveVideo() bool }); return ok && v.LiveVideo() }
	if isLive(&videoProbeWriter{}) || isLive(&streamWriter{media: "audio/aac"}) || !isLive(&streamWriter{media: "video/h265"}) || !isLive(&streamWriter{media: "video/h264"}) {
		t.Fatal("incorrect wake permission")
	}
}
