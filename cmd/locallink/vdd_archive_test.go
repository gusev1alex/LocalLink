package main

import (
	"bytes"
	"os"
	"testing"
)

func TestVDDArchiveRejectsInvalidInput(t *testing.T) {
	for _, b := range [][]byte{nil, []byte("PK"), make([]byte, vddMaxBytes+1)} {
		if _, err := readDriverArchive(b); err == nil {
			t.Fatal("unverified archive accepted")
		}
	}
}
func TestOriginalVDDArchive(t *testing.T) {
	path := os.Getenv("LOCALLINK_TEST_VDD_ZIP")
	if path == "" {
		t.Skip("no original release ZIP specified")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	files, err := readDriverArchive(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 4 || checkVDDBytes(files["MttVDD.inf"], vddInfSHA) != nil || checkVDDBytes(files["MttVDD.dll"], vddDLLSHA) != nil || checkVDDBytes(files["MttVDD.cat"], pinnedVDDCatalog) != nil {
		t.Fatal("signed files changed")
	}
	xml := files["vdd_settings.xml"]
	if !bytes.Contains(xml, []byte(vddGPU)) || checkVDDBytes(bytes.Replace(xml, []byte(vddGPU), []byte("default"), 1), vddXMLSHA) != nil {
		t.Fatal("unexpected configuration changes")
	}
	raw[len(raw)/2] ^= 1
	if _, err = readDriverArchive(raw); err == nil {
		t.Fatal("tampered archive accepted")
	}
}
