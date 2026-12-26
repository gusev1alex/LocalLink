package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

const pcmContent = "application/vnd.locallink.pcm"

type AudioShare struct {
	mu      sync.Mutex
	allow   string
	managed bool
	capture Capture
	live    context.CancelFunc
	log     Message
}

func NewAudioShare(c Capture, log Message) *AudioShare { return &AudioShare{capture: c, log: log} }
func (a *AudioShare) Enable(host string) error {
	ep, e := address(host)
	if e != nil {
		return e
	}
	a.enablePeer(ep)
	return nil
}

func (a *AudioShare) EnableCertificate(pin string) { a.enablePeer(pin) }

func (a *AudioShare) enablePeer(peer string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.live != nil {
		a.live()
	}
	a.managed = false
	a.allow = peer
}
func (a *AudioShare) EnableManaged() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.managed = true
}
func (a *AudioShare) Stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.managed = false
	a.allow = ""
	if a.live != nil {
		a.live()
	}
}
func (a *AudioShare) enabledFor(peer string) bool {
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.managed || a.allow == peer
}

func (a *AudioShare) serve(ep string, w http.ResponseWriter, r *http.Request) {
	trace := TraceFrom(r.Context())
	a.mu.Lock()
	if r.Context().Err() != nil {
		a.mu.Unlock()
		return
	}
	if !a.managed && ep != a.allow {
		a.mu.Unlock()
		http.Error(w, "Windows audio sharing is off", http.StatusForbidden)
		return
	}
	if a.live != nil {
		a.mu.Unlock()
		http.Error(w, "audio already connected", http.StatusConflict)
		return
	}
	ctx, stop := context.WithCancel(r.Context())
	a.live = stop
	a.mu.Unlock()
	defer func() { stop(); a.mu.Lock(); a.live = nil; a.mu.Unlock() }()
	link := traceLink(r)
	trace.RecordFor(link, "audio_host_start", 0, 0, 0, 0)
	ctx = withTraceStream(ctx, trace, link)
	dst := &streamWriter{trace: trace, traceAudio: true, traceLink: link, ctx: ctx, w: w, ctrl: http.NewResponseController(w), media: pcmContent}
	if a.log != nil {
		a.log("Звук: подключилось доверенное устройство " + ep)
	}
	e := a.capture(ctx, dst)
	trace.RecordFor(link, "audio_host_end", 0, int64(boolInt(e == nil)), 0, 0)
	reported := dst.end(r.Context(), e)
	if a.log != nil && e != nil && !errors.Is(e, context.Canceled) {
		a.log("Звук: " + e.Error())
	}
	if !reported && r.Context().Err() == nil {
		detail := "Windows did not provide an active audio output"
		if e != nil {
			switch message := strings.ToLower(e.Error()); {
			case strings.Contains(message, "selected-render-device"), strings.Contains(message, "выход wasapi"):
				detail = "Сохранённый выход WASAPI недоступен. Выбери активный выход на Windows."
			case strings.Contains(message, "choose-a-supported"):
				detail = "Выбери на Windows выход WASAPI с поддерживаемым моно или стереоформатом."
			case strings.Contains(message, "нужен рабочий стол"):
				detail = e.Error()
			}
		}
		http.Error(w, detail, http.StatusServiceUnavailable)
	}
}
func (d *Device) ListenAudio(ctx context.Context, host string, dst io.Writer) error {
	v, c, e := d.desktopConnectionTo(host)
	if e != nil {
		return e
	}
	if err := verifySelectedPeer(ctx, v.Pin); err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	c.Transport.(*http.Transport).ResponseHeaderTimeout = mediaHeaderTimeout
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, e := http.NewRequestWithContext(ctx, "GET", "https://"+v.Endpoint+"/v2/audio", nil)
	if e != nil {
		return e
	}
	trace := d.ClientTrace("mac-audio")
	defer trace.Close()
	if trace != nil {
		trace.setRequest(req)
	}
	trace.Record("audio_request", 0, 0, 0, 0)
	r, e := c.Do(trace.watchRequest(req))
	if e != nil {
		return mediaTransportError(ctx, e)
	}
	defer r.Body.Close()
	trace.Record("audio_response", 0, int64(r.StatusCode), 0, 0)
	if r.StatusCode != 200 {
		why, _ := io.ReadAll(io.LimitReader(r.Body, 192))
		return mediaStatus(r.StatusCode, fmt.Errorf("звук: %d %s (%s)", r.StatusCode, http.StatusText(r.StatusCode), why))
	}
	if r.Header.Get("Content-Type") != pcmContent {
		return errors.New("неизвестный звуковой формат")
	}
	// WASAPI loopback can go quiet indefinitely while Windows is silent.
	if trace != nil {
		dst = &traceReceiveWriter{Writer: dst, trace: trace, tag: "audio"}
	}
	err := copyMedia(ctx, cancel, dst, r, 0)
	trace.Record("audio_client_end", 0, int64(boolInt(err == nil)), 0, 0)
	return err
}
