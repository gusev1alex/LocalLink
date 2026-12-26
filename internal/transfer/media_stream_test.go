package transfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// All connections in these tests are TLS over net.Pipe. The payload is a
// fixed byte pattern, not screen content or an encoded picture.
func TestPrivateSyntheticMedia(t *testing.T) {
	for _, withFile := range []bool{false, true} {
		t.Run(fmt.Sprintf("file=%t", withFile), func(t *testing.T) {
			host, peer := pairedSettingsDevice(t)
			desktop := host.Receiver(nil)
			share := NewScreenShare(func(ctx context.Context, dst io.Writer) error {
				// Repeatable 165 Hz burst/jitter pattern with one injected gap.
				for i := range 100 {
					if i > 0 {
						delay := [...]time.Duration{4, 8, 5, 7}[i%4] * time.Millisecond
						if i == 50 {
							delay += 125 * time.Millisecond
						}
						select {
						case <-time.After(delay):
						case <-ctx.Done():
							return ctx.Err()
						}
					}
					if _, err := dst.Write(syntheticMediaFrame); err != nil {
						return err
					}
				}
				return ErrMediaInterrupted
			}, nil)
			share.EnableManaged()
			desktop.AllowVideo(share)
			grant, err := host.Grant("127.0.0.1", AccessScreen|AccessFiles)
			if err != nil {
				t.Fatal(err)
			}
			policy, err := NewAccessPolicy([]DeviceAccess{grant})
			if err != nil {
				t.Fatal(err)
			}
			desktop.UseAccessPolicy(policy)
			ctx, stop := context.WithTimeout(t.Context(), 12*time.Second)
			defer stop()
			invite, stopped, client := settingsTLSListener(t, ctx, "desktop", "", desktop, peer)
			defer func() { stop(); <-stopped }()

			var sent <-chan error
			if withFile {
				dir := t.TempDir()
				files := host.Receiver(nil)
				files.UseAccessPolicy(policy)
				// Keep the file active across both media attempts.
				if err := host.SetFileSettings(grant.Host, grant.Pin, FileSettings{ReceiveKiB: 2048}); err != nil {
					t.Fatal(err)
				}
				started := make(chan struct{})
				files.ConfigureFiles(share.ViewingDevice, false, func(progress FileProgress) {
					if progress.Phase == "copy" && progress.Bytes == 0 {
						close(started)
					}
				})
				fileAddr, fileStopped, sendClient := settingsTLSListener(t, ctx, "files", dir, files, peer)
				defer func() { stop(); <-fileStopped }()
				path := filepath.Join(t.TempDir(), "fixture.bin")
				fixture := bytes.Repeat([]byte("LocalLink synthetic file\n"), 260_000)
				if err := os.WriteFile(path, fixture, 0600); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				sent = done
				go func() { done <- send(ctx, sendClient, fileAddr, []string{path}, nil) }()
				waitForSettingsEvent(t, started)
			}

			var loss time.Time
			for attempt := range 2 {
				if attempt == 1 {
					loss = time.Now()
					select {
					case <-time.After(250 * time.Millisecond):
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					}
				}
				start := time.Now()
				body := &syntheticFrameSink{}
				err := openSyntheticMedia(ctx, client, invite, body)
				if !errors.Is(err, ErrMediaInterrupted) || len(body.arrivals) != 100 || body.offset != 0 {
					t.Fatalf("attempt %d: frames=%d offset=%d err=%v", attempt, len(body.arrivals), body.offset, err)
				}
				gaps := make([]float64, 0, len(body.arrivals)-1)
				longGaps := 0
				for i := 1; i < len(body.arrivals); i++ {
					gap := milliseconds(body.arrivals[i].Sub(body.arrivals[i-1]))
					gaps = append(gaps, gap)
					if gap >= 100 {
						longGaps++
					}
				}
				slices.Sort(gaps)
				percentile := func(p float64) float64 { return gaps[int(math.Ceil(float64(len(gaps))*p))-1] }
				recovery := ""
				if !loss.IsZero() {
					recovery = fmt.Sprintf(" outage_to_first_payload_ms=%.2f", milliseconds(body.arrivals[0].Sub(loss)))
				}
				t.Logf("attempt=%d frames=%d first_payload_ms=%.2f gap_p50_ms=%.2f gap_p95_ms=%.2f gap_p99_ms=%.2f gaps_over_100_ms=%d%s",
					attempt+1, len(body.arrivals), milliseconds(body.arrivals[0].Sub(start)), percentile(.5), percentile(.95), percentile(.99), longGaps, recovery)
			}
			if sent != nil {
				select {
				case err := <-sent:
					t.Fatalf("file ended before both media attempts: %v", err)
				default:
				}
				if err := <-sent; err != nil {
					t.Fatalf("resumable transfer / receipt: %v", err)
				}
				t.Log("concurrent file receipt confirms size and SHA-256")
			}

			noAccess, _ := NewAccessPolicy(nil)
			desktop.UseAccessPolicy(noAccess)
			if err := openSyntheticMedia(ctx, client, invite, io.Discard); !errors.Is(err, ErrMediaDenied) {
				t.Fatalf("denial must be terminal: %v", err)
			}
		})
	}
}

var syntheticMediaFrame = bytes.Repeat([]byte{0x3c, 0xa5}, 8192)

type syntheticFrameSink struct {
	offset   int
	arrivals []time.Time
}

func (s *syntheticFrameSink) Write(b []byte) (int, error) {
	for i := 0; i < len(b); {
		n := min(len(b)-i, len(syntheticMediaFrame)-s.offset)
		if !bytes.Equal(b[i:i+n], syntheticMediaFrame[s.offset:s.offset+n]) {
			return i, errors.New("synthetic frame corrupt")
		}
		i += n
		s.offset += n
		if s.offset == len(syntheticMediaFrame) {
			s.arrivals = append(s.arrivals, time.Now())
			s.offset = 0
		}
	}
	return len(b), nil
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func openSyntheticMedia(ctx context.Context, client *http.Client, invite Invite, dst io.Writer) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+invite.Endpoint+"/v2/screen", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return mediaTransportError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return mediaStatus(resp.StatusCode, errors.New(resp.Status))
	}
	return copyMedia(ctx, cancel, dst, resp, videoIdle)
}

func TestLiveMediaTerminalRevocationAndIdle(t *testing.T) {
	for _, kind := range []string{"revoke", "stop", "cancel", "idle", "static", "clean"} {
		t.Run(kind, func(t *testing.T) {
			host, peer := pairedSettingsDevice(t)
			rx := host.Receiver(nil)
			grant, err := host.Grant("127.0.0.1", AccessScreen)
			if err != nil {
				t.Fatal(err)
			}
			allowed, _ := NewAccessPolicy([]DeviceAccess{grant})
			rx.UseAccessPolicy(allowed)
			screen := NewScreenShare(func(ctx context.Context, w io.Writer) error {
				if _, err := w.Write(syntheticMediaFrame); err != nil || kind == "clean" {
					return err
				}
				if kind == "static" {
					tick := time.NewTicker(videoIdle / 4)
					defer tick.Stop()
					for range 5 {
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-tick.C:
							if _, err := w.Write(syntheticMediaFrame); err != nil {
								return err
							}
						}
					}
					return nil
				}
				<-ctx.Done()
				return ctx.Err()
			}, nil)
			screen.EnableManaged()
			released := make(chan struct{})
			screen.OnEnd(func() { close(released) })
			rx.AllowVideo(screen)
			ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
			defer stop()
			invite, stopped, client := settingsTLSListener(t, ctx, "desktop", "", rx, peer)
			defer func() { stop(); <-stopped }()
			view, cancel := context.WithCancel(ctx)
			defer cancel()
			sink := writerFunc(func(b []byte) (int, error) {
				switch kind {
				case "revoke":
					denied, _ := NewAccessPolicy(nil)
					rx.UseAccessPolicy(denied)
				case "stop":
					screen.Stop()
				case "cancel":
					cancel()
				}
				return len(b), nil
			})
			err = openSyntheticMedia(view, client, invite, sink)
			want := map[string]error{"revoke": ErrMediaDenied, "cancel": context.Canceled, "idle": ErrMediaInterrupted}[kind]
			if !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
			waitForSettingsEvent(t, released)
		})
	}
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

func TestDesktopPacingUsesSelectedCertificate(t *testing.T) {
	d, peer := pairedSettingsDevice(t)
	var activity DesktopActivity
	activity.Set(d, "127.0.0.1")
	if !activity.ActiveFor(peer.Pin) || activity.ActiveFor(d.Pin) {
		t.Fatal("desktop limit followed an unrelated certificate")
	}
	activity.Set(d, "-")
	if activity.ActiveFor(peer.Pin) {
		t.Fatal("stale limit after session end")
	}
	if err := verifySelectedPeer(WithExpectedPeer(t.Context(), peer.Pin), d.Pin); !errors.Is(err, ErrMediaDenied) {
		t.Fatalf("changed pairing was accepted: %v", err)
	}
}

func TestDisconnectReleasesInputBeforeNextViewer(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	rx := host.Receiver(nil)
	grant, err := host.Grant("127.0.0.1", AccessScreen|AccessInput)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := NewAccessPolicy([]DeviceAccess{grant})
	if err != nil {
		t.Fatal(err)
	}
	rx.UseAccessPolicy(policy)
	released := make(chan struct{}, 1)
	events := make(chan string, 3)
	control := NewControl(func(input Input) error {
		events <- input.Kind
		if input.Kind == "release" {
			released <- struct{}{}
		}
		return nil
	})
	control.EnableManaged()
	defer control.Stop()
	streaming := make(chan struct{})
	screen := NewScreenShare(func(ctx context.Context, w io.Writer) error {
		if _, err := w.Write(syntheticMediaFrame); err != nil {
			return err
		}
		close(streaming)
		<-ctx.Done()
		return ctx.Err()
	}, nil)
	screen.EnableManaged()
	cleanup := make(chan struct{})
	screen.OnEnd(func() {
		control.Release()
		<-cleanup
	})
	rx.AllowVideo(screen)
	rx.AllowControl(control)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	invite, stopped, client := settingsTLSListener(t, ctx, "desktop", "", rx, peer)
	defer func() { close(cleanup); stop(); <-stopped }()
	view, closeView := context.WithCancel(ctx)
	defer closeView()
	frames := make(chan struct{}, 1)
	viewDone := make(chan error, 1)
	go func() {
		viewDone <- openSyntheticMedia(view, client, invite, writerFunc(func(b []byte) (int, error) {
			select {
			case frames <- struct{}{}:
			default:
			}
			return len(b), nil
		}))
	}()
	waitForSettingsEvent(t, frames)
	waitForSettingsEvent(t, streaming)
	input := InputClient{invite, client}
	for _, action := range []Input{{Kind: "key-down", Key: 65}, {Kind: "left-down"}} {
		if err := input.Send(ctx, action); err != nil {
			t.Fatal(err)
		}
	}
	closeView()
	waitForSettingsEvent(t, released)
	if err := <-viewDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("viewer cancellation: %v", err)
	}
	if err := openSyntheticMedia(ctx, client, invite, io.Discard); !errors.Is(err, ErrMediaBusy) {
		t.Fatalf("viewer admitted before cleanup completed: %v", err)
	}
	for _, want := range []string{"key-down", "left-down", "release"} {
		if got := <-events; got != want {
			t.Fatalf("input sequence got %q, want %q", got, want)
		}
	}
}

func TestInputWhileFileIOIsBlocked(t *testing.T) {
	host, peer := pairedSettingsDevice(t)
	desktop, files := host.Receiver(nil), host.Receiver(nil)
	grant, err := host.Grant("127.0.0.1", AccessScreen|AccessInput|AccessFiles)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := NewAccessPolicy([]DeviceAccess{grant})
	if err != nil {
		t.Fatal(err)
	}
	desktop.UseAccessPolicy(policy)
	files.UseAccessPolicy(policy)
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	streaming := make(chan struct{})
	screen := NewScreenShare(func(ctx context.Context, w io.Writer) error {
		if _, err := w.Write(syntheticMediaFrame); err != nil {
			return err
		}
		close(streaming)
		<-ctx.Done()
		return ctx.Err()
	}, nil)
	events := make(chan string, 3)
	control := NewControl(func(event Input) error { events <- event.Kind; return nil })
	control.EnableManaged()
	defer control.Stop()
	screen.EnableManaged()
	screen.OnEnd(control.Release)
	desktop.AllowVideo(screen)
	desktop.AllowControl(control)
	desk, deskDone, deskClient := settingsTLSListener(t, ctx, "desktop", "", desktop, peer)
	defer func() { stop(); <-deskDone }()
	viewDone := make(chan error, 1)
	go func() { viewDone <- openSyntheticMedia(ctx, deskClient, desk, io.Discard) }()
	waitForSettingsEvent(t, streaming)

	blocked := make(chan struct{})
	unblock := make(chan struct{})
	files.ConfigureFiles(screen.ViewingDevice, false, func(update FileProgress) {
		if update.Phase == "copy" && update.Bytes == 0 {
			close(blocked)
			select {
			case <-unblock:
			case <-ctx.Done():
			}
		}
	})
	file, fileDone, fileClient := settingsTLSListener(t, ctx, "files", t.TempDir(), files, peer)
	defer func() { stop(); <-fileDone }()
	path := filepath.Join(t.TempDir(), "synthetic.bin")
	if err = os.WriteFile(path, syntheticMediaFrame, 0600); err != nil {
		t.Fatal(err)
	}
	sent := make(chan error, 1)
	go func() { sent <- send(ctx, fileClient, file, []string{path}, nil) }()
	waitForSettingsEvent(t, blocked)

	input := InputClient{desk, deskClient}
	start := time.Now()
	step, finish := context.WithTimeout(ctx, 600*time.Millisecond)
	defer finish()
	for _, kind := range []string{"key-down", "key-up"} {
		if err = input.Send(step, Input{Kind: kind, Key: 'W'}); err != nil {
			t.Fatalf("input during paused file write: %v", err)
		}
		if got := <-events; got != kind {
			t.Fatalf("got %q, want %q", got, kind)
		}
	}
	t.Logf("two input acknowledgements during blocked synthetic file copy: %.2f ms (TLS over net.Pipe)", milliseconds(time.Since(start)))
	close(unblock)
	if err = <-sent; err != nil {
		t.Fatal(err)
	}
	stop()
	<-viewDone
}
