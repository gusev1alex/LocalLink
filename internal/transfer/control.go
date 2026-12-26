package transfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Control transports clicks, wheel ticks, held keys and bounded motion. No raw
// commands, scripts, clipboard, non-Shift modifiers, or remote enabling.
type Input struct {
	Kind      string `json:"kind"`
	X         uint16 `json:"x,omitempty"`
	Y         uint16 `json:"y,omitempty"`
	Key       uint16 `json:"key,omitempty"`
	Wheel     int16  `json:"wheel,omitempty"`
	Shift     bool   `json:"shift,omitempty"`
	DX        int16  `json:"dx,omitempty"`
	DY        int16  `json:"dy,omitempty"`
	traceCall *inputTraceCall
}

type inputTraceCall struct {
	trace     *Trace
	link, seq uint64
	kind      int64
}

func (e Input) TraceDriver(event string, a, b int64) {
	if e.traceCall != nil {
		call := e.traceCall
		call.trace.RecordFor(call.link, event, call.seq, call.kind, a, b)
	}
}

func (e Input) traceKind() int64 {
	switch e.Kind {
	case "key", "key-down", "key-up", "switch-layout":
		return 1
	case "move", "move-relative":
		return 2
	case "left", "right", "left-down", "left-up", "right-down", "right-up":
		return 3
	case "wheel":
		return 4
	case "gamepad":
		return 5
	default:
		return 0
	}
}

func (e Input) right() Access {
	switch e.Kind {
	case "key", "key-down", "key-up", "switch-layout":
		return AccessKeyboard
	case "gamepad":
		return AccessGamepad
	case "ping", "probe", "release":
		return AccessInput
	default:
		return AccessMouse
	}
}

func (e Input) Valid() bool {
	// X/Y and DX/DY carry signed stick axes. Wheel packs two 8-bit triggers.
	// Keep the system/Guide button and the reserved button disabled.
	if e.Kind == "gamepad" {
		return !e.Shift && e.Key&0x0c00 == 0
	}
	if e.Kind == "move-relative" {
		return e.X == 0 && e.Y == 0 && e.Key == 0 && e.Wheel == 0 && !e.Shift &&
			e.DX >= -512 && e.DX <= 512 && e.DY >= -512 && e.DY <= 512 && (e.DX != 0 || e.DY != 0)
	}
	if e.DX != 0 || e.DY != 0 {
		return false
	}
	switch e.Kind {
	case "probe", "ping", "release", "switch-layout":
		return e.X == 0 && e.Y == 0 && e.Key == 0 && e.Wheel == 0 && !e.Shift
	case "left", "right", "left-down", "left-up", "right-down", "right-up", "move":
		return e.Key == 0 && e.Wheel == 0 && !e.Shift
	case "wheel":
		return e.Key == 0 && e.Wheel != 0 && e.Wheel >= -480 && e.Wheel <= 480 && !e.Shift
	case "key", "key-down", "key-up":
		if e.Kind != "key" && e.Shift {
			return false
		}
		if e.Kind != "key" && e.Key == 0x10 {
			return e.X == 0 && e.Y == 0 && e.Wheel == 0
		}
		if e.X != 0 || e.Y != 0 || e.Wheel != 0 {
			return false
		}
		if (e.Key >= 0x30 && e.Key <= 0x39) || (e.Key >= 0x41 && e.Key <= 0x5a) {
			return true
		}
		switch e.Key {
		case 0x08, 0x09, 0x0d, 0x1b, 0x20, 0x25, 0x26, 0x27, 0x28, 0x2e:
			return true
		case 0xBA, 0xBB, 0xBC, 0xBD, 0xBE, 0xBF, 0xC0, 0xDB, 0xDC, 0xDD, 0xDE:
			return true
		}
	}
	return false
}

type Control struct {
	mu          sync.Mutex
	allow       string
	managed     bool
	owner       string
	legacyUntil time.Time
	now         func() time.Time
	handle      func(Input) error
	watchSeq    uint64
	releaseSeq  uint64
	lastInput   time.Time
	armed       bool
	held        Access
}

const inputKeepaliveLimit = 1500 * time.Millisecond

func NewControl(handle func(Input) error) *Control {
	return &Control{handle: handle, now: time.Now}
}
func (c *Control) Enable(host string) error {
	return c.enable(host, false)
}

// EnableTrusted is for a host profile explicitly opted into on Windows.
// Foreground-view check and key-release watchdogs still apply.
func (c *Control) EnableTrusted(host string) error {
	return c.enable(host, true)
}
func (c *Control) enable(host string, standing bool) error {
	ep, e := address(host)
	if e != nil {
		return e
	}
	var until time.Time
	if !standing {
		until = c.now().Add(5 * time.Minute)
	}
	c.enablePeer(ep, until)
	return nil
}

// EnableCertificate is a local grant for the paired certificate. Input still
// requires an active viewer with that certificate and stops on local revocation.
func (c *Control) EnableCertificate(pin string) { c.enablePeer(pin, time.Time{}) }

func (c *Control) enablePeer(peer string, legacyUntil time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releaseLocked()
	c.watchSeq++
	seq := c.watchSeq
	c.managed = false
	c.allow = peer
	c.legacyUntil = legacyUntil
	go c.watch(seq)
}

// Managed input is checked against the receiver policy and active viewer.
func (c *Control) EnableManaged() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releaseLocked()
	c.watchSeq++
	c.allow = ""
	c.legacyUntil = time.Time{}
	c.managed = true
	go c.watch(c.watchSeq)
}
func (c *Control) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.managed = false
	c.allow = ""
	c.legacyUntil = time.Time{}
	c.watchSeq++
	c.releaseLocked()
}
func (c *Control) releaseLocked() {
	c.releaseSeq++
	if c.armed && c.handle != nil {
		_ = c.handle(Input{Kind: "release"})
	}
	c.armed = false
	c.held = 0
	c.owner = ""
}
func (c *Control) watch(seq uint64) {
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		if !c.checkWatchdog(seq) {
			return
		}
	}
}

func (c *Control) checkWatchdog(seq uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.watchSeq != seq {
		return false
	}
	now := c.now()
	if !c.legacyUntil.IsZero() && !now.Before(c.legacyUntil) {
		c.releaseLocked()
		return false
	}
	if c.armed && now.Sub(c.lastInput) >= inputKeepaliveLimit {
		c.releaseLocked()
	}
	return true
}
func (c *Control) Release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.releaseLocked()
}

func (c *Control) enabledFor(peer string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.grantedLocked(peer, c.now())
}

func (c *Control) grantedLocked(peer string, now time.Time) bool {
	return peer != "" && (c.managed || c.allow == peer) && (c.legacyUntil.IsZero() || now.Before(c.legacyUntil))
}

func (c *Control) releaseDenied(permits func(string, Access) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.owner != "" && !permits(c.owner, c.held) {
		c.releaseLocked()
	}
}

func (c *Control) serve(ep string, screen *ScreenShare, w http.ResponseWriter, r *http.Request) {
	c.serveGranted(ep, screen, w, r, nil)
}

func (c *Control) serveGranted(ep string, screen *ScreenShare, w http.ResponseWriter, r *http.Request, receiver *PairReceiver) {
	var received time.Time
	if r.Header.Get(traceHeader) != "" {
		received = time.Now()
	}
	// Do not replay a delayed HTTP body after a loss of focus, watchdog
	// release, screen replacement, or a stop followed by a fresh grant.
	c.mu.Lock()
	generation := c.releaseSeq
	c.mu.Unlock()
	if r.ContentLength > 512 {
		http.Error(w, "input too large", http.StatusRequestEntityTooLarge)
		return
	}
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(2 * time.Second))
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
	dec.DisallowUnknownFields()
	var input Input
	if dec.Decode(&input) != nil || !input.Valid() {
		http.Error(w, "invalid input", http.StatusBadRequest)
		return
	}
	if e := dec.Decode(&struct{}{}); e != io.EOF {
		http.Error(w, "trailing input", http.StatusBadRequest)
		return
	}
	// Hold the policy lock until the control lock is acquired. This prevents
	// an already parsed request from being injected after local revocation.
	if receiver != nil {
		receiver.access.mu.Lock()
		if !receiver.permitsLocked(r, input.right()) {
			receiver.access.mu.Unlock()
			w.Header().Set("X-LocalLink-Input", "disabled")
			http.Error(w, "input type disabled", http.StatusForbidden)
			return
		}
		c.mu.Lock()
		receiver.access.mu.Unlock()
	} else {
		c.mu.Lock()
	}
	defer c.mu.Unlock()
	if r.Context().Err() != nil {
		http.Error(w, "control revoked", http.StatusForbidden)
		return
	}
	if generation != c.releaseSeq {
		w.Header().Set("X-LocalLink-Input", "disabled")
		http.Error(w, "input reset during transfer", http.StatusForbidden)
		return
	}
	now := c.now()
	if !c.grantedLocked(ep, now) {
		http.Error(w, "control not enabled on Windows", http.StatusForbidden)
		return
	}
	if input.Kind == "release" {
		if c.owner == ep {
			c.releaseLocked()
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if input.Kind != "probe" {
		var active, reserved bool
		if screen != nil {
			active, reserved = screen.inputViewState(ep)
		}
		if !active {
			if reserved {
				w.Header().Set("X-LocalLink-Input", "viewer-not-ready")
			}
			http.Error(w, "keep the screen viewer connected while controlling", http.StatusForbidden)
			return
		}
	}
	if input.Kind != "probe" {
		c.owner = ep
		c.lastInput = now
	}
	if input.Kind == "ping" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	// The client already coalesces motion. Each acknowledged relative delta counts.
	if c.handle == nil {
		http.Error(w, "control unavailable", http.StatusNotImplemented)
		return
	}
	trace := screen.activeTrace(ep, r.Header.Get(traceHeader))
	seq, _ := strconv.ParseUint(r.Header.Get("X-LocalLink-Trace-Seq"), 10, 64)
	kind, link := input.traceKind(), traceLink(r)
	if trace != nil && seq != 0 {
		trace.linkAt(received.Sub(trace.start).Nanoseconds(), link, "input_host_handler_entry", seq, kind, 0, 0)
		trace.RecordFor(link, "input_dispatch", seq, kind, 0, 0)
		input.traceCall = &inputTraceCall{trace: trace, link: link, seq: seq, kind: kind}
	}
	e := c.handle(input)
	if trace != nil && seq != 0 {
		trace.RecordFor(link, "input_return", seq, kind, int64(boolInt(e == nil)), 0)
		w.Header().Set("X-LocalLink-Trace-Time", strconv.FormatInt(trace.elapsed(), 10))
		w.Header().Set(traceEpochHeader, trace.epoch)
	}
	if e != nil {
		if errors.Is(e, ErrInputDisabled) {
			w.Header().Set("X-LocalLink-Input", "disabled")
			http.Error(w, e.Error(), http.StatusForbidden)
			return
		}
		http.Error(w, e.Error(), http.StatusConflict)
		return
	}
	if input.Kind == "gamepad" || strings.HasSuffix(input.Kind, "-down") {
		c.held |= input.right()
		c.armed = true
	}
	w.WriteHeader(http.StatusNoContent)
}

// ErrInputDisabled suppresses one class of events without dropping other grants.
var ErrInputDisabled = errors.New("этот вид ввода отключён")

type InputClient struct {
	v      Invite
	client *http.Client
}

func (d *Device) OpenControl(host string) (*InputClient, error) {
	return d.openControl(host, false)
}
func (d *Device) OpenDesktopControl(host string) (*InputClient, error) {
	return d.openControl(host, true)
}
func (d *Device) openControl(host string, desktop bool) (*InputClient, error) {

	connect := d.connectionTo
	if desktop {
		connect = d.desktopConnectionTo
	}
	v, c, e := connect(host)
	if e != nil {
		return nil, e
	}
	c.Timeout = 3 * time.Second
	return &InputClient{v, c}, nil
}
func (c *InputClient) Close() { c.client.CloseIdleConnections() }
func (c *InputClient) Send(ctx context.Context, input Input) error {
	if err := verifySelectedPeer(ctx, c.v.Pin); err != nil {
		return err
	}
	if !input.Valid() {
		return errors.New("неподдерживаемое действие")
	}
	body, _ := json.Marshal(input)
	req, e := http.NewRequestWithContext(ctx, "POST", "https://"+c.v.Endpoint+"/v2/control", bytes.NewReader(body))
	if e != nil {
		return e
	}
	req.Header.Set("Content-Type", "application/json")
	t := TraceFrom(ctx)
	var seq uint64
	var before int64
	if t != nil {
		seq = t.seq.Add(1)
		before = t.elapsed()
		t.setRequest(req)
		req.Header.Set("X-LocalLink-Trace-Seq", strconv.FormatUint(seq, 10))
		t.Record("input_send", seq, input.traceKind(), 0, 0)
	}
	r, e := c.client.Do(req)
	if e != nil {
		return mediaTransportError(ctx, e)
	}
	defer r.Body.Close()
	if t != nil {
		after := t.elapsed()
		t.Record("input_reply", seq, int64(r.StatusCode), after-before, 0)
		if host, e := strconv.ParseInt(r.Header.Get("X-LocalLink-Trace-Time"), 10, 64); e == nil && host >= 0 {
			t.clockSample(r.Header.Get(traceEpochHeader), host, before, after)
		}
	}
	if r.StatusCode != 204 {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 192))
		detail := fmt.Errorf("управление: %s (%s)", r.Status, bytes.TrimSpace(b))
		if r.StatusCode == http.StatusForbidden {
			switch r.Header.Get("X-LocalLink-Input") {
			case "disabled":
				return fmt.Errorf("%w: %w", ErrInputDisabled, detail)
			case "viewer-not-ready":
				return fmt.Errorf("%w: %w", ErrMediaInterrupted, detail)
			}
		}
		if r.StatusCode == http.StatusUnauthorized || r.StatusCode == http.StatusForbidden {
			return fmt.Errorf("%w: %w", ErrMediaDenied, detail)
		}
		return detail
	}
	return nil
}
