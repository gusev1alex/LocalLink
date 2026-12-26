package transfer

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const traceHeader = "X-LocalLink-Trace"
const traceLinkHeader = "X-LocalLink-Trace-Link"
const traceEpochHeader = "X-LocalLink-Trace-Epoch"
const traceSegmentBytes = 4 << 20

type traceKey struct{}
type traceLinkKey struct{}

func withTraceStream(ctx context.Context, t *Trace, link uint64) context.Context {
	if t == nil {
		return ctx
	}
	return context.WithValue(WithTrace(ctx, t), traceLinkKey{}, link)
}
func TraceStreamLink(ctx context.Context) uint64 {
	link, _ := ctx.Value(traceLinkKey{}).(uint64)
	return link
}
func (t *Trace) RecordDelayed(link uint64, event string, seq uint64, a, b, c int64, delay time.Duration) {
	if t != nil {
		t.linkAt(t.elapsed()-delay.Nanoseconds(), link, event, seq, a, b, c)
	}
}

type traceEvent struct {
	Session string `json:"session"`
	Role    string `json:"role"`
	At      int64  `json:"mono_ns"`
	Event   string `json:"event"`
	Seq     uint64 `json:"seq,omitempty"`
	A       int64  `json:"a,omitempty"`
	B       int64  `json:"b,omitempty"`
	C       int64  `json:"c,omitempty"`
	Epoch   string `json:"epoch,omitempty"`
	Link    uint64 `json:"link,omitempty"`
}

type Trace struct {
	snapshot   atomic.Value
	id, role   string
	start      time.Time
	queue      chan traceEvent
	done, stop chan struct{}
	once       sync.Once
	stopped    atomic.Bool
	dropped    atomic.Uint64
	seq        atomic.Uint64
	epoch      string
	link       uint64
	lastAnchor atomic.Int64
}

func validTraceID(id string) bool {
	if len(id) != 32 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (d *Device) trace(id, role string) *Trace {
	if !validTraceID(id) {
		return nil
	}
	dir := filepath.Join(d.dir, "diagnostics")
	if CheckLocalPath(dir) != nil || os.MkdirAll(dir, 0700) != nil {
		return nil
	}
	if role == "host" && !tracePermitted(id) {
		marker := filepath.Join(d.dir, "diagnostics-session")
		if CheckLocalPath(marker) != nil {
			return nil
		}
		f, err := os.Open(marker)
		if err != nil {
			return nil
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			f.Close()
			return nil
		}
		b, err := io.ReadAll(io.LimitReader(f, 65))
		f.Close()
		if err != nil || strings.TrimSpace(string(b)) != id {
			return nil
		}
	}
	// Keep a fixed disk budget even when the approved peer reconnects.
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) >= 96 {
		return nil
	}
	t := &Trace{id: id, role: role, start: time.Now(), queue: make(chan traceEvent, 1024), done: make(chan struct{}), stop: make(chan struct{})}
	var nonce [8]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return nil
	}
	token := hex.EncodeToString(nonce[:])
	if role == "host" {
		t.epoch = token
	} else {
		t.link, _ = strconv.ParseUint(os.Getenv("LOCALLINK_TRACE_LINK"), 10, 52)
	}
	prefix := filepath.Join(dir, id+"-"+role+"-"+token)
	first, e := os.OpenFile(prefix+"-0.ndjson.gz", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return nil
	}
	go t.write(prefix, first)
	return t
}

func (d *Device) ClientTrace(role string) *Trace {
	if role != "mac-video" && role != "mac-input" && role != "mac-audio" && role != "mac-mic" {
		return nil
	}
	return d.trace(os.Getenv("LOCALLINK_TRACE_ID"), role)
}

func WithTrace(ctx context.Context, t *Trace) context.Context {
	if t == nil {
		return ctx
	}
	return context.WithValue(ctx, traceKey{}, t)
}
func TraceFrom(ctx context.Context) *Trace {
	t, _ := ctx.Value(traceKey{}).(*Trace)
	return t
}
func traceLink(r *http.Request) uint64 {
	value, _ := strconv.ParseUint(r.Header.Get(traceLinkHeader), 10, 52)
	return value
}
func (t *Trace) setRequest(r *http.Request) {
	if os.Getenv("LOCALLINK_TRACE_LOCAL_ONLY") == "1" {
		return
	}
	r.Header.Set(traceHeader, t.id)
	if t.link != 0 {
		r.Header.Set(traceLinkHeader, strconv.FormatUint(t.link, 10))
	}
}
func (t *Trace) linkAt(at int64, link uint64, event string, seq uint64, a, b, c int64) {
	if t == nil || t.stopped.Load() {
		return
	}
	t.enqueue(traceEvent{Session: t.id, Role: t.role, At: at, Event: event, Seq: seq, A: a, B: b, C: c, Link: link})
}
func (t *Trace) RecordFor(link uint64, event string, seq uint64, a, b, c int64) {
	if t != nil {
		t.linkAt(t.elapsed(), link, event, seq, a, b, c)
	}
}

func (t *Trace) elapsed() int64 { return time.Since(t.start).Nanoseconds() }
func (t *Trace) Record(event string, seq uint64, a, b, c int64) {
	if t == nil || t.stopped.Load() {
		return
	}
	t.recordAt(t.elapsed(), event, seq, a, b, c)
}

func (t *Trace) recordAt(at int64, event string, seq uint64, a, b, c int64) {
	if t == nil || t.stopped.Load() {
		return
	}
	t.enqueue(traceEvent{Session: t.id, Role: t.role, At: at, Event: event, Seq: seq, A: a, B: b, C: c, Link: t.link})
	// These anchors compare processes on the same Mac. Network time is
	// calibrated separately by the pinned byte-free clock request.
	if t.link != 0 {
		prev := t.lastAnchor.Load()
		if (prev == 0 || at-prev > int64(time.Second)) && t.lastAnchor.CompareAndSwap(prev, max(1, at)) {
			now := time.Now()
			t.enqueue(traceEvent{Session: t.id, Role: t.role, At: now.Sub(t.start).Nanoseconds(), Event: "local_clock_anchor", A: now.UnixNano(), Link: t.link})
		}
	}
}
func (t *Trace) enqueue(e traceEvent) {
	select {
	case t.queue <- e:
	default:
		t.dropped.Add(1)
	}
}
func (t *Trace) Close() {
	if t == nil {
		return
	}
	t.once.Do(func() { t.stopped.Store(true); close(t.stop) })
	<-t.done
}
func (t *Trace) write(prefix string, f *os.File) {
	defer close(t.done)
	defer t.stopped.Store(true)
	var live liveCounters
	segment, n := 0, 0
	z := gzip.NewWriter(f)
	defer func() { z.Close(); f.Close() }()
	put := func(e traceEvent) bool {
		if t.role == "host" {
			e.Epoch = t.epoch
			live.observe(t, e)
		}
		b, err := json.Marshal(e)
		if err != nil {
			return false
		}
		_, err = z.Write(append(b, '\n'))
		n += len(b) + 1
		return err == nil
	}
	summary := func() {
		put(traceEvent{Session: t.id, Role: t.role, At: t.elapsed(), Event: "log_dropped_total", A: int64(t.dropped.Load()), Link: t.link})
	}
	for {
		select {
		case <-t.stop:
			for len(t.queue) > 0 {
				e := <-t.queue
				if n >= traceSegmentBytes {
					t.dropped.Add(1)
					continue
				}
				if !put(e) {
					return
				}
			}
			summary()
			return
		case e := <-t.queue:
			if n >= traceSegmentBytes {
				if segment == 3 {
					t.dropped.Add(1)
					continue
				}
				z.Close()
				f.Close()
				segment++
				next, err := os.OpenFile(prefix+"-"+string(rune('0'+segment))+".ndjson.gz", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
				if err != nil {
					return
				}
				f = next
				z = gzip.NewWriter(f)
				n = 0
			}
			if !put(e) {
				return
			}
		}
	}
}

type traceReceiveWriter struct {
	io.Writer
	trace *Trace
	seq   uint64
	count int64
	tag   string
	aud   *traceAUD
}

func (w *traceReceiveWriter) Write(b []byte) (int, error) {
	w.seq++
	if w.tag == "" {
		w.tag = "video"
	}
	w.trace.Record(w.tag+"_receive_chunk", w.seq, int64(len(b)), w.count, 0)
	if w.aud != nil {
		w.aud.feed(b, w.trace, "video_rx_au")
	}
	n, e := w.Writer.Write(b)
	w.trace.Record(w.tag+"_pipe_write", w.seq, int64(n), w.count, 0)
	w.count += int64(n)
	return n, e
}

// Scan only Annex B delimiter headers. No bytes from the stream are retained
// on disk. Offsets and ordinals are local to a single HTTP video connection.
type traceAUD struct {
	filler           int
	ended            bool
	hevc             bool
	offset, previous int64
	zeroes           int
	header           bool
	prefix           int64
	seq              uint64
}

func (a *traceAUD) feed(b []byte, t *Trace, label string) {
	for _, v := range b {
		if a.filler > 0 {
			// H.264 and HEVC use distinct headers and six ff bytes followed by trailing bits.
			if a.filler == 8 && v == 1 || a.filler >= 2 && a.filler <= 7 && v == 255 {
				a.filler--
			} else {
				if a.filler == 1 && v == 128 && a.seq > 0 && !a.ended {
					t.Record(label+"_end", a.seq, a.offset+1-a.previous, a.previous, 0)
					a.ended = true
				}
				a.filler = 0
			}
		}
		if a.header {
			a.header = false
			isAUD := (!a.hevc && v&31 == 9) || (a.hevc && (v>>1)&63 == 35)
			if !a.hevc && v == 12 {
				a.filler = 7
			} else if a.hevc && v == 76 {
				a.filler = 8
			}
			if isAUD {
				if a.seq != 0 && !a.ended {
					t.Record(label+"_end", a.seq, a.prefix-a.previous, a.previous, 0)
				}
				a.ended = false
				a.seq++
				t.Record(label+"_start", a.seq, a.prefix, 0, 0)
				a.previous = a.prefix
			}
		}
		switch {
		case v == 0:
			a.zeroes = min(3, a.zeroes+1)
		case v == 1 && a.zeroes >= 2:
			a.prefix = a.offset - int64(a.zeroes)
			a.header = true
			a.zeroes = 0
		default:
			a.zeroes = 0
		}
		a.offset++
	}
}

type tracePCMReader struct {
	io.Reader
	trace  *Trace
	event  string
	seq    uint64
	offset int64
	link   uint64
}

func (r *tracePCMReader) Read(b []byte) (int, error) {
	n, err := r.Reader.Read(b)
	if n > 0 {
		r.seq++
		if r.link == 0 {
			r.trace.Record(r.event, r.seq, int64(n), r.offset, 0)
		} else {
			r.trace.RecordFor(r.link, r.event, r.seq, int64(n), r.offset, 0)
		}
		r.offset += int64(n)
	}
	return n, err
}

func (t *Trace) clockSample(epoch string, host, before, after int64) {
	if len(epoch) != 16 {
		return
	}
	if _, err := hex.DecodeString(epoch); err != nil {
		return
	}
	t.enqueue(traceEvent{Session: t.id, Role: t.role, At: after, Event: "clock_sample", A: host - (before + (after-before)/2), B: (after - before + 1) / 2, C: host, Epoch: epoch, Link: t.link})
}

// Hook only diagnostic requests. The callbacks never keep addresses or errors.
func (t *Trace) watchRequest(req *http.Request) *http.Request {
	if t == nil {
		return req
	}
	callbacks := &httptrace.ClientTrace{
		ConnectStart:      func(_, _ string) { t.Record("tcp_connect_start", 0, 0, 0, 0) },
		ConnectDone:       func(_, _ string, err error) { t.Record("tcp_connect_done", 0, int64(boolInt(err == nil)), 0, 0) },
		TLSHandshakeStart: func() { t.Record("tls_start", 0, 0, 0, 0) },
		TLSHandshakeDone:  func(_ tls.ConnectionState, err error) { t.Record("tls_done", 0, int64(boolInt(err == nil)), 0, 0) },
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			t.Record("http_request_written", 0, int64(boolInt(info.Err == nil)), 0, 0)
		},
	}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), callbacks))
}
