package transfer

import (
	"context"
	"testing"
)

func TestUpdateWhileViewing(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &ScreenShare{viewer: "test", viewing: ctx, managed: true}
	p := new(PairReceiver)
	p.fileGate.RLock()
	if ReserveHostUpdate(p, nil) {
		t.Fatal("interrupted inbound transfer")
	}
	p.fileGate.RUnlock()
	if ReserveHostUpdate(p, s) || !s.IsViewing() || !s.enabledFor("test") {
		t.Fatal("active desktop interrupted")
	}
	cancel()
	if !ReserveHostUpdate(p, s) || p.fileGate.TryRLock() || s.enabledFor("test") {
		t.Fatal("new session admitted during update")
	}
}
