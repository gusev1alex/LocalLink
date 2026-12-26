package transfer

import (
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// A local, expiring opt-in. The peer must still own the authorized live screen.
type tracePermit struct {
	id    string
	until time.Time
}

var permittedTrace atomic.Pointer[tracePermit]

func ArmTrace(id string) bool {
	if id == "" {
		permittedTrace.Store(nil)
		return true
	}
	if !validTraceID(id) {
		return false
	}
	permittedTrace.Store(&tracePermit{id, time.Now().Add(2 * time.Hour)})
	return true
}
func tracePermitted(id string) bool {
	p := permittedTrace.Load()
	return p != nil && p.id == id && time.Now().Before(p.until)
}
func TraceArmed() bool { p := permittedTrace.Load(); return p != nil && time.Now().Before(p.until) }

type liveCounters struct {
	fresh, repeats int64
	stages         [4][]int64
	published      int64
}

func (s *liveCounters) observe(t *Trace, e traceEvent) {
	if t.role != "host" {
		return
	}
	add := func(i int, v int64) {
		if v < 0 {
			return
		}
		a := s.stages[i]
		if len(a) < 512 {
			s.stages[i] = append(a, v)
		}
	}
	switch e.Event {
	case "dxgi_frame":
		if e.A < 0 {
			s.repeats++
		} else {
			s.fresh++
			add(0, e.A)
		}
	case "ffmpeg_frame":
		add(1, e.A)
		add(2, e.B)
	case "wasapi_mic_released":
		add(3, e.B)
	}
	if e.At-s.published < int64(500*time.Millisecond) {
		return
	}
	s.published = e.At
	var b strings.Builder
	fmt.Fprintf(&b, "%d,%d,%d,%d", e.At/1000000, s.fresh, s.repeats, t.dropped.Load())
	for i, a := range s.stages {
		sort.Slice(a, func(i, j int) bool { return a[i] < a[j] })
		for _, p := range []int{50, 95, 99, 100} {
			v := int64(-1)
			if len(a) > 0 {
				v = a[(len(a)*p+99)/100-1]
			}
			fmt.Fprintf(&b, ",%d", v)
		}
		s.stages[i] = a[:0]
	}
	t.snapshot.Store(b.String())
}
