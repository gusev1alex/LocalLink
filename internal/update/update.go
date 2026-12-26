// Package update stages authenticated releases. It never executes a download.
package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const Repo = "gusev1alex/LocalLink"
const MaxSize = 512 << 20
const (
	Stable  = "stable"
	Preview = "preview"
)

var invalid = errors.New("обновление отклонено: проверьте подпись, версию и файлы выпуска")
var sem = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})(?:-rc\.([1-9][0-9]{0,8}))?$`)

func version(s string) (v [4]int, ok bool) {
	m := sem.FindStringSubmatch(s)
	if m == nil {
		return
	}
	for i, s := range m[1:] {
		v[i], _ = strconv.Atoi(s)
	}
	if v[3] == 0 {
		v[3] = 1000000000
	}
	return v, true
}
func Channel(s string) string {
	v, ok := version(s)
	if !ok {
		return ""
	}
	if v[3] < 1000000000 {
		return Preview
	}
	return Stable
}
func compare(a, b string) int {
	x, _ := version(a)
	y, _ := version(b)
	for i, n := range x {
		if n != y[i] {
			return n - y[i]
		}
	}
	return 0
}

type Asset struct {
	Platform, Name, SHA256 string
	Size                   int64
}
type Manifest struct {
	Repository, Version, Channel string
	Assets                       []Asset
}

func Name(v, p string) string {
	switch p {
	case "darwin-arm64":
		return "LocalLink-" + v + "-macOS-arm64.zip"
	case "windows-amd64":
		return "LocalLink-" + v + "-x64.exe"
	case "windows-portable":
		return "LocalLink-" + v + "-Windows-x64.zip"
	}
	return ""
}
func (m Manifest) validate(v, ch, p string) (Asset, error) {
	if m.Repository != Repo || m.Version != v || Channel(v) != ch || m.Channel != ch || ch == "" || len(m.Assets) != 3 {
		return Asset{}, invalid
	}
	seen := map[string]Asset{}
	for _, a := range m.Assets {
		h, e := hex.DecodeString(a.SHA256)
		if e != nil || len(h) != 32 || a.Name == "" || a.Name != Name(v, a.Platform) || a.Size < 1 || a.Size > MaxSize || seen[a.Platform].Name != "" {
			return Asset{}, invalid
		}
		seen[a.Platform] = a
	}
	if seen[p].Name == "" {
		return Asset{}, invalid
	}
	return seen[p], nil
}

type release struct {
	Tag               string `json:"tag_name"`
	Draft, Prerelease bool
}
type Client struct {
	Current, Platform, Dir string
	key                    ed25519.PublicKey
	http                   *http.Client
}

func New(current string) (*Client, error) {
	dir, e := os.UserConfigDir()
	if e != nil {
		return nil, e
	}
	key, e := hex.DecodeString(PublicKey)
	if e != nil || len(key) != ed25519.PublicKeySize || Channel(current) == "" {
		return nil, invalid
	}
	dir = filepath.Join(dir, "LocalLink", "Updates")
	if real, err := filepath.EvalSymlinks(dir); err == nil && !strings.EqualFold(real, dir) {
		return nil, invalid
	}
	if runtime.GOOS == "windows" {
		if !strings.EqualFold(filepath.VolumeName(dir), "C:") {
			return nil, invalid
		}
	}
	return &Client{current, runtime.GOOS + "-" + runtime.GOARCH, dir, key, &http.Client{Timeout: 4 * time.Minute, CheckRedirect: redirect}}, nil
}
func redirect(r *http.Request, via []*http.Request) error {
	u := r.URL
	if len(via) > 3 || u.Scheme != "https" || u.User != nil || u.Host != "release-assets.githubusercontent.com" && u.Host != "objects.githubusercontent.com" {
		return invalid
	}
	return nil
}
func (c *Client) get(ctx context.Context, url string) (io.ReadCloser, error) {
	r, e := http.NewRequestWithContext(ctx, "GET", url, nil)
	if e != nil {
		return nil, invalid
	}
	r.Header.Set("User-Agent", "LocalLink-Updater")
	r.Header.Set("Accept-Encoding", "identity")
	resp, e := c.http.Do(r)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("GitHub недоступен")
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}
func (c *Client) small(ctx context.Context, url string, n int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	b, e := c.get(ctx, url)
	if e != nil {
		return nil, e
	}
	defer b.Close()
	data, e := io.ReadAll(io.LimitReader(b, n+1))
	if e != nil || int64(len(data)) > n {
		return nil, invalid
	}
	return data, nil
}

type Progress struct {
	State, Version, Name, SHA256, Path, Message string
	Size, Received                              int64
}

func (c *Client) Check(ctx context.Context, ch string, emit func(Progress)) error {
	if ch != Stable && ch != Preview {
		return invalid
	}
	raw, e := c.small(ctx, "https://api.github.com/repos/"+Repo+"/releases?per_page=30", 2<<20)
	if e != nil {
		return e
	}
	var list []release
	if json.Unmarshal(raw, &list) != nil || list == nil {
		return invalid
	}
	v := ""
	for _, r := range list {
		s, ok := strings.CutPrefix(r.Tag, "v")
		if !ok || r.Draft || r.Prerelease != (ch == Preview) || Channel(s) != ch {
			continue
		}
		if v == "" || compare(s, v) > 0 {
			v = s
		}
	}
	if v == "" {
		emit(Progress{State: "empty", Message: "В канале пока нет выпусков"})
		return nil
	}
	if compare(v, c.Current) <= 0 {
		emit(Progress{State: "current", Version: c.Current, Message: "Более новых версий нет"})
		return nil
	}
	base := "https://github.com/" + Repo + "/releases/download/v" + v + "/"
	data, e := c.small(ctx, base+"manifest.json", 16384)
	if e != nil {
		return e
	}
	sig, e := c.small(ctx, base+"manifest.sig", 64)
	if e != nil {
		return e
	}
	var m Manifest
	if !ed25519.Verify(c.key, data, sig) || json.Unmarshal(data, &m) != nil {
		return invalid
	}
	a, e := m.validate(v, ch, c.Platform)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(c.Dir, 0700); e != nil {
		return invalid
	}
	// Immutable high water records survive restarts. A re-tag cannot change a manifest.
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(data))
	remember := func() error {
		entries, err := os.ReadDir(c.Dir)
		if err != nil {
			return invalid
		}
		for _, f := range entries {
			old, ok := strings.CutPrefix(f.Name(), "seen-")
			if !ok {
				continue
			}
			old, h, _ := strings.Cut(old, "_")
			if Channel(old) == "" || compare(old, v) > 0 || old == v && h != fingerprint {
				return invalid
			}
		}
		return nil
	}
	if e = remember(); e != nil {
		return e
	}
	if e = os.Mkdir(filepath.Join(c.Dir, "seen-"+v+"_"+fingerprint), 0700); e != nil && !os.IsExist(e) {
		return invalid
	}
	if e = remember(); e != nil {
		return e
	}
	dst := filepath.Join(c.Dir, a.Name)
	status := Progress{Version: v, Name: a.Name, Size: a.Size, SHA256: a.SHA256}
	ready := func() error {
		if e := remember(); e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		status.Received = a.Size
		status.State = "ready"
		status.Path = dst
		status.Message = "Проверено. Установите вручную после завершения сеанса"
		emit(status)
		return nil
	}
	if st, err := os.Lstat(dst); err == nil {
		if !st.Mode().IsRegular() || st.Size() != a.Size {
			return invalid
		}
		f, err := os.Open(dst)
		if err != nil {
			return invalid
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(f, a.Size+1))
		f.Close()
		if err != nil || n != a.Size || fmt.Sprintf("%x", h.Sum(nil)) != a.SHA256 {
			return invalid
		}
		return ready()
	}
	status.State = "download"
	emit(status)
	b, e := c.get(ctx, base+a.Name)
	if e != nil {
		return e
	}
	defer b.Close()
	f, e := os.CreateTemp(c.Dir, ".partial-*")
	if e != nil {
		return invalid
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	last := time.Now()
	writer := io.MultiWriter(f, h)
	for status.Received <= a.Size {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, err := io.CopyN(writer, b, min(256<<10, a.Size+1-status.Received))
		status.Received += n
		if err == io.EOF {
			break
		}
		if err != nil {
			return invalid
		}
		if time.Since(last) > 300*time.Millisecond {
			emit(status)
			last = time.Now()
		}
	}
	if status.Received != a.Size || fmt.Sprintf("%x", h.Sum(nil)) != a.SHA256 || f.Sync() != nil || f.Close() != nil {
		return invalid
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if markInternet(f.Name()) != nil || remember() != nil || os.Link(f.Name(), dst) != nil {
		return invalid
	}
	return ready()
}
func (c *Client) Run(ctx context.Context, ch string, once bool, emit func(Progress)) {
	retry := 15 * time.Minute
	for {
		emit(Progress{State: "checking", Message: "Проверка GitHub…"})
		e := c.Check(ctx, ch, emit)
		delay := 12 * time.Hour
		if ctx.Err() != nil {
			return
		}
		if e != nil {
			emit(Progress{State: "error", Message: e.Error()})
			delay = retry
			retry = min(2*retry, 12*time.Hour)
		} else {
			retry = 15 * time.Minute
		}
		if once {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
