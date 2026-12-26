package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const partialDirectory = ".locallink-parts"

type resumeMeta struct {
	name                 string
	output, part, digest string
	length               int64
}
type resumeReceiver struct {
	device *Device
	root   *os.Root
	auth   func(*http.Request) bool
	pace   func(*http.Request) *pacer
	commit func(*http.Request, func() error) error
	events FileEvents
	log    Message
	gates  [64]sync.Mutex
	budget *hostFileBudget
}

func newResumeReceiver(r *os.Root, a func(*http.Request) bool, p func(*http.Request) *pacer, l Message, events FileEvents) *resumeReceiver {
	return &resumeReceiver{root: r, auth: a, pace: p, log: l, events: events}
}
func readResumeMeta(r *http.Request) (resumeMeta, error) {
	_, pin, ok := remote(r)
	name, e := base64.RawURLEncoding.DecodeString(r.Header.Get("X-LocalLink-Path"))
	batch, sum := r.Header.Get("X-LocalLink-Batch"), r.Header.Get("X-LocalLink-Hash")
	size, n := strconv.ParseInt(r.Header.Get("X-LocalLink-Length"), 10, 64)
	if !ok || e != nil || n != nil || size < 0 || !folderPattern.MatchString(batch) || !safeRelative(string(name)) || !isHex(sum, 32) {
		return resumeMeta{}, errors.New("invalid resumable file metadata")
	}
	m := resumeMeta{name: string(name), output: path.Join("LocalLink-"+batch, string(name)), digest: sum, length: size}
	m.part = path.Join(partialDirectory, fingerprint([]byte(pin+":"+m.output+":"+sum+":"+strconv.FormatInt(size, 10)))+".part")
	return m, nil
}
func sameFile(ctx context.Context, root *os.Root, m resumeMeta) (bool, error) {
	info, e := root.Lstat(m.output)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if !info.Mode().IsRegular() || info.Size() != m.length {
		return false, errors.New("output already exists and will not be overwritten")
	}
	f, e := root.Open(m.output)
	if e != nil {
		return false, e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, cancellable{ctx, f}); e != nil {
		return false, e
	}
	if hex.EncodeToString(h.Sum(nil)) != m.digest {
		return false, errors.New("output already exists and will not be overwritten")
	}
	return true, nil
}
func (r *resumeReceiver) serve(w http.ResponseWriter, q *http.Request) {
	if !r.auth(q) {
		http.Error(w, "device is not paired", http.StatusUnauthorized)
		return
	}
	m, e := readResumeMeta(q)
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	if r.budget != nil && m.length > HostMaxFileBytes {
		http.Error(w, "Windows receive limit: 128 GiB per file", http.StatusRequestEntityTooLarge)
		return
	}
	releaseSlot, ok := r.budget.admit(w)
	if !ok {
		return
	}
	defer releaseSlot()
	h := sha256.Sum256([]byte(m.output))
	gate := &r.gates[int(h[0])%len(r.gates)]
	if !gate.TryLock() {
		http.Error(w, "file operation already in progress", http.StatusTooManyRequests)
		return
	}
	defer gate.Unlock()
	done, e := sameFile(q.Context(), r.root, m)
	if e != nil {
		http.Error(w, e.Error(), http.StatusConflict)
		return
	}
	if done {
		w.Header().Set("X-LocalLink-Offset", strconv.FormatInt(m.length, 10))
		w.Header().Set("X-LocalLink-Done", "1")
		w.Header().Set("X-LocalLink-Hash", m.digest)
		if q.Method == "POST" {
			_ = json.NewEncoder(w).Encode(Receipt{m.length, m.digest})
		} else {
			w.WriteHeader(204)
		}
		return
	}
	i, e := r.root.Lstat(m.part)
	var current int64
	if e == nil {
		if !i.Mode().IsRegular() || i.Size() > m.length {
			http.Error(w, "invalid partial file", http.StatusConflict)
			return
		}
		current = i.Size()
	} else if !errors.Is(e, os.ErrNotExist) {
		http.Error(w, "cannot inspect staging file", 500)
		return
	}
	w.Header().Set("X-LocalLink-Offset", strconv.FormatInt(current, 10))
	if q.Method == "HEAD" {
		if r.pace != nil {
			if flow := r.pace(q); flow != nil && flow.limit != nil {
				if bps := flow.limit(); bps > 0 {
					w.Header().Set("X-LocalLink-Read-BPS", strconv.FormatInt(bps, 10))
				}
			}
		}
		w.WriteHeader(204)
		return
	}
	offset, e := strconv.ParseInt(q.Header.Get("X-LocalLink-Offset"), 10, 64)
	if e != nil || offset != current || q.ContentLength != m.length-current {
		http.Error(w, "partial file offset changed", http.StatusConflict)
		return
	}
	releaseSpace, ok := r.budget.reserve(w, m.part, m.length)
	if !ok {
		return
	}
	defer releaseSpace()
	reservation := fingerprint([]byte(r.root.Name() + ":" + m.part))
	finish, ok := r.device.reserveUpload(w, q, reservation, current, r.log)
	if !ok {
		return
	}
	var copied int64
	defer func() { finish(copied) }()
	if e = r.root.MkdirAll(partialDirectory, 0700); e != nil {
		http.Error(w, "cannot prepare staging folder", 500)
		return
	}
	flags := os.O_WRONLY | os.O_APPEND
	if i == nil {
		flags |= os.O_CREATE | os.O_EXCL
	}
	file, e := r.root.OpenFile(m.part, flags, 0600)
	if e != nil {
		http.Error(w, "cannot open staging file", 500)
		return
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != current || !singleLink(file, info) || (i != nil && !os.SameFile(i, info)) {
		file.Close()
		http.Error(w, "staging file changed", http.StatusConflict)
		return
	}
	var pace *pacer
	if r.pace != nil {
		pace = r.pace(q)
	}
	id := path.Base(m.part)
	reader := receiveProgress(q, w, pace, r.events, id, m.name, current, m.length)
	n, ec := io.Copy(file, reader)
	copied = n
	phase := "failed"
	defer func() { r.events.emit(id, m.name, phase, current+n, m.length) }()
	synced, closed := file.Sync(), file.Close()
	if ec != nil || synced != nil || closed != nil || n != q.ContentLength {
		http.Error(w, "transfer interrupted; partial file saved", http.StatusUnprocessableEntity)
		return
	}
	verify, e := r.root.Open(m.part)
	if e != nil {
		http.Error(w, "cannot verify transferred file", 500)
		return
	}
	if verifiedInfo, err := verify.Stat(); err != nil || !os.SameFile(verifiedInfo, info) || !singleLink(verify, verifiedInfo) {
		verify.Close()
		http.Error(w, "staging file changed", http.StatusConflict)
		return
	}
	digest := sha256.New()
	length, hashErr := io.Copy(digest, cancellable{q.Context(), verify})
	verify.Close()
	if hashErr != nil {
		http.Error(w, "verification interrupted; retry the transfer", http.StatusUnprocessableEntity)
		return
	}
	if length != m.length || hex.EncodeToString(digest.Sum(nil)) != m.digest {
		if e := r.root.Remove(m.part); e != nil {
			http.Error(w, "SHA-256 mismatch; cannot discard invalid staging file", http.StatusInternalServerError)
			return
		}
		http.Error(w, "SHA-256 mismatch; invalid part discarded", http.StatusUnprocessableEntity)
		return
	}
	if !r.auth(q) {
		http.Error(w, errReceiveRevoked.Error(), http.StatusForbidden)
		return
	}
	if e = r.root.MkdirAll(path.Dir(m.output), 0700); e != nil {
		http.Error(w, "cannot create final folder", 500)
		return
	}
	link := func() error {
		currentInfo, err := r.root.Lstat(m.part)
		if err != nil || !os.SameFile(info, currentInfo) || currentInfo.Size() != m.length {
			return errors.New("staging file changed")
		}
		return r.root.Link(m.part, m.output)
	}
	if r.commit != nil {
		e = r.commit(q, link)
	} else {
		e = link()
	}
	if errors.Is(e, errReceiveRevoked) {
		http.Error(w, e.Error(), http.StatusForbidden)
		return
	}
	if e != nil {
		http.Error(w, "cannot commit without overwriting", http.StatusConflict)
		return
	}
	_ = r.root.Remove(m.part)
	phase = "done"
	_, pin, _ := remote(q)
	r.device.recordFile(pin, "receive", m.output, Receipt{m.length, m.digest}, r.log)
	if r.log != nil {
		r.log("Получено: " + m.output + " (SHA-256 подтверждён)")
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(Receipt{m.length, m.digest})
}

func stableBatch(v Invite, files []source) (string, error) {
	// Keep the order of the visible queue but canonicalize the manifest, so
	// selecting the same files after a restart or DHCP change can resume.
	ordered := append([]source(nil), files...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].name < ordered[j].name })
	var key strings.Builder
	key.WriteString(v.Pin)
	for _, f := range ordered {
		if f.info == nil {
			return "", errors.New("missing file metadata")
		}
		fmt.Fprintf(&key, "\n%q %q %d %d", f.full, f.name, f.info.Size(), f.info.ModTime().UnixNano())
	}
	return fingerprint([]byte(key.String()))[:20], nil
}
func resumeHeaders(q *http.Request, v Invite, batch, name, sum string, size int64) {
	q.Header.Set("Authorization", "Bearer "+v.Token)
	q.Header.Set("X-LocalLink-Path", base64.RawURLEncoding.EncodeToString([]byte(name)))
	q.Header.Set("X-LocalLink-Batch", batch)
	q.Header.Set("X-LocalLink-Hash", sum)
	q.Header.Set("X-LocalLink-Length", strconv.FormatInt(size, 10))
}

var errFileBusy = errors.New("получатель занят")

func (d *Device) sendResumable(ctx context.Context, c *http.Client, v Invite, batch string, s source, f *os.File, hash string, size int64, log Message, pace *pacer, events FileEvents) (bool, error) {
	// Large receivers can spend minutes rereading a completed file for its
	// receipt. Scale only the confirmation wait, not the network dial timeout.
	if t, ok := c.Transport.(*http.Transport); ok && size > 512<<20 {
		transport := t.Clone()
		transport.ResponseHeaderTimeout += time.Duration(size>>24) * time.Second
		copyClient := *c
		copyClient.Transport = transport
		c = &copyClient
		defer c.CloseIdleConnections()
	}
	delays := []time.Duration{250 * time.Millisecond, time.Second, 3 * time.Second}
	for attempt := 0; ; attempt++ {
		if d != nil && attempt > 0 {
			// A local authenticated discovery may have updated the route.
			// The TLS transport remains pinned to the original certificate.
			v.Endpoint = d.routed(v.Endpoint, v.Pin)
		}
		supported, err := sendResumeAttempt(ctx, c, v, batch, s, f, hash, size, log, pace, events)
		var transportErr *url.Error
		transient := errors.Is(err, errFileBusy) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) ||
			(errors.As(err, &transportErr) && !errors.Is(err, ErrMediaDenied) && !strings.Contains(err.Error(), "tls:"))
		if !transient || attempt >= len(delays) || ctx.Err() != nil {
			return supported, err
		}
		if log != nil {
			log(fmt.Sprintf("Повтор %d/%d · %s", attempt+1, len(delays), s.name))
		}
		select {
		case <-ctx.Done():
			return true, ctx.Err()
		case <-time.After(delays[attempt]):
		}
	}
}
func sendResumeAttempt(ctx context.Context, c *http.Client, v Invite, batch string, s source, f *os.File, hash string, size int64, log Message, pace *pacer, events FileEvents) (bool, error) {
	url := "https://" + v.Endpoint + "/v3/resume"
	head, e := http.NewRequestWithContext(ctx, "HEAD", url, nil)
	if e != nil {
		return true, e
	}
	resumeHeaders(head, v, batch, s.name, hash, size)
	r, e := c.Do(head)
	if e != nil {
		return true, e
	}
	r.Body.Close()
	if r.StatusCode == 404 || r.StatusCode == 405 {
		return false, nil
	}
	if r.StatusCode == http.StatusTooManyRequests {
		return true, errFileBusy
	}
	if r.StatusCode == http.StatusConflict {
		return true, errors.New("имя занято другим файлом, исходный файл не изменён")
	}
	if r.StatusCode != 204 {
		return true, fmt.Errorf("cannot resume: %s", r.Status)
	}
	offset, e := strconv.ParseInt(r.Header.Get("X-LocalLink-Offset"), 10, 64)
	if e != nil || offset < 0 || offset > size {
		return true, errors.New("invalid offset from receiver")
	}
	if r.Header.Get("X-LocalLink-Done") == "1" && offset == size {
		// Earlier versions confirmed the digest implicitly through the request.
		if ack := r.Header.Get("X-LocalLink-Hash"); ack != "" && ack != hash {
			return true, errors.New("повторная проверка SHA-256 не совпала")
		}
		if log != nil {
			log("Уже получен и проверен: " + s.name)
		}
		return true, nil
	}
	if offset > 0 && log != nil {
		log(fmt.Sprintf("Продолжаю %s с %d из %d байт", s.name, offset, size))
	}
	var body io.Reader = http.NoBody
	if offset < size {
		body = &progress{r: pacedReader{io.NewSectionReader(f, offset, size-offset), ctx, pace}, log: log, sent: offset, total: size, name: s.name, id: s.name, events: events}
	}
	q, e := http.NewRequestWithContext(ctx, "POST", url, body)
	if e != nil {
		return true, e
	}
	q.ContentLength = size - offset
	if q.ContentLength > 0 {
		q.Header.Set("Expect", "100-continue")
		// The transport can finish writing to a buffered TCP socket long
		// before a throttled receiver finishes reading. Leave enough time
		// for its declared pace, retaining the caller's cancellation.
		bps, _ := strconv.ParseInt(r.Header.Get("X-LocalLink-Read-BPS"), 10, 64)
		if t, ok := c.Transport.(*http.Transport); ok && bps >= 1024 && bps <= MaxRateKiB*1024 && t.ResponseHeaderTimeout > 0 {
			seconds := (q.ContentLength-1)/bps + 1
			const maxSeconds = int64((1<<63 - 1) / time.Second)
			if seconds > int64(t.ResponseHeaderTimeout/(2*time.Second)) && seconds < maxSeconds-int64(t.ResponseHeaderTimeout/time.Second) {
				transport := t.Clone()
				transport.ResponseHeaderTimeout += time.Duration(seconds) * time.Second
				copyClient := *c
				copyClient.Transport = transport
				c = &copyClient
				defer c.CloseIdleConnections()
			}
		}
	}
	resumeHeaders(q, v, batch, s.name, hash, size)
	q.Header.Set("X-LocalLink-Offset", strconv.FormatInt(offset, 10))
	result, e := c.Do(q)
	if e != nil {
		return true, e
	}
	defer result.Body.Close()
	if result.StatusCode == http.StatusTooManyRequests {
		return true, errFileBusy
	}
	if result.StatusCode != 200 {
		why, _ := io.ReadAll(io.LimitReader(result.Body, 256))
		return true, fmt.Errorf("%s: %s", result.Status, strings.TrimSpace(string(why)))
	}
	var out Receipt
	if e = json.NewDecoder(io.LimitReader(result.Body, 1024)).Decode(&out); e != nil {
		return true, e
	}
	if out.Size != size || out.Hash != hash {
		return true, errors.New("receiver did not confirm size and SHA-256")
	}
	return true, nil
}
