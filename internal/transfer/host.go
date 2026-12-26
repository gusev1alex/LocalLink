package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

const Version = "0.11.12"

type HostListeners struct {
	Files   bool `json:"files"`
	Desktop bool `json:"desktop"`
}

type DisplayOutput struct {
	DisplayID  string  `json:"display_id,omitempty"`
	Primary    bool    `json:"primary,omitempty"`
	Selectable bool    `json:"selectable,omitempty"`
	Index      int     `json:"index"`
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	Bits       int     `json:"bits,omitempty"`
	Color      string  `json:"color"`
	RefreshHz  float64 `json:"refresh_hz,omitempty"`
	Virtual    bool    `json:"virtual,omitempty"`
}

type VDDColorSettings struct {
	SDR10bit        *bool `json:"sdr10bit,omitempty"`
	HDRPlus         *bool `json:"hdr_plus,omitempty"`
	ForceBitDepth   int   `json:"force_bit_depth,omitempty"`
	AutoSelectDepth *bool `json:"auto_select_depth,omitempty"`
}

type HostDetails struct {
	PreferredPrimary    string            `json:"preferred_primary,omitempty"`
	VDDColorSettings    *VDDColorSettings `json:"vdd_color_settings,omitempty"`
	ActiveSource        string            `json:"active_source,omitempty"`
	VirtualApproved     bool              `json:"virtual_approved,omitempty"`
	Virtual165Confirmed bool              `json:"virtual_165_confirmed,omitempty"`
	ActiveDisplays      int               `json:"active_displays"`
	InConsole           bool              `json:"active_console"`
	IndirectDisplays    *int              `json:"indirect_displays,omitempty"`
	MaxIndirectHz       float64           `json:"max_indirect_hz,omitempty"`
	Encoder             string            `json:"encoder,omitempty"`
	DisplayState        string            `json:"display_state,omitempty"`
	DisplayPolicy       string            `json:"display_policy,omitempty"`
	SessionState        string            `json:"session_state,omitempty"`
	DXGIOutput          *int              `json:"dxgi_output,omitempty"`
	DXGIOutputs         *[]DisplayOutput  `json:"dxgi_outputs,omitempty"`
	Listeners           *HostListeners    `json:"listeners,omitempty"`
	VideoProfiles       bool              `json:"video_profiles,omitempty"`
}

type hostPermissions struct {
	Screen     bool `json:"screen"`
	Input      bool `json:"input"`
	Audio      bool `json:"audio"`
	Files      bool `json:"files"`
	Keyboard   bool `json:"keyboard,omitempty"`
	Mouse      bool `json:"mouse,omitempty"`
	Gamepad    bool `json:"gamepad,omitempty"`
	Microphone bool `json:"microphone,omitempty"`
}

// HostStatus is an authenticated capabilities query. It never starts capture or input.
func (d *Device) HostStatus(ctx context.Context, host string, dst io.Writer) error {
	return queryHostStatus(ctx, dst, func(ctx context.Context, desktop bool) ([]byte, error) {
		getConnection := d.connectionTo
		if desktop {
			getConnection = d.desktopConnectionTo
		}
		v, c, e := getConnection(host)
		if e != nil {
			return nil, e
		}
		return hostStatusAt(ctx, v, c)
	})
}

func queryHostStatus(ctx context.Context, dst io.Writer, query func(context.Context, bool) ([]byte, error)) error {
	// Leave time to query the independent files listener when the desktop
	// address cannot be reached in time. Explicit TLS, authorization, and HTTP
	// errors surface directly.
	desktop, cancel := context.WithTimeout(ctx, 2*time.Second)
	data, e := query(desktop, true)
	cancel()
	if e == nil {
		_, e = dst.Write(data)
		return e
	}
	var dial *net.OpError
	if ctx.Err() != nil || !(errors.Is(e, context.DeadlineExceeded) || (errors.As(e, &dial) && dial.Op == "dial")) {
		return e
	}
	data, filesErr := query(ctx, false)
	if filesErr != nil {
		return fmt.Errorf("статус рабочего стола: %w; статус через файловый порт: %w", e, filesErr)
	}
	_, filesErr = dst.Write(data)
	return filesErr
}

func hostStatusAt(ctx context.Context, v Invite, c *http.Client) ([]byte, error) {
	if err := verifySelectedPeer(ctx, v.Pin); err != nil {
		return nil, err
	}
	defer c.CloseIdleConnections()
	q, e := http.NewRequestWithContext(ctx, "GET", "https://"+v.Endpoint+"/v3/host", nil)
	if e != nil {
		return nil, e
	}
	rsp, e := c.Do(q)
	if e != nil {
		return nil, e
	}
	defer rsp.Body.Close()
	if rsp.StatusCode == http.StatusUnauthorized {
		return nil, errors.New("Windows не разрешил статус для этого устройства. Проверь сохранённую пару и права на Windows")
	}
	if rsp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("статус Windows недоступен: %s", rsp.Status)
	}
	const maxStatus = 8192
	data, e := io.ReadAll(io.LimitReader(rsp.Body, maxStatus+1))
	if e != nil {
		return nil, e
	}
	if len(data) > maxStatus || !json.Valid(data) {
		return nil, errors.New("некорректный отчёт о состоянии Windows")
	}
	return data, nil
}
