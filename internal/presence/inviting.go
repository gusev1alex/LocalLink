package presence

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"net"
	"time"
)

// A first-contact search is deliberately separate from trusted presence.
// Only the pairing screen explicitly opened on Windows may answer. A fresh
// public query contains no client identity, name or address. A reply is only
// an untrusted hint until TLS proves the advertised pin AND the user compares
// codes on both machines. No pairing or TCP connection is initiated here.
const searchLabel = "LocalLink/open/v1"
const searchSize = 92 // 32 ephemeral key + 12 nonce + 32 digest + 16 GCM tag

type Candidate struct {
	IP  string `json:"ip"`
	Pin string `json:"pin"`
}

func queryKey() (*ecdh.PrivateKey, []byte, error) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	packet := make([]byte, searchSize)
	rand.Read(packet)
	copy(packet, searchLabel)
	copy(packet[len(searchLabel):], k.PublicKey().Bytes())
	return k, packet, nil
}
func exchange(localKey *ecdh.PrivateKey, peer, packet []byte) (Key, bool) {
	key, err := ecdh.X25519().NewPublicKey(peer)
	if err != nil {
		return Key{}, false
	}
	secret, err := localKey.ECDH(key)
	if err != nil {
		return Key{}, false
	}
	raw, err := hkdf.Key(sha256.New, secret, packet, searchLabel, 32)
	if err != nil {
		return Key{}, false
	}
	return Key(raw), true
}
func invitation(packet []byte, pin string) []byte {
	if len(packet) != searchSize || !bytes.HasPrefix(packet, []byte(searchLabel)) {
		return nil
	}
	cert, ok := Parse(pin)
	if !ok {
		return nil
	}
	ephemeral, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil
	}
	key, ok := exchange(ephemeral, packet[len(searchLabel):len(searchLabel)+32], packet)
	if !ok {
		return nil
	}
	return key.box().Seal(ephemeral.PublicKey().Bytes(), nil, cert[:], packet)
}
func readHint(k *ecdh.PrivateKey, packet, reply []byte) string {
	if len(reply) != searchSize || len(packet) != searchSize {
		return ""
	}
	key, ok := exchange(k, reply[:32], packet)
	if !ok {
		return ""
	}
	raw, err := key.box().Open(nil, nil, reply[32:], packet)
	if err != nil || len(raw) != 32 || Key(raw) == (Key{}) {
		return ""
	}
	return Key(raw).String()
}
func Search(ctx context.Context) ([]Candidate, error) {
	return search(ctx, &net.UDPAddr{IP: net.IPv4bcast, Port: Desktop})
}
func search(ctx context.Context, addr *net.UDPAddr) ([]Candidate, error) {
	c, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	k, q, err := queryKey()
	if err != nil {
		return nil, err
	}
	result := []Candidate{}
	seen := map[string]bool{}
	var buf [searchSize + 1]byte
	for i := 0; i < 2; i++ {
		if _, err = c.WriteToUDP(q, addr); err != nil {
			return nil, err
		}
		_ = c.SetReadDeadline(time.Now().Add(450 * time.Millisecond))
		for count := 0; count < 64 && len(result) < 8; count++ {
			n, from, e := c.ReadFromUDP(buf[:])
			if e != nil {
				break
			}
			if n != searchSize || from.Port != addr.Port || !local(from.IP) || seen[from.IP.String()] {
				continue
			}
			if pin := readHint(k, q, buf[:n]); pin != "" {
				seen[from.IP.String()] = true
				result = append(result, Candidate{from.IP.String(), pin})
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if len(result) > 0 {
			break
		}
	}
	return result, nil
}
