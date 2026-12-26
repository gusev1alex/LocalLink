// Package presence implements paired presence and opt-in pairing hints.
// No device IDs or names are broadcast.
package presence

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"time"
)

const Desktop = 43134
const Boot = 43136

type Key [32]byte

func New() Key {
	var k Key
	rand.Read(k[:])
	return k
}
func (k Key) String() string { return hex.EncodeToString(k[:]) }
func Parse(s string) (Key, bool) {
	var k Key
	if len(s) != 64 {
		return k, false
	}
	_, err := hex.Decode(k[:], []byte(s))
	return k, err == nil && k != (Key{})
}
func (k Key) box() cipher.AEAD {
	c, _ := aes.NewCipher(k[:])
	a, _ := cipher.NewGCMWithRandomNonce(c)
	return a
}
func note(port int, reply bool) []byte {
	b := []byte("LocalLink/presence/v1/query")
	if reply {
		b = []byte("LocalLink/presence/v1/answer")
	}
	return binary.BigEndian.AppendUint16(b, uint16(port))
}
func challenge(k Key, port int, now time.Time) ([]byte, []byte) {
	token := binary.BigEndian.AppendUint64(nil, uint64(now.Unix()))
	var nonce [24]byte
	rand.Read(nonce[:])
	token = append(token, nonce[:]...)
	return k.box().Seal(nil, nil, token, note(port, false)), token
}
func answer(k Key, port int, packet []byte, now time.Time) []byte {
	if len(packet) != 60 || k == (Key{}) {
		return nil
	}
	a := k.box()
	token, err := a.Open(nil, nil, packet, note(port, false))
	if err != nil || len(token) != 32 {
		return nil
	}
	then := int64(binary.BigEndian.Uint64(token))
	if then < now.Unix()-120 || then > now.Unix()+120 {
		return nil
	}
	return a.Seal(nil, nil, token, note(port, true))
}
func valid(k Key, port int, packet, token []byte) bool {
	if len(packet) != 60 || len(token) != 32 {
		return false
	}
	v, err := k.box().Open(nil, nil, packet, note(port, true))
	return err == nil && bytes.Equal(v, token)
}
func local(ip net.IP) bool {
	return ip.To4() != nil && (ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLoopback())
}

// Serve answers only authenticated fixed-size packets. A replay has no side
// effects, cannot change a route or an ACL, and expires within two minutes.
func Serve(ctx context.Context, port int, keys func() []Key) error {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil {
		return err
	}
	return serve(ctx, c, port, keys, nil)
}

func ServePairing(ctx context.Context, keys func() []Key, openPin func() string) error {
	c, err := net.ListenUDP("udp4", &net.UDPAddr{Port: Desktop})
	if err != nil {
		return err
	}
	return serve(ctx, c, Desktop, keys, openPin)
}

func serve(ctx context.Context, c *net.UDPConn, port int, keys func() []Key, openPin func() string) error {
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	var buf [searchSize + 1]byte
	var next, nextHint time.Time
	for {
		n, addr, e := c.ReadFromUDP(buf[:])
		if e != nil {
			return e
		}
		now := time.Now()
		if !local(addr.IP) {
			continue
		}
		if n == searchSize && openPin != nil && !now.Before(nextHint) && bytes.HasPrefix(buf[:n], []byte(searchLabel)) {
			nextHint = now.Add(100 * time.Millisecond)
			if hint := invitation(buf[:n], openPin()); hint != nil {
				_, _ = c.WriteToUDP(hint, addr)
			}
			continue
		}
		if n != 60 || now.Before(next) {
			continue
		}
		next = now.Add(8 * time.Millisecond)
		for _, key := range keys() {
			if v := answer(key, port, buf[:n], now); v != nil {
				_, _ = c.WriteToUDP(v, addr)
				break
			}
		}
	}
}

// Find probes only the supplied private route and the local link broadcast.
// Any returned address is still verified against the pinned TLS certificate
// before use by the desktop client.
func Find(ctx context.Context, k Key, port int, hint string) (string, error) {
	if k == (Key{}) {
		return "", errors.New("для поиска требуется первый контакт по TLS")
	}
	var addr *net.UDPAddr
	if net.ParseIP(hint).IsLoopback() {
		addr = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)}
	}
	c, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return "", err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	packet, token := challenge(k, port, time.Now())
	var buf [61]byte
	for i := 0; i < 2; i++ {
		if a, e := netip.ParseAddr(hint); e == nil && a.Is4() && local(net.ParseIP(hint)) {
			_, _ = c.WriteToUDP(packet, &net.UDPAddr{IP: net.ParseIP(hint), Port: port})
		}
		if !net.ParseIP(hint).IsLoopback() {
			_, _ = c.WriteToUDP(packet, &net.UDPAddr{IP: net.IPv4bcast, Port: port})
		}
		_ = c.SetReadDeadline(time.Now().Add(375 * time.Millisecond))
		for {
			n, from, e := c.ReadFromUDP(buf[:])
			if e != nil {
				break
			}
			if from.Port == port && local(from.IP) && valid(k, port, buf[:n], token) {
				return from.IP.String(), nil
			}
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
	}
	return "", errors.New("нет ответа от доверенного устройства в LAN")
}
