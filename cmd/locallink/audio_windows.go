package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

func audioHelper() (string, error) {
	exe, e := os.Executable()
	if e != nil {
		return "", e
	}
	helper, e := localC(filepath.Join(filepath.Dir(exe), "helpers", "locallink-audio.exe"))
	if e != nil {
		return "", e
	}
	st, e := os.Stat(helper)
	if e != nil || !st.Mode().IsRegular() {
		return "", errors.New("распакуй папку helpers из звуковой сборки целиком")
	}
	return helper, nil
}

type loopbackDevice struct{ id, name string }

func listLoopback() ([]loopbackDevice, error) {
	exe, err := audioHelper()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--list")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("перечисление выходов WASAPI: %w", err)
	}
	var result []loopbackDevice
	for line := range strings.SplitSeq(strings.TrimSpace(string(data)), "\n") {
		a, b, ok := strings.Cut(strings.TrimSpace(line), "\t")
		id, e1 := hex.DecodeString(a)
		name, e2 := hex.DecodeString(b)
		if ok && e1 == nil && e2 == nil && len(id) > 0 && len(id) <= 512 && utf8.Valid(name) && len(name) <= 512 {
			result = append(result, loopbackDevice{a, string(name)})
		}
	}
	return result, nil
}

func captureAudio(ctx context.Context, dst io.Writer) error {
	exe, e := audioHelper()
	if e != nil {
		return e
	}
	if state, _ := sessionFacts(); state != "interactive" {
		return errors.New("для звука нужен рабочий стол открытой сессии Windows")
	}
	id, followDefault, e := effectiveLoopbackSelection()
	if e != nil {
		return e
	}
	args := []string{"--capture", "--device", id}
	if followDefault {
		args = append(args, "--follow-default")
	}
	// Pin the actual WASAPI endpoint for the lifetime of this capture. An
	// edit to the saved preference must not route a live microphone back
	// into a loopback capture that still uses the previous endpoint.
	micEndpoint.Lock()
	if id == microphoneCable() || micEndpoint.capture != "" {
		micEndpoint.Unlock()
		return errors.New("выход WASAPI должен отличаться от кабеля микрофона и быть свободным")
	}
	micEndpoint.capture = id
	micEndpoint.Unlock()
	defer func() {
		micEndpoint.Lock()
		micEndpoint.capture = ""
		micEndpoint.Unlock()
	}()
	ctx, stop := interactiveMediaContext(ctx)
	defer stop()
	p := exec.CommandContext(ctx, exe, args...)
	p.WaitDelay = 2 * time.Second
	p.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	var log boundedLog
	p.Stdout = dst
	p.Stderr = audioHelperLog(ctx, p, &log)
	if e = p.Run(); e != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if detail := strings.TrimSpace(string(log)); detail != "" {
			return fmt.Errorf("%s", detail)
		}
		return e
	}
	return nil
}

func effectiveLoopback() (string, error) {
	id, _, err := effectiveLoopbackSelection()
	return id, err
}

func effectiveLoopbackSelection() (id string, followDefault bool, err error) {
	if w.dev == nil {
		return "", false, errors.New("хранилище LocalLink недоступно")
	}
	id, err = w.dev.LocalAudioOutput()
	if err != nil {
		return "", false, fmt.Errorf("сохранённый выход WASAPI: %w", err)
	}
	followDefault = id == ""
	if followDefault {
		helper, err := audioHelper()
		if err != nil {
			return "", false, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, helper, "--default")
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
		out, err := cmd.Output()
		if err != nil {
			return "", false, errors.New("системный выход WASAPI недоступен")
		}
		id = strings.TrimSpace(string(out))
	}
	raw, err := hex.DecodeString(id)
	if err != nil || len(raw) == 0 || len(raw) > 512 || !utf8.Valid(raw) {
		return "", false, errors.New("идентификатор выхода WASAPI повреждён")
	}
	return strings.ToLower(id), followDefault, nil
}

func audioArguments(mode string) ([]string, error) {
	id, err := effectiveLoopback()
	if err != nil {
		return nil, err
	}
	if id == microphoneCable() {
		return nil, errors.New("выбери выход WASAPI, отличный от кабеля микрофона")
	}
	return []string{mode, "--device", id}, nil
}

// A microphone cable is a separate, explicitly chosen render endpoint. Never
// silently route speech to the system speakers or reuse the loopback output.
func microphoneCable() string {
	if w.dev == nil {
		return ""
	}
	id, err := w.dev.LocalMicCable()
	if err != nil {
		return ""
	}
	return id
}

func validateMicCable(id string) error {
	if id == "" || w.dev == nil {
		return errors.New("выбери виртуальный аудиокабель для микрофона Mac")
	}
	output, err := effectiveLoopback()
	if err != nil {
		return err
	}
	if output == id {
		return errors.New("для микрофона и звука Windows нужны разные выходы")
	}
	devices, err := listLoopback()
	if err != nil {
		return err
	}
	for _, d := range devices {
		if d.id != id {
			continue
		}
		name := strings.ToLower(d.name)
		if strings.Contains(name, "cable") || strings.Contains(name, "кабел") ||
			strings.Contains(name, "voicemeeter") || strings.Contains(name, "virtual audio") {
			return nil
		}
		return errors.New("выбери вход виртуального кабеля, например CABLE Input")
	}
	return errors.New("виртуальный кабель не найден, выбери его повторно")
}

var micEndpoint struct {
	sync.Mutex
	cancel  context.CancelFunc
	capture string
}

func setMicrophoneCable(id string) error {
	if w.dev == nil {
		return errors.New("хранилище LocalLink недоступно")
	}
	if id != "" {
		if err := validateMicCable(id); err != nil {
			return err
		}
	}
	micEndpoint.Lock()
	defer micEndpoint.Unlock()
	if id != "" && micEndpoint.capture == id {
		return errors.New("этот выход уже захватывается. Перезапусти звук с другим выходом")
	}
	if err := w.dev.SetLocalMicCable(id); err != nil {
		return err
	}
	if micEndpoint.cancel != nil {
		micEndpoint.cancel()
	}
	return nil
}

func renderMicrophone(ctx context.Context, pcm io.Reader) error {
	exe, err := audioHelper()
	if err != nil {
		return err
	}
	if state, _ := sessionFacts(); state != "interactive" {
		return errors.New("микрофон требует активного рабочего стола Windows")
	}
	id := microphoneCable()
	if err := validateMicCable(id); err != nil {
		ui(func() { logLine("Микрофон Mac: " + err.Error()) })
		return err
	}
	ctx, stop := interactiveMediaContext(ctx)
	defer stop()
	micEndpoint.Lock()
	if micEndpoint.cancel != nil || id != microphoneCable() || id == micEndpoint.capture {
		micEndpoint.Unlock()
		return errors.New("виртуальный кабель изменился или занят")
	}
	micEndpoint.cancel = stop
	micEndpoint.Unlock()
	defer func() {
		micEndpoint.Lock()
		micEndpoint.cancel = nil
		micEndpoint.Unlock()
	}()
	cmd := exec.CommandContext(ctx, exe, "--render", "--device", id)
	cmd.WaitDelay = 2 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	var log boundedLog
	cmd.Stderr = audioHelperLog(ctx, cmd, &log)
	cmd.Stdin = pcm
	ui(func() { logLine("Микрофон Mac → выбранный аудиокабель.") })
	err = cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		detail := strings.TrimSpace(string(log))
		ui(func() { logLine("Микрофон Mac: " + detail) })
	}
	return err
}
