package transfer

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDeveloperConsentAndTail(t *testing.T) {
	id := strings.Repeat("a", 32)
	defer ArmTrace("")
	if ArmTrace("not-an-id") || !ArmTrace(id) || tracePermitted(strings.Repeat("b", 32)) || !tracePermitted(id) {
		t.Fatal("trace permission")
	}
	if !ArmTrace("") || tracePermitted(id) {
		t.Fatal("disarm")
	}
	t.Setenv("LOCALLINK_TRACE_LOCAL_ONLY", "1")
	req, _ := http.NewRequest("GET", "https://example.invalid", nil)
	(&Trace{id: id}).setRequest(req)
	if req.Header.Get(traceHeader) != "" {
		t.Fatal("local capture sent id")
	}
	for _, hevc := range []bool{false, true} {
		tr := &Trace{id: id, start: time.Now(), queue: make(chan traceEvent, 20)}
		parser := traceAUD{hevc: hevc}
		unit := []byte{0, 0, 0, 1, 9, 16, 0, 0, 1, 5, 129}
		filler := []byte{0, 0, 0, 1, 12}
		if hevc {
			unit = []byte{0, 0, 0, 1, 70, 1, 80, 0, 0, 1, 38, 1, 129}
			filler = []byte{0, 0, 0, 1, 76, 1}
		}
		for i := 1; i < 4; i++ {
			for _, part := range [][]byte{unit, filler, {255, 255, 255, 255, 255, 255, 128}, filler, {128}} {
				for _, v := range part {
					parser.feed([]byte{v}, tr, "video_tx_au")
				}
			}
			if len(tr.queue) != 2 {
				t.Fatal("AU boundaries", len(tr.queue))
			}
			a, b := <-tr.queue, <-tr.queue
			if a.Seq != uint64(i) || b.Seq != a.Seq || a.Event != "video_tx_au_start" || b.Event != "video_tx_au_end" {
				t.Fatal(a, b)
			}
		}
	}
}
