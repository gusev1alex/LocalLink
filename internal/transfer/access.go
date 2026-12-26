package transfer

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

type Access uint16

const (
	AccessScreen Access = 1 << iota
	AccessInput         // Legacy saved bit grants keyboard and mouse only.
	AccessAudio
	AccessFiles
	AccessKeyboard
	AccessMouse
	AccessMicrophone
	AccessGamepad
	AccessControls = AccessKeyboard | AccessMouse | AccessGamepad
	AccessAll      = AccessScreen | AccessControls | AccessAudio | AccessFiles | AccessMicrophone
	AccessFull     = AccessScreen | AccessInput | AccessAudio | AccessFiles
)

// Expanded normalizes on read without changing existing paired profiles.
func (a Access) Expanded() Access {
	if a&AccessInput != 0 {
		return (a &^ AccessInput) | AccessKeyboard | AccessMouse
	}
	return a
}

func (a Access) allows(need Access) bool {
	if need == AccessInput { // Generic probe/release/keepalive only.
		return a.Expanded()&AccessControls != 0
	}
	return a.Expanded()&need.Expanded() == need.Expanded()
}

type DeviceAccess struct {
	Host   string `json:"host"`
	Pin    string `json:"pin"`
	Rights Access `json:"rights"`
}

type AccessPolicy struct {
	byPin       map[string]DeviceAccess
	owner       VerifiedDevice
	ownerRights *Access
}

func (d *Device) Grant(host string, rights Access) (DeviceAccess, error) {
	endpoint, e := address(host)
	if e != nil {
		return DeviceAccess{}, e
	}
	p, e := d.known(endpoint)
	if e != nil {
		return DeviceAccess{}, errors.New("сначала подтверди устройство")
	}
	return DeviceAccess{Host: host, Pin: p.Pin, Rights: rights}, nil
}

func NewAccessPolicy(grants []DeviceAccess) (*AccessPolicy, error) {
	p := &AccessPolicy{byPin: map[string]DeviceAccess{}}
	hosts := map[string]bool{}
	for _, grant := range grants {
		endpoint, e := address(grant.Host)
		if e != nil || !isHex(grant.Pin, 32) || grant.Rights == 0 || grant.Rights.Expanded() & ^AccessAll != 0 ||
			(grant.Rights.Expanded()&(AccessControls|AccessMicrophone) != 0 && grant.Rights&AccessScreen == 0) {
			return nil, errors.New("некорректные права устройства")
		}
		if _, exists := p.byPin[grant.Pin]; exists || hosts[endpoint] {
			return nil, errors.New("устройство указано дважды")
		}
		p.byPin[grant.Pin] = grant
		hosts[endpoint] = true
	}
	return p, nil
}

func (p *AccessPolicy) permits(d *Device, pin string, need Access) bool {
	if p.isOwner(d, pin) {
		if p.ownerRights != nil {
			return p.ownerRights.allows(need)
		}
		return AccessFull.allows(need)
	}
	grant, ok := p.byPin[pin]
	if !ok || !grant.Rights.allows(need) {
		return false
	}
	endpoint, e := address(grant.Host)
	if e != nil {
		return false
	}
	paired, e := d.known(endpoint)
	return e == nil && paired.Pin == pin
}

func (p *AccessPolicy) isOwner(d *Device, pin string) bool {
	return p != nil && pin != "" && p.owner.Pin == pin && d.verifiesDevice(p.owner)
}

// Admission, policy changes, and file publication use the same lock so a
// removed grant cannot race a new session or a completed file into existence.
type receiverAccess struct {
	mu       sync.Mutex
	policy   *AccessPolicy
	standing bool
	active   map[*activeRequest]struct{}
}

type activeRequest struct {
	request *http.Request
	right   Access
	revoke  func()
}

func (p *PairReceiver) UseAccessPolicy(policy *AccessPolicy) {
	p.usePolicy(policy, policy != nil)
}

// UseManualAccessPolicy pins a temporary file permission without advertising
// standing access. Verified pairs can still query listener status.
func (p *PairReceiver) UseManualAccessPolicy(policy *AccessPolicy) {
	p.usePolicy(policy, false)
}

func (p *PairReceiver) usePolicy(policy *AccessPolicy, standing bool) {
	p.access.mu.Lock()
	defer p.access.mu.Unlock()
	p.access.policy = policy
	p.access.standing = standing
	p.revokeDeniedLocked()
	if p.control != nil && policy != nil {
		p.control.releaseDenied(func(pin string, held Access) bool {
			return policy.permits(p.device, pin, AccessScreen|held)
		})
	}
}

func (p *PairReceiver) managed() bool {
	p.access.mu.Lock()
	defer p.access.mu.Unlock()
	return p.access.standing
}

type accessStatus struct {
	allowed, standing, owner, home bool
	permissions                    hostPermissions
}

func (p *PairReceiver) statusAccess(r *http.Request) accessStatus {
	p.access.mu.Lock()
	defer p.access.mu.Unlock()
	var s accessStatus
	s.standing = p.access.standing
	policy := p.access.policy
	s.home = policy != nil && policy.owner.Pin != ""
	_, pin, _ := remote(r)
	s.owner = policy.isOwner(p.device, pin)
	s.allowed = p.allowed(r)
	if s.standing {
		s.allowed = p.permitsLocked(r, 0)
	}
	if s.allowed {
		s.permissions = hostPermissions{
			Screen:     p.permitsLocked(r, AccessScreen),
			Input:      p.permitsLocked(r, AccessInput),
			Audio:      p.permitsLocked(r, AccessAudio),
			Files:      p.permitsLocked(r, AccessFiles),
			Keyboard:   p.permitsLocked(r, AccessKeyboard),
			Mouse:      p.permitsLocked(r, AccessMouse),
			Gamepad:    p.permitsLocked(r, AccessGamepad),
			Microphone: p.permitsLocked(r, AccessMicrophone),
		}
	}
	return s
}

func (p *PairReceiver) permits(r *http.Request, need Access) bool {
	p.access.mu.Lock()
	defer p.access.mu.Unlock()
	return p.permitsLocked(r, need)
}

func (p *PairReceiver) permitsLocked(r *http.Request, need Access) bool {
	if r.Context().Err() != nil {
		return false
	}
	_, pin, ok := remote(r)
	if !ok {
		return false
	}
	if policy := p.access.policy; policy != nil {
		return policy.permits(p.device, pin, need)
	}
	if need&(AccessGamepad|AccessMicrophone) != 0 || !p.allowed(r) {
		return false
	}
	return need != AccessFiles || p.fileFlows == nil || !p.fileFlows.local || p.device.allowsIncoming(pin)
}

func (p *PairReceiver) revokeDeniedLocked() {
	for request := range p.access.active {
		if !p.permitsLocked(request.request, request.right) {
			request.revoke()
			delete(p.access.active, request)
		}
	}
}

// Apply local changes in the live file receiver before acknowledging them.
func (p *PairReceiver) SetReceiveFiles(host, pin string, allow bool) error {
	return p.updatePair(func() error { return p.device.SetReceiveFiles(host, pin, allow) })
}

func (p *PairReceiver) ForgetDevice(host, pin string) error {
	return p.updatePair(func() error { return p.device.ForgetDevice(host, pin) })
}

func (p *PairReceiver) updatePair(update func() error) error {
	p.access.mu.Lock()
	defer p.access.mu.Unlock()
	if err := update(); err != nil {
		return err
	}
	p.revokeDeniedLocked()
	return nil
}

func (p *PairReceiver) withAccess(need Access, serve http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p.access.mu.Lock()
		if !p.permitsLocked(r, need) {
			p.access.mu.Unlock()
			http.Error(w, "device not authorized", http.StatusUnauthorized)
			return
		}
		ctx, cancel := context.WithCancelCause(r.Context())
		r = r.WithContext(ctx)
		ctrl := http.NewResponseController(w)
		request := &activeRequest{request: r, right: need, revoke: func() {
			cancel(ErrMediaDenied)
			// Wake a peer stalled on a body or media write.
			if need == AccessFiles || need == AccessInput || need&AccessMicrophone != 0 {
				_ = ctrl.SetReadDeadline(time.Now())
			}
			if need == AccessScreen || need == AccessAudio {
				// Allow the end trailer to reach a reading client while bounding a blocked write.
				_ = ctrl.SetWriteDeadline(time.Now().Add(150 * time.Millisecond))
			}
		}}
		if p.access.active == nil {
			p.access.active = make(map[*activeRequest]struct{})
		}
		p.access.active[request] = struct{}{}
		p.access.mu.Unlock()
		defer func() {
			p.access.mu.Lock()
			delete(p.access.active, request)
			p.access.mu.Unlock()
			cancel(nil)
		}()
		serve(w, r)
	}
}

func (p *PairReceiver) commitFile(r *http.Request, commit func() error) error {
	if p == nil {
		return commit()
	}
	p.access.mu.Lock()
	defer p.access.mu.Unlock()
	if !p.permitsLocked(r, AccessFiles) {
		return errReceiveRevoked
	}
	return commit()
}
