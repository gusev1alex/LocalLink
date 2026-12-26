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
