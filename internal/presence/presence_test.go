package presence

import (
	"context"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestOnlyLiveAuthenticatedChallenges(t *testing.T) {
	k, other := New(), New()
	now := time.Now()
	req, token := challenge(k, Boot, now)
	reply := answer(k, Boot, req, now)
	_, newToken := challenge(k, Boot, now)
	if !valid(k, Boot, reply, token) || valid(k, Boot, reply, newToken) || valid(other, Boot, reply, token) || valid(k, Boot, req, token) || valid(k, Desktop, reply, token) {
		t.Fatal("wrong response validation")
	}
	if answer(k, Boot, req, now.Add(3*time.Minute)) != nil || answer(other, Boot, req, now) != nil || answer(k, Desktop, req, now) != nil {
		t.Fatal("unauthorized response")
	}
	for i := range req {
		req[i] ^= 1
		if answer(k, Boot, req, now) != nil {
			t.Fatal("tampered challenge")
		}
		req[i] ^= 1
	}
}

func TestAuthenticatedPresenceLoopback(t *testing.T) {
	c, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	port := c.LocalAddr().(*net.UDPAddr).Port
	key := New()
	var revoked atomic.Bool
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, c, port, func() []Key {
			if revoked.Load() {
				return nil
			}
			return []Key{key}
		}, nil)
	}()
	defer func() { cancel(); <-done }()
	start := time.Now()
	if ip, err := Find(ctx, key, port, "127.0.0.1"); err != nil || ip != "127.0.0.1" {
		t.Fatal(ip, err)
	}
	t.Logf("authenticated UDP loopback only %.3f ms", float64(time.Since(start))/float64(time.Millisecond))
	revoked.Store(true)
	if _, err := Find(ctx, key, port, "127.0.0.1"); err == nil {
		t.Fatal("revoked key answered")
	}
}

func TestPairingHints(t *testing.T) {
	k, q, err := queryKey()
	if err != nil {
		t.Fatal(err)
	}
	pin := New().String()
	hint := invitation(q, pin)
	if len(hint) != len(q) || readHint(k, q, hint) != pin || invitation(q, "") != nil {
		t.Fatal("invalid hint")
	}
	_, other, err := queryKey()
	if err != nil || readHint(k, other, hint) != "" || readHint(k, q, q) != "" {
		t.Fatal("cross-query hint")
	}
	for i := range hint {
		hint[i] ^= 1
		if readHint(k, q, hint) != "" {
			t.Fatal("tampering accepted")
		}
		hint[i] ^= 1
	}
	c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	a := c.LocalAddr().(*net.UDPAddr)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	var open atomic.Bool
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, c, a.Port, func() []Key { return nil }, func() string {
			if open.Load() {
				return pin
			}
			return ""
		})
	}()
	defer func() { cancel(); <-done }()
	open.Store(true)
	found, err := search(ctx, a)
	if err != nil || len(found) != 1 || found[0].Pin != pin || found[0].IP != "127.0.0.1" {
		t.Fatal(found, err)
	}
	open.Store(false)
	if found, err = search(ctx, a); err != nil || len(found) != 0 {
		t.Fatal("closed gate", found, err)
	}
}
