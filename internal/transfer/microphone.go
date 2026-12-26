package transfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync/atomic"
	"time"
)

const microphonePCM = "application/vnd.locallink.pcm-s16le-48000-mono"

// Microphone consumes PCM only. The client can never select a Windows device,
// change the system default or start a local recording on either end.
type Microphone struct {
	render func(context.Context, io.Reader) error
	active atomic.Bool
}

func NewMicrophone(render func(context.Context, io.Reader) error) *Microphone {
	return &Microphone{render: render}
}

func (p *PairReceiver) AllowMicrophone(m *Microphone) { p.microphone = m }

func (d *Device) LocalMicCable() (string, error) {
	var id string
	err := d.readSetting(d.Pin, "mic-cable", &id)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return id, err
}

func (d *Device) SetLocalMicCable(id string) error {
	return d.writeSetting(d.Pin, "mic-cable", id)
}

func (p *PairReceiver) addMicrophoneRoute(m *http.ServeMux) {
	m.HandleFunc("POST /v4/microphone", func(w http.ResponseWriter, r *http.Request) {
		// Abort unauthorized uploads immediately without draining the body.
		w.Header().Set("Connection", "close")
		_ = http.NewResponseController(w).EnableFullDuplex()
		p.withAccess(AccessScreen|AccessMicrophone, p.receiveMicrophone)(w, r)
	})
}

type micReader struct {
	ctx        context.Context
	stream     io.Reader
	controller *http.ResponseController
}

func (r micReader) Read(b []byte) (int, error) {
	_ = r.controller.SetReadDeadline(time.Now().Add(2 * time.Second))
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.stream.Read(b)
	if cause := r.ctx.Err(); cause != nil {
		return 0, cause
	}
	return n, err
}

func (p *PairReceiver) receiveMicrophone(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != microphonePCM {
		http.Error(w, "unsupported microphone format", http.StatusUnsupportedMediaType)
		return
	}
	m := p.microphone
	if m == nil || m.render == nil {
		http.Error(w, "Windows не поддерживает микрофон", http.StatusNotImplemented)
		return
	}
	_, pin, _ := remote(r)
	var viewing context.Context
	if p.managed() && p.video != nil {
		p.video.mu.Lock()
		if p.video.viewer == pin && p.video.streaming {
			viewing = p.video.viewing
		}
		p.video.mu.Unlock()
	}
	if viewing == nil || viewing.Err() != nil {
		http.Error(w, "для микрофона нужен активный просмотр и отдельное право", http.StatusForbidden)
		return
	}
	if !m.active.CompareAndSwap(false, true) {
		http.Error(w, "микрофон уже занят", http.StatusConflict)
		return
	}
	defer m.active.Store(false)
	ctx, cancel := context.WithCancel(r.Context())
	ctrl := http.NewResponseController(w)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		select {
		case <-viewing.Done():
			cancel()
		case <-ctx.Done():
		}
		_ = ctrl.SetReadDeadline(time.Now())
	}()
	trace := p.video.activeTrace(p.desktopPeer(r), r.Header.Get(traceHeader))
	link := traceLink(r)
	trace.RecordFor(link, "mic_host_start", 0, 0, 0, 0)
	var pcm io.Reader = micReader{ctx, r.Body, ctrl}
	if trace != nil {
		pcm = &tracePCMReader{Reader: pcm, trace: trace, event: "mic_host_receive", link: link}
	}
	err := m.render(withTraceStream(ctx, trace, link), pcm)
	trace.RecordFor(link, "mic_host_end", 0, int64(boolInt(err == nil)), 0, 0)
	cancel()
	<-stopped
	if errors.Is(context.Cause(r.Context()), ErrMediaDenied) || errors.Is(err, context.Canceled) {
		http.Error(w, "доступ к микрофону остановлен", http.StatusForbidden)
		return
	}
	if err != nil {
		http.Error(w, "проверь виртуальный аудиокабель в настройках Windows", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d *Device) SendMicrophone(ctx context.Context, host string, src io.Reader) error {
	v, c, err := d.desktopConnectionTo(host)
	if err != nil {
		return err
	}
	trace := d.ClientTrace("mac-mic")
	defer trace.Close()
	return sendMicrophone(WithTrace(ctx, trace), v, c, src)
}

func sendMicrophone(ctx context.Context, v Invite, c *http.Client, src io.Reader) error {
	defer c.CloseIdleConnections()
	if err := verifySelectedPeer(ctx, v.Pin); err != nil {
		return err
	}
	trace := TraceFrom(ctx)
	if trace != nil {
		src = &tracePCMReader{Reader: src, trace: trace, event: "mic_helper_upload_read"}
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "https://"+v.Endpoint+"/v4/microphone", src)
	if err != nil {
		return err
	}
	req.Close = true
	req.Header.Set("Content-Type", microphonePCM)
	if trace != nil {
		trace.setRequest(req)
	}
	trace.Record("mic_request", 0, 0, 0, 0)
	resp, err := c.Do(trace.watchRequest(req))
	if err != nil {
		return mediaTransportError(ctx, err)
	}
	defer resp.Body.Close()
	trace.Record("mic_response", 0, int64(resp.StatusCode), 0, 0)
	if resp.StatusCode != http.StatusNoContent {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 192))
		return mediaStatus(resp.StatusCode, fmt.Errorf("микрофон: %s (%s)", resp.Status, bytes.TrimSpace(detail)))
	}
	return nil
}
