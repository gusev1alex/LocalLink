package transfer

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

type FileProgress struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Phase          string `json:"phase"`
	Bytes          int64  `json:"bytes"`
	Total          int64  `json:"total"`
	BytesPerSecond int64  `json:"bytes_per_second"`
}

type FileEvents func(FileProgress)

func (events FileEvents) emit(id, name, phase string, count, total int64) {
	if events != nil {
		events(FileProgress{ID: id, Name: name, Phase: phase, Bytes: count, Total: total})
	}
}

type fileRate struct {
	device *Device
	pin    string
	mu     sync.Mutex
	until  time.Time
	prefs  FileSettings
}

func (f *fileRate) read() FileSettings {
	f.mu.Lock()
	defer f.mu.Unlock()
	if now := time.Now(); now.After(f.until) {
		f.prefs = f.device.fileSettings(f.pin)
		f.until = now.Add(500 * time.Millisecond)
	}
	return f.prefs
}

type receiveFlow struct {
	rate fileRate
	pace pacer
}

type receiveFlows struct {
	device  *Device
	desktop func(string) bool
	local   bool
	events  FileEvents
	byPin   sync.Map
}

// ConfigureFiles applies local per-certificate rates on both receive routes.
// localRights is used by the Mac receiver; Windows keeps its host access policy.
// Configure before Listen.
func (p *PairReceiver) ConfigureFiles(desktop func(string) bool, localRights bool, events FileEvents) {
	p.fileFlows = &receiveFlows{device: p.device, desktop: desktop, local: localRights, events: events}
}

func (f *receiveFlows) forRequest(r *http.Request) *receiveFlow {
	_, pin, _ := remote(r)
	if prior, ok := f.byPin.Load(pin); ok {
		return prior.(*receiveFlow)
	}
	flow := &receiveFlow{rate: fileRate{device: f.device, pin: pin}}
	flow.pace.limit = func() int64 {
		settings := flow.rate.read()
		return EffectiveRate(settings.ReceiveKiB, f.desktop != nil && f.desktop(pin))
	}
	actual, _ := f.byPin.LoadOrStore(pin, flow)
	return actual.(*receiveFlow)
}

var errReceiveRevoked = errors.New("file receive permission revoked")

func (d *Device) SendFiles(ctx context.Context, host string, files []string, log Message, desktop func(string) bool, events FileEvents) error {
	v, c, err := d.connectionTo(host)
	if err != nil {
		return err
	}
	return d.sendPaired(ctx, c, v, files, log, desktop, events)
}

func (d *Device) sendPaired(ctx context.Context, c *http.Client, v Invite, files []string, log Message, desktop func(string) bool, events FileEvents) error {
	if err := verifySelectedPeer(ctx, v.Pin); err != nil {
		return err
	}
	rate := &fileRate{device: d, pin: v.Pin}
	if !d.hasPin(v.Pin) || !d.allowsOutgoing(v.Pin) {
		return errSendRevoked
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !d.hasPin(v.Pin) || !d.allowsOutgoing(v.Pin) {
					cancel(errSendRevoked)
					return
				}
			}
		}
	}()
	err := d.sendWithPace(ctx, c, v, files, log, &pacer{limit: func() int64 {
		settings := rate.read()
		return EffectiveRate(settings.SendKiB, desktop != nil && desktop(v.Pin))
	}}, events)
	if errors.Is(context.Cause(ctx), errSendRevoked) {
		return errSendRevoked
	}
	return err
}

var errSendRevoked = errors.New("право отправки на это устройство отозвано")

// Shutdown may race the last accepted connection. Registering a handler
// and closing admission use the same lock, so no Add races a zero-count Wait.
type fileHandlers struct {
	mu     sync.Mutex
	closed bool
	active sync.WaitGroup
}

func (h *fileHandlers) wrap(serve http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			http.Error(w, "file receiver closed", http.StatusServiceUnavailable)
			return
		}
		h.active.Add(1)
		h.mu.Unlock()
		defer h.active.Done()
		serve(w, r)
	}
}

func (h *fileHandlers) finish() {
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.active.Wait()
}
