package canvas

import (
	"golang.org/x/image/font"
	"image"
	"math"
	"strconv"
)

// Both live toolbar and fixtures paint the same controls. Only fixtures
// supply a backdrop. No frame or image data enters this package.
func (p *painter) bar(s State, demo bool) {
	if demo {
		p.box(15, 15, 1070, 588.75, 20, pick(s.Theme < 2, pick(p.dark, uint32(0x575757), 0xafafaf), pick(p.dark, uint32(0x52585b), 0xa8b1b6)))
		for i := 15; i < 1085; i++ {
			y := 330 + 65*math.Sin(float64(i-320)/97) + 22*math.Cos(float64(i)/340)
			p.box(float64(i), y, 1, 602-y, 0, pick(s.Theme < 2, pick(p.dark, uint32(0x6d6d6d), 0xd2d2d2), pick(p.dark, uint32(0x626f75), 0xcbd3d6)))
		}
		p.box(65, 177, 365, 226, 16, pick(s.Theme < 2, pick(p.dark, uint32(0x383838), 0xe8e8e8), pick(p.dark, uint32(0x34393c), 0xe5e9e9)))
		p.label(85, 219, 24, p.ink, "Рабочий стол Windows", 340)
		for i := 0; i < 3; i++ {
			p.box(86, float64(255+i*41), float64(226-i*33), 15, 6, pick(s.Theme < 2, pick(p.dark, uint32(0x696969), 0xadadad), pick(p.dark, uint32(0x626a6e), 0xa4afb0)))
		}
	}
	p.glass(570, 35, 486, 58, 29, p.card, pick(demo, .86, 1.), demo)
	if !demo {
		p.fadePanel(570, 35, 486, 58, s.Transparency)
	}
	p.label(590, 70, 19, p.ink, s.Hz, 90)
	p.circle(686, 63, 5, p.active)
	p.hit("quality", "Частота дисплея Mac · качество, файлы и ввод", 570, 35, 132, 58, true)
	for i, label := range []string{"Дисплеи", "Звук", "Микрофон", "Ввод и файлы", "Отключиться"} {
		x := float64(744 + 62*i)
		if i == 0 && s.Selected >= 0 || i == 1 && s.Rights[0] == 1 || i == 2 && s.Rights[1] == 1 {
			p.box(x-25, 42, 49, 43, 15, p.soft)
		}
		p.hit("tool"+strconv.Itoa(i), label, x-29, 36, 58, 55, true)
	}
	c := p.ink
	p.line(c, 2, 731, 54, 757, 54, 757, 70, 731, 70, 731, 54)
	p.line(c, 2, 744, 70, 744, 75)
	p.line(c, 2, 735, 75, 753, 75)
	p.line(c, 2, 794, 60, 800, 60, 808, 52, 808, 76, 800, 68, 794, 68, 794, 60)
	p.line(c, 2, 813, 58, 816, 61, 816, 67, 813, 70)
	p.line(c, 2, 864, 61, 864, 55, 866, 52, 870, 52, 872, 55, 872, 64, 870, 67, 866, 67, 864, 64, 864, 60)
	p.line(c, 2, 859, 62, 860, 67, 864, 71, 872, 71, 876, 67, 877, 62)
	p.line(c, 2, 868, 71, 868, 77)
	p.line(c, 2, 916, 55, 944, 55, 944, 73, 916, 73, 916, 55)
	for j := 0; j < 5; j++ {
		p.circle(float64(920+j*5), 60, 1.3, c)
		p.circle(float64(920+j*5), 64, 1.3, c)
	}
	p.line(c, 2, 924, 68, 936, 68)
	p.line(p.warm, 2.4, 983, 52, 998, 52, 998, 58)
	p.line(p.warm, 2.4, 983, 76, 998, 76, 998, 70)
	p.line(p.warm, 2.4, 980, 64, 1005, 64, 1000, 59)
	p.line(p.warm, 2.4, 1005, 64, 1000, 69)
	if s.Selected < 0 {
		return
	}
	p.glass(660, 111, 396, 272, 20, p.card, pick(demo, .86, 1.), demo)
	if !demo {
		p.fadePanel(660, 111, 396, 272, s.Transparency)
	}
	p.label(680, 148, 25, p.ink, "Дисплеи", 210)
	if s.Action != "" {
		p.text(1034, 146, 17, p.muted, s.Action, 132, 2, 0)
		p.hit("nextDisplay", "Следующий дисплей", 898, 120, 139, 38, !s.Choosing)
	}
	if len(s.Devices) == 0 {
		p.label(680, 202, 18, p.muted, "Нет доступных выходов", 353)
	}
	for i, d := range s.Devices[:min(2, len(s.Devices))] {
		y := float64(163 + i*86)
		if i == s.Selected {
			p.box(680, y, 355, pick(i == 0, 81., 65.), 15, p.soft)
		}
		p.label(695, y+27, 21, p.ink, d.Name, 302)
		p.label(695, y+pick(i == 0, 53., 51.), 16, pick(d.Online, p.active, p.muted), d.Hint, 296)
		if d.Online {
			p.line(p.active, 2, 998, y+41, 1005, y+48, 1019, y+30)
		}
		p.hit("screen"+strconv.Itoa(i), d.Name+" · "+d.Hint, 680, y, 355, pick(i == 0, 81., 65.), true)
	}
	p.button("primary", "Сделать основным", 680, 319, 355, 42, p.soft, pick(s.Locked, p.off, p.ink), false, !s.Locked)
}

// Scale only the premultiplied glass. Controls remain legible at every setting.
func (p *painter) fadePanel(x, y, w, h, transparency int) {
	alpha := 1 - .45*clamp(float64(transparency)/100)
	for j := int(float64(y) * p.k); j < int(math.Ceil(float64(y+h)*p.k)); j++ {
		row := p.img.Pix[j*p.img.Stride:]
		for i := 4 * int(float64(x)*p.k); i < 4*int(math.Ceil(float64(x+w)*p.k)); i++ {
			row[i] = byte(float64(row[i])*alpha + .5)
		}
	}
}

func DemoBar(s State, width int) *image.RGBA {
	initFonts.Do(loadFonts)
	p := painter{img: image.NewRGBA(image.Rect(0, 0, width, (width*9+8)/16)), k: float64(width) / 1100, palette: themes[s.Theme], dark: s.Theme%2 == 1, faces: make(map[[2]int]font.Face)}
	defer p.finish()
	if s.Theme == 2 || s.Theme == 3 {
		p.active = pick(p.dark, uint32(0xa6bad0), p.primary)
	}
	p.ground()
	p.bar(s, true)
	return p.img
}
