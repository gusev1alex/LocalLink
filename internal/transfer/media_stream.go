package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
	"time"
)

var (
	ErrMediaInterrupted = errors.New("media transport interrupted")
	ErrMediaDenied      = errors.New("media access denied or revoked")
	ErrMediaBusy        = errors.New("media session still in use")
	errMediaIdle        = errors.New("no media received for 3 seconds")
)

const mediaEndHeader = "X-LocalLink-Stream-End"
const videoIdle = 3 * time.Second
const mediaHeaderTimeout = 12 * time.Second

func (w *streamWriter) end(request context.Context, captureErr error) bool {
	revoked := errors.Is(context.Cause(request), ErrMediaDenied)
	if !w.first {
		if revoked {
			http.Error(w.w, "media access revoked", http.StatusForbidden)
		}
		return revoked
	}
	switch {
	case revoked:
		w.w.Header().Set(mediaEndHeader, "revoked")
	case w.ctx.Err() != nil:
		w.w.Header().Set(mediaEndHeader, "stopped")
	case captureErr != nil:
		w.w.Header().Set(mediaEndHeader, "interrupted")
	default:
		w.w.Header().Set(mediaEndHeader, "ended")
	}
	return true
}

func mediaStatus(code int, detail error) error {
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: %w", ErrMediaDenied, detail)
	case http.StatusConflict:
		return fmt.Errorf("%w: %w", ErrMediaBusy, detail)
	default:
		return detail
	}
}

func mediaTransportError(ctx context.Context, err error) error {
	if errors.Is(context.Cause(ctx), errMediaIdle) {
		return fmt.Errorf("%w: %w", ErrMediaInterrupted, errMediaIdle)
	}
	if err == nil || ctx.Err() != nil {
		return err
	}
	var transport net.Error
	if errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ENETDOWN) || errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ECONNABORTED) ||
		(errors.As(err, &transport) && transport.Timeout()) {
		return fmt.Errorf("%w: %w", ErrMediaInterrupted, err)
	}
	return err
}

type mediaReader struct {
	body   io.Reader
	cancel context.CancelCauseFunc
	idle   time.Duration
}

func (r mediaReader) Read(b []byte) (int, error) {
	timer := time.AfterFunc(r.idle, func() { r.cancel(errMediaIdle) })
	defer timer.Stop()
	return r.body.Read(b)
}

func copyMedia(ctx context.Context, cancel context.CancelCauseFunc, dst io.Writer, resp *http.Response, idle time.Duration) error {
	var body io.Reader = resp.Body
	if idle > 0 {
		body = mediaReader{body, cancel, idle}
	}
	_, err := io.Copy(dst, body)
	// The server can signal revocation even after media headers have been sent.
	switch resp.Trailer.Get(mediaEndHeader) {
	case "revoked":
		return ErrMediaDenied
	case "interrupted":
		return ErrMediaInterrupted
	}
	return mediaTransportError(ctx, err)
}
