package transfer

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"sync/atomic"
	"time"
)

// Isolate application RTT from the media socket, input execution and file I/O.
// Handshakes and time waiting for a free connection are excluded. The result
// still includes server scheduling, TLS framing and authorization.
func oneVideoRTT(ctx context.Context, c *http.Client, endpoint string) (time.Duration, int) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var sent, reply atomic.Int64
	origin := time.Now()
	trace := &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				sent.Store(time.Since(origin).Nanoseconds())
			}
		},
		GotFirstResponseByte: func() { reply.Store(time.Since(origin).Nanoseconds()) },
	}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), "HEAD", "https://"+endpoint+"/v3/screen", nil)
	if err != nil {
		return 0, 0
	}
	t := TraceFrom(ctx)
	if t != nil {
		t.setRequest(req)
	}
	before := int64(0)
	if t != nil {
		before = t.elapsed()
	}
	response, err := c.Do(req)
	if err != nil {
		return 0, 0
	}
	response.Body.Close()
	if t != nil && response.StatusCode == http.StatusNoContent {
		after := t.elapsed()
		if line := response.Header.Get("X-LocalLink-Stats"); len(line) > 0 && len(line) < 512 {
			valid := true
			for _, c := range line {
				if (c < '0' || c > '9') && c != ',' && c != '-' {
					valid = false
					break
				}
			}
			if valid {
				t.snapshot.Store(line)
			}
		}
		if host, e := strconv.ParseInt(response.Header.Get("X-LocalLink-Trace-Time"), 10, 64); e == nil && host >= 0 {
			t.clockSample(response.Header.Get(traceEpochHeader), host, before, after)
		}
	}
	if response.StatusCode != http.StatusNoContent || sent.Load() == 0 || reply.Load() <= sent.Load() {
		return 0, response.StatusCode
	}
	rtt := time.Duration(reply.Load() - sent.Load())
	t.Record("tls_http_rtt", 0, rtt.Nanoseconds(), 0, 0)
	return rtt, response.StatusCode
}

func sampleVideoRTT(ctx context.Context, c *http.Client, endpoint string, report Message) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			d, code := oneVideoRTT(ctx, c, endpoint)
			if code == http.StatusForbidden || code == http.StatusUnauthorized || code == http.StatusNotFound {
				return
			}
			if d > 0 {
				report(fmt.Sprintf("rtt-us=%d", d.Microseconds()))
				if t := TraceFrom(ctx); t != nil {
					if line, ok := t.snapshot.Load().(string); ok {
						report("host-stats=" + line)
					}
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}
