package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"locallink/internal/transfer"
)

func captureBinary() (string, error) {
	exe, e := os.Executable()
	if e != nil {
		return "", e
	}
	helper, e := localC(filepath.Join(filepath.Dir(exe), "helpers", "ffmpeg.exe"))
	if e != nil {
		return "", e
	}
	st, e := os.Stat(helper)
	if e != nil || !st.Mode().IsRegular() {
		return "", errors.New("Эта сборка не содержит видеокодировщик. Распакуй комплект видео целиком.")
	}
	return helper, nil
}

func sdrlayer() []string {
	return []string{"-colorspace", "bt709", "-color_trc", "bt709", "-color_primaries", "bt709", "-color_range", "tv"}
}

func captureDesktop(ctx context.Context, mode transfer.VideoMode, dst io.Writer, log transfer.Message) error {
	profile := transfer.VideoProfile{Height: 1080, FPS: 60, Color: transfer.ColorH264, Mbps: 14, Encoder: "nvenc"}
	if mode != transfer.Video1080 {
		profile.Height, profile.FPS, profile.Mbps = 1440, 165, 75
		profile.Color = transfer.ColorNative
		if mode == transfer.VideoMain10Compat {
			profile.Color = transfer.ColorFrom8
		}
	}
	if mode == transfer.Video1080 && softwareVideo.Load() {
		profile.Encoder = "cpu"
	}
	return captureVideoProfile(ctx, profile, dst, log)
}

func captureVideoProfile(ctx context.Context, p transfer.VideoProfile, dst io.Writer, log transfer.Message) error {
	if e := p.Validate(); e != nil {
		return e
	}
	if state, _ := sessionFacts(); state != "interactive" {
		return errors.New("Для видео нужен доступный рабочий стол в локальной сессии Windows.")
	}
	exe, e := captureBinary()
	if e != nil {
		return transfer.CaptureUnavailable(e.Error())
	}
	ctx, cancel := interactiveMediaContext(ctx)
	defer cancel()

	viewer, ok := dst.(interface{ LiveVideo() bool })
	live := ok && viewer.LiveVideo()
	primary := ""
	if p.Output == nil {
		primary = preferredPrimary()
	}
	target, virtual, err := resolveSessionOutput(ctx, p, displayPolicy(), live)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return transfer.CaptureUnavailable(err.Error())
	}
	if virtual == nil {
		if err := checkPhysicalMode(p, target.DisplayOutput, target.RefreshHz); err != nil {
			return transfer.CaptureUnavailable(err.Error())
		}
	}
	if p.Encoder == "nvenc" && target.vendor != 0x10de {
		return transfer.CaptureUnavailable("Выбранный выход DXGI не принадлежит NVIDIA. Для NVENC назначь NVIDIA основным адаптером и выбери её для отрисовки виртуального дисплея.")
	}
	if p.Color == transfer.ColorNative {
		if target.Bits < 10 || target.Color != "sdr" {
			return transfer.CaptureUnavailable(fmt.Sprintf("Для Main 10 нужен 10-битный SDR-источник DXGI. Этот выход сообщает %d бит, режим %s.", target.Bits, target.Color))
		}
	}
	if live {
		defer bindCaptureInput(target)()
		capturingDisplay.Store(&target.DisplayID)
		defer capturingDisplay.Store(nil)
	}
	if log != nil {
		source := "физический"
		if virtual != nil {
			source = "проверенный виртуальный"
		}
		log(fmt.Sprintf("Видео: запуск · %s выход DXGI %d · %d×%d %s · поток %dp%d · %s · %s · %d Мбит/с", source, target.Index, target.Width, target.Height, displayRate(target.RefreshHz), p.Height, p.FPS, p.Encoder, p.Color, p.Mbps))
	}
	labelTarget, _ := dst.(interface{ Label(string) })
	label := func(value string) {
		if labelTarget != nil {
			labelTarget.Label(value)
		}
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	if live {
		go func() {
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
					if p.Output == nil && preferredPrimary() != primary {
						stop(fmt.Errorf("%w: основной дисплей изменён", transfer.ErrMediaInterrupted))
						return
					}
					var err error
					if virtual != nil {
						err = virtualRouteStillActive(*virtual, p, target)
					} else {
						err = physicalRouteStillActive(target, p)
					}
					if err != nil {
						stop(fmt.Errorf("%w: %w", transfer.ErrMediaInterrupted, err))
						return
					}
				}
			}
		}()
	}
	startup := time.AfterFunc(7*time.Second, func() {
		stop(transfer.CaptureUnavailable("Windows не выдал первый кадр. Проверь DXGI, профиль и кодировщик в журнале Windows."))
	})
	defer startup.Stop()
	stream := &captureStartupWriter{Writer: dst, startup: startup, ctx: ctx, target: target, stop: stop, needNVENC: p.Encoder == "nvenc", needNative: p.Color == transfer.ColorNative, ready: make(chan struct{})}
	// FFmpeg re-emits the last desktop image during static scenes, so a
	// transport read timeout measures lack of encoded bytes, not screen motion.
	grab := fmt.Sprintf("ddagrab=output_idx=%d:framerate=%d:draw_mouse=1:dup_frames=1:output_fmt=", target.Index, p.FPS)
	bitrate, gop := fmt.Sprintf("%dM", p.Mbps), strconv.Itoa(p.FPS)
	if p.Encoder == "cpu" {
		label("DXGI8-SOFTWARE-H264-MF")
		scale := fmt.Sprintf("hwdownload,format=bgra,scale=%d:%d:force_original_aspect_ratio=decrease:force_divisible_by=2,format=nv12", p.Width(), p.Height)
		args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-f", "lavfi", "-i", grab + "8bit", "-an", "-vf", scale,
			"-c:v", "h264_mf", "-hw_encoding", "0", "-scenario", "display_remoting", "-b:v", bitrate, "-g", gop,
			"-bf", "0", "-bsf:v", "h264_metadata=aud=insert", "-f", "h264", "-flush_packets", "1", "pipe:1"}
		return runCaptureCommand(ctx, exe, stream, args, "DXGI/CPU", log)
	}
	buffer := fmt.Sprintf("%dk", max(100, p.Mbps*40))
	gpuScale := fmt.Sprintf("scale_d3d11=width='trunc(min(%d,%d*iw/ih)/2)*2':height='trunc(min(%d,%d*ih/iw)/2)*2':format=", p.Width(), p.Height, p.Height, p.Width())
	if p.Color == transfer.ColorNative {
		label("DXGI10-D3D11-P010-NVENC-HEVC")
		scale := gpuScale + "p010le"
		return captureCommand(ctx, log, exe, stream, grab+"10bit:allow_fallback=0", scale, "hevc_nvenc", "hevc", "main10", bitrate, buffer, gop, sdrlayer())
	}
	if p.Color == transfer.ColorFrom8 {
		label("DXGI8-D3D11-NV12-NVENC-UPCONVERT-HEVC")
		scale := gpuScale + "nv12"
		color := append(sdrlayer(), "-highbitdepth", "1")
		return captureCommand(ctx, log, exe, stream, grab+"8bit", scale, "hevc_nvenc", "hevc", "main10", bitrate, buffer, gop, color)
	}
	label("DXGI-D3D11-NV12-NVENC-H264")
	scale := gpuScale + "nv12"
	return captureCommand(ctx, log, exe, stream, grab+"8bit", scale, "h264_nvenc", "h264", "main", bitrate, buffer, gop, sdrlayer())
}

type captureStartupWriter struct {
	io.Writer
	startup    *time.Timer
	ctx        context.Context
	target     captureOutput
	stop       context.CancelCauseFunc
	needNVENC  bool
	needNative bool
	ready      chan struct{}
}

func (w *captureStartupWriter) Write(b []byte) (int, error) {
	if len(b) > 0 && w.startup != nil {
		// The two child-process pipes are copied independently. Wait for
		// the helper's adapter records before sending the first frame.
		// Earlier FFmpeg builds without these records remain usable.
		select {
		case <-w.ready:
		case <-w.ctx.Done():
			return 0, context.Cause(w.ctx)
		case <-time.After(250 * time.Millisecond):
			if w.needNative {
				err := transfer.CaptureUnavailable("FFmpeg не подтвердил 10-битную поверхность DXGI и адаптер NVENC.")
				w.stop(err)
				return 0, err
			}
		}
		w.startup.Stop()
		w.startup = nil
	}
	if err := context.Cause(w.ctx); err != nil {
		return 0, err
	}
	return w.Writer.Write(b)
}

type captureAdapterGuard struct {
	metrics     *captureMetrics
	stream      *captureStartupWriter
	dxgi, nvenc string
	confirmed   bool
}

func (g *captureAdapterGuard) Write(p []byte) (int, error) {
	n, err := g.metrics.Write(p)
	if g.stream.needNative && g.metrics.format != 0 && g.metrics.format != 24 {
		g.stream.stop(transfer.CaptureUnavailable(fmt.Sprintf("Захват DXGI вернул формат %d. Для Main 10 требуется R10G10B10A2_UNORM (24).", g.metrics.format)))
		return n, err
	}
	g.dxgi, g.nvenc = g.metrics.dxgi, g.metrics.nvenc
	if mismatch := g.stream.target.checkAdapter(g.dxgi, g.nvenc); mismatch != nil {
		g.stream.stop(transfer.CaptureUnavailable(mismatch.Error()))
	} else if !g.confirmed && g.dxgi != "" && (!g.stream.needNVENC || g.nvenc != "") &&
		(!g.stream.needNative || g.metrics.format == 24) {
		close(g.stream.ready)
		g.confirmed = true
	}
	return n, err
}

func captureCommand(ctx context.Context, log transfer.Message, exe string, dst *captureStartupWriter, input, scale, encoder, format, profile, bitrate, buffer, gop string, color []string) error {
	args := []string{"-hide_banner", "-loglevel", "error", "-nostdin", "-f", "lavfi", "-i", input,
		"-an", "-vf", scale, "-c:v", encoder, "-profile:v", profile, "-preset", "p1", "-tune", "ull", "-rc", "cbr",
		"-b:v", bitrate, "-maxrate", bitrate, "-bufsize", buffer, "-g", gop, "-bf", "0", "-delay", "0", "-rc-lookahead", "0", "-zerolatency", "1", "-aud", "1"}
	args = append(args, color...)
	// DDA already paces and repeats the last texture on idle desktops.
	// Avoid a second CFR conversion which fills late slots in bursts.
	args = append(args, "-fps_mode", "passthrough", "-f", format, "-flush_packets", "1", "pipe:1")
	return runCaptureCommand(ctx, exe, dst, args, "DXGI/NVENC", log)
}

func runCaptureCommand(ctx context.Context, exe string, dst *captureStartupWriter, args []string, name string, log transfer.Message) error {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	cmd.Stdout = dst
	var tail boundedLog
	metrics := captureMetrics{tail: &tail, trace: transfer.TraceFrom(ctx)}
	cmd.Stderr = &captureAdapterGuard{metrics: &metrics, stream: dst}
	cmd.Env = append(os.Environ(), "LOCALLINK_VIDEO_TIMINGS=1")
	if metrics.trace != nil || dst.needNative {
		cmd.Env = append(cmd.Env, "LOCALLINK_STAGE_TRACE=1")
	}
	if transfer.HasAUTail(ctx) && name == "DXGI/NVENC" {
		cmd.Env = append(cmd.Env, "LOCALLINK_AU_TAIL=1")
	}
	start := time.Now()
	e := cmd.Start()
	if e == nil {
		gpu := startEngineStats(cmd.Process.Pid)
		e = cmd.Wait()
		elapsed := time.Since(start)
		usage := gpu()
		if cmd.ProcessState != nil && metrics.trace != nil {
			metrics.trace.Record("ffmpeg_process_total", 0, elapsed.Nanoseconds(), cmd.ProcessState.UserTime().Nanoseconds(), cmd.ProcessState.SystemTime().Nanoseconds())
		}
		_, _ = tail.Write(metrics.pending)
		if log != nil && cmd.ProcessState != nil && elapsed >= time.Second {
			cpu := 100 * (cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()).Seconds() / elapsed.Seconds() / float64(runtime.NumCPU())
			log(fmt.Sprintf("Видео · FFmpeg за %.1f с · CPU %.1f%% · GPU %s\r\n%s", elapsed.Seconds(), cpu, usage, metrics.summary()))
		}
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if e != nil {
		if detail := strings.TrimSpace(string(tail)); detail != "" {
			return fmt.Errorf("%s: %s", name, detail)
		}
		return fmt.Errorf("%s: %w", name, e)
	}
	return nil
}

type boundedLog []byte

func (l *boundedLog) Write(p []byte) (int, error) {
	const size = 2048
	if len(p) >= size {
		*l = append((*l)[:0], p[len(p)-size:]...)
	} else {
		*l = append(*l, p...)
		if len(*l) > size {
			*l = (*l)[len(*l)-size:]
		}
	}
	return len(p), nil
}

// An output index may be reused after a hotplug. End the old capture so a
// new stream can select the approved VDD and bind its own monitor for input.
func physicalRouteStillActive(previous captureOutput, p transfer.VideoProfile) error {
	routes, err := activeDisplayRoutes()
	if err != nil {
		return err
	}
	current, err := resolveConfiguredOutput(previous.Index, routes)
	if err != nil {
		return err
	}
	if !strings.EqualFold(current.source, previous.source) || current.monitor != previous.monitor ||
		current.luid != previous.luid || current.Width != previous.Width || current.Height != previous.Height || current.Color != previous.Color {
		return errors.New("Изменился монитор или режим захвата Windows.")
	}
	return checkPhysicalMode(p, current.DisplayOutput, current.RefreshHz)
}
