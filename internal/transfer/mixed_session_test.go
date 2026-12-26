package transfer

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Runs the production TLS handlers over independent in-memory connections.
// Payloads and input endpoints are synthetic. Acknowledgement latency does
// not include GPU/OS/display delivery or physical network delays.
func TestMixedPrivateSession(t *testing.T) {
	for _, load := range []bool{false, true} {
		t.Run(fmt.Sprintf("file=%t", load), func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 12*time.Second)
			defer stop()
			host, peer := pairedSettingsDevice(t)
			desktop := host.Receiver(nil)
			grant, err := host.Grant("127.0.0.1", AccessAll)
			if err != nil {
				t.Fatal(err)
			}
			policy, err := NewAccessPolicy([]DeviceAccess{grant})
			if err != nil {
				t.Fatal(err)
			}
			desktop.UseAccessPolicy(policy)
			pulse := func(interval time.Duration, data []byte) Capture {
				return func(ctx context.Context, w io.Writer) error {
					tick := time.NewTicker(interval)
					defer tick.Stop()
					for {
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-tick.C:
							if _, err := w.Write(data); err != nil {
								return err
							}
						}
					}
				}
			}
			screen := NewScreenShare(pulse(time.Second/60, syntheticMediaFrame), nil)
			screen.EnableManaged()
			defer screen.Stop()
			desktop.AllowVideo(screen)
			pcm := bytes.Repeat([]byte{0x0a, 0x04}, 480)
			audio := NewAudioShare(pulse(10*time.Millisecond, bytes.Repeat(pcm, 2)), nil)
			audio.EnableManaged()
			defer audio.Stop()
			desktop.AllowAudio(audio)
			var received atomic.Int32
			control := NewControl(func(i Input) error { received.Add(1); return nil })
			control.EnableManaged()
			defer control.Stop()
			screen.OnEnd(control.Release)
			desktop.AllowControl(control)
			voice := make(chan []byte, 1)
			desktop.AllowMicrophone(NewMicrophone(func(ctx context.Context, r io.Reader) error {
				b, err := io.ReadAll(io.LimitReader(r, 200000))
				voice <- b
				return err
			}))
			v, complete, client := settingsTLSListener(t, ctx, "desktop", "", desktop, peer)
			defer func() { stop(); <-complete }()
			var videoBytes, audioBytes atomic.Int64
			for path, counter := range map[string]*atomic.Int64{"/v2/screen": &videoBytes, "/v2/audio": &audioBytes} {
				req, _ := http.NewRequestWithContext(ctx, "GET", "https://"+v.Endpoint+path, nil)
				resp, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				if resp.StatusCode != 200 {
					resp.Body.Close()
					t.Fatal(resp.Status)
				}
				go func() {
					defer resp.Body.Close()
					_, _ = io.Copy(writerFunc(func(b []byte) (int, error) { counter.Add(int64(len(b))); return len(b), nil }), resp.Body)
				}()
			}
			var fileDone chan error
			if load {
				files := host.Receiver(nil)
				files.UseAccessPolicy(policy)
				start := make(chan struct{})
				var once sync.Once
				files.ConfigureFiles(screen.ViewingDevice, false, func(p FileProgress) {
					if p.Phase == "copy" {
						once.Do(func() { close(start) })
					}
				})
				if err := host.SetFileSettings(grant.Host, grant.Pin, FileSettings{ReceiveKiB: 1024}); err != nil {
					t.Fatal(err)
				}
				fileID, fileClosed, fc := settingsTLSListener(t, ctx, "files", t.TempDir(), files, peer)
				defer func() { stop(); <-fileClosed }()
				path := filepath.Join(t.TempDir(), "демо.bin")
				if err := os.WriteFile(path, bytes.Repeat(syntheticMediaFrame, 128), 0600); err != nil {
					t.Fatal(err)
				}
				fileDone = make(chan error, 1)
				go func() { fileDone <- send(ctx, fc, fileID, []string{path}, nil) }()
				waitForSettingsEvent(t, start)
			}
			stream, write := io.Pipe()
			defer write.Close()
			micDone := make(chan error, 1)
			go func() { micDone <- sendMicrophone(ctx, v, client, stream) }()
			input := InputClient{v, client}
			actions := []Input{{Kind: "key-down", Key: 'W'}, {Kind: "move-relative", DX: 1}, {Kind: "gamepad", Key: 4096}, {Kind: "key-up", Key: 'W'}, {Kind: "gamepad"}}
			var times []time.Duration
			tick := time.NewTicker(10 * time.Millisecond)
			defer tick.Stop()
			initialVideo, initialAudio := videoBytes.Load(), audioBytes.Load()
			begin := time.Now()
			for i := range 100 {
				<-tick.C
				if _, err := write.Write(pcm); err != nil {
					t.Fatal(err)
				}
				sent := time.Now()
				if err := input.Send(ctx, actions[i%len(actions)]); err != nil {
					t.Fatal(err)
				}
				times = append(times, time.Since(sent))
			}
			elapsed := time.Since(begin)
			videoRead := videoBytes.Load() - initialVideo
			audioRead := audioBytes.Load() - initialAudio
			if videoRead <= 0 || audioRead <= 0 || received.Load() != 100 {
				t.Fatal("missing video, system audio or input")
			}
			if err := write.Close(); err != nil {
				t.Fatal(err)
			}
			if err := <-micDone; err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(<-voice, bytes.Repeat(pcm, 100)) {
				t.Fatal("PCM mismatch")
			}
			if load {
				select {
				case err := <-fileDone:
					t.Fatalf("file ended before input: %v", err)
				default:
				}
				if err := <-fileDone; err != nil {
					t.Fatal(err)
				}
				t.Log("2 MiB file completed after session overlap, SHA-256 verified")
			}
			slices.Sort(times)
			t.Logf("TLS net.Pipe 100 input replies, p50=%v p95=%v elapsed=%v synthetic_video_bytes=%d synthetic_audio_bytes=%d mic=96000", times[49], times[94], elapsed, videoRead, audioRead)
		})
	}
}
