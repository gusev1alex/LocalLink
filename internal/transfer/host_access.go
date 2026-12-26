package transfer

import "errors"

// VerifiedDevice is a local selection from the verified pair store. Host is
// the lookup key for that record. Incoming owner authorization uses the pin.
type VerifiedDevice struct {
	Host string `json:"host"`
	Pin  string `json:"pin"`
}

type HostAccess struct {
	OwnerRights *Access         `json:"owner_rights,omitempty"`
	Devices     []DeviceAccess  `json:"devices"`
	Standing    *bool           `json:"standing_enabled,omitempty"`
	Owner       *VerifiedDevice `json:"owner,omitempty"`
	Home        bool            `json:"home_mode,omitempty"`
}

func (a HostAccess) Active() bool {
	if a.Home {
		return true
	}
	if a.Standing != nil {
		return *a.Standing
	}
	// Older profiles with explicit certificate grants keep their existing mode.
	// An endpoint-only profile carries no verified authorization.
	return a.Devices != nil
}

func (d *Device) verifiesDevice(selected VerifiedDevice) bool {
	grant, err := d.Grant(selected.Host, 0)
	return err == nil && grant.Pin == selected.Pin
}

func (a *HostAccess) AssignOwner(d *Device, selected VerifiedDevice) error {
	if !d.verifiesDevice(selected) {
		return errors.New("сохранённая пара изменилась; сначала подтверди сертификат")
	}
	a.removeGrants(selected.Pin)
	a.Owner = &selected
	a.OwnerRights = nil
	return nil
}

func (a *HostAccess) SetHome(d *Device, enabled bool) error {
	if enabled && (a.Owner == nil || !d.verifiesDevice(*a.Owner)) {
		return errors.New("сначала выбери владельца из подтверждённых устройств")
	}
	a.Home = enabled
	return nil
}

func (a *HostAccess) RemoveDevice(pin string) {
	a.removeGrants(pin)
	if a.Owner != nil && a.Owner.Pin == pin {
		a.Owner = nil
		a.OwnerRights = nil
		a.Home = false
	}
}

func (a *HostAccess) removeGrants(pin string) {
	devices := make([]DeviceAccess, 0, len(a.Devices))
	for _, g := range a.Devices {
		if g.Pin != pin {
			devices = append(devices, g)
		}
	}
	if a.Devices != nil {
		a.Devices = devices
	}
}

func (a HostAccess) Policy() (*AccessPolicy, error) {
	p, err := NewAccessPolicy(a.Devices)
	if err != nil {
		return nil, err
	}
	if a.Owner != nil {
		if _, err := address(a.Owner.Host); err != nil || !isHex(a.Owner.Pin, 32) {
			return nil, errors.New("некорректный сертификат владельца")
		}
		// Owner access has exactly one source, even with old ordinary grants.
		delete(p.byPin, a.Owner.Pin)
		if a.OwnerRights != nil && *a.OwnerRights != 0 {
			if _, err := NewAccessPolicy([]DeviceAccess{{a.Owner.Host, a.Owner.Pin, *a.OwnerRights}}); err != nil {
				return nil, err
			}
		}
		if a.Home {
			if a.OwnerRights != nil {
				r := *a.OwnerRights
				p.ownerRights = &r
			}
			p.owner = *a.Owner
		}
	} else if a.Home {
		return nil, errors.New("для домашнего режима нужен владелец")
	}
	return p, nil
}

func (a HostAccess) VerifiedOwner(d *Device) bool {
	return a.Owner != nil && d != nil && d.verifiesDevice(*a.Owner)
}
