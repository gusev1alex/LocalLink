package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type mock func(*http.Request) (*http.Response, error)

func (f mock) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestReleaseChecks(t *testing.T) {
	key, priv, _ := ed25519.GenerateKey(rand.Reader)
	for _, tc := range []string{"valid", "bad-signature", "tamper", "oversize", "platform", "wrong-repo", "wrong-tag", "rollback", "replay", "retag", "cancel", "preview", "offline"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			c := Client{"1.0.0", "darwin-arm64", dir, key, &http.Client{}}
			v := "1.0.2"
			if tc == "rollback" {
				v = "0.9.9"
			}
			if tc == "preview" {
				v = "1.0.2-rc.2"
			}
			h := fmt.Sprintf("%x", sha256.Sum256([]byte("ZIP")))
			m := Manifest{Repository: Repo, Version: v, Channel: Channel(v)}
			for _, p := range []string{"darwin-arm64", "windows-amd64", "windows-portable"} {
				m.Assets = append(m.Assets, Asset{p, Name(v, p), h, 3})
			}
			switch tc {
			case "wrong-repo":
				m.Repository = "other/project"
			case "wrong-tag":
				m.Version = "1.1.0"
			case "platform":
				m.Assets[0].Platform = "windows-amd64"
			case "replay", "retag":
				old := "1.0.3"
				if tc == "retag" {
					old = v
				}
				if e := os.Mkdir(filepath.Join(dir, "seen-"+old+"_different"), 0700); e != nil {
					t.Fatal(e)
				}
			}
			data, _ := json.Marshal(m)
			sig := ed25519.Sign(priv, data)
			if tc == "bad-signature" {
				sig[0] ^= 1
			}
			calls := 0
			c.http.Transport = mock(func(r *http.Request) (*http.Response, error) {
				calls++
				if tc == "offline" {
					return nil, io.EOF
				}
				if r.URL.Scheme != "https" || !strings.Contains(r.URL.Path, Repo) || r.Header.Get("Authorization") != "" {
					t.Fatal("request scope")
				}
				body := "ZIP"
				switch filepath.Base(r.URL.Path) {
				case "releases":
					body = fmt.Sprintf(`[{"tag_name":"v%s","prerelease":%t},{"tag_name":"v8.9.9","draft":true}]`, v, tc == "preview")
				case "manifest.json":
					body = string(data)
				case "manifest.sig":
					body = string(sig)
				case Name(v, c.Platform):
					if tc == "tamper" {
						body = "BAD"
					} else if tc == "oversize" {
						body = "ZIP+"
					}
				default:
					t.Fatal("unexpected URL")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var status Progress
			emit := func(p Progress) {
				status = p
				if p.State == "download" && tc == "cancel" {
					cancel()
				}
			}
			err := c.Check(ctx, Stable, emit)
			switch tc {
			case "valid":
				if err != nil || status.State != "ready" {
					t.Fatal(err, status.State)
				}
				if b, e := os.ReadFile(status.Path); e != nil || string(b) != "ZIP" {
					t.Fatal("file")
				}
				if err = c.Check(ctx, Stable, emit); err != nil || calls != 7 {
					t.Fatal("cache", err, calls)
				}
			case "preview", "rollback":
				if calls != 1 || err != nil || status.State == "ready" {
					t.Fatal("wrong channel/downgrade")
				}
				if tc == "preview" {
					if err = c.Check(ctx, Preview, emit); err != nil || status.State != "ready" {
						t.Fatal("preview", err)
					}
				}
			default:
				if err == nil || status.State == "ready" {
					t.Fatal("accepted")
				}
				entries, _ := os.ReadDir(dir)
				for _, entry := range entries {
					if !entry.IsDir() {
						t.Fatal("unverified file retained")
					}
				}
			}
		})
	}
}
func TestRedirectAndVersions(t *testing.T) {
	for _, s := range []string{"http://release-assets.githubusercontent.com/", "https://evil.invalid/", "https://github.com@objects.githubusercontent.com/", "https://github.com/other/project"} {
		r, _ := http.NewRequest("GET", s, nil)
		if redirect(r, nil) == nil {
			t.Fatal(s)
		}
	}
	if compare("1.2.10", "1.2.9") <= 0 || compare("1.2.10-rc.3", "1.2.10") >= 0 || Channel("01.02.0") != "" {
		t.Fatal("versions")
	}
}
