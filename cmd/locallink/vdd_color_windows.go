package main

import (
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"

	"locallink/internal/transfer"
)

// Report only selected fields from the known driver's plain C: settings file.
// This describes the file on disk. DXGI and the duplication texture remain
// the authority for the active signal and the captured format.
func vddColorSettings() *transfer.VDDColorSettings {
	path, err := localC(filepath.Join(vddDir, "vdd_settings.xml"))
	if err != nil {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	const limit = 64 << 10
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) > limit {
		return nil
	}
	var fields struct {
		SDR10bit        string `xml:"colour>SDR10bit"`
		HDRPlus         string `xml:"colour>HDRPlus"`
		ForceBitDepth   int    `xml:"color_advanced>bit_depth_management>force_bit_depth"`
		AutoSelectDepth string `xml:"color_advanced>bit_depth_management>auto_select_from_color_space"`
	}
	if err = xml.NewDecoder(bytes.NewReader(b)).Decode(&fields); err != nil {
		return nil
	}
	boolField := func(s string) *bool {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "true":
			v := true
			return &v
		case "false":
			v := false
			return &v
		default:
			return nil
		}
	}
	out := &transfer.VDDColorSettings{
		SDR10bit: boolField(fields.SDR10bit), HDRPlus: boolField(fields.HDRPlus),
		AutoSelectDepth: boolField(fields.AutoSelectDepth),
	}
	if fields.ForceBitDepth == 8 || fields.ForceBitDepth == 10 || fields.ForceBitDepth == 12 {
		out.ForceBitDepth = fields.ForceBitDepth
	}
	return out
}
