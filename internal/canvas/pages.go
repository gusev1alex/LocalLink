package canvas

import (
	"fmt"
	"golang.org/x/image/font"
	"image"
	"math"
	"strconv"
)

// The shell receives display strings and scoped actions, never a path to open,
// an instruction to run, or a peer's security identifier.
type Device struct {
	Name, Hint, Status, Action string
	Online, Enabled            bool
}
type Item struct {
	Name, Size string
	Folder     bool
}
type State struct {
	Page, Theme, Mode, Transparency, Selected, Offset, Angle                                                                         int
	Accent                                                                                                                           uint32
	HighContrast, System, Startup, Host, Receiving, Sending, CanSend, CanReceive, Locked, Choosing                                   bool
	Devices                                                                                                                          []Device
	Left, Right                                                                                                                      []Item
	Rights                                                                                                                           [4]int
	Local, Peer, Path, Destination, Note, Progress, Rate, Primary, Action, Caption, Display, Quality, Sound, Width, Hz, Codec, Depth string
	Fraction                                                                                                                         float64
}
type Hit struct {
	ID, Label  string
	X, Y, W, H float64
	Disabled   bool
}

func (p *painter) hit(id, title string, x, y, w, h float64, enabled bool) {
	if id != "" {
		p.hits = append(p.hits, Hit{id, title, x, y, w, h, !enabled})
	}
}
func (p *painter) button(id, title string, x, y, w, h float64, c, fg uint32, active, enabled bool) {
	p.shape(x, y, w, h, h/2, c, 1, false, pick(active, 6., 0.))
	p.text(x+w/2, y+h/2+7, 20, fg, title, w-20, 1, 0)
	p.hit(id, title, x, y, w, h, enabled)
}
func (p *painter) tabs(file bool) {
	p.glass(418, 20, 264, 48, 24, p.rail, .86, false)
	p.shape(pick(file, 551., 423.), 25, 126, 38, 19, p.soft, 1, false, 3)
	p.text(486, 50, 21, pick(file, p.muted, p.ink), "Экран", 120, 1, pick(file, 0, 1))
	p.text(pick(file, 614., 611.), 50, 21, pick(file, p.ink, p.muted), "Файлы", 120, 1, pick(file, 1, 0))
	p.hit("home", "Экран", 418, 20, 132, 48, true)
	p.hit("files", "Файлы", 550, 20, 132, 48, true)
	p.glass(1023, 18, 53, 53, 26.5, p.rail, .86, true)
	p.gear()
	p.hit("settings", "Настройки", 1021, 16, 57, 57, true)
}
func (p *painter) home(s State) {
	p.tabs(false)
	p.label(33, 116, 33, p.ink, "Мои компьютеры", 700)
	for i := 0; i < 2; i++ {
		k := s.Offset + i
		x := 32 + 526*float64(i)
		if k >= len(s.Devices) {
			p.glass(x, 147, 510, 465, 23, p.rail, .72, false)
			p.line(p.off, 2, x+241, 365, x+269, 365)
			p.line(p.off, 2, x+255, 351, x+255, 379)
			p.text(x+255, 411, 21, p.muted, "Добавить устройство", 455, 1, 0)
			p.hit("add", "Добавить устройство", x, 147, 510, 465, !s.Locked)
			break
		}
		d := s.Devices[k]
		on := d.Online
		active := d.Enabled && !s.Locked
		fg, sub, status := pick(on, p.ink, p.off), pick(on, p.muted, p.off), pick(on, p.active, p.off)
		p.glass(x, 147, 510, 465, 23, pick(on, p.card, p.rail), pick(on, .79, .86), on)
		p.box(x+21, 195, 57, 57, 15, pick(on, p.soft, p.disabled))
		p.line(fg, 2.4, x+36, 214, x+62, 214, x+62, 231, x+36, 231, x+36, 214)
		p.line(fg, 2.4, x+49, 231, x+49, 236)
		p.line(fg, 2.4, x+39, 236, x+59, 236)
		p.label(x+94, 218, 25, fg, d.Name, 394)
		p.text(x+94, 244, 17, sub, d.Hint, 390, 0, 2)
		p.circle(x+29, 361, 6, status)
		p.label(x+46, 368, 19, status, d.Status, 440)
		p.hit("select"+strconv.Itoa(k), d.Name+" · "+d.Status, x+20, 186, 470, 205, !s.Locked)
		title := d.Action
		if title == "" {
			title = "Подключиться"
		}
		p.button("open"+strconv.Itoa(k), title, x+22, 541, 466, 46, pick(active && on, p.primary, p.disabled), pick(active && on, p.onPrimary, pick(active, p.muted, p.off)), active && on, active)
		p.hits[len(p.hits)-1].Label = title + " · " + d.Name
	}
	if len(s.Devices) > 2 {
		p.label(869, 116, 20, p.muted, "Следующие  ›", 198)
		p.hit("next", "Следующие компьютеры", 847, 80, 219, 55, true)
	}
	if s.Note != "" {
		p.label(36, 658, 18, p.muted, s.Note, 845)
	}
	if s.Host {
		p.text(1064, 658, 19, p.ink, "Управление", 187, 2, 0)
		p.hit("advanced", "Управление доступом", 880, 620, 188, 57, true)
	}
}
func (p *painter) icon(x, y float64, folder bool) {
	if folder {
		p.line(p.muted, 1.8, x+1, y+4, x+9, y+4, x+12, y+7, x+23, y+7, x+23, y+21, x+1, y+21, x+1, y+4)
		return
	}
	p.line(p.muted, 1.85, x+2, y+1, x+13, y+1, x+20, y+8, x+20, y+23, x+2, y+23, x+2, y+1)
	p.line(p.muted, 1.85, x+13, y+1, x+13, y+8, x+20, y+8)
}
func (p *painter) filesPage(s State) {
	p.tabs(true)
	p.label(33, 117, 33, p.ink, "Передача файлов", 750)
	p.glass(811, 86, 255, 42, 21, p.rail, .86, false)
	p.circle(830, 107, 5, pick(s.Selected >= 0 && s.Selected < len(s.Devices) && s.Devices[s.Selected].Online, p.active, p.off))
	p.label(846, 114, 19, p.ink, s.Peer, 170)
	p.line(p.muted, 1.8, 1032, 103, 1040, 111, 1048, 103)
	p.hit("peer", "Выбор устройства · "+s.Peer, 811, 86, 255, 42, s.Page != 2 && !s.Sending && len(s.Devices) > 1)
	for i, items := range [][]Item{s.Left, s.Right} {
		x := 32 + 526*float64(i)
		p.glass(x, 150, 510, 389, 23, p.card, .79, true)
		p.label(x+21, 188, 25, p.ink, pick(i == 0, s.Local, s.Peer), 455)
		p.box(x+21, 204, 468, 40, 12, p.soft)
		p.label(x+33, 230, 19, p.muted, pick(i == 0, s.Path, s.Destination), 436)
		p.hit(pick(i == 0, "choose", "details"), pick(i == 0, "Добавить файлы и папки", "Приём и история"), x+21, 204, 468, 40, i != 0 || !s.Sending)
		if i == 1 && s.Page == 2 {
			p.shape(579, 252, 468, 267, 20, p.drop, .90, true, 3)
			rot := float64(s.Angle) * math.Pi / 180
			for _, xy := range [][]float64{{-23, -35, 7, -35, 25, -17, 25, 35, -23, 35, -23, -35}, {7, -35, 7, -17, 25, -17}, {0, -7, 0, 18}, {-10, 8, 0, 18, 10, 8}} {
				for j := 0; j < len(xy); j += 2 {
					a, b := xy[j], xy[j+1]
					xy[j] = 813 + a*math.Cos(rot) - b*math.Sin(rot)
					xy[j+1] = 345 + b*math.Cos(rot) + a*math.Sin(rot)
				}
				p.line(p.files, 2.8, xy...)
			}
			p.text(813, 420, 27, p.dropInk, "Положите сюда файл", 450, 1, 1)
			p.text(813, 451, 18, p.dropSub, "В очередь · "+s.Peer, 450, 1, 0)
			p.text(53, 590, 20, p.muted, "Отпустите файл, затем нажмите «Отправить».", 980, 0, 2)
			return
		}
		if len(items) == 0 {
			title := pick(i == 0, "+  Выбрать файлы и папки", "Передач пока нет")
			p.text(x+255, 355, 20, p.muted, title, 440, 1, 0)
			p.hit(pick(i == 0, "chooseMore", "history"), title, x+21, 252, 468, 205, i != 0 || !s.Sending)
		}
		for j, it := range items[:min(len(items), 4)] {
			y := float64(280 + j*50)
			selected := i == 0 && s.Progress == it.Name
			if selected {
				p.box(x+21, y-29, 468, 46, 12, p.soft)
			}
			p.icon(x+34, y-18, it.Folder)
			p.label(x+70, y, 20, pick(selected, p.ink, p.muted), it.Name, 289)
			p.text(x+467, y, 17, p.muted, it.Size, 96, 2, 0)
			p.hit(fmt.Sprintf("item%d-%d", i, j), it.Name+" "+it.Size, x+21, y-29, 468, 46, true)
		}
		if i == 0 {
			can := s.CanSend || s.Sending
			p.button("send", pick(s.Sending, "Отменить", "Отправить"), 53, 475, 468, 44, pick(can, p.files, p.soft), pick(can, p.onFiles, p.muted), can, can)
			if !s.Sending {
				c := pick(can, p.onFiles, p.muted)
				p.line(c, 1.5, 345, 497, 363, 497, 357, 492)
				p.line(c, 1.5, 363, 497, 357, 502)
			}
		} else {
			p.button("receive", pick(s.Receiving, "Закрыть приём", "Получить"), 579, 475, 468, 44, p.soft, p.muted, false, s.CanReceive || s.Receiving)
			if !s.Receiving {
				p.line(p.muted, 1.5, 756, 497, 738, 497, 744, 492)
				p.line(p.muted, 1.5, 738, 497, 744, 502)
			}
		}
	}
	p.glass(32, 557, 1036, 94, 19, p.card, .79, true)
	p.label(53, 585, 21, p.ink, s.Progress, 640)
	p.text(1044, 585, 18, p.muted, s.Rate, 330, 2, 0)
	p.box(53, 606, 820, 9, 4.5, p.disabled)
	p.box(53, 606, 820*clamp(s.Fraction), 9, 4.5, p.files)
	p.text(1039, 619, 18, p.muted, "Подробнее", 140, 2, 0)
	p.hit("more", "Очередь, приём и история", 32, 557, 1036, 94, true)
}
func (p *painter) toggle(x, y float64, on bool) {
	p.box(x, y, 48, 27, 13.5, pick(on, p.active, p.soft))
	p.circle(x+pick(on, 34., 13.5), y+13.5, 10, 0xf7f7f7)
}
func (p *painter) settings(s State) {
	p.label(35, 67, 33, p.ink, "Настройки", 510)
	p.glass(1023, 18, 53, 53, 26.5, p.soft, .86, false)
	p.line(p.ink, 1.8, 1041, 36, 1058, 53)
	p.line(p.ink, 1.8, 1041, 53, 1058, 36)
	p.hit("back", "Закрыть настройки", 1023, 18, 53, 53, true)
	for _, x := range []float64{32, 558} {
		p.glass(x, 102, 510, 548, 23, p.card, .86, true)
	}
	p.label(55, 147, 26, p.ink, "Доверенные устройства", 460)
	has := s.Selected >= 0 && s.Selected < len(s.Devices)
	if has {
		dev := s.Devices[s.Selected]
		p.label(55, 194, 25, p.ink, dev.Name, 347)
		c := pick(dev.Online, p.active, p.off)
		p.circle(433, 187, 5, c)
		p.label(447, 194, 17, c, pick(dev.Online, "В сети", pick(s.Host, "Нет сеанса", "Не в сети")), 87)
		p.hit("device", dev.Name+" · Права доступа", 55, 159, 462, 50, true)
		for i, t := range []string{"Экран и управление", "Передача файлов", "Звук", "Микрофон"} {
			y := float64(250 + i*54)
			p.label(55, y, 20, p.ink, t, 340)
			status := "Проверить"
			if s.Rights[i] < 0 {
				p.text(518, y, 17, p.muted, status, 125, 2, 0)
			} else {
				p.toggle(470, y-20, s.Rights[i] == 1)
				status = pick(s.Rights[i] == 1, "Включено", "Выключено")
			}
			p.hit("right"+strconv.Itoa(i), t+" · "+status, 55, y-30, 465, 47, !s.Locked)
		}
		if len(s.Devices) > 1 {
			d := s.Devices[(s.Selected+1)%len(s.Devices)]
			p.label(55, 475, 24, p.muted, d.Name, 325)
			p.text(510, 475, 17, p.muted, d.Status, 128, 2, 0)
			p.hit("cycle", "Выбрать "+d.Name, 55, 441, 462, 49, true)
		}
	} else {
		p.label(55, 205, 20, p.muted, "Устройств пока нет", 460)
	}
	p.button("add", "Добавить", 55, 514, 216, 42, p.soft, p.ink, false, !s.Locked)
	p.button("revoke", "Отозвать доступ", 284, 514, 234, 42, p.soft, p.muted, false, has && !s.Locked)
	p.label(55, 612, 19, p.ink, "Дополнительные настройки  ›", 455)
	p.hit("advanced", "Дополнительные настройки", 55, 573, 465, 60, true)
	p.label(580, 147, 26, p.ink, "Внешний вид", 455)
	p.label(580, 190, 19, p.muted, "Тема", 440)
	p.label(580, 293, 19, p.muted, "Цветовые акценты", 440)
	for i, title := range []string{"Система", "Светлая", "Тёмная", "Моно", "Один", "Несколько"} {
		sel := pick(i < 3, i == s.Mode, i-3 == s.Theme/2)
		c := pick(i == 5 && s.Theme == 5, uint32(0xd7c2e4), pick(i < 3, p.warm, p.files))
		p.button("mode"+strconv.Itoa(i), title, float64(580+i%3*153), float64(206+i/3*103), 143, 41, pick(sel, c, p.soft), pick(sel, contrast(c), p.ink), sel, true)
	}
	p.label(580, 390, 20, p.ink, "Цвет системы", 370)
	p.toggle(993, 368, s.System && s.Theme >= 2)
	p.hit("system", "Цвет системы", 580, 354, 465, 50, s.Theme >= 2)
	if s.Theme >= 2 {
		for i := 0; i < 4; i++ {
			c := Swatch(s.Theme, i)
			x := float64(595 + 43*i)
			p.circle(x, 438, 13, c)
			p.hit("color"+strconv.Itoa(i), "Цвет "+strconv.Itoa(i+1), x-18, 420, 36, 36, true)
		}
		p.text(1015, 445, 18, p.muted, "Свой цвет…", 220, 2, 0)
		p.hit("custom", "Свой цвет", 808, 413, 225, 50, true)
	} else {
		p.label(580, 445, 18, p.muted, "Цветовые акценты отключены", 460)
	}
	p.label(580, 510, 20, p.ink, "Запуск при входе в систему", 395)
	p.toggle(993, 489, s.Startup)
	p.hit("startup", "Запуск при входе в систему", 580, 477, 466, 51, true)
	p.label(580, 559, 20, p.ink, "Прозрачность панели", 344)
	p.text(1015, 559, 19, p.muted, fmt.Sprintf("%d%%", s.Transparency), 88, 2, 0)
	w := 435 * clamp(float64(s.Transparency)/100)
	p.box(580, 583, 435, 8, 4, p.soft)
	p.box(580, 583, w, 8, 4, p.warm)
	p.shape(570+w, 577, 20, 20, 10, p.warm, 1, false, 3)
	p.hit("slider", "Прозрачность панели", 568, 566, 460, 40, true)
	p.label(580, 623, 16, p.muted, "0% · непрозрачная", 230)
	p.text(1015, 623, 16, p.muted, "100% · минимум фона", 218, 2, 0)
}
func contrast(c uint32) uint32 {
	return pick(((c>>16)*299+(c>>8&255)*587+(c&255)*114) > 147000, uint32(0x191919), uint32(0xffffff))
}
func Swatch(theme, i int) uint32 {
	// Both shells use these four fixed choices. A custom accent must
	// never recolor the choices themselves.
	c := themes[4+theme%2]
	return []uint32{c.warm, pick(theme%2 == 1, uint32(0xd7c2e4), c.files), c.active, c.other}[i%4]
}
func (p *painter) connect(s State) {
	p.label(35, 65, 31, p.ink, "Подключение к "+s.Peer, 1025)
	p.text(35, 100, 19, p.muted, s.Caption, 1025, 0, 2)
	p.glass(32, 125, 1036, 519, 23, p.card, .86, true)
	p.label(56, 163, 25, p.ink, s.Display, 743)
	p.button("manual", "Вручную", 825, 139, 220, 38, p.soft, p.ink, false, true)
	for i, v := range []string{s.Width, s.Hz, s.Codec, s.Depth, s.Quality, s.Sound, "Полный экран"} {
		t := []string{"Разрешение", "Частота", "Кодек", "Глубина", "Битрейт", "Звук", "Развёртывание"}[i]
		x, y := float64(56+i*247), 210.
		if i >= 4 {
			x, y = 56+float64(i-4)*328, 359
		}
		p.label(x, y, 18, p.muted, t, 229)
		p.label(x, y+pick(i < 4, 37., 35.), pick(i < 4, 25, 24), p.ink, v, pick(i < 4, 228., 302.))
	}
	p.label(56, 313, 22, p.ink, "Качество", 390)
	p.text(56, 457, 19, p.muted, s.Note, 969, 0, 2)
	p.button("cancel", "Отмена", 56, 542, 246, 43, p.soft, p.ink, false, true)
	p.button("connect", "Подключиться", 320, 542, 725, 43, pick(s.Locked, p.soft, p.warm), pick(s.Locked, p.off, contrast(p.warm)), !s.Locked, !s.Locked)
}
func Render(s State, width int) (*image.RGBA, []Hit) {
	initFonts.Do(loadFonts)
	s.Theme = min(5, max(0, s.Theme))
	width = min(2560, max(320, width))
	p := painter{palette: themes[s.Theme], k: float64(width) / 1100, dark: s.Theme%2 == 1, faces: make(map[[2]int]font.Face)}
	if s.Theme == 2 || s.Theme == 3 {
		// Device status on the home screen stays neutral in single-accent mode.
		if s.Page != 0 {
			p.active = pick(p.dark, uint32(0xa6bad0), p.primary)
		}
	}
	if s.Accent > 0 && s.Theme >= 2 {
		c := (s.Accent - 1) & 0xffffff
		p.primary = c
		p.onPrimary = contrast(c)
		p.warm = c
		if s.Theme < 4 {
			p.files = c
			p.onFiles = contrast(c)
			if s.Page != 0 {
				p.active = c
			}
		}
	}
	if s.HighContrast {
		p.ink = pick(p.dark, uint32(0xffffff), 0x111111)
		p.muted = pick(p.dark, uint32(0xf0f0f0), 0x303030)
		p.off = pick(p.dark, uint32(0xdcdcdc), 0x484848)
		p.active = p.ink
		p.primary = p.ink
		p.files = p.ink
		p.warm = p.ink
		p.onPrimary = contrast(p.primary)
		p.onFiles = p.onPrimary
	}
	p.img = image.NewRGBA(image.Rect(0, 0, width, (width*5+4)/8))
	defer p.finish()
	if s.Page == 5 {
		p.bar(s, false)
		return p.img, p.hits
	}
	p.background()
	switch s.Page {
	case 1, 2:
		p.filesPage(s)
	case 3:
		p.settings(s)
	case 4:
		p.connect(s)
	default:
		p.home(s)
	}
	return p.img, p.hits
}
