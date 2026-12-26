package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Capture is supplied by the platform and must stop on context cancellation.
// It writes H.264 Annex B with access-unit delimiters, SPS/PPS and regular IDRs.
type Capture func(context.Context, io.Writer) error

type VideoMode string

const (
	Video1080         VideoMode = "1080p60"
	VideoMain10       VideoMode = "1440p165-main10"
	VideoMain10Compat VideoMode = "1440p165-main10-from8"
)

func (m VideoMode) mediaType() string {
	if m == VideoMain10 || m == VideoMain10Compat {
		return "video/h265"
	}
	return "video/h264"
}
func (m VideoMode) valid() bool { return m == Video1080 || m == VideoMain10 || m == VideoMain10Compat }

type ModeCapture func(context.Context, VideoMode, io.Writer) error

type ScreenShare struct {
	trace     *Trace
	mu        sync.Mutex
	allow     string
	managed   bool
	viewer    string
	viewerPin string
	streaming bool
	viewing   context.Context
	capture   ModeCapture
	profiles  ProfileCapture
	stop      context.CancelFunc
	attempt   uint64
	log       Message
	onEnd     func()
}

func NewScreenShare(c Capture, log Message) *ScreenShare {
	return NewModeScreenShare(func(ctx context.Context, m VideoMode, w io.Writer) error {
		if m != Video1080 {
			return errors.New("video mode unsupported")
		}
		return c(ctx, w)
	}, log)
}
func NewModeScreenShare(c ModeCapture, log Message) *ScreenShare {
	return &ScreenShare{capture: c, log: log}
}

// Configure before the listener starts.
func (s *ScreenShare) CaptureProfiles(c ProfileCapture) { s.profiles = c }

func (s *ScreenShare) OnEnd(f func()) { s.onEnd = f }
func (s *ScreenShare) Enable(host string) error {
	ep, e := address(host)
	if e != nil {
		return e
	}
	s.enablePeer(ep)
	return nil
}

func (s *ScreenShare) EnableCertificate(pin string) { s.enablePeer(pin) }

func (s *ScreenShare) enablePeer(peer string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil {
		s.stop()
	}
	s.managed = false
	s.allow = peer
}

// Managed screen requests are authorized by the receiver's device policy.
func (s *ScreenShare) EnableManaged() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.managed = true
}
func (s *ScreenShare) enabledFor(peer string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.managed || s.allow == peer
}

func (s *ScreenShare) IsViewing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewer != "" && s.viewing != nil && s.viewing.Err() == nil
}
func (s *ScreenShare) IsStreaming() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.streaming && s.viewing != nil && s.viewing.Err() == nil
}

func (s *ScreenShare) ViewingDevice(pin string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return pin != "" && pin == s.viewerPin && s.viewing != nil && s.viewing.Err() == nil
}
func (s *ScreenShare) ActiveFor(ep string) bool {
	active, _ := s.inputViewState(ep)
	return active
}

func (s *ScreenShare) inputViewState(ep string) (active, reserved bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reserved = ep != "" && ep == s.viewer && s.viewing != nil && s.viewing.Err() == nil
	return reserved && s.streaming, reserved
}
func (s *ScreenShare) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.managed = false
	s.allow = ""
	s.viewer = ""
	if s.stop != nil {
		s.stop()
	}
}

type tailMarkerKey struct{}

func WithAUTail(ctx context.Context) context.Context {
	return context.WithValue(ctx, tailMarkerKey{}, true)
}
func HasAUTail(ctx context.Context) bool { return ctx.Value(tailMarkerKey{}) == true }

type streamWriter struct {
	trace      *Trace
	traceSeq   uint64
	traceBytes int64
	traceAudio bool
	traceLink  uint64
	aud        *traceAUD
	ctx        context.Context
	w          http.ResponseWriter
	ctrl       *http.ResponseController
	first      bool
	media      string
	onFirst    func()
}

// LiveVideo is implemented only by the authenticated, exclusive viewer.
// Status queries and diagnostic encodes must never change the desktop.
func (w *streamWriter) LiveVideo() bool { return strings.HasPrefix(w.media, "video/") }

// Label the pipeline before the capture writes its first bytes.
func (w *streamWriter) Label(pipeline string) {
	if !w.first {
		w.w.Header().Set("X-LocalLink-Pipeline", pipeline)
	}
}
func (w *streamWriter) Write(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	// Fail a stalled media socket rather than building up seconds of stale frames.
	deadline := 1200 * time.Millisecond
	if !w.first {
		deadline = 4 * time.Second
	}
	_ = w.ctrl.SetWriteDeadline(time.Now().Add(deadline))
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	first := !w.first
	if first {
		w.first = true
		w.w.Header().Set("Content-Type", w.media)
		if strings.HasPrefix(w.media, "video/") {
			w.w.Header().Set("X-LocalLink-RTT", "1")
		}
		w.w.Header().Set("Cache-Control", "no-store")
		w.w.Header().Add("Trailer", mediaEndHeader)
		w.w.WriteHeader(http.StatusOK)
	}
	label := "video"
	if w.trace != nil {
		if w.traceAudio {
			label = "audio"
		}
		w.traceSeq++
		if w.aud != nil {
			w.aud.feed(b, w.trace, "video_tx_au")
		}
		w.trace.RecordFor(w.traceLink, label+"_send_chunk", w.traceSeq, int64(len(b)), w.traceBytes, 0)
	}
	n, e := w.w.Write(b)
	if e == nil {
		e = w.ctrl.Flush()
	}
	if w.trace != nil {
		w.trace.RecordFor(w.traceLink, label+"_flush_chunk", w.traceSeq, int64(n), w.traceBytes, int64(boolInt(e == nil)))
		w.traceBytes += int64(n)
	}
	if first && e == nil && w.onFirst != nil {
		w.onFirst()
	}
	return n, e
}
func (s *ScreenShare) serve(ep string, w http.ResponseWriter, r *http.Request, custom bool, device ...*Device) {
	s.mu.Lock()
	if r.Context().Err() != nil {
		s.mu.Unlock()
		return
	}
	if !s.managed && ep != s.allow {
		s.mu.Unlock()
		http.Error(w, "screen sharing not enabled for this device", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodHead {
		_, pin, ok := remote(r)
		live := ok && pin != "" && pin == s.viewerPin && s.streaming && s.viewing != nil && s.viewing.Err() == nil
		if t := s.trace; live && t != nil && r.Header.Get(traceHeader) == t.id {
			w.Header().Set("X-LocalLink-Trace-Time", strconv.FormatInt(t.elapsed(), 10))
			w.Header().Set(traceEpochHeader, t.epoch)
			if value, ok := t.snapshot.Load().(string); ok {
				w.Header().Set("X-LocalLink-Stats", value)
			}
		}
		s.mu.Unlock()
		if !live {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	mode := VideoMode(r.URL.Query().Get("mode"))
	if mode == "" {
		mode = Video1080
	}
	var capture Capture
	var media string
	if custom {
		if s.profiles == nil {
			s.mu.Unlock()
			http.Error(w, "custom profiles are unavailable on this host", http.StatusNotImplemented)
			return
		}
		profile, err := DecodeVideoProfile(r.URL.Query().Get("profile"))
		if err != nil {
			s.mu.Unlock()
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		media = profile.mediaType()
		capture = func(ctx context.Context, w io.Writer) error { return s.profiles(ctx, profile, w) }
	} else {
		if !mode.valid() {
			s.mu.Unlock()
			http.Error(w, "unknown video mode", http.StatusBadRequest)
			return
		}
		media = mode.mediaType()
		capture = func(ctx context.Context, w io.Writer) error { return s.capture(ctx, mode, w) }
	}
	if s.stop != nil {
		s.mu.Unlock()
		http.Error(w, "screen already has a viewer", http.StatusConflict)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	s.stop = cancel
	probe := r.URL.Path == "/v3/video-profile"
	if !probe {
		s.viewer = ep
		_, s.viewerPin, _ = remote(r)
		s.viewing = ctx
	}
	s.attempt++
	session := s.attempt
	s.mu.Unlock()
	released := make(chan struct{})
	context.AfterFunc(ctx, func() {
		defer close(released)
		if !probe && s.onEnd != nil {
			s.onEnd()
		}
	})
	defer func() {
		cancel()
		// Reserve the slot until the old viewer's held input has been released.
		<-released
		s.mu.Lock()
		if s.attempt == session {
			s.viewer, s.viewerPin, s.viewing, s.stop = "", "", nil, nil
			s.streaming = false
		}
		s.mu.Unlock()
	}()
	if probe {
		serveVideoProbe(ctx, capture, w)
		return
	}
	var trace *Trace
	if len(device) > 0 && device[0] != nil {
		trace = device[0].trace(r.Header.Get(traceHeader), "host")
	}
	if trace != nil {
		s.mu.Lock()
		s.trace = trace
		s.mu.Unlock()
		defer func() { s.mu.Lock(); s.trace = nil; s.mu.Unlock(); trace.Close() }()
		ctx = WithTrace(ctx, trace)
		w.Header().Set(traceHeader, trace.id)
		w.Header().Set(traceEpochHeader, trace.epoch)
		trace.RecordFor(traceLink(r), "video_host_start", 0, 0, 0, 0)
	}
	dst := &streamWriter{trace: trace, traceLink: traceLink(r), ctx: ctx, w: w, ctrl: http.NewResponseController(w), media: media, onFirst: func() {
		s.mu.Lock()
		s.streaming = true
		s.mu.Unlock()
	}}
	if s.log != nil {
		s.log("Видео: подключился " + ep)
	}
	if trace != nil {
		dst.aud = &traceAUD{hevc: media == VideoMain10.mediaType()}
	}
	if r.Header.Get("X-LocalLink-AU-Tail") == "filler-v1" {
		ctx = WithAUTail(ctx)
	}
	err := capture(ctx, dst)
	trace.Record("video_host_end", 0, int64(boolInt(err == nil)), 0, 0)
	reported := dst.end(r.Context(), err)
	if err != nil && !errors.Is(err, context.Canceled) && s.log != nil {
		s.log("Видео: " + err.Error())
	}
	if !reported {
		status := http.StatusServiceUnavailable
		if errors.Is(err, ErrMediaInterrupted) {
			status = http.StatusBadGateway
		}
		http.Error(w, screenProblem(err), status)
	}
	if s.log != nil {
		s.log("Видео: просмотр завершён")
	}
}
func screenProblem(e error) string {
	if e == nil {
		return "Windows did not produce a video frame"
	}
	var unavailable CaptureUnavailable
	if errors.As(e, &unavailable) {
		return unavailable.Error()
	}
	v := strings.ToLower(e.Error())
	switch {
	case strings.Contains(v, "cpu supports") || strings.Contains(v, "нет активного дисплея") ||
		strings.Contains(v, "нужен доступный рабочий стол") || strings.Contains(v, "выход dxgi") ||
		strings.Contains(v, "режим sdr"):
		return e.Error()
	case strings.Contains(v, "failed to enumerate dxgi output"):
		return "Выбранный выход DXGI отсутствует на адаптере захвата Windows. Проверь индекс в настройках видео"
	case strings.Contains(v, "requested output format unavailable") || strings.Contains(v, "unexpected texture output format"):
		return "DXGI не предоставил формат Main 10 (no 8-bit fallback)."
	case strings.Contains(v, "10 bit encode not supported"):
		return "NVENC не принял формат 10 бит."
	case strings.Contains(v, "minimum required nvidia driver") || strings.Contains(v, "nvenc api version"):
		return "Драйвер NVIDIA несовместим с этой версией NVENC."
	case strings.Contains(v, "cannot load nvencode") || strings.Contains(v, "cannot load nvcuda") ||
		strings.Contains(v, "no nvenc capable devices") || strings.Contains(v, "does not support nvenc"):
		return "Кодировщик NVIDIA недоступен. Выбери на Mac профиль H.264 с CPU до 1080p60 или проверь GPU и драйвер Windows."
	case strings.Contains(v, "h264_mf") || strings.Contains(v, "media foundation"):
		return "Media Foundation не смог запустить H.264 на CPU."
	case strings.Contains(v, "access denied") || strings.Contains(v, "80070005"):
		return "DXGI desktop capture is not available in the active Windows session"
	case strings.Contains(v, "selected output not supported") || strings.Contains(v, "failed duplicating output"):
		return "DXGI не смог захватить выбранный выход. Проверь поддержку Desktop Duplication у установленного драйвера и активную локальную сессию."
	}
	return "Захват Windows не дал кадров. Подробности в журнале хоста."
}
func (d *Device) Watch(ctx context.Context, host string, dst io.Writer) error {
	return d.WatchMode(ctx, host, Video1080, dst)
}
func (d *Device) WatchMode(ctx context.Context, host string, mode VideoMode, dst io.Writer) error {
	return d.WatchWithReport(ctx, host, mode, dst, nil)
}
func (d *Device) WatchWithReport(ctx context.Context, host string, mode VideoMode, dst io.Writer, report Message) error {
	return d.watchOn(ctx, host, mode, dst, report, false, nil)
}
func (d *Device) WatchDesktop(ctx context.Context, host string, mode VideoMode, dst io.Writer, report Message) error {
	return d.watchOn(ctx, host, mode, dst, report, true, nil)
}
func (d *Device) watchOn(ctx context.Context, host string, mode VideoMode, dst io.Writer, report Message, desktop bool, profile *VideoProfile) error {
	if profile == nil && !mode.valid() {
		return errors.New("неизвестный видеорежим")
	}

	connect := d.connectionTo
	if desktop {
		connect = d.desktopConnectionTo
	}
	v, c, e := connect(host)
	if e != nil {
		return e
	}
	if err := verifySelectedPeer(ctx, v.Pin); err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	// Windows may need a short startup wait for a virtual output followed
	// by encoder initialization. This deadline ends with the HTTP headers.
	c.Transport.(*http.Transport).ResponseHeaderTimeout = 16 * time.Second
	route := "/v2/screen?mode=" + string(mode)
	media := mode.mediaType()
	if profile != nil {
		data, _ := json.Marshal(profile)
		route = "/v3/screen?profile=" + url.QueryEscape(string(data))
		media = profile.mediaType()
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, e := http.NewRequestWithContext(ctx, "GET", "https://"+v.Endpoint+route, nil)
	if e != nil {
		return e
	}
	if HasAUTail(ctx) {
		req.Header.Set("X-LocalLink-AU-Tail", "filler-v1")
	}
	trace := d.ClientTrace("mac-video")
	defer trace.Close()
	if trace != nil {
		trace.setRequest(req)
		ctx = WithTrace(ctx, trace)
	}
	trace.Record("video_request", 0, 0, 0, 0)
	resp, e := c.Do(trace.watchRequest(req))
	if e != nil {
		return mediaTransportError(ctx, e)
	}
	defer resp.Body.Close()
	trace.Record("video_response", 0, int64(resp.StatusCode), 0, 0)
	if profile != nil && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented) {
		return errors.New("Windows не поддерживает собственные профили. Выбери готовый режим или обнови хост.")
	}
	if resp.StatusCode != 200 {
		why, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if resp.StatusCode == http.StatusBadGateway {
			return fmt.Errorf("%w: %s", ErrMediaInterrupted, strings.TrimSpace(string(why)))
		}
		if resp.StatusCode == http.StatusServiceUnavailable {
			return fmt.Errorf("%w: %s", ErrVideoProfile, strings.TrimSpace(string(why)))
		}
		return mediaStatus(resp.StatusCode, fmt.Errorf("видео: %s (%s)", resp.Status, string(why)))
	}
	if resp.Header.Get("Content-Type") != media {
		return errors.New("unknown video content type")
	}
	if trace != nil {
		dst = &traceReceiveWriter{Writer: dst, trace: trace, aud: &traceAUD{hevc: media == VideoMain10.mediaType()}}
		trace.Record("host_trace_accepted", 0, int64(boolInt(resp.Header.Get(traceHeader) == trace.id)), 0, 0)
	}
	if report != nil || trace != nil {
		if report == nil {
			report = func(string) {}
		}
		pipeline := resp.Header.Get("X-LocalLink-Pipeline")
		if pipeline == "" || len(pipeline) > 128 {
			pipeline = "unknown"
		}
		report("pipeline=" + pipeline)
		if resp.Header.Get("X-LocalLink-RTT") == "1" {
			finish := sampleVideoRTT(ctx, c, v.Endpoint, report)
			defer finish()
		}
	}
	err := copyMedia(ctx, cancel, dst, resp, videoIdle)
	trace.Record("video_client_end", 0, int64(boolInt(err == nil)), 0, 0)
	return err
}

// CaptureUnavailable is a user-facing host readiness error safe to send to
// an authenticated viewer. Driver details and local paths belong in host logs.
type CaptureUnavailable string

func (e CaptureUnavailable) Error() string { return string(e) }

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *ScreenShare) activeTrace(peer, id string) *Trace {
	if s == nil || id == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.streaming && s.viewer == peer && s.trace != nil && s.trace.id == id {
		return s.trace
	}
	return nil
}

// ReserveHostUpdate is used only immediately before the host window is destroyed.
// Stop admitting incoming file requests and desktop sessions together.
func ReserveHostUpdate(p *PairReceiver, s *ScreenShare) bool {
	if p != nil && !p.fileGate.TryLock() {
		return false
	}
	if s != nil && !s.ReserveUpdate() {
		if p != nil {
			p.fileGate.Unlock()
		}
		return false
	}
	return true
}

// ReserveUpdate prevents a new viewer from racing an idle-only host shutdown.
func (s *ScreenShare) ReserveUpdate() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.viewer != "" && s.viewing != nil && s.viewing.Err() == nil {
		return false
	}
	s.managed = false
	s.allow = ""
	return true
}
