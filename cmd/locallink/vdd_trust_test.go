package main

import (
	"archive/zip"
	"io"
	"os"
	"strings"
	"testing"
)

func TestVDDAuthenticodePolicy(t *testing.T) {
	for _, c := range []struct {
		ok      bool
		code    uint32
		allowed bool
	}{
		{true, 0, true}, {false, 0xe0000241, true}, {false, 0xe0000242, true},
		{false, 0xe0000243, false}, {false, 0x800b010c, false}, {false, 0, false},
		{false, 0x800b0109, false}, {false, 0x241, false}, {false, 0xe000022f, false},
	} {
		if acceptVDDSigner(c.ok, c.code, vddPublisher, true) != c.allowed {
			t.Errorf("status %#x, OK %v", c.code, c.ok)
		}
		if acceptVDDSigner(c.ok, c.code, vddPublisher, false) || acceptVDDSigner(c.ok, c.code, vddPublisher+" inc", true) || acceptVDDSigner(c.ok, c.code, "", true) {
			t.Fatalf("unverified package accepted for %#x", c.code)
		}
	}
	for _, raw := range [][]byte{nil, []byte("SignPath Foundation"), {0x30, 0x01, 0x00}} {
		if checkVDDPublisher(raw) == nil || checkVDDBytes(raw, pinnedVDDCatalog) == nil {
			t.Fatal("accepted invalid CAT")
		}
	}
}

// Optional local integration fixture. No driver is bundled, fetched or run.
func TestVDDPinnedRelease(t *testing.T) {
	archive := os.Getenv("LOCALLINK_TEST_VDD_ZIP")
	if archive == "" {
		t.Skip("requires local original 26.12.3 x64 package")
	}
	z, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	expected := map[string]string{"mttvdd.cat": pinnedVDDCatalog, "mttvdd.dll": vddDLLSHA, "mttvdd.inf": vddInfSHA}
	for _, f := range z.File {
		name := strings.ToLower(f.Name)
		if expected[name] == "" {
			continue
		}
		r, e := f.Open()
		if e != nil {
			t.Fatal(e)
		}
		data, e := io.ReadAll(io.LimitReader(r, 1<<20))
		r.Close()
		if e != nil || len(data) == 0 {
			t.Fatal(name, e)
		}
		if err := checkVDDBytes(data, expected[name]); err != nil {
			t.Fatal(name, err)
		}
		if name == "mttvdd.cat" {
			if e := checkVDDPublisher(data); e != nil {
				t.Fatal(e)
			}
			// Change the serial in the primary SignerInfo. The correct leaf is
			// still embedded and must no longer be accepted as the signer.
			changed := append([]byte(nil), data...)
			changed[6399] ^= 1
			if checkVDDPublisher(changed) == nil {
				t.Fatal("detached signer accepted")
			}
		}
		data[0] ^= 1
		if checkVDDBytes(data, expected[name]) == nil {
			t.Fatal("tampered " + name)
		}
		delete(expected, name)
	}
	if len(expected) != 0 {
		t.Fatal("missing files", expected)
	}
}
