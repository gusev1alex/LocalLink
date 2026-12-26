package main

import (
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

// Read-only check for native Windows runs, under whichever account invoked
// the tests. Never prompt for elevation. Compare with the Shell membership API.
func TestVDDElevationMatchesCurrentToken(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	var info [4]byte
	var n uint32
	if err := syscall.GetTokenInformation(token, syscall.TokenElevation, &info[0], uint32(len(info)), &n); err != nil || n != 4 {
		t.Fatalf("TokenElevation: bytes=%d err=%v", n, err)
	}
	member, _, _ := shell32.NewProc("IsUserAnAdmin").Call()
	want := info != [4]byte{} && member != 0
	if got := vddElevated(); got != want {
		t.Fatalf("vddElevated()=%t, want %t", got, want)
	}
}

func TestVDDDeviceInfoLayout(t *testing.T) {
	if runtime.GOARCH == "amd64" {
		var d vddDeviceData
		if unsafe.Sizeof(d) != 32 || unsafe.Offsetof(d.instance) != 20 || unsafe.Offsetof(d.reserved) != 24 {
			t.Fatal("incorrect SP_DEVINFO_DATA layout")
		}
	}
}
