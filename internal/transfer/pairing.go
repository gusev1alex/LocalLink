package transfer

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Device struct {
	dir  string
	cert tls.Certificate
	Pin  string
}

type identityFile struct{ Certificate, Secret []byte }
type peerFile struct{ Endpoint, Pin string }

func DeviceForUser() (*Device, error) {
	dir, e := os.UserConfigDir()
	if e != nil {
		return nil, e
	}
	return OpenDevice(filepath.Join(dir, "LocalLink"))
}

func OpenDevice(dir string) (*Device, error) {
	if e := CheckLocalPath(filepath.Join(dir, "identity.json")); e != nil {
		return nil, e
	}
	if e := CheckLocalPath(filepath.Join(dir, "peers")); e != nil {
		return nil, e
	}
	if e := CheckLocalPath(filepath.Join(dir, "device-settings")); e != nil {
		return nil, e
	}
	if e := os.MkdirAll(filepath.Join(dir, "peers"), 0700); e != nil {
		return nil, e
	}
	p := filepath.Join(dir, "identity.json")
	b, e := os.ReadFile(p)
	if errors.Is(e, os.ErrNotExist) {
		c, err := certificate(5 * 365 * 24 * time.Hour)
		if err != nil {
			return nil, err
		}
		key, err := x509.MarshalECPrivateKey(c.PrivateKey.(*ecdsa.PrivateKey))
		if err != nil {
			return nil, err
		}
		b, _ = json.Marshal(identityFile{c.Certificate[0], key})
		// Exclusive, atomic publication: macOS GUI may create two helpers concurrently.
		if err = publish(dir, p, b, false); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		b, e = os.ReadFile(p)
	}
	if e != nil {
		return nil, e
	}
	var rec identityFile
	if json.Unmarshal(b, &rec) != nil {
		return nil, errors.New("LocalLink identity is unreadable")
	}
	key, e := x509.ParseECPrivateKey(rec.Secret)
	if e != nil {
		return nil, e
	}
	leaf, e := x509.ParseCertificate(rec.Certificate)
	if e != nil {
		return nil, e
	}
	public, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok || !key.PublicKey.Equal(public) {
		return nil, errors.New("LocalLink identity does not match its key")
	}
	cert := tls.Certificate{Certificate: [][]byte{rec.Certificate}, PrivateKey: key, Leaf: leaf}
	return &Device{dir, cert, fingerprint(rec.Certificate)}, nil
}

func publish(dir, dst string, data []byte, replace bool) error {
	f, e := os.CreateTemp(dir, ".locallink-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, w := f.Write(data)
	syncErr := f.Sync()
	c := f.Close()
	if e = errors.Join(w, syncErr, c); e != nil {
		return e
	}
	if replace {
		return os.Rename(f.Name(), dst)
	}
	return os.Link(f.Name(), dst)
}

func address(s string) (string, error) {
	s = strings.TrimSpace(s)
	if localIPv4(s) {
		return net.JoinHostPort(s, fmt.Sprint(Port)), nil
	}
	ip, p, e := net.SplitHostPort(s)
	if e == nil && localIPv4(ip) {
		v, _ := netip.ParseAddr(ip)
		n, pe := strconv.Atoi(p)
		if p != fmt.Sprint(Port) && !(v.IsLoopback() && pe == nil && n > 0 && n <= 65535) {
			return "", errors.New("LocalLink работает на порту 43134")
		}
		return net.JoinHostPort(ip, p), nil
	}
	return "", errors.New("введи локальный IPv4 второго устройства")
}

func (d *Device) SavedHosts() []string {
	var hosts []string
	for _, endpoint := range d.savedEndpoints() {
		ip, _, _ := net.SplitHostPort(endpoint)
		hosts = append(hosts, ip)
	}
	return hosts
}

func (d *Device) savedEndpoints() []string {
	entries, e := os.ReadDir(filepath.Join(d.dir, "peers"))
	if e != nil {
		return nil
	}
	var hosts []string
	for _, entry := range entries {
		if entry.IsDir() || len(entry.Name()) != 69 || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		b, e := os.ReadFile(filepath.Join(d.dir, "peers", entry.Name()))
		if e != nil {
			continue
		}
		var p peerFile
		if json.Unmarshal(b, &p) != nil {
			continue
		}
		endpoint, e := address(p.Endpoint)
		if e != nil || endpoint != p.Endpoint || !isHex(p.Pin, 32) || filepath.Base(d.peerPath(endpoint)) != entry.Name() {
			continue
		}
		hosts = append(hosts, endpoint)
	}
	sort.Strings(hosts)
	return hosts
}
func PreferredLocalIP(host string) string {
	ep, e := address(host)
	if e != nil {
		return ""
	}
	// UDP connect chooses a local route; without a write, no packet is sent.
	r, e := net.ResolveUDPAddr("udp4", ep)
	if e != nil {
		return ""
	}
	c, e := net.DialUDP("udp4", nil, r)
	if e != nil {
		return ""
	}
	defer c.Close()
	if a, ok := c.LocalAddr().(*net.UDPAddr); ok {
		if ip := a.IP.String(); localIPv4(ip) {
			return ip
		}
	}
	return ""
}

func (d *Device) peerPath(endpoint string) string {
	return filepath.Join(d.dir, "peers", fingerprint([]byte(endpoint))+".json")
}
func (d *Device) known(endpoint string) (peerFile, error) {
	var p peerFile
	raw, e := os.ReadFile(d.peerPath(endpoint))
	if e != nil {
		return p, e
	}
	if json.Unmarshal(raw, &p) != nil || p.Endpoint != endpoint || !isHex(p.Pin, 32) {
		return p, errors.New("stored LocalLink pair is invalid")
	}
	return p, nil
}
func (d *Device) remember(endpoint, pin string) error {
	old, e := d.known(endpoint)
	if e == nil {
		if old.Pin == pin {
			return nil
		}
		return errors.New("отпечаток устройства изменился; сначала удали старую пару")
	}
	if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	file, _ := json.Marshal(peerFile{endpoint, pin})
	if e = publish(filepath.Join(d.dir, "peers"), d.peerPath(endpoint), file, false); errors.Is(e, os.ErrExist) {
		p, err := d.known(endpoint)
		if err == nil && p.Pin == pin {
			return nil
		}
		return errors.New("для этого адреса уже сохранено другое устройство")
	}
	return e
}
func (d *Device) Forget(host string) error {
	ep, e := address(host)
	if e != nil {
		return e
	}
	v, _ := d.known(ep)
	if v.Pin != "" {
		for _, other := range d.savedEndpoints() {
			if other == ep {
				continue
			}
			if alias, err := d.known(other); err == nil && alias.Pin == v.Pin {
				if err = os.Remove(d.peerPath(other)); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
		}
	}
	e = os.Remove(d.peerPath(ep))
	if e == nil {
		d.forgetRoutes(v.Pin)
	}
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	return e
}

type expectedPeerKey struct{}

// WithExpectedPeer binds a local selection to the certificate the UI showed.
func WithExpectedPeer(ctx context.Context, pin string) context.Context {
	if pin == "" {
		return ctx
	}
	return context.WithValue(ctx, expectedPeerKey{}, pin)
}

func verifySelectedPeer(ctx context.Context, pin string) error {
	if expected, ok := ctx.Value(expectedPeerKey{}).(string); ok && expected != pin {
		return fmt.Errorf("%w: сохранённая пара изменилась; обнови список устройств", ErrMediaDenied)
	}
	return nil
}

func (d *Device) desktopConnectionTo(host string) (Invite, *http.Client, error) {
	ep, e := address(host)
	if e != nil {
		return Invite{}, nil, e
	}
	p, e := d.known(ep)
	if errors.Is(e, os.ErrNotExist) {
		return Invite{}, nil, fmt.Errorf("%w: сначала подтверди пару", ErrMediaDenied)
	}
	if e != nil {
		return Invite{}, nil, e
	}
	ip, _, _ := net.SplitHostPort(d.routed(ep, p.Pin))
	v := Invite{Endpoint: net.JoinHostPort(ip, fmt.Sprint(DesktopPort)), Pin: p.Pin}
	return v, connection(v, d, nil), nil
}
func (d *Device) connectionTo(host string) (Invite, *http.Client, error) {
	ep, e := address(host)
	if e != nil {
		return Invite{}, nil, e
	}
	peer, e := d.known(ep)
	if errors.Is(e, os.ErrNotExist) {
		return Invite{}, nil, errors.New("сначала нажми «Подключиться» и подтверди пару")
	}
	if e != nil {
		return Invite{}, nil, e
	}
	v := Invite{Endpoint: d.routed(ep, peer.Pin), Pin: peer.Pin}
	return v, connection(v, d, nil), nil
}
func (d *Device) Send(ctx context.Context, host string, files []string, log Message) error {
	return d.SendFiles(ctx, host, files, log, nil, nil)
}
func (d *Device) Check(ctx context.Context, host string) (string, error) {
	v, c, e := d.connectionTo(host)
	if e != nil {
		return "", e
	}
	if err := verifySelectedPeer(ctx, v.Pin); err != nil {
		return "", err
	}
	if !d.allowsOutgoing(v.Pin) {
		return "", errSendRevoked
	}
	return check(ctx, c, v)
}

type PairRequest struct {
	ID, Endpoint, Pin, Comparison string
	expiry                        time.Time
}
type PairReceiver struct {
	fileGate           sync.RWMutex
	device             *Device
	show               func(PairRequest)
	mu                 sync.Mutex
	pending            map[string]PairRequest
	last               time.Time
	video              *ScreenShare
	control            *Control
	fileFlows          *receiveFlows
	audio              *AudioShare
	microphone         *Microphone
	changePrimary      PrimaryDisplayChange
	only               string
	access             receiverAccess
	details            func() HostDetails
	filesStatus        func() *PairReceiver
	listener           atomic.Pointer[listenerLifetime]
	certificateDesktop bool
	pairingClosed      atomic.Bool
	limitHostFiles     bool
}

func (d *Device) IsPaired(host string) bool {
	ep, e := address(host)
	if e != nil {
		return false
	}
	_, e = d.known(ep)
	return e == nil
}

// Restrict must be called before Listen. Only this already-paired endpoint can
// use the services, and new pairing requests are not accepted while unattended.
func (p *PairReceiver) Restrict(host string) error {
	ep, e := address(host)
	if e != nil {
		return e
	}
	if _, e = p.device.known(ep); e != nil {
		return errors.New("already-paired device required for unattended access")
	}
	p.only = ep
	return nil
}
func (d *Device) Receiver(show func(PairRequest)) *PairReceiver {
	return &PairReceiver{device: d, show: show, pending: map[string]PairRequest{}}
}

// AllowVideo must be attached before Listen. It is off by default and independent of file reception.
func (p *PairReceiver) DescribeHost(f func() HostDetails)           { p.details = f }
func (p *PairReceiver) ReportFilesFrom(source func() *PairReceiver) { p.filesStatus = source }
func (p *PairReceiver) AllowVideo(v *ScreenShare)                   { p.video = v }
func (p *PairReceiver) AllowControl(v *Control)                     { p.control = v }
func (p *PairReceiver) AllowAudio(v *AudioShare)                    { p.audio = v }

// UseCertificateDesktop binds manual media toggles to a selected certificate.
// Configure before ListenDesktop.
func (p *PairReceiver) UseCertificateDesktop() { p.certificateDesktop = true }
func (p *PairReceiver) SetPairingOpen(open bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pairingClosed.Store(!open)
	if !open {
		clear(p.pending)
	}
}
func (p *PairReceiver) ListenFiles(ctx context.Context, bind, folder string, log Message) (<-chan error, error) {
	_, done, e := startScoped(ctx, bind, folder, 0, log, p, "files")
	return done, e
}
func (p *PairReceiver) ListenDesktop(ctx context.Context, bind string, log Message) (<-chan error, error) {
	_, done, e := startScoped(ctx, bind, "", 0, log, p, "desktop")
	return done, e
}
func (p *PairReceiver) Listen(ctx context.Context, bind, folder string, log Message) (<-chan error, error) {
	_, done, e := startListener(ctx, bind, folder, 0, log, p)
	return done, e
}
func (p *PairReceiver) Approve(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	q, ok := p.pending[id]
	if !ok || time.Now().After(q.expiry) {
		delete(p.pending, id)
		return errors.New("запрос истёк; подключись ещё раз")
	}
	if e := p.device.remember(q.Endpoint, q.Pin); e != nil {
		return e
	}
	delete(p.pending, id)
	return nil
}
func (p *PairReceiver) Reject(id string) {
	p.mu.Lock()
	delete(p.pending, id)
	p.mu.Unlock()
}
func remote(r *http.Request) (string, string, bool) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) != 1 {
		return "", "", false
	}
	ip, _, e := net.SplitHostPort(r.RemoteAddr)
	if e != nil || !localIPv4(ip) {
		return "", "", false
	}
	ep, _ := address(ip)
	c := r.TLS.PeerCertificates[0]
	if now := time.Now(); now.Before(c.NotBefore) || now.After(c.NotAfter) {
		return "", "", false
	}
	return ep, fingerprint(c.Raw), true
}
func (p *PairReceiver) allowed(r *http.Request) bool {
	ep, fp, ok := remote(r)
	if !ok {
		return false
	}
	if p.only != "" && ep != p.only {
		return false
	}
	saved, e := p.device.known(ep)
	if e == nil && saved.Pin == fp {
		return true
	}
	return p.only == "" && (p.certificateDesktop || (p.fileFlows != nil && p.fileFlows.local)) && p.device.hasPin(fp)
}
func compare(a, b string) string {
	xs := []string{a, b}
	sort.Strings(xs)
	hex := strings.ToUpper(fingerprint([]byte("LocalLink pairing v2:" + xs[0] + ":" + xs[1]))[:16])
	return hex[:4] + "-" + hex[4:8] + "-" + hex[8:12] + "-" + hex[12:]
}
func (p *PairReceiver) desktopPeer(r *http.Request) string {
	ep, fp, _ := remote(r)
	if p.certificateDesktop || p.managed() {
		return fp
	}
	return ep
}
func (p *PairReceiver) addRoutes(m *http.ServeMux, scope string) {
	if scope != "files" || p.details != nil {
		m.HandleFunc("GET /v3/host", func(w http.ResponseWriter, r *http.Request) {
			access := p.statusAccess(r)
			if !access.allowed {
				http.Error(w, "device not authorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/json")
			var details *HostDetails
			if p.details != nil {
				v := p.details()
				details = &v
			}
			var permissions *hostPermissions
			if access.standing {
				permissions = &access.permissions
			}
			fileOpen := scope != "desktop" && access.permissions.Files
			if p.filesStatus != nil {
				other := p.filesStatus()
				fileOpen = other.Listening() && other.permits(r, AccessFiles)
			}
			peer, pin, _ := remote(r)
			if p.certificateDesktop || access.standing {
				peer = pin
			}
			_ = json.NewEncoder(w).Encode(struct {
				Version     string           `json:"version"`
				Managed     bool             `json:"standing_access"`
				Home        bool             `json:"home_mode,omitempty"`
				Owner       bool             `json:"owner,omitempty"`
				RightScreen bool             `json:"screen"`
				RightInput  bool             `json:"input"`
				RightAudio  bool             `json:"audio"`
				RightFiles  bool             `json:"files"`
				Details     *HostDetails     `json:"details,omitempty"`
				Permissions *hostPermissions `json:"permissions,omitempty"`
			}{
				Version: Version, Managed: access.standing, Home: access.home, Owner: access.owner,
				RightScreen: access.permissions.Screen && p.video.enabledFor(peer), RightInput: access.permissions.Input && p.control.enabledFor(peer),
				RightAudio: access.permissions.Audio && p.audio.enabledFor(peer), RightFiles: fileOpen,
				Details: details, Permissions: permissions,
			})
		})
	}

	if scope != "files" {
		p.addMicrophoneRoute(m)
		if p.changePrimary != nil {
			m.HandleFunc("POST /v3/primary-display", p.withAccess(AccessScreen|AccessKeyboard|AccessMouse, p.servePrimaryDisplay))
		}
		m.HandleFunc("GET /v2/audio", p.withAccess(AccessAudio, func(w http.ResponseWriter, r *http.Request) {
			if p.audio == nil {
				http.Error(w, "audio not available", http.StatusNotImplemented)
				return
			}
			peer := p.desktopPeer(r)
			trace := p.video.activeTrace(peer, r.Header.Get(traceHeader))
			p.audio.serve(peer, w, r.WithContext(WithTrace(r.Context(), trace)))
		}))
		m.HandleFunc("POST /v2/control", p.withAccess(AccessInput, func(w http.ResponseWriter, r *http.Request) {
			if p.control == nil {
				http.Error(w, "control unavailable", http.StatusNotImplemented)
				return
			}
			p.control.serveGranted(p.desktopPeer(r), p.video, w, r, p)
		}))
		screen := func(custom bool) http.HandlerFunc {
			return p.withAccess(AccessScreen, func(w http.ResponseWriter, r *http.Request) {
				if p.video == nil {
					http.Error(w, "this host does not support screen capture", http.StatusNotImplemented)
					return
				}
				p.video.serve(p.desktopPeer(r), w, r, custom, p.device)
			})
		}
		m.HandleFunc("GET /v2/screen", screen(false))
		m.HandleFunc("GET /v3/screen", screen(true))
		m.HandleFunc("POST /v3/video-profile", screen(true))
	}
	if scope == "desktop" || p.only != "" {
		return
	}
	m.HandleFunc("POST /v2/pair", func(w http.ResponseWriter, r *http.Request) {
		ep, fp, ok := remote(r)
		if !ok || fp == p.device.Pin || r.ContentLength != 0 {
			http.Error(w, "invalid pair request", 400)
			return
		}
		if p.allowed(r) || (p.only == "" && p.device.hasPinForRequest(r)) {
			p.device.advertise(w, r)
			w.Header().Set(deviceNameHeader, deviceNameHeaderValue())
			p.device.rememberName(fp, decodeDeviceName(r.Header.Get(deviceNameHeader)))
			w.WriteHeader(204)
			return
		}
		if prior, e := p.device.known(ep); e == nil && prior.Pin != fp {
			http.Error(w, "forget old pair first", 409)
			return
		}
		p.mu.Lock()
		if p.pairingClosed.Load() {
			p.mu.Unlock()
			http.Error(w, "pairing is closed on Windows", http.StatusForbidden)
			return
		}
		now := time.Now()
		for id, q := range p.pending {
			if now.After(q.expiry) {
				delete(p.pending, id)
				continue
			}
			if q.Endpoint == ep && q.Pin == fp {
				p.mu.Unlock()
				w.WriteHeader(202)
				return
			}
		}
		if len(p.pending) >= 4 || now.Sub(p.last) < time.Second {
			p.mu.Unlock()
			http.Error(w, "too many requests", 429)
			return
		}
		id, e := randomHex(12)
		if e != nil {
			p.mu.Unlock()
			http.Error(w, "could not create request", 500)
			return
		}
		q := PairRequest{ID: id, Endpoint: ep, Pin: fp, Comparison: compare(p.device.Pin, fp),
			expiry: now.Add(90 * time.Second)}
		p.pending[id] = q
		p.last = now
		p.mu.Unlock()
		if p.show != nil {
			p.show(q)
		}
		w.WriteHeader(202)
	})
	m.HandleFunc("GET /v2/pair", func(w http.ResponseWriter, r *http.Request) {
		if p.allowed(r) || (p.only == "" && p.device.hasPinForRequest(r)) {
			p.device.advertise(w, r)
			_, pin, _ := remote(r)
			p.device.rememberName(pin, decodeDeviceName(r.Header.Get(deviceNameHeader)))
			w.Header().Set(deviceNameHeader, deviceNameHeaderValue())
			w.WriteHeader(204)
			return
		}
		w.WriteHeader(202)
	})
}

type PendingPair struct {
	device                    *Device
	Endpoint, Pin, Comparison string
	already                   bool
}

func (d *Device) Pair(ctx context.Context, host string) (PendingPair, error) {
	ep, e := address(host)
	if e != nil {
		return PendingPair{}, e
	}
	prior, pe := d.known(ep)
	if pe != nil && !errors.Is(pe, os.ErrNotExist) {
		return PendingPair{}, pe
	}
	pins := make(chan string, 1)
	c := connection(Invite{Endpoint: ep}, d, func(pin string) error {
		if err := verifySelectedPeer(ctx, pin); err != nil {
			return err
		}
		if pe == nil && pin != prior.Pin {
			return errors.New("отпечаток изменился; удали старую пару на обоих устройствах")
		}
		select {
		case pins <- pin:
		default:
		}
		return nil
	})
	defer c.CloseIdleConnections()
	req, e := http.NewRequestWithContext(ctx, "POST", "https://"+ep+"/v2/pair", http.NoBody)
	if e != nil {
		return PendingPair{}, e
	}
	if pe == nil {
		req.Header.Set(deviceNameHeader, deviceNameHeaderValue())
	}
	response, e := c.Do(req)
	if e != nil {
		return PendingPair{}, e
	}
	defer response.Body.Close()
	if response.StatusCode != 202 && response.StatusCode != 204 {
		b, _ := io.ReadAll(io.LimitReader(response.Body, 128))
		if response.StatusCode == 404 {
			return PendingPair{}, errors.New("на втором устройстве запущена старая версия LocalLink")
		}
		return PendingPair{}, fmt.Errorf("сопряжение не принято: %s %s", response.Status, strings.TrimSpace(string(b)))
	}
	select {
	case pin := <-pins:
		pair := PendingPair{device: d, Endpoint: ep, Pin: pin, Comparison: compare(d.Pin, pin),
			already: response.StatusCode == 204 && pe == nil}
		if !pair.already && pe != nil && response.StatusCode == 204 && d.hasPin(pin) {
			// A trusted endpoint moved. Retain the stable lookup key used by
			// existing grants and update only its authenticated routing hint.
			ip, _, _ := net.SplitHostPort(ep)
			if err := d.writeSetting(pin, "route", ip); err != nil {
				return PendingPair{}, err
			}
			pair.already = true
		}
		if pair.already {
			d.cachePresence(pin, response.Header)
			d.rememberName(pin, decodeDeviceName(response.Header.Get(deviceNameHeader)))
		}
		return pair, nil
	default:
		return PendingPair{}, errors.New("нет отпечатка устройства")
	}
}
func (p PendingPair) Already() bool { return p.already }
func (p PendingPair) Confirm(ctx context.Context) error {
	if p.already {
		return nil
	}
	c := connection(Invite{Endpoint: p.Endpoint, Pin: p.Pin}, p.device, nil)
	defer c.CloseIdleConnections()
	for {
		req, e := http.NewRequestWithContext(ctx, "GET", "https://"+p.Endpoint+"/v2/pair", nil)
		if e != nil {
			return e
		}
		req.Header.Set(deviceNameHeader, deviceNameHeaderValue())
		response, e := c.Do(req)
		if e != nil {
			return e
		}
		response.Body.Close()
		if response.StatusCode == 204 {
			if e := p.device.remember(p.Endpoint, p.Pin); e != nil {
				return e
			}
			p.device.cachePresence(p.Pin, response.Header)
			p.device.rememberName(p.Pin, decodeDeviceName(response.Header.Get(deviceNameHeader)))
			return nil
		}
		if response.StatusCode != 202 {
			return errors.New("второе устройство не подтвердило пару")
		}
		select {
		case <-ctx.Done():
			return errors.New("пара не подтверждена за отведённое время")
		case <-time.After(750 * time.Millisecond):
		}
	}
}
