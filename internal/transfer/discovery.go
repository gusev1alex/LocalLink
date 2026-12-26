package transfer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"locallink/internal/presence"
)

const discoveryHeader = "X-LocalLink-Discovery"
const bootHeader = "X-LocalLink-Boot"

func (d *Device) hasPin(pin string) bool {
	if !isHex(pin, 32) {
		return false
	}
	for _, ep := range d.savedEndpoints() {
		if v, e := d.known(ep); e == nil && v.Pin == pin {
			return true
		}
	}
	return false
}
func (d *Device) CurrentIP(pin, original string) string {
	var ip string
	if isHex(pin, 32) && d.readSetting(pin, "route", &ip) == nil && localIPv4(ip) {
		return ip
	}
	return original
}
func (d *Device) routed(ep, pin string) string {
	ip, port, _ := net.SplitHostPort(ep)
	return net.JoinHostPort(d.CurrentIP(pin, ip), port)
}
func (d *Device) presenceKey(pin, name string, create bool) presence.Key {
	if !isHex(pin, 32) {
		return presence.Key{}
	}
	var value string
	if err := d.readSetting(pin, name, &value); create && errors.Is(err, os.ErrNotExist) {
		path := d.settingPath(pin, name)
		if os.MkdirAll(filepath.Dir(path), 0700) == nil {
			_ = publish(filepath.Dir(path), path, []byte(`"`+presence.New().String()+`"`), false)
			_ = d.readSetting(pin, name, &value)
		}
	}
	k, _ := presence.Parse(value)
	return k
}
func (d *Device) BootKey(pin string) string {
	if !d.hasPin(pin) {
		return ""
	}
	return d.presenceKey(pin, "serve-boot", true).String()
}
func (d *Device) advertise(w http.ResponseWriter, r *http.Request) {
	ep, pin, ok := remote(r)
	if !ok || !d.hasPin(pin) {
		return
	}
	ip, _, _ := net.SplitHostPort(ep)
	if d.CurrentIP(pin, "") != ip {
		_ = d.writeSetting(pin, "route", ip)
	}
	w.Header().Set(discoveryHeader, d.presenceKey(pin, "serve-lan", true).String())
	w.Header().Set(bootHeader, d.BootKey(pin))
}
func (d *Device) cachePresence(pin string, h http.Header) {
	if !d.hasPin(pin) {
		return
	}
	for name, field := range map[string]string{discoveryHeader: "remote-lan", bootHeader: "remote-boot"} {
		if k, ok := presence.Parse(h.Get(name)); ok && d.presenceKey(pin, field, false) != k {
			_ = d.writeSetting(pin, field, k.String())
		}
	}
}

func (p *PairReceiver) ServeDiscovery(ctx context.Context, log Message) {
	d := p.device
	go func() {
		err := presence.ServePairing(ctx, func() []presence.Key {
			var keys []presence.Key
			for _, ep := range d.savedEndpoints() {
				if v, e := d.known(ep); e == nil {
					if k := d.presenceKey(v.Pin, "serve-lan", false); k != (presence.Key{}) {
						keys = append(keys, k)
					}
				}
			}
			return keys
		}, func() string {
			if p.pairingClosed.Load() || p.only != "" || p.show == nil {
				return ""
			}
			return d.Pin
		})
		if ctx.Err() == nil && err != nil && log != nil {
			log("Поиск LAN недоступен. Используй IP. " + err.Error())
		}
	}()
}

// Locate preserves the original pair record as a stable lookup key. Only
// a verified TLS session to the same certificate may change a routing hint.
func (d *Device) Locate(ctx context.Context, host, pin, manual string, boot bool) (string, error) {
	ep, err := address(host)
	if err != nil {
		return "", err
	}
	v, err := d.known(ep)
	if err != nil || v.Pin != pin {
		return "", errors.New("сохранённая пара изменилась")
	}
	ip, port, _ := net.SplitHostPort(ep)
	ip = d.CurrentIP(pin, ip)
	if boot {
		if manual != "" {
			if !localIPv4(manual) {
				return "", errors.New("укажи локальный IPv4")
			}
			ip = manual
		}
		key := d.presenceKey(pin, "remote-boot", false)
		if key == (presence.Key{}) {
			return "", errors.New("Ключ службы пока не получен. Проверь статус хоста во время входа в Windows.")
		}
		return presence.Find(ctx, key, presence.Boot, ip)
	}
	if manual != "" {
		if !localIPv4(manual) {
			return "", errors.New("укажи локальный IPv4")
		}
		ip = manual
	} else if k := d.presenceKey(pin, "remote-lan", false); k != (presence.Key{}) {
		if found, e := presence.Find(ctx, k, presence.Desktop, ip); e == nil {
			ip = found
		}
	}
	inv := Invite{Endpoint: net.JoinHostPort(ip, port), Pin: pin}
	c := connection(inv, d, nil)
	defer c.CloseIdleConnections()
	req, e := http.NewRequestWithContext(ctx, "GET", "https://"+inv.Endpoint+"/v2/pair", nil)
	if e != nil {
		return "", e
	}
	req.Header.Set(deviceNameHeader, deviceNameHeaderValue())
	resp, e := c.Do(req)
	if e != nil {
		return "", e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 {
		return "", fmt.Errorf("пара не подтверждена (%s)", resp.Status)
	}
	if p, e := d.known(ep); e != nil || p.Pin != pin {
		return "", ErrMediaDenied
	}
	d.cachePresence(pin, resp.Header)
	d.rememberName(pin, decodeDeviceName(resp.Header.Get(deviceNameHeader)))
	if d.CurrentIP(pin, "") == ip {
		return ip, nil
	}
	if err = d.writeSetting(pin, "route", ip); err != nil {
		return "", err
	}
	return ip, nil
}

func (d *Device) forgetRoutes(pin string) {
	if !isHex(pin, 32) {
		return
	}
	for _, key := range strings.Fields("route remote-boot remote-lan serve-boot serve-lan pending") {
		_ = os.Remove(d.settingPath(pin, key))
	}
}
func (d *Device) hasPinForRequest(r *http.Request) bool {
	_, pin, ok := remote(r)
	return ok && d.hasPin(pin)
}
