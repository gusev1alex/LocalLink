// Local, offline signing utility. The seed never enters a repository or a command line.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"locallink/internal/update"
	"os"
	"path/filepath"
	"runtime"
)

func must(e error) {
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func create(path string, data []byte) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	must(e)
	_, e = f.Write(data)
	must(e)
	must(f.Sync())
	must(f.Close())
}
func main() {
	if runtime.GOOS != "darwin" || len(os.Args) < 2 {
		must(fmt.Errorf("use on release Mac: init | public | sign VERSION OUTPUT"))
	}
	home, e := os.UserConfigDir()
	must(e)
	dir := filepath.Join(home, "LocalLink-Releases")
	must(os.MkdirAll(dir, 0700))
	st, e := os.Lstat(dir)
	must(e)
	if !st.IsDir() || st.Mode().Perm()&0077 != 0 {
		must(fmt.Errorf("unsafe signing directory"))
	}
	path := filepath.Join(dir, "release.seed")
	if len(os.Args) == 4 && os.Args[1] == "verify" {
		v, out := os.Args[2], os.Args[3]
		pk, e := hex.DecodeString(update.PublicKey)
		must(e)
		raw, e := os.ReadFile(filepath.Join(out, "manifest.json"))
		must(e)
		sig, e := os.ReadFile(filepath.Join(out, "manifest.sig"))
		must(e)
		if len(pk) != ed25519.PublicKeySize || !ed25519.Verify(pk, raw, sig) || !bytes.Equal(manifest(v, out), raw) {
			must(fmt.Errorf("release verification failed"))
		}
		return
	}
	if os.Args[1] == "init" {
		seed := make([]byte, ed25519.SeedSize)
		_, e := rand.Read(seed)
		must(e)
		create(path, seed)
	}
	st, e = os.Lstat(path)
	must(e)
	if !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 || st.Size() != ed25519.SeedSize {
		must(fmt.Errorf("invalid signing key file"))
	}
	seed, e := os.ReadFile(path)
	must(e)
	sk := ed25519.NewKeyFromSeed(seed)
	pk := sk.Public().(ed25519.PublicKey)
	if os.Args[1] == "init" || os.Args[1] == "public" {
		fmt.Println(hex.EncodeToString(pk))
		return
	}
	if len(os.Args) != 4 || os.Args[1] != "sign" || update.Channel(os.Args[2]) == "" || hex.EncodeToString(pk) != update.PublicKey {
		must(fmt.Errorf("check version, signing key and command"))
	}
	v, out := os.Args[2], os.Args[3]
	data := manifest(v, out)
	sig := ed25519.Sign(sk, data)
	if !ed25519.Verify(pk, data, sig) {
		must(fmt.Errorf("signature verification failed"))
	}
	create(filepath.Join(out, "manifest.json"), data)
	create(filepath.Join(out, "manifest.sig"), sig)
}

func manifest(v, out string) []byte {
	if update.Channel(v) == "" {
		must(fmt.Errorf("invalid version"))
	}
	m := update.Manifest{Repository: update.Repo, Version: v, Channel: update.Channel(v)}
	for _, p := range []string{"darwin-arm64", "windows-amd64", "windows-portable"} {
		name := update.Name(v, p)
		file := filepath.Join(out, name)
		s, e := os.Lstat(file)
		must(e)
		if !s.Mode().IsRegular() || s.Size() < 1 || s.Size() > update.MaxSize {
			must(fmt.Errorf("invalid asset"))
		}
		f, e := os.Open(file)
		must(e)
		h := sha256.New()
		n, e := io.Copy(h, f)
		must(e)
		must(f.Close())
		m.Assets = append(m.Assets, update.Asset{Platform: p, Name: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))})
	}
	data, e := json.MarshalIndent(m, "", "  ")
	must(e)
	data = append(data, '\n')
	return data
}
