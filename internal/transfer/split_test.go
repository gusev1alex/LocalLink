package transfer

import (
	"context"
	"io"
	"net/http"
	"testing"
)

func TestDesktopAndFilesCanCloseIndependently(t *testing.T) {
	a, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	b, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if e = b.remember("127.0.0.1:43134", a.Pin); e != nil {
		t.Fatal(e)
	}
	fileReceiver := b.Receiver(nil)
	deskReceiver := b.Receiver(nil)
	screen := NewScreenShare(func(ctx context.Context, w io.Writer) error { _, e := w.Write([]byte("frame")); return e }, nil)
	if e = screen.Enable("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	deskReceiver.AllowVideo(screen)
	filesCtx, stopFiles := context.WithCancel(t.Context())
	deskCtx, stopDesk := context.WithCancel(t.Context())
	files, filesDone, e := startScoped(filesCtx, "127.0.0.1:0", t.TempDir(), 0, nil, fileReceiver, "files")
	if e != nil {
		stopFiles()
		stopDesk()
		t.Fatal(e)
	}
	desk, deskDone, e := startScoped(deskCtx, "127.0.0.1:0", "", 0, nil, deskReceiver, "desktop")
	if e != nil {
		stopFiles()
		stopDesk()
		<-filesDone
		t.Fatal(e)
	}
	defer func() { stopDesk(); <-deskDone }()
	defer func() { stopFiles(); <-filesDone }()
	do := func(inv Invite, method, path string) int {
		t.Helper()
		c := connection(inv, a, nil)
		defer c.CloseIdleConnections()
		req, e := http.NewRequestWithContext(t.Context(), method, "https://"+inv.Endpoint+path, http.NoBody)
		if e != nil {
			t.Fatal(e)
		}
		r, e := c.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		r.Body.Close()
		return r.StatusCode
	}
	if n := do(files, "GET", "/v2/screen"); n != 404 {
		t.Fatalf("files accepted screen at %d", n)
	}
	if n := do(desk, "POST", "/v1/file"); n != 404 {
		t.Fatalf("desktop accepted files at %d", n)
	}
	if n := do(desk, "POST", "/v2/pair"); n != 404 {
		t.Fatalf("desktop accepted new pairing at %d", n)
	}
	stopFiles()
	if n := do(desk, "GET", "/v2/screen"); n != 200 {
		t.Fatalf("closing files stopped screen: %d", n)
	}
}
