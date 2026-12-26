package transfer

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
)

func TestAudioTransportClassification(t *testing.T) {
	for _, err := range []error{io.ErrUnexpectedEOF, syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ENETDOWN, syscall.EHOSTUNREACH} {
		if got := mediaTransportError(t.Context(), err); !errors.Is(got, ErrMediaInterrupted) || !errors.Is(got, err) {
			t.Errorf("transport error %v classified as %v", err, got)
		}
	}
	for _, err := range []error{nil, io.EOF, errors.New("certificate does not match"), errors.New("unknown PCM format"), syscall.EPIPE} {
		if got := mediaTransportError(t.Context(), err); got != err {
			t.Errorf("terminal error %v classified as %v", err, got)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := mediaTransportError(ctx, syscall.ECONNRESET); got != syscall.ECONNRESET {
		t.Errorf("cancelled connection classified as %v", got)
	}

}

func TestAudioRequiresSeparatePermission(t *testing.T) {
	a := NewAudioShare(func(_ context.Context, w io.Writer) error {
		_, e := w.Write([]byte("LLPCM 1 48000 2\n\x00\x00\x00\x00"))
		return e
	}, nil)
	req := httptest.NewRequest(http.MethodGet, "/v2/audio", nil)
	call := func(ep string) *httptest.ResponseRecorder { w := httptest.NewRecorder(); a.serve(ep, w, req); return w }
	if w := call("127.0.0.1:43134"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if e := a.Enable("127.0.0.1"); e != nil {
		t.Fatal(e)
	}
	if w := call("127.0.0.2:43134"); w.Code != 403 {
		t.Fatal(w.Code)
	}
	if w := call("127.0.0.1:43134"); w.Code != 200 || w.Header().Get("Content-Type") != pcmContent || !strings.HasPrefix(w.Body.String(), "LLPCM") {
		t.Fatal(w)
	}
	a.Stop()
	if w := call("127.0.0.1:43134"); w.Code != 403 {
		t.Fatal(w.Code)
	}
}
