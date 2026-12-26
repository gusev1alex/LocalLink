package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
)

const (
	vddZIPName  = "VirtualDisplayDriver-x64.Driver.Only.zip"
	vddZIPSHA   = "9238068c6288e05445381e7bfb111d71e1a554d44f5f9293d5156d181c83c066"
	vddXMLSHA   = "f2d9d56cb62ab7f406b47b0c351aebe8b22486e7567953d591f69d439e03a535"
	vddGPU      = "NVIDIA GeForce RTX 3080"
	vddMaxBytes = 1 << 20
)

func readDriverArchive(raw []byte) (map[string][]byte, error) {
	if len(raw) > vddMaxBytes || checkVDDBytes(raw, vddZIPSHA) != nil {
		return nil, errors.New("Ожидается оригинальный ZIP VirtualDrivers 26.12.3 x64. Проверь SHA-256 архива.")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	expected := map[string]string{"MttVDD.inf": vddInfSHA, "MttVDD.cat": pinnedVDDCatalog, "MttVDD.dll": vddDLLSHA, "vdd_settings.xml": vddXMLSHA}
	if len(zr.File) != len(expected) {
		return nil, errors.New("Неожиданный состав ZIP драйвера.")
	}
	files := make(map[string][]byte, len(expected))
	for _, entry := range zr.File {
		pin, ok := expected[entry.Name]
		if !ok || !entry.Mode().IsRegular() || entry.UncompressedSize64 > vddMaxBytes {
			return nil, errors.New("Недопустимая запись в ZIP драйвера.")
		}
		delete(expected, entry.Name)
		f, e := entry.Open()
		if e != nil {
			return nil, e
		}
		b, e := io.ReadAll(io.LimitReader(f, vddMaxBytes+1))
		if e = errors.Join(e, f.Close(), checkVDDBytes(b, pin)); e != nil {
			return nil, fmt.Errorf("%s: %w", entry.Name, e)
		}
		if entry.Name == "MttVDD.cat" {
			if e = checkVDDPublisher(b); e != nil {
				return nil, e
			}
		}
		if entry.Name == "vdd_settings.xml" {
			// Only the separate unsigned settings file is changed. Leave the INF,
			// DLL and CAT byte-for-byte identical to the signed release.
			before := []byte("<friendlyname>default</friendlyname>")
			if bytes.Count(b, before) != 1 || !bytes.Contains(b, []byte("<g_refresh_rate>165</g_refresh_rate>")) || !bytes.Contains(b, []byte("<width>2560</width>")) || !bytes.Contains(b, []byte("<height>1440</height>")) || !bytes.Contains(b, []byte("<count>1</count>")) {
				return nil, errors.New("В настройках драйвера отсутствует требуемый режим.")
			}
			b = bytes.Replace(b, before, []byte("<friendlyname>"+vddGPU+"</friendlyname>"), 1)
		}
		files[entry.Name] = b
	}
	return files, nil
}
