package transfer

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"unicode"
)

const MaxRateKiB int64 = 1024 * 1024
const DesktopRateKiB int64 = 6 * 1024

type FileSettings struct {
	SendKiB    int64 `json:"send_kib"`
	ReceiveKiB int64 `json:"receive_kib"`
}

func (s FileSettings) valid() bool {
	return s.SendKiB >= 0 && s.SendKiB <= MaxRateKiB && s.ReceiveKiB >= 0 && s.ReceiveKiB <= MaxRateKiB
}

// EffectiveRate returns bytes per second. The local cap during a desktop
// session also applies when the configured limit is unlimited.
func EffectiveRate(kib int64, desktop bool) int64 {
	if desktop && (kib == 0 || kib > DesktopRateKiB) {
		kib = DesktopRateKiB
	}
	return kib * 1024
}

type DeviceSettings struct {
	CurrentIP    string `json:"current_ip"`
	Host         string `json:"host"`
	Pin          string `json:"pin"`
	Alias        string `json:"alias"`
	Hint         string `json:"hint"`
	SendFiles    bool   `json:"send_files"`
	ReceiveFiles bool   `json:"receive_files"`
	QuotaMiB     int64  `json:"quota_mib"`
	FileSettings
}

func cleanDeviceName(s string) string {
	s = strings.TrimSpace(s)
	var result strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if result.Len()+len(string(r)) > 128 {
			break
		}
		result.WriteRune(r)
	}
	return strings.TrimSpace(result.String())
}

const deviceNameHeader = "X-LocalLink-Device-Name"

func deviceNameHeaderValue() string {
	name, _ := os.Hostname()
	return base64.RawURLEncoding.EncodeToString([]byte(cleanDeviceName(name)))
}

func decodeDeviceName(value string) string {
	if len(value) > 172 {
		return ""
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return ""
	}
	return cleanDeviceName(string(data))
}

func (d *Device) settingPath(pin, name string) string {
	return filepath.Join(d.dir, "device-settings", pin+"-"+name+".json")
}

func (d *Device) readSetting(pin, name string, value any) error {
	p := d.settingPath(pin, name)
	if err := CheckLocalPath(p); err != nil {
		return err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, value)
}

func (d *Device) writeSetting(pin, name string, value any) error {
	p := d.settingPath(pin, name)
	if err := CheckLocalPath(p); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return publish(filepath.Dir(p), p, data, true)
}

func (d *Device) rememberName(pin, hint string) {
	if hint != "" {
		_ = d.writeSetting(pin, "hint", hint)
	}
}

func (d *Device) fileSettings(pin string) FileSettings {
	var value FileSettings
	if err := d.readSetting(pin, "rates", &value); err != nil || !value.valid() {
		return FileSettings{}
	}
	return value
}

func (d *Device) allowsOutgoing(pin string) bool {
	var allowed bool
	err := d.readSetting(pin, "send", &allowed)
	return errors.Is(err, os.ErrNotExist) || (err == nil && allowed)
}

func (d *Device) SetSendFiles(host, pin string, allow bool) error {
	return d.setForDevice(host, pin, "send", allow)
}

func (d *Device) allowsIncoming(pin string) bool {
	var allowed bool
	err := d.readSetting(pin, "receive", &allowed)
	// Existing pairs retain the access they had when the user opens Receive.
	return errors.Is(err, os.ErrNotExist) || (err == nil && allowed)
}

func (d *Device) Devices() []DeviceSettings {
	result := make([]DeviceSettings, 0)
	for _, endpoint := range d.savedEndpoints() {
		peer, err := d.known(endpoint)
		if err != nil {
			continue
		}
		host, port, _ := net.SplitHostPort(endpoint)
		if port != "43134" {
			host = endpoint
		}
		entry := DeviceSettings{
			Host: host, CurrentIP: d.CurrentIP(peer.Pin, host), Pin: peer.Pin, SendFiles: d.allowsOutgoing(peer.Pin), ReceiveFiles: d.allowsIncoming(peer.Pin), FileSettings: d.fileSettings(peer.Pin),
		}
		entry.QuotaMiB, _ = d.fileQuota(peer.Pin)
		_ = d.readSetting(peer.Pin, "alias", &entry.Alias)
		_ = d.readSetting(peer.Pin, "hint", &entry.Hint)
		result = append(result, entry)
	}
	return result
}

func (d *Device) setForDevice(host, pin, field string, value any) error {
	ep, err := address(host)
	if err != nil {
		return err
	}
	peer, err := d.known(ep)
	if err != nil || peer.Pin != pin {
		return errors.New("сохранённая пара изменилась; обнови список устройств")
	}
	return d.writeSetting(peer.Pin, field, value)
}

func (d *Device) SetDeviceAlias(host, pin, name string) error {
	return d.setForDevice(host, pin, "alias", cleanDeviceName(name))
}

func (d *Device) SetFileSettings(host, pin string, settings FileSettings) error {
	if !settings.valid() {
		return errors.New("лимит должен быть целым числом от 0 до 1048576 КиБ/с")
	}
	return d.setForDevice(host, pin, "rates", settings)
}

func (d *Device) SetReceiveFiles(host, pin string, allow bool) error {
	return d.setForDevice(host, pin, "receive", allow)
}

// DesktopActivity is local to a helper process. The GUI updates it over stdin;
// it is neither saved nor set by an incoming network message.
type DesktopActivity struct {
	pin atomic.Pointer[string]
}

func (a *DesktopActivity) Set(d *Device, host string) {
	if ep, e := address(host); e == nil {
		if peer, e := d.known(ep); e == nil {
			a.pin.Store(&peer.Pin)
			return
		}
	}
	a.pin.Store(nil)
}

func (a *DesktopActivity) ActiveFor(pin string) bool {
	active := a.pin.Load()
	return active != nil && *active == pin
}

func (d *Device) ForgetDevice(host, pin string) error {
	ep, err := address(host)
	if err != nil {
		return err
	}
	if peer, err := d.known(ep); err != nil || peer.Pin != pin {
		return errors.New("сохранённая пара изменилась; обнови список устройств")
	}
	return d.Forget(ep)
}

// LocalAudioOutput is a Windows host preference, separate from device grants.
func (d *Device) LocalAudioOutput() (string, error) {
	var value string
	err := d.readSetting(d.Pin, "audio-output", &value)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return value, err
}

func (d *Device) SetLocalAudioOutput(value string) error {
	return d.writeSetting(d.Pin, "audio-output", value)
}
