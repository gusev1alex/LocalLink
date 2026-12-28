package main

import (
	"encoding/json"
	"fmt"
	"locallink/internal/canvas"
	"os"
	"path/filepath"
)

// Generate the actual top-down Windows pixel buffer and metadata for a
// headless comparison with the Swift CGImage bridge. No window is created.
func audit(dir string) {
	must(os.MkdirAll(dir, 0755))
	for theme := 0; theme < 6; theme++ {
		for page, name := range []string{"connections", "files", "drop", "settings", "connect", "session"} {
			s := demo(theme, page)
			if page == 5 {
				s.Devices = []canvas.Device{{Name: "Виртуальный 1", Hint: "Основной · передаётся", Online: true}, {Name: "Телевизор", Hint: "1280 × 1024 · 75 Гц"}}
				s.Rights = [4]int{}
				s.Locked = true
			}
			prefix := filepath.Join(dir, fmt.Sprintf("%s-%d", name, theme))
			data, err := json.Marshal(s)
			must(err)
			must(os.WriteFile(prefix+".json", data, 0600))
			img, hits := canvas.WindowsDIB(s, 1100)
			meta, err := json.Marshal(hits)
			must(err)
			must(os.WriteFile(prefix+".hits", meta, 0600))
			must(os.WriteFile(prefix+".bgra", img.Pix, 0600))
			for i := 0; i < len(img.Pix); i += 4 {
				img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
			}
			save(prefix+"-dib.png", img)
		}
		for page, name := range []string{"connections", "files", "drop", "settings"} {
			s := demo(theme, page)
			s.Host = true
			s.Local = "Этот ПК"
			s.Peer = "MacBook Air"
			s.Devices = []canvas.Device{
				{Name: s.Peer, Hint: "Mac · доступ разрешён", Online: true, Enabled: true, Status: "В сети", Action: "Остановить сеанс"},
				{Name: "MacBook Pro", Hint: "Mac · доверенная пара", Enabled: true, Status: "Нет сеанса", Action: "Управление доступом"}}
			img, _ := canvas.WindowsDIB(s, 912)
			for i := 0; i < len(img.Pix); i += 4 {
				img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
			}
			save(filepath.Join(dir, fmt.Sprintf("host-%s-%d.png", name, theme)), img)
		}
	}
}
