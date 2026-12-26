package main

import (
	"os"
	"testing"
	"unsafe"
)

// Check the Win64 SDK layouts when cross-compiling the test binary too.
var (
	_ [88]byte   = [unsafe.Sizeof(vddTrustData{})]byte{}
	_ [32]byte   = [unsafe.Sizeof(vddTrustFile{})]byte{}
	_ [72]byte   = [unsafe.Sizeof(vddTrustMember{})]byte{}
	_ [1568]byte = [unsafe.Sizeof(vddINFSignerInfo{})]byte{}
	_ [40]byte   = [unsafe.Offsetof(vddTrustData{}.subject)]byte{}
	_ [64]byte   = [unsafe.Offsetof(vddTrustMember{}.admin)]byte{}
)

// Opt-in native verification only. The first fixture is an extracted package.
// The second is the INF path returned by SetupGetInfDriverStoreLocationW for
// an existing installation. No device or catalog is registered by this test.
func TestVDDNativeTrust(t *testing.T) {
	for _, step := range []struct {
		env       string
		installed bool
	}{
		{"LOCALLINK_TEST_STAGED_VDD_INF", false},
		{"LOCALLINK_TEST_INSTALLED_VDD_INF", true},
	} {
		t.Run(step.env, func(t *testing.T) {
			inf := os.Getenv(step.env)
			if inf == "" {
				t.Skip("requires a local VDD fixture on C:")
			}
			signer, err := verifyPinnedVDD(inf, step.installed)
			if err != nil || signer != vddPublisher {
				t.Fatalf("signer %q, err %v", signer, err)
			}
		})
	}
}
