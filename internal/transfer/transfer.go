package transfer

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const Port = 43134
const DesktopPort = 43135

type Message func(string)
type Invite struct {
	Endpoint string `json:"host"`
	Pin      string `json:"pin"`
	Token    string `json:"key"`
}
type Receipt struct {
	Size int64  `json:"size"`
	Hash string `json:"sha256"`
}

const prefix = "LL1:"

func (v Invite) Code() string {
	data, _ := json.Marshal(v)
	return prefix + base64.RawURLEncoding.EncodeToString(data)
}

func localIPv4(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Is4() && (a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast())
}
func parse(code string) (Invite, error) {
	var v Invite
	code = strings.TrimSpace(code)
	if !strings.HasPrefix(code, prefix) || len(code) > 1024 {
		return v, errors.New("invalid LocalLink invitation")
	}
	data, e := base64.RawURLEncoding.DecodeString(code[len(prefix):])
	if e != nil || json.Unmarshal(data, &v) != nil {
		return v, errors.New("invalid LocalLink invitation")
	}
	ip, p, e := net.SplitHostPort(v.Endpoint)
	n, pe := strconv.Atoi(p)
	if e != nil || pe != nil || n < 1 || n > 65535 || !localIPv4(ip) || !isHex(v.Pin, 32) || !isHex(v.Token, 24) {
		return v, errors.New("invitation must specify a local IPv4, a certificate fingerprint and a valid key")
	}
	return v, nil
}
func isHex(s string, n int) bool { b, e := hex.DecodeString(s); return e == nil && len(b) == n }
func randomHex(n int) (string, error) {
	b := make([]byte, n)
	_, e := rand.Read(b)
	return hex.EncodeToString(b), e
}
func fingerprint(b []byte) string              { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func newCertificate() (tls.Certificate, error) { return certificate(time.Hour) }
func certificate(life time.Duration) (tls.Certificate, error) {
	priv, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return tls.Certificate{}, e
	}
	serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if e != nil {
		return tls.Certificate{}, e
	}
	now := time.Now()
	template := x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "LocalLink invitation"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(life), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}, BasicConstraintsValid: true}
	der, e := x509.CreateCertificate(rand.Reader, &template, &template, &priv.PublicKey, priv)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, e
}

var reserved = regexp.MustCompile(`(?i)^(con|conin\$|conout\$|prn|aux|nul|com[0-9¹²³]|lpt[0-9¹²³])$`)

func safeRelative(name string) bool {
	if !utf8.ValidString(name) || len(name) > 1024 || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, `\:*?"<>|`) {
		return false
	}
	for _, piece := range strings.Split(name, "/") {
		if strings.TrimSpace(piece) != piece || strings.HasSuffix(piece, ".") || len(piece) > 250 || reserved.MatchString(strings.TrimSpace(strings.SplitN(piece, ".", 2)[0])) {
			return false
		}
		for _, r := range piece {
			if unicode.IsControl(r) || unicode.In(r, unicode.Cf) {
				return false
			}
		}
	}
	return true
}

var folderPattern = regexp.MustCompile(`^[a-f0-9]{20}$`)

func Start(ctx context.Context, bind, folder string, life time.Duration, log Message) (Invite, <-chan error, error) {
	return startListener(ctx, bind, folder, life, log, nil)
}
func startListener(ctx context.Context, bind, folder string, life time.Duration, log Message, pairing *PairReceiver) (Invite, <-chan error, error) {
	return startScoped(ctx, bind, folder, life, log, pairing, "all")
}

type listenerLifetime struct{ context.Context }

func (p *PairReceiver) Listening() bool {
	if p == nil {
		return false
	}
	lifetime := p.listener.Load()
	return lifetime != nil && lifetime.Err() == nil
}

func startScoped(ctx context.Context, bind, folder string, life time.Duration, log Message, pairing *PairReceiver, scope string) (Invite, <-chan error, error) {
	ip, _, e := net.SplitHostPort(bind)
	if e != nil || !localIPv4(ip) {
		return Invite{}, nil, errors.New("bind to a specific local IPv4 address, not all interfaces")
	}
	return startScopedOn(ctx, func() (net.Listener, error) {
		return net.Listen("tcp4", bind)
	}, folder, life, log, pairing, scope)
}

func startScopedOn(ctx context.Context, listen func() (net.Listener, error), folder string, life time.Duration, log Message, pairing *PairReceiver, scope string) (Invite, <-chan error, error) {
	if scope != "all" && scope != "files" && scope != "desktop" {
		return Invite{}, nil, errors.New("invalid listener scope")
	}
	if scope == "desktop" && pairing == nil {
		return Invite{}, nil, errors.New("desktop requires pairing")
	}
	if pairing == nil && (life <= 0 || life > time.Hour) {
		return Invite{}, nil, errors.New("invitation duration must be between zero and one hour")
	}
	var root *os.Root
	var e error
	if scope != "desktop" {
		root, e = openReceiveFolder(folder)
		if e != nil {
			return Invite{}, nil, e
		}
	}
	closeRoot := func() {
		if root != nil {
			_ = root.Close()
		}
	}
	raw, e := listen()
	if e != nil {
		closeRoot()
		return Invite{}, nil, e
	}
	var cert tls.Certificate
	if pairing != nil {
		cert = pairing.device.cert
	} else {
		cert, e = newCertificate()
	}
	if e != nil {
		raw.Close()
		closeRoot()
		return Invite{}, nil, e
	}
	var secret string
	if pairing == nil {
		secret, e = randomHex(24)
	}
	if e != nil {
		raw.Close()
		closeRoot()
		return Invite{}, nil, e
	}
	inv := Invite{raw.Addr().String(), fingerprint(cert.Certificate[0]), secret}
	deadline := time.Now().Add(life)
	slots := make(chan struct{}, 3)
	mux := http.NewServeMux()
	var budget *hostFileBudget
	if pairing != nil && pairing.limitHostFiles {
		budget = &hostFileBudget{root: root, slots: make(chan struct{}, 3), reservedBytes: make(map[string]int64)}
	}
	authorized := func(r *http.Request) bool {
		if pairing != nil {
			return pairing.permits(r, AccessFiles)
		}
		return time.Now().Before(deadline) && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+secret)) == 1
	}
	if pairing != nil {
		pairing.addRoutes(mux, scope)
	}

	paceFor := func(r *http.Request) *pacer {
		if pairing != nil && pairing.fileFlows != nil {
			return &pairing.fileFlows.forRequest(r).pace
		}
		return nil
	}
	var events FileEvents
	if pairing != nil && pairing.fileFlows != nil {
		events = pairing.fileFlows.events
	}
	var files fileHandlers
	if root != nil {
		fileRoute := func(handler http.HandlerFunc) http.HandlerFunc {
			// A host budget already has a shared admission queue. Receivers
			// without one still bound concurrency across both protocol versions.
			if budget == nil {
				serve := handler
				handler = func(w http.ResponseWriter, r *http.Request) {
					select {
					case slots <- struct{}{}:
						defer func() { <-slots }()
					default:
						http.Error(w, "receiver busy", http.StatusTooManyRequests)
						return
					}
					serve(w, r)
				}
			}
			if pairing != nil {
				serveFile := handler
				handler = pairing.withAccess(AccessFiles, func(w http.ResponseWriter, r *http.Request) {
					if !pairing.fileGate.TryRLock() {
						http.Error(w, "update pending", http.StatusServiceUnavailable)
						return
					}
					defer pairing.fileGate.RUnlock()
					serveFile(w, r)
				})
			}
			return files.wrap(handler)
		}
		if pairing != nil {
			resume := newResumeReceiver(root, authorized, paceFor, log, events)
			resume.commit = pairing.commitFile
			resume.device = pairing.device
			resume.budget = budget
			mux.HandleFunc("HEAD /v3/resume", fileRoute(resume.serve))
			mux.HandleFunc("POST /v3/resume", fileRoute(resume.serve))
		}
		mux.HandleFunc("POST /v3/directory", fileRoute(func(w http.ResponseWriter, r *http.Request) {
			if !authorized(r) {
				http.Error(w, "device is not paired or invitation expired", http.StatusUnauthorized)
				return
			}
			release, admitted := budget.admit(w)
			if !admitted {
				return
			}
			defer release()
			makeDirectory(root, pairing, w, r)
		}))
		mux.HandleFunc("POST /v1/file", fileRoute(func(w http.ResponseWriter, r *http.Request) {
			if !authorized(r) {
				http.Error(w, "device is not paired or invitation expired", http.StatusUnauthorized)
				return
			}
			releaseSlot, ok := budget.admit(w)
			if !ok {
				return
			}
			defer releaseSlot()
			if r.ContentLength < 0 {
				http.Error(w, "missing content length", http.StatusLengthRequired)
				return
			}
			if budget != nil {
				key, err := randomHex(12)
				if err != nil {
					http.Error(w, "could not reserve transfer space", 500)
					return
				}
				releaseSpace, ok := budget.reserve(w, key, r.ContentLength)
				if !ok {
					return
				}
				defer releaseSpace()
			}
			var device *Device
			if pairing != nil {
				device = pairing.device
			}
			finish, ok := device.reserveUpload(w, r, "", 0, log)
			if !ok {
				return
			}
			payload := &uploadCounter{ReadCloser: r.Body}
			r.Body = payload
			defer func() { finish(payload.count) }()
			receipt, outs, e := receive(root, w, r, paceFor(r), events, pairing)
			if e != nil {
				if log != nil {
					log("Отклонено: " + e.Error())
				}
				http.Error(w, "transfer failed: "+e.Error(), http.StatusBadRequest)
				return
			}
			if device != nil {
				_, pin, _ := remote(r)
				device.recordFile(pin, "receive", outs, receipt, log)
			}
			if log != nil {
				log("Получено: " + outs + " (" + strconv.FormatInt(receipt.Size, 10) + " байт)")
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(receipt)
		}))
		// Public only in the sense that it is local: every request, including the built-in
		// self-test, needs the unguessable short-lived invitation and encrypted channel.
		mux.HandleFunc("POST /v1/check", fileRoute(func(w http.ResponseWriter, r *http.Request) {
			if !authorized(r) {
				http.Error(w, "device is not paired or invitation expired", http.StatusUnauthorized)
				return
			}
			releaseSlot, ok := budget.admit(w)
			if !ok {
				return
			}
			defer releaseSlot()
			if r.ContentLength != 65536 {
				http.Error(w, "invalid test payload", 400)
				return
			}
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Second))
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(10 * time.Second))
			data, e := io.ReadAll(io.LimitReader(r.Body, 65537))
			if e != nil || len(data) != 65536 {
				http.Error(w, "test data incomplete", 400)
				return
			}
			key, err := randomHex(12)
			if err != nil {
				http.Error(w, "could not create test storage", 500)
				return
			}
			tmp := ".locallink-check-" + key
			f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				http.Error(w, "cannot write to the selected folder", 500)
				return
			}
			defer root.Remove(tmp)
			_, err = f.Write(data)
			closeErr := f.Close()
			if err != nil || closeErr != nil {
				http.Error(w, "test write failed", 500)
				return
			}
			persisted, err := root.ReadFile(tmp)
			if err != nil || fingerprint(data) != fingerprint(persisted) {
				http.Error(w, "test file hash mismatch", 500)
				return
			}
			w.Header().Set("X-LocalLink-Hash", fingerprint(persisted))
			_, _ = w.Write(persisted)
		}))
	}
	server := &http.Server{Handler: mux, MaxHeaderBytes: 8192, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second,
		TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}}
	done := make(chan error, 1)
	lifetime := &listenerLifetime{ctx}
	if pairing != nil {
		// Authentication of a new self-signed identity occurs by comparing
		// the pairing code. Every subsequent route also checks the saved pin.
		server.TLSConfig.ClientAuth = tls.RequireAnyClientCert
		server.TLSConfig.VerifyConnection = validPeerCertificate
		server.BaseContext = func(net.Listener) context.Context { return ctx }
		pairing.listener.Store(lifetime)
	}
	go func() {
		if pairing != nil {
			<-ctx.Done()
			_ = server.Close()
			return
		}
		// After expiry reject all new requests, but give admitted transfers time to finish.
		t := time.NewTimer(life)
		defer t.Stop()
		select {
		case <-ctx.Done():
			_ = server.Close()
		case <-t.C:
			if log != nil {
				log("Срок приглашения истёк. Новые передачи закрыты.")
			}
			_ = server.Shutdown(context.Background())
		}
	}()
	go func() {
		err := server.ServeTLS(raw, "", "")
		if pairing != nil {
			pairing.listener.CompareAndSwap(lifetime, nil)
		}
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		_ = server.Shutdown(context.Background())
		// Close() can remove active connections before their handlers finish.
		// Wait for staging writes, quota refunds and receipts as well.
		files.finish()
		closeRoot()
		done <- err
		close(done)
	}()
	return inv, done, nil
}

type deadlineReader struct {
	r   io.Reader
	c   *http.ResponseController
	ctx context.Context
}

func (d deadlineReader) Read(b []byte) (int, error) {
	_ = d.c.SetReadDeadline(time.Now().Add(45 * time.Second))
	if err := d.ctx.Err(); err != nil {
		return 0, err
	}
	return d.r.Read(b)
}

func receive(root *os.Root, w http.ResponseWriter, r *http.Request, pace *pacer, events FileEvents, pairing *PairReceiver) (Receipt, string, error) {
	var zero Receipt
	name, e := base64.RawURLEncoding.DecodeString(r.Header.Get("X-LocalLink-Path"))
	key := r.Header.Get("X-LocalLink-Batch")
	hash := r.Header.Get("X-LocalLink-Hash")
	if e != nil || !safeRelative(string(name)) || !folderPattern.MatchString(key) || !isHex(hash, 32) || r.ContentLength < 0 {
		return zero, "", errors.New("invalid file metadata")
	}
	// Scope every path operation to the destination root. Output names are never replaced.
	batch := "LocalLink-" + key
	dst := path.Join(batch, string(name))
	if e = root.MkdirAll(path.Dir(dst), 0700); e != nil {
		return zero, "", errors.New("cannot create destination directory")
	}
	salt, e := randomHex(12)
	if e != nil {
		return zero, "", e
	}
	temporary := path.Join(batch, ".locallink-"+salt+".part")
	f, e := root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return zero, "", errors.New("cannot create staging file")
	}
	defer root.Remove(temporary)
	h := sha256.New()
	reader := receiveProgress(r, w, pace, events, salt, string(name), 0, r.ContentLength)
	count, copyErr := io.Copy(io.MultiWriter(f, h), reader)
	phase := "failed"
	defer func() { events.emit(salt, string(name), phase, count, r.ContentLength) }()
	syncErr, closeErr := f.Sync(), f.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil || count != r.ContentLength {
		return zero, "", errors.New("incomplete write or insufficient space")
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if sum != hash {
		return zero, "", errors.New("SHA-256 mismatch")
	}
	if e = pairing.commitFile(r, func() error { return root.Link(temporary, dst) }); e != nil {
		if errors.Is(e, errReceiveRevoked) {
			return zero, "", e
		}
		if errors.Is(e, os.ErrExist) {
			return zero, "", errors.New("name already exists; not overwritten")
		}
		return zero, "", errors.New("cannot commit file; destination must support hard links (APFS/NTFS)")
	}
	phase = "done"
	return Receipt{count, sum}, dst, nil
}

func validPeerCertificate(cs tls.ConnectionState) error {
	if len(cs.PeerCertificates) != 1 {
		return fmt.Errorf("%w: invalid peer certificate", ErrMediaDenied)
	}
	cert := cs.PeerCertificates[0]
	if now := time.Now(); now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return fmt.Errorf("%w: проверь часы обоих устройств и срок действия сертификата", ErrMediaDenied)
	}
	return nil
}

func client(v Invite) *http.Client { return connection(v, nil, nil) }
func connection(v Invite, me *Device, identify func(string) error) *http.Client {
	t := &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ExpectContinueTimeout: 2 * time.Second, IdleConnTimeout: 5 * time.Second, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 45 * time.Second,
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true,
			// First-contact authentication is against the entire certificate fingerprint in the invite.
			VerifyConnection: func(cs tls.ConnectionState) error {
				if err := validPeerCertificate(cs); err != nil {
					return err
				}
				pin := fingerprint(cs.PeerCertificates[0].Raw)
				if identify != nil {
					return identify(pin)
				}
				if subtle.ConstantTimeCompare([]byte(pin), []byte(v.Pin)) != 1 {
					return fmt.Errorf("%w: certificate does not match the invitation", ErrMediaDenied)
				}
				return nil
			}}}
	if me != nil {
		t.TLSClientConfig.Certificates = []tls.Certificate{me.cert}
	}
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type source struct {
	full, name string
	info       os.FileInfo
}

func collect(ctx context.Context, paths []string) ([]source, error) {
	var files []source
	seen := map[string]bool{}
	for _, p := range paths {
		if err := CheckLocalPath(p); err != nil {
			return nil, err
		}
		p = filepath.Clean(p)
		base := filepath.Base(p)
		err := filepath.WalkDir(p, func(full string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := CheckLocalPath(full); err != nil {
				return err
			}
			if d.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("symbolic links are not sent: %s", full)
			}
			info, e := d.Info()
			if e != nil {
				return e
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				return fmt.Errorf("not a regular file: %s", full)
			}
			rel, e := filepath.Rel(p, full)
			if e != nil {
				return e
			}
			name := path.Join(base, filepath.ToSlash(rel))
			if !safeRelative(name) {
				return fmt.Errorf("incompatible path: %s", name)
			}
			key := strings.ToLower(name)
			if seen[key] {
				return fmt.Errorf("duplicate destination: %s", name)
			}
			seen[key] = true
			// WalkDir visits a parent immediately before its first child.
			// Non-empty directories will be created by their children.
			if n := len(files); n > 0 && rel != "." && files[n-1].info.IsDir() && path.Dir(name) == files[n-1].name {
				files = files[:n-1]
			}
			files = append(files, source{full, name, info})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if len(files) == 0 {
		return nil, errors.New("выбери файлы или папки")
	}
	return files, nil
}

type progress struct {
	r           io.Reader
	log         Message
	last        time.Time
	started     time.Time
	baseline    int64
	sent, total int64
	name        string
	id          string
	events      FileEvents
}

func (p *progress) Read(b []byte) (int, error) {
	if p.started.IsZero() {
		p.started, p.baseline = time.Now(), p.sent
	}
	n, e := p.r.Read(b)
	p.sent += int64(n)
	if n > 0 && (p.log != nil || p.events != nil) && (time.Since(p.last) > time.Second || p.sent == p.total) {
		p.last = time.Now()
		var rate int64
		if elapsed := p.last.Sub(p.started); elapsed >= 50*time.Millisecond {
			rate = int64(float64(p.sent-p.baseline) / elapsed.Seconds())
		}
		if p.events != nil {
			p.events(FileProgress{ID: p.id, Name: p.name, Phase: "copy", Bytes: p.sent, Total: p.total, BytesPerSecond: rate})
		}
		if p.log != nil {
			message := fmt.Sprintf("%s: %d / %d байт", p.name, p.sent, p.total)
			if rate > 0 {
				message += fmt.Sprintf(" · %.1f КиБ/с", float64(rate)/1024)
			}
			p.log(message)
		}
	}
	return n, e
}

type cancellable struct {
	ctx context.Context
	r   io.Reader
}

func (c cancellable) Read(b []byte) (int, error) {
	if e := c.ctx.Err(); e != nil {
		return 0, e
	}
	return c.r.Read(b)
}

func receiveProgress(r *http.Request, w http.ResponseWriter, pace *pacer, events FileEvents, id, name string, offset, total int64) io.Reader {
	reader := pacedReader{deadlineReader{r.Body, http.NewResponseController(w), r.Context()}, r.Context(), pace}
	events.emit(id, name, "copy", offset, total)
	return &progress{r: reader, events: events, id: id, sent: offset, total: total, name: name}
}

func Send(ctx context.Context, code string, paths []string, log Message) error {
	v, e := parse(code)
	if e != nil {
		return e
	}
	c := client(v)
	return send(ctx, c, v, paths, log)
}
func send(ctx context.Context, c *http.Client, v Invite, paths []string, log Message) error {
	return (*Device)(nil).sendWithPace(ctx, c, v, paths, log, nil, nil)
}
func (d *Device) sendWithPace(ctx context.Context, c *http.Client, v Invite, paths []string, log Message, pace *pacer, events FileEvents) error {
	defer c.CloseIdleConnections()
	files, e := collect(ctx, paths)
	if e != nil {
		return e
	}
	batch, e := stableBatch(v, files)
	if e != nil {
		return e
	}
	count := 0
	for _, s := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if d != nil && (!d.hasPin(v.Pin) || !d.allowsOutgoing(v.Pin)) {
			return errSendRevoked
		}
		events.emit(s.name, s.name, "hash", 0, 0)
		if s.info.IsDir() {
			e = sendDirectory(ctx, c, v, batch, s.name)
		} else {
			count++
			e = d.sendFile(ctx, c, v, batch, s, log, pace, events)
		}
		if e != nil {
			events.emit(s.name, s.name, "failed", 0, 0)
			return fmt.Errorf("%s: %w", s.name, e)
		}
		events.emit(s.name, s.name, "done", 0, 0)
	}
	if log != nil {
		log(fmt.Sprintf("Передано файлов с SHA-256: %d. Пустых папок: %d.", count, len(files)-count))
	}
	return nil
}

func (d *Device) sendFile(ctx context.Context, c *http.Client, v Invite, batch string, s source, log Message, pace *pacer, events FileEvents) (result error) {
	if err := CheckLocalPath(s.full); err != nil {
		return err
	}
	f, e := openSource(s.full)
	if e != nil {
		return e
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !os.SameFile(info, s.info) || !info.Mode().IsRegular() {
		return errors.New("файл в очереди заменён")
	}
	h := sha256.New()
	if log != nil {
		log("Проверка SHA-256: " + s.name)
	}
	size, e := io.Copy(h, cancellable{ctx, f})
	if e != nil {
		return e
	}
	if _, e = f.Seek(0, io.SeekStart); e != nil {
		return e
	}
	if stat, e := f.Stat(); e != nil || stat.Size() != size || size != s.info.Size() || !stat.ModTime().Equal(s.info.ModTime()) {
		return errors.New("source changed while hashing")
	}
	sum := hex.EncodeToString(h.Sum(nil))
	defer func() {
		if result == nil && d != nil {
			d.recordFile(v.Pin, "send", s.name, Receipt{size, sum}, log)
		}
	}()
	if v.Token == "" {
		supported, err := d.sendResumable(ctx, c, v, batch, s, f, sum, size, log, pace, events)
		if supported {
			return err
		}
	}
	var body io.Reader = http.NoBody
	if size > 0 {
		body = &progress{r: pacedReader{io.LimitReader(f, size), ctx, pace}, log: log, total: size, name: s.name, id: s.name, events: events}
	}
	req, e := http.NewRequestWithContext(ctx, "POST", "https://"+v.Endpoint+"/v1/file", body)
	if e != nil {
		return e
	}
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+v.Token)
	req.Header.Set("X-LocalLink-Path", base64.RawURLEncoding.EncodeToString([]byte(s.name)))
	req.Header.Set("X-LocalLink-Batch", batch)
	req.Header.Set("X-LocalLink-Hash", sum)
	resp, e := c.Do(req)
	if e != nil {
		return e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	var receipt Receipt
	if e = json.NewDecoder(io.LimitReader(resp.Body, 1024)).Decode(&receipt); e != nil || receipt.Hash != sum || receipt.Size != size {
		return errors.New("receiver did not confirm the expected size and SHA-256")
	}
	return nil
}

func Check(ctx context.Context, code string) (string, error) {
	v, e := parse(code)
	if e != nil {
		return "", e
	}
	return check(ctx, client(v), v)
}
func check(ctx context.Context, c *http.Client, v Invite) (string, error) {
	defer c.CloseIdleConnections()
	data := make([]byte, 65536)
	if _, e := rand.Read(data); e != nil {
		return "", e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", "https://"+v.Endpoint+"/v1/check", strings.NewReader(string(data)))
	if e != nil {
		return "", e
	}
	req.Header.Set("Authorization", "Bearer "+v.Token)
	start := time.Now()
	resp, e := c.Do(req)
	if e != nil {
		return "", e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		if v.Token == "" && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return "", fmt.Errorf("приём отклонён (%s). Открой приём для этой пары или проверь право «Файлы»", resp.Status)
		}
		return "", fmt.Errorf("проверка приёма: %s (%s)", resp.Status, strings.TrimSpace(string(detail)))
	}
	back, e := io.ReadAll(io.LimitReader(resp.Body, 65537))
	sum := fingerprint(data)
	if e != nil || len(back) != len(data) || resp.Header.Get("X-LocalLink-Hash") != sum || fingerprint(back) != sum {
		return "", errors.New("bidirectional SHA-256 mismatch")
	}
	tempDir := os.TempDir()
	if err := CheckLocalPath(tempDir); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(tempDir, "locallink-self-test-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(back)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return "", errors.New("local test write failed")
	}
	persisted, err := os.ReadFile(f.Name())
	if err != nil || fingerprint(persisted) != sum {
		return "", errors.New("local test file hash mismatch")
	}
	return fmt.Sprintf("Проверка пройдена: тестовый файл 64 КиБ записан на обоих устройствах, SHA-256 совпал (%s).", time.Since(start).Round(time.Millisecond)), nil
}

func LocalIPs() []string {
	addrs, _ := net.InterfaceAddrs()
	var ips []string
	for _, a := range addrs {
		v, _, _ := net.ParseCIDR(a.String())
		if v != nil && localIPv4(v.String()) && !v.IsLoopback() {
			ips = append(ips, v.String())
		}
	}
	return ips
}

// A shared file-only limiter. It never sleeps on a screen or input handler.
type pacer struct {
	init  sync.Once
	slot  chan struct{}
	limit func() int64
}
type pacedReader struct {
	r   io.Reader
	ctx context.Context
	p   *pacer
}

func (p pacedReader) Read(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	if p.p == nil || p.p.limit == nil {
		return p.r.Read(b)
	}
	bytes := p.p.limit()
	chunk := int64(64 * 1024)
	if bytes > 0 {
		chunk = min(chunk, max(1, bytes/4))
	}
	if int64(len(b)) > chunk {
		b = b[:chunk]
	}
	n, e := p.r.Read(b)
	if n <= 0 {
		return n, e
	}
	if bytes <= 0 {
		return n, e
	}
	p.p.init.Do(func() { p.p.slot = make(chan struct{}, 1) })
	select {
	case p.p.slot <- struct{}{}:
		defer func() { <-p.p.slot }()
	case <-p.ctx.Done():
		return 0, p.ctx.Err()
	}
	// Read the shared limit again after taking the file-only slot. A
	// cancelled reader leaves no reservation for the next transfer.
	bytes = p.p.limit()
	if bytes <= 0 {
		return n, e
	}
	timer := time.NewTimer(time.Duration(int64(time.Second) * int64(n) / bytes))
	defer timer.Stop()
	select {
	case <-timer.C:
		if err := p.ctx.Err(); err != nil {
			return 0, err
		}
		return n, e
	case <-p.ctx.Done():
		return 0, p.ctx.Err()
	}
}

type uploadCounter struct {
	io.ReadCloser
	count int64
}

func (body *uploadCounter) Read(p []byte) (int, error) {
	n, err := body.ReadCloser.Read(p)
	body.count += int64(n)
	return n, err
}
