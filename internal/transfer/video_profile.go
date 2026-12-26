package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var ErrVideoProfile = errors.New("профиль видео недоступен")

type VideoProfile struct {
	Height  int    `json:"height"`
	FPS     int    `json:"fps"`
	Color   string `json:"color"`
	Mbps    int    `json:"mbps"`
	Encoder string `json:"encoder"`
	Output  *int   `json:"output,omitempty"`
}

const (
	ColorH264     = "h264-8"
	ColorNative   = "hevc-native10"
	ColorFrom8    = "hevc-from8"
	MaxDXGIOutput = 31
)

func (p VideoProfile) Width() int { return p.Height * 16 / 9 }

func (p VideoProfile) Validate() error {
	if p.Height != 720 && p.Height != 1080 && p.Height != 1440 {
		return errors.New("resolution must be 720p, 1080p or 1440p")
	}
	switch p.FPS {
	case 30, 60, 90, 120, 144, 165:
	default:
		return errors.New("unsupported capture frame rate")
	}
	if p.Mbps < 2 || p.Mbps > 100 {
		return errors.New("bitrate must be 2–100 Mb/s")
	}
	if p.Output != nil && (*p.Output < 0 || *p.Output > MaxDXGIOutput) {
		return errors.New("DXGI output must be 0–31 or host default")
	}
	if p.Color != ColorH264 && p.Color != ColorNative && p.Color != ColorFrom8 {
		return errors.New("unsupported color pipeline")
	}
	switch p.Encoder {
	case "nvenc":
	case "cpu":
		if p.Height > 1080 || p.FPS > 60 || p.Color != ColorH264 {
			return errors.New("CPU supports 8-bit H.264 up to 1080p60")
		}
	default:
		return errors.New("unsupported encoder")
	}
	return nil
}

func DecodeVideoProfile(raw string) (VideoProfile, error) {
	var p VideoProfile
	if len(raw) > 256 {
		return p, errors.New("video profile is too long")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, errors.New("invalid video profile")
	}
	if dec.Decode(new(any)) != io.EOF {
		return p, errors.New("invalid video profile")
	}
	return p, p.Validate()
}

func (p VideoProfile) mediaType() string {
	if p.Color == ColorH264 {
		return "video/h264"
	}
	return "video/h265"
}

type ProfileCapture func(context.Context, VideoProfile, io.Writer) error

func (d *Device) WatchDesktopProfile(ctx context.Context, host string, profile VideoProfile, dst io.Writer, report Message) error {
	if err := profile.Validate(); err != nil {
		return err
	}
	return d.watchOn(ctx, host, "", dst, report, true, &profile)
}

type VideoProbe struct {
	Pipeline string `json:"pipeline"`
}

type videoProbeWriter struct {
	stop     context.CancelFunc
	pipeline string
	started  bool
}

func (p *videoProbeWriter) Label(label string) { p.pipeline = label }

func (p *videoProbeWriter) Write(data []byte) (int, error) {
	if len(data) > 0 {
		p.started = true
		p.stop()
	}
	return len(data), nil
}

func serveVideoProbe(ctx context.Context, capture Capture, w http.ResponseWriter) {
	attempt, stop := context.WithTimeout(ctx, 12*time.Second)
	defer stop()
	probe := &videoProbeWriter{stop: stop}
	err := capture(attempt, probe)
	if ctx.Err() != nil {
		return
	}
	if !probe.started {
		if errors.Is(attempt.Err(), context.DeadlineExceeded) {
			http.Error(w, "Windows did not produce a frame within 12 seconds", http.StatusServiceUnavailable)
			return
		}
		http.Error(w, screenProblem(err), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(VideoProbe{Pipeline: probe.pipeline})
}

// ProbeDesktopProfile starts the same capture and encoder as WatchDesktopProfile,
// stops after initial encoded output, and returns the pipeline without media.
func (d *Device) ProbeDesktopProfile(ctx context.Context, host, expectedPin string, profile VideoProfile, dst io.Writer) error {
	if err := profile.Validate(); err != nil {
		return err
	}
	v, c, err := d.desktopConnectionTo(host)
	if err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	if v.Pin != expectedPin {
		return errors.New("сохранённая пара изменилась; обнови список устройств")
	}
	data, _ := json.Marshal(profile)
	req, err := http.NewRequestWithContext(ctx, "POST", "https://"+v.Endpoint+"/v3/video-profile?profile="+url.QueryEscape(string(data)), nil)
	if err != nil {
		return err
	}
	response, err := c.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNotFound, http.StatusNotImplemented:
		return errors.New("хост не поддерживает проверку собственных профилей")
	case http.StatusConflict:
		return errors.New("для проверки профиля закрой окно просмотра рабочего стола")
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.New("на Windows требуется право на просмотр экрана")
	case http.StatusOK:
		var result VideoProbe
		if err = json.NewDecoder(io.LimitReader(response.Body, 1024)).Decode(&result); err != nil {
			return errors.New("Windows вернул неполный результат проверки видео")
		}
		return json.NewEncoder(dst).Encode(result)
	default:
		why, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		if response.StatusCode == http.StatusServiceUnavailable {
			return fmt.Errorf("%w: %s", ErrVideoProfile, strings.TrimSpace(string(why)))
		}
		return fmt.Errorf("проверка видео: %s (%s)", response.Status, strings.TrimSpace(string(why)))
	}
}
