package transfer

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestResumeAfterShortWriteAndManifestProtection(t *testing.T) {
	dir := t.TempDir()
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	host, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	sender, e := OpenDevice(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	if e = host.remember("127.0.0.1:43134", sender.Pin); e != nil {
		t.Fatal(e)
	}
	class := host.Receiver(nil)
	receiver := newResumeReceiver(root, class.allowed, nil, nil, nil)
	const job = "0123456789abcdef0123"
	target := []byte("trusted file across an internet-free LAN")
	call := func(method, path, digest string, total, remaining, offset int64, payload []byte) *httptest.ResponseRecorder {
		t.Helper()
		var body io.Reader = http.NoBody
		if payload != nil {
			body = bytes.NewReader(payload)
		}
		req := httptest.NewRequest(method, "https://127.0.0.1/v3/resume", body)
		req.TLS.PeerCertificates = append(req.TLS.PeerCertificates, sender.cert.Leaf)
		req.RemoteAddr = "127.0.0.1:43210"
		req.ContentLength = remaining
		resumeHeaders(req, Invite{}, job, path, digest, total)
		if method == "POST" {
			req.Header.Set("X-LocalLink-Offset", strconv.FormatInt(offset, 10))
		}
		w := httptest.NewRecorder()
		receiver.serve(w, req)
		return w
	}
	sum := fingerprint(target)
	size := int64(len(target))
	corrupt := append([]byte{}, target[:12]...)
	corrupt[2] ^= 0xff
	if got := call("POST", "corrupt.txt", sum, size, size, 0, corrupt); got.Code != 422 {
		t.Fatalf("expected a partial file: %d", got.Code)
	}
	if got := call("POST", "corrupt.txt", sum, size, size-12, 12, target[12:]); got.Code != 422 {
		t.Fatalf("corrupt prefix was published: %d", got.Code)
	}
	if got := call("HEAD", "corrupt.txt", sum, size, 0, 0, nil); got.Code != 204 || got.Header().Get("X-LocalLink-Offset") != "0" {
		t.Fatalf("resume retained a bad prefix: %d %v", got.Code, got.Header())
	}
	if _, err := os.Stat(filepath.Join(dir, "LocalLink-"+job, "corrupt.txt")); !os.IsNotExist(err) {
		t.Fatalf("corrupt file appeared in output: %v", err)
	}
	if got := call("POST", "corrupt.txt", sum, size, size, 0, target); got.Code != 200 {
		t.Fatalf("correct retry could not publish: %d", got.Code)
	}
	expect(t, dir, "corrupt.txt", target)
	initial := call("POST", "file.txt", sum, size, size, 0, target[:12])
	if initial.Code != 422 {
		t.Fatal(initial.Code, initial.Body.String())
	}
	if _, e = os.Stat(filepath.Join(dir, "LocalLink-"+job, "file.txt")); !os.IsNotExist(e) {
		t.Fatal("incomplete file appeared at destination")
	}
	read := call("HEAD", "file.txt", sum, size, 0, 0, nil)
	if read.Code != 204 || read.Header().Get("X-LocalLink-Offset") != "12" {
		t.Fatal(read.Code, read.Header())
	}
	conflict := call("POST", "file.txt", sum, size, size-11, 11, target[11:])
	if conflict.Code != 409 {
		t.Fatal(conflict.Code)
	}
	finish := call("POST", "file.txt", sum, size, size-12, 12, target[12:])
	if finish.Code != 200 {
		t.Fatal(finish.Code, finish.Body.String())
	}
	expect(t, dir, "file.txt", target)
	again := call("HEAD", "file.txt", sum, size, 0, 0, nil)
	if again.Code != 204 || again.Header().Get("X-LocalLink-Done") != "1" {
		t.Fatal(again.Code, again.Header())
	}
	modified := call("POST", "file.txt", fingerprint([]byte("other")), 5, 5, 0, []byte("other"))
	if modified.Code != 409 {
		t.Fatal(modified.Code)
	}
	expect(t, dir, "file.txt", target)
}
