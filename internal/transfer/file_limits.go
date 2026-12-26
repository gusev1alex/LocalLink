package transfer

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
)

const (
	HostMaxFileBytes    int64 = 128 << 30
	hostMaxPendingBytes int64 = 256 << 30
	hostMaxParts              = 512
)

type hostFileBudget struct {
	root          *os.Root
	slots         chan struct{}
	mu            sync.Mutex
	reservedBytes map[string]int64
}

func (p *PairReceiver) LimitHostFiles() { p.limitHostFiles = true }

func (b *hostFileBudget) admit(w http.ResponseWriter) (func(), bool) {
	if b == nil {
		return func() {}, true
	}
	select {
	case b.slots <- struct{}{}:
		return func() { <-b.slots }, true
	default:
		http.Error(w, "receiver busy; retry when a transfer finishes", http.StatusTooManyRequests)
		return nil, false
	}
}

func (b *hostFileBudget) reserve(w http.ResponseWriter, key string, size int64) (func(), bool) {
	if b == nil {
		return func() {}, true
	}
	if size > HostMaxFileBytes {
		http.Error(w, "Windows receive limit: 128 GiB per file", http.StatusRequestEntityTooLarge)
		return nil, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining, count := hostMaxPendingBytes-size, len(b.reservedBytes)
	for _, bytes := range b.reservedBytes {
		remaining -= bytes
	}
	if remaining < 0 {
		http.Error(w, "Windows receive staging quota reached", http.StatusInsufficientStorage)
		return nil, false
	}
	if err := b.countParts(key, &remaining, &count); err != nil {
		http.Error(w, "Windows receive staging unavailable: "+err.Error(), http.StatusInsufficientStorage)
		return nil, false
	}
	b.reservedBytes[key] = size
	return func() {
		b.mu.Lock()
		delete(b.reservedBytes, key)
		b.mu.Unlock()
	}, true
}

func (b *hostFileBudget) countParts(current string, bytes *int64, count *int) error {
	f, err := b.root.Open(partialDirectory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	for {
		entries, err := f.ReadDir(32)
		if err != nil && err != io.EOF {
			return err
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".part") {
				continue
			}
			key := path.Join(partialDirectory, entry.Name())
			if _, held := b.reservedBytes[key]; held || key == current {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			*bytes -= info.Size()
			*count += 1
			if *bytes < 0 || *count >= hostMaxParts {
				return errors.New("resume or clear old partial files in the receiving folder")
			}
		}
		if err == io.EOF {
			return nil
		}
	}
}
