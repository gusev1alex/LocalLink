package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"locallink/internal/transfer"
)

func TestHomeCommandsOnLoopback(t *testing.T) {
	open := func() *transfer.Device {
		t.Helper()
		d, err := transfer.OpenDevice(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	host, client := open(), open()
	openClient := func() (*transfer.Device, error) { return client, nil }
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const ip = "127.0.0.1"
	requests := make(chan transfer.PairRequest, 1)
	var liveFiles, liveDesktop atomic.Pointer[transfer.PairReceiver]
	factReport := func() transfer.HostDetails {
		// Test facts are fixed. Each listener reports its real lifecycle.
		return transfer.HostDetails{
			DisplayState: "none", SessionState: "desktop_inaccessible",
			Listeners: &transfer.HostListeners{Files: liveFiles.Load().Listening(), Desktop: liveDesktop.Load().Listening()},
		}
	}
	newReceiver := func(grants []transfer.DeviceAccess, show func(transfer.PairRequest)) *transfer.PairReceiver {
		t.Helper()
		p, e := transfer.NewAccessPolicy(grants)
		if e != nil {
			t.Fatal(e)
		}
		r := host.Receiver(show)
		r.UseAccessPolicy(p)
		r.DescribeHost(factReport)
		return r
	}
	listen := func(r *transfer.PairReceiver, port int) func() {
		t.Helper()
		listenerCtx, closeListener := context.WithCancel(ctx)
		addr := net.JoinHostPort(ip, fmt.Sprint(port))
		var done <-chan error
		var err error
		if port == transfer.Port {
			done, err = r.ListenFiles(listenerCtx, addr, t.TempDir(), nil)
		} else {
			done, err = r.ListenDesktop(listenerCtx, addr, nil)
		}
		if err != nil {
			closeListener()
			t.Fatal(err)
		}
		if port == transfer.Port {
			liveFiles.Store(r)
		} else {
			liveDesktop.Store(r)
		}
		closeAndWait := func() {
			closeListener()
			<-done
		}
		t.Cleanup(closeAndWait)
		return closeAndWait
	}
	files := newReceiver(nil, func(q transfer.PairRequest) { requests <- q })
	desktop := newReceiver(nil, nil)
	closeFiles, closeDesktop := listen(files, transfer.Port), listen(desktop, transfer.DesktopPort)
	pending, err := client.Pair(ctx, ip)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case q := <-requests:
		if q.Comparison != pending.Comparison {
			t.Fatal("pairing codes differ")
		}
		if err = files.Approve(q.ID); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("no pair request")
	}
	if err = pending.Confirm(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Check(ctx, ip); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("paired device has implicit files access: %v", err)
	}
	var output bytes.Buffer
	cli := func(command string) error {
		output.Reset()
		return run(ctx, []string{command, ip}, openClient, &output)
	}
	if err = cli("host-status"); err == nil || !strings.Contains(err.Error(), "не разрешил статус") {
		t.Fatalf("status for paired device without grant: %v", err)
	}

	grant, err := host.Grant(ip, transfer.AccessAudio|transfer.AccessFiles)
	if err != nil {
		t.Fatal(err)
	}
	grants := []transfer.DeviceAccess{grant}
	closeFiles()
	files = newReceiver(grants, nil)
	listen(files, transfer.Port)
	if err = cli("host-status"); err == nil || !strings.Contains(err.Error(), "не разрешил статус") {
		t.Fatalf("desktop authorization failure was masked by files: %v", err)
	}

	checkStatus := func(desktopUp bool) {
		t.Helper()
		if err := cli("host-status"); err != nil {
			t.Fatal(err)
		}
		var status struct {
			Version     string               `json:"version"`
			Permissions map[string]bool      `json:"permissions"`
			Details     transfer.HostDetails `json:"details"`
		}
		if err := json.Unmarshal(output.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		if status.Version != transfer.Version || status.Details.Listeners == nil ||
			!status.Details.Listeners.Files || status.Details.Listeners.Desktop != desktopUp ||
			status.Details.DisplayState != "none" || status.Details.SessionState != "desktop_inaccessible" ||
			!status.Permissions["audio"] || !status.Permissions["files"] ||
			status.Permissions["screen"] || status.Permissions["input"] {
			t.Fatalf("unexpected status: %s", &output)
		}
	}
	closeDesktop()
	checkStatus(false)
	if err = cli("listen-audio"); !errors.Is(err, transfer.ErrMediaInterrupted) {
		t.Fatalf("closed port should be retryable: %v", err)
	}
	desktop = newReceiver(grants, nil)
	const pcm = "LLPCM 1 48000 2\n\x00\x40\x00\xc0"
	started := make(chan struct{})
	finishAudio := make(chan struct{})
	defer close(finishAudio)
	audio := transfer.NewAudioShare(func(ctx context.Context, dst io.Writer) error {
		_, err := io.WriteString(dst, pcm)
		if err != nil {
			return err
		}
		close(started)
		<-finishAudio
		return ctx.Err()
	}, nil)
	audio.EnableManaged()
	desktop.AllowAudio(audio)
	closeDesktop = listen(desktop, transfer.DesktopPort)
	checkStatus(true)

	// A failure after audio has started must be classified at the CLI boundary.
	audioResult := make(chan error, 1)
	go func() { audioResult <- cli("listen-audio") }()
	select {
	case <-started:
		closeDesktop()
	case <-ctx.Done():
		t.Fatal("synthetic audio did not start")
	}
	if err = <-audioResult; !errors.Is(err, transfer.ErrMediaInterrupted) || output.String() != pcm {
		t.Fatalf("interrupted audio: bytes=%q error=%v", output.String(), err)
	}
	desktop = newReceiver(nil, nil)
	listen(desktop, transfer.DesktopPort)
	if err = cli("listen-audio"); !errors.Is(err, transfer.ErrMediaDenied) {
		t.Fatalf("revoked audio should stop with a terminal error: %v", err)
	}
}

func TestInputHelperAcknowledgesOnlyAcceptedEvents(t *testing.T) {
	var replies strings.Builder
	var calls int
	slow := context.DeadlineExceeded
	send := func(_ context.Context, event transfer.Input) error {
		calls++
		switch calls {
		case 1:
			if event.Kind != "ping" || replies.Len() != 0 {
				t.Fatalf("first event: %q, replies %q", event.Kind, replies.String())
			}
			return nil
		case 2:
			if event.Kind != "key-down" || replies.String() != "\n" {
				t.Fatalf("second event: %q, replies %q", event.Kind, replies.String())
			}
			return slow
		default:
			t.Fatal("sent stale input after an outage")
			return nil
		}
	}
	commands := strings.NewReader("{\"kind\":\"ping\"}\n{\"kind\":\"key-down\",\"key\":87}\n{\"kind\":\"key-up\",\"key\":87}\n")
	err := forwardInput(t.Context(), commands, &replies, true, send)
	if !errors.Is(err, transfer.ErrMediaInterrupted) || !errors.Is(err, slow) || replies.String() != "\n" {
		t.Fatalf("helper returned %v with replies %q", err, replies.String())
	}
}

func TestForwardInputRejectedEventDoesNotStopClicks(t *testing.T) {
	var replies bytes.Buffer
	commands := strings.NewReader("{\"kind\":\"key-down\",\"key\":87}\n{\"kind\":\"left\"}\n")
	err := forwardInput(t.Context(), commands, &replies, true, func(_ context.Context, e transfer.Input) error {
		if e.Kind == "key-down" {
			return transfer.ErrInputDisabled
		}
		return nil
	})
	if err != nil || replies.String() != "!\n" {
		t.Fatalf("err=%v ack=%q", err, replies.String())
	}
}
