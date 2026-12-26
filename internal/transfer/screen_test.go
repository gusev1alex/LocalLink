package transfer

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestScreenOptIn(t *testing.T) {
	a, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	b, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	rx := b.Receiver(nil)
	fixture := []byte{0, 0, 0, 1, 9, 16, 0, 0, 1, 0x65, 0xac, 0xae}
	share := NewScreenShare(func(ctx context.Context, w io.Writer) error {
		_, e := w.Write(fixture)
		return e
	}, nil)
	rx.AllowVideo(share)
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
	if e = share.Enable("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	var got bytes.Buffer
	before, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if e = a.Watch(before, inv.Endpoint, &got); e == nil {
		t.Fatal("unpaired receiver got video")
	}
	if e = b.remember("127.0.0.1:43134", a.Pin); e != nil {
		t.Fatal(e)
	}
	share.Stop()
	c, cc := context.WithTimeout(t.Context(), 2*time.Second)
	defer cc()
	if e = a.Watch(c, inv.Endpoint, &got); e == nil {
		t.Fatal("pair without sharing on got video")
	}
	if e = share.Enable("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	if e = a.Watch(c, inv.Endpoint, &got); e != nil || !bytes.Equal(got.Bytes(), fixture) {
		t.Fatalf("wrong stream %x %v", got.Bytes(), e)
	}
	if e = b.Forget("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	if e = a.Watch(c, inv.Endpoint, &got); e == nil {
		t.Fatal("revoked client got video")
	}
}
func TestScreenStopClosesCapture(t *testing.T) {
	stopped := make(chan struct{})
	share := NewScreenShare(func(ctx context.Context, w io.Writer) error {
		defer close(stopped)
		if _, e := w.Write([]byte("video")); e != nil {
			return e
		}
		<-ctx.Done()
		return ctx.Err()
	}, nil)
	if e := share.Enable("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	w := &videoRecorder{header: make(http.Header), first: make(chan struct{}, 1)}
	r, _ := http.NewRequestWithContext(t.Context(), "GET", "https://127.0.0.1/video", nil)
	done := make(chan struct{})
	go func() { share.serve("127.0.0.1:43134", w, r, false); close(done) }()
	select {
	case <-w.first:
	case <-time.After(time.Second):
		t.Fatal("no frame")
	}
	share.Stop()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("capture did not stop")
	}
	<-done
}

type videoRecorder struct {
	header http.Header
	first  chan struct{}
}

func (v *videoRecorder) Header() http.Header         { return v.header }
func (v *videoRecorder) WriteHeader(int)             {}
func (v *videoRecorder) Write(p []byte) (int, error) { v.first <- struct{}{}; return len(p), nil }
func (v *videoRecorder) Flush()                      {}
