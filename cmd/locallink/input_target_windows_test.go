package main

import (
	"errors"
	"testing"
	"unsafe"

	"locallink/internal/transfer"
)

// Win64 checks also run when building the cross-compiled test binary.
var _ [104]byte = [unsafe.Sizeof(inputMonitorInfoEx{})]byte{}
var _ [40]byte = [unsafe.Sizeof(winInput{})]byte{}

// No real input is sent by this test. All events are unbound or releases
// without a corresponding press.
func TestInputTargetCaptureLifetime(t *testing.T) {
	a := captureForInputTest(inputRect{0, 0, 1920, 1080})
	b := captureForInputTest(inputRect{1920, 0, 4480, 1440})
	stopA := bindCaptureInput(a)
	stopB := bindCaptureInput(b)
	stopA()
	if injected.target == nil || injected.target.Width != 2560 {
		t.Fatal("stale capture unbound new session")
	}
	stopB()
	if injected.target != nil {
		t.Fatal("capture target not unbound")
	}
	for _, kind := range []string{"left-up", "right-up", "key-up", "release"} {
		if err := deliverInput(transfer.Input{Kind: kind}); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"move", "key-down", "left-down", "wheel", "switch-layout"} {
		if err := deliverInput(transfer.Input{Kind: kind}); !errors.Is(err, transfer.ErrInputDisabled) {
			t.Errorf("unbound %s: %v", kind, err)
		}
	}
}
