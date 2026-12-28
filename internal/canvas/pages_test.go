package canvas

import (
	"strings"
	"testing"
)

func TestSurface(t *testing.T) {
	for theme := 0; theme < 6; theme++ {
		for page := 0; page <= 5; page++ {
			s := State{Page: page, Theme: theme, Devices: []Device{{Name: strings.Repeat("Ш", 150), Enabled: true, Online: true}, {Name: "Laptop"}}, Peer: "Studio", Left: []Item{{Name: "notes.txt"}}, Right: []Item{{Name: "clip.mov"}}}
			width := []int{784, 912, 1100, 1280, 1440, 1984}[(theme+page)%6]
			img, buttons := Render(s, width)
			if img.Bounds().Dx() != width || img.Bounds().Dy() != (width*5+4)/8 {
				t.Fatal("aspect")
			}
			ids := map[string]bool{}
			for _, b := range buttons {
				if b.X < 0 || b.Y < 0 || b.W < 24 || b.H < 24 || b.X+b.W > 1100 || b.Y+b.H > 687.5 || b.Label == "" || ids[b.ID] {
					t.Fatalf("invalid hit %#v", b)
				}
				if b.ID == "open1" && !b.Disabled {
					t.Fatal("offline device allowed")
				}
				ids[b.ID] = true
			}
			for _, k := range [][]string{{"settings", "files", "open0", "open1"}, {"home", "send", "receive", "more"}, {"send", "peer"}, {"advanced", "right0", "slider", "startup", "mode5", "back"}, {"manual", "cancel", "connect"}, {"primary", "tool4", "quality"}}[page] {
				if !ids[k] {
					t.Fatal(page, k)
				}
			}
		}
	}
}
func TestLockedOffline(t *testing.T) {
	_, controls := Render(State{Locked: true, Devices: []Device{{Name: "test", Online: true, Enabled: true}}}, 800)
	for _, h := range controls {
		if (h.ID == "add" || h.ID == "open0") && !h.Disabled {
			t.Fatal(h)
		}
	}
}

func TestOption09Controls(t *testing.T) {
	if len(themes) != 6 || len(DesktopFonts()) != 3 {
		t.Fatal("missing palette or private font")
	}
	for _, v := range []struct{ x, percent int }{{0, 0}, {12, 0}, {229, 50}, {447, 100}, {459, 100}} {
		if SliderPercent(v.x, 460) != v.percent {
			t.Fatal(v)
		}
	}
	for theme := range themes {
		s := State{Page: 5, Theme: theme, Selected: 1, Action: "Следующий", Hz: "165 Гц", Transparency: 100,
			Devices: []Device{{Name: strings.Repeat("Ш", 180), Online: true}, {Name: "Second", Hint: strings.Repeat("П", 120)}}}
		img, hits := Render(s, 1100)
		if a := img.RGBAAt(708, 54).A; a != 140 {
			t.Fatal("panel alpha", a)
		}
		if a := img.RGBAAt(744, 54).A; a != 255 {
			t.Fatal("dimmed control", a)
		}
		for i, a := range hits {
			for _, b := range hits[i+1:] {
				if max(a.X, b.X) < min(a.X+a.W, b.X+b.W) && max(a.Y, b.Y) < min(a.Y+a.H, b.Y+b.H) {
					t.Fatal("overlap", a, b)
				}
			}
		}
		s.Selected = -1
		_, hits = Render(s, 784)
		if len(hits) != 6 {
			t.Fatal("collapsed controls", hits)
		}
		s.Page = 3
		s.Accent = 0xFF0001
		img, _ = Render(s, 784)
		if theme < 2 {
			for i := 0; i < len(img.Pix); i += 4 {
				if img.Pix[i] != img.Pix[i+1] || img.Pix[i] != img.Pix[i+2] {
					t.Fatal("non-neutral", theme, i)
				}
			}
		} else {
			seen := map[uint32]bool{}
			for j := 0; j < 4; j++ {
				seen[Swatch(theme, j)] = true
			}
			if len(seen) != 4 {
				t.Fatal("duplicated swatches", theme)
			}
		}
	}
}
