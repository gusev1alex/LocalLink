// Reproducible public UI fixtures. No user state is read.
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"locallink/internal/canvas"
	"os"
	"path/filepath"
)

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func save(path string, img image.Image) {
	must(os.MkdirAll(filepath.Dir(path), 0755))
	f, e := os.Create(path)
	must(e)
	must(png.Encode(f, img))
	must(f.Close())
}
func icons() {
	for _, size := range []int{16, 32, 128, 256, 512} {
		save(fmt.Sprintf(".cache/LocalLink.iconset/icon_%dx%d.png", size, size), canvas.Mark(size, false, false))
		save(fmt.Sprintf(".cache/LocalLink.iconset/icon_%dx%d@2x.png", size, size), canvas.Mark(2*size, false, false))
	}
	save("platform/mac/LocalLinkTemplate.png", canvas.Mark(48, true, false))
	sizes := []int{16, 20, 24, 32, 40, 48, 64, 128, 256}
	for i, suffix := range []string{"", "-ink", "-light"} {
		var ico, body bytes.Buffer
		write := func(v any) { must(binary.Write(&ico, binary.LittleEndian, v)) }
		write([3]uint16{0, 1, uint16(len(sizes))})
		for _, n := range sizes {
			from := body.Len()
			must(png.Encode(&body, canvas.Mark(n, i > 0, i == 2)))
			write([4]byte{byte(n), byte(n), 0, 0})
			write([2]uint16{1, 32})
			write([2]uint32{uint32(body.Len() - from), uint32(6 + 16*len(sizes) + from)})
		}
		must(os.WriteFile("cmd/locallink/LocalLink"+suffix+".ico", append(ico.Bytes(), body.Bytes()...), 0644))
	}
}
func demo(t, j int) canvas.State {
	return canvas.State{Page: j, Theme: t, Startup: true, System: true, Transparency: 75, Devices: []canvas.Device{
		{Name: "Studio PC", Hint: "Windows · доступ разрешён", Online: true, Enabled: true, Status: "В сети"},
		{Name: "MacBook Air", Hint: "Доступ не предоставлен", Status: "Не в сети"}},
		Rights: [4]int{1, 1, 1, 0}, Local: "Этот Mac", Peer: "Studio PC", Path: "+  Выбрано · 4", Destination: "История передач этой пары",
		Left:     []canvas.Item{{"Проекты", "—", true}, {"Видео", "—", true}, {"archive.zip", "840 МБ", false}, {"notes.txt", "24 КБ", false}},
		Right:    []canvas.Item{{"Полученные", "—", true}, {"Документы", "—", true}, {"render.mp4", "1,2 ГБ", false}, {"image.png", "8,4 МБ", false}},
		Progress: "archive.zip", Fraction: .42, Rate: "42% · 6,4 МБ/с", CanSend: true, CanReceive: true,
		Caption: "Авто определён по дисплею, на котором открыто окно.", Display: "Авто · MSI G321Q", Width: "2560 × 1440", Hz: "165 Гц", Codec: "Авто", Depth: "Авто", Quality: "Авто", Sound: "Включён",
		Note: map[int]string{4: "Подстройка под дисплей при переносе окна включена."}[j]}
}
func main() {
	if len(os.Args) == 3 && os.Args[1] == "audit" {
		audit(os.Args[2])
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "icons" {
		icons()
		return
	}
	for i := 0; i < 6; i++ {
		state := demo(i, 5)
		state.Devices = []canvas.Device{{Name: "Виртуальный 1", Hint: "Основной · передаётся", Online: true}, {Name: "Телевизор", Hint: "1280 × 1024 · 75 Гц"}}
		state.Rights = [4]int{}
		save(fmt.Sprintf("assets/screens/session-%d.png", i), canvas.DemoBar(state, 1100))
		for j, name := range []string{"connections", "files", "drop", "settings", "connect"} {
			s := demo(i, j)
			im, _ := canvas.Render(s, 1100)
			save(fmt.Sprintf("assets/screens/%s-%d.png", name, i), im)
		}
	}
}
