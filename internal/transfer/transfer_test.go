package transfer

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func start(t *testing.T, dest string) Invite {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	v, done, e := Start(ctx, "127.0.0.1:0", dest, time.Minute, nil)
	if e != nil {
		cancel()
		t.Fatal(e)
	}
	t.Cleanup(func() {
		cancel()
		select {
		case e := <-done:
			if e != nil {
				t.Error(e)
			}
		case <-time.After(5 * time.Second):
			t.Error("listener did not close")
		}
	})
	return v
}
func put(t *testing.T, root, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(root, name)
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, b, 0600); e != nil {
		t.Fatal(e)
	}
	return p
}
func expect(t *testing.T, folder, relative string, want []byte) {
	t.Helper()
	found, e := filepath.Glob(filepath.Join(folder, "LocalLink-*", relative))
	if e != nil || len(found) != 1 {
		t.Fatalf("missing %s: %v %v", relative, found, e)
	}
	have, e := os.ReadFile(found[0])
	if e != nil || !bytes.Equal(have, want) {
		t.Fatalf("different contents of %s: %v", relative, e)
	}
}
func TestBothDirections(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	left, right := start(t, a), start(t, b)
	data := bytes.Repeat([]byte{0xab, 0x10, 0x8e, 0x01}, 1<<20)
	dir := filepath.Join(a, "Фото")
	put(t, dir, "большой.bin", data)
	put(t, dir, "пустой.txt", nil)
	if e := Send(t.Context(), right.Code(), []string{dir}, nil); e != nil {
		t.Fatal(e)
	}
	expect(t, b, filepath.Join("Фото", "большой.bin"), data)
	expect(t, b, filepath.Join("Фото", "пустой.txt"), nil)
	payload := []byte("ответ Windows / Mac")
	reply := put(t, b, "ответ.txt", payload)
	if e := Send(t.Context(), left.Code(), []string{reply}, nil); e != nil {
		t.Fatal(e)
	}
	expect(t, a, "ответ.txt", payload)
	if _, e := Check(t.Context(), right.Code()); e != nil {
		t.Fatal(e)
	}
}
func TestAuthAndPaths(t *testing.T) {
	dest := t.TempDir()
	v := start(t, dest)
	wrong := v
	wrong.Pin = strings.Repeat("0", 64)
	if _, e := Check(t.Context(), wrong.Code()); e == nil {
		t.Fatal("untrusted cert accepted")
	}
	wrong = v
	wrong.Token = strings.Repeat("0", 48)
	if _, e := Check(t.Context(), wrong.Code()); e == nil {
		t.Fatal("unauthorized test accepted")
	}
	c := client(v)
	defer c.CloseIdleConnections()
	for _, name := range []string{"../bad", "my/../bad", "a\\..\\b", "C:evil", "NUL.txt", "a/COM1", "a. ", "a\x00"} {
		if safeRelative(name) {
			t.Fatalf("unsafe path: %q", name)
		}
	}
	post := func(name, hash, body string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), "POST", "https://"+v.Endpoint+"/v1/file", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+v.Token)
		req.Header.Set("X-LocalLink-Path", base64.RawURLEncoding.EncodeToString([]byte(name)))
		req.Header.Set("X-LocalLink-Batch", "0123456789abcdef0123")
		req.Header.Set("X-LocalLink-Hash", hash)
		resp, e := c.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post("../blocked", fingerprint([]byte("data")), "data"); code == 200 {
		t.Fatal("invalid path accepted")
	}
	if code := post("file.txt", strings.Repeat("0", 64), "data"); code == 200 {
		t.Fatal("invalid hash accepted")
	}
	if code := post("file.txt", fingerprint([]byte("original")), "original"); code != 200 {
		t.Fatal(code)
	}
	if code := post("file.txt", fingerprint([]byte("replacement")), "replacement"); code == 200 {
		t.Fatal("overwrite")
	}
	expect(t, dest, "file.txt", []byte("original"))
	if tmp, _ := filepath.Glob(filepath.Join(dest, "LocalLink-*", "*.part")); len(tmp) != 0 {
		t.Fatal(tmp)
	}
}
