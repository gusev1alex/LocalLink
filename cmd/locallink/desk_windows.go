package main

import (
	"fmt"
	"locallink/internal/transfer"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unsafe"
)

var traceCode, traceButton, themeButton, tintButton, tintEdit uintptr
var lastCode string
var scheme = 2
var tint uint32
var schemeTitles = []string{"Светлая · моно", "Тёмная · моно", "Светлая · акцент", "Тёмная · акцент", "Светлая · цвет", "Тёмная · цвет"}

func themeFile() string {
	p, e := cProfilePath()
	if e != nil {
		return ""
	}
	p, e = localC(filepath.Join(filepath.Dir(p), "appearance.txt"))
	if e != nil {
		return ""
	}
	return p
}
func readAppearance() {
	path := themeFile()
	shell.mode = 1
	shell.transparency = 75
	if st, e := os.Lstat(path); e == nil && st.Mode().IsRegular() && st.Size() < 48 {
		if b, e := os.ReadFile(path); e == nil {
			var m int
			var c uint32
			if n, _ := fmt.Sscan(string(b), &m, &c); n == 2 && m >= 0 && m < 6 && c <= 0x1000000 {
				scheme, tint = m, c
				shell.mode = 1 + m%2
				var mode, level int
				var sys bool
				if n, _ := fmt.Sscan(string(b), &m, &c, &mode, &level, &sys); n == 5 && mode >= 0 && mode <= 2 && level >= 0 && level <= 100 {
					shell.mode = mode
					shell.transparency = level
					shell.system = sys
					setOSMode()
				}
			}
		}
	}
}
func saveAppearance() {
	if path := themeFile(); path != "" {
		if f, e := os.CreateTemp(filepath.Dir(path), ".theme-"); e == nil {
			defer os.Remove(f.Name())
			_, e = fmt.Fprintln(f, scheme, tint, shell.mode, shell.transparency, shell.system)
			if f.Close() == nil && e == nil {
				_ = os.Rename(f.Name(), path)
			}
		}
	}
	set(themeButton, "Тема · "+schemeTitles[scheme])
	w.updatePalette()
	w.repaint()
}
func chooseTint() {
	raw := strings.TrimPrefix(strings.TrimSpace(get(tintEdit)), "#")
	value, err := strconv.ParseUint(raw, 16, 24)
	if err != nil || len(raw) != 6 {
		logLine("Введите цвет в формате #RRGGBB.")
		return
	}
	shell.system = false
	tint = uint32(color(uintptr(value))) + 1
	if scheme < 2 {
		scheme += 2
	}
	saveAppearance()
	openFront(pageSettings)
}
func mixColor(a, b uintptr, p int) uintptr {
	var v uintptr
	for s := 0; s < 24; s += 8 {
		v |= uintptr((int(a>>s&255)*(100-p)+int(b>>s&255)*p)/100) << s
	}
	return v
}
func deskPalette(t *nativeTheme) {
	dark := scheme%2 == 1
	if dark {
		t.canvas, t.card, t.rail, t.ink, t.muted = color(0x202020), color(0x2a2a2a), color(0x242424), color(0xdadada), color(0xb3b3b3)
	} else {
		t.canvas, t.card, t.rail, t.ink, t.muted = color(0xf5f5f5), color(0xfcfcfc), color(0xe5e5e5), color(0x424242), color(0x666666)
	}
	t.accent = color([6]uintptr{0x686868, 0xb9b9b9, 0x58789b, 0x9db5cf, 0xa96f53, 0xd6b2a0}[scheme])
	if scheme >= 2 {
		if shell.system {
			t.accent, _, _ = user32.NewProc("GetSysColor").Call(13)
		} else if tint != 0 {
			t.accent = uintptr(tint - 1)
		}
	}
	t.onAccent = 0xffffff
	if (t.accent&255)*21+(t.accent>>8&255)*72+(t.accent>>16&255)*7 > 13000 {
		t.onAccent = 0
	}
	t.border = mixColor(t.canvas, t.ink, 8)
}
func rounded(dc uintptr, r winRect, brush uintptr, d int) {
	region, _, _ := gdi32.NewProc("CreateRoundRectRgn").Call(uintptr(r.left), uintptr(r.top), uintptr(r.right+1), uintptr(r.bottom+1), uintptr(d), uintptr(d))
	if region != 0 {
		gdi32.NewProc("FillRgn").Call(dc, region, brush)
		gdi32.NewProc("DeleteObject").Call(region)
	}
}
func gear(dc uintptr, r winRect, fg uintptr) {
	var pts [129]winPoint
	scale := float64(r.bottom-r.top) * .32
	for i := range pts {
		a := float64(i) * math.Pi / 64
		radius := scale * (.89 + .11*math.Tanh(2.5*math.Cos(8*a)))
		pts[i] = winPoint{(r.right+r.left)/2 + int32(math.Round(radius*math.Cos(a))), (r.bottom+r.top)/2 + int32(math.Round(radius*math.Sin(a)))}
	}
	pen, _, _ := gdi32.NewProc("CreatePen").Call(0, uintptr(w.dp(2)), fg)
	pick := gdi32.NewProc("SelectObject")
	old, _, _ := pick.Call(dc, pen)
	for i := 0; i < 2; i++ {
		if i == 1 {
			for j := range pts {
				a := float64(j) * math.Pi / 64
				pts[j] = winPoint{(r.right+r.left)/2 + int32(math.Round(scale*.34*math.Cos(a))), (r.bottom+r.top)/2 + int32(math.Round(scale*.34*math.Sin(a)))}
			}
		}
		gdi32.NewProc("Polyline").Call(dc, uintptr(unsafe.Pointer(&pts[0])), uintptr(len(pts)))
	}
	pick.Call(dc, old)
	gdi32.NewProc("DeleteObject").Call(pen)
}

func toggleDeveloper() {
	if transfer.TraceArmed() {
		if w.video != nil && w.video.IsViewing() {
			logLine("Сначала заверши сеанс, чтобы сохранить журнал.")
			return
		}
		transfer.ArmTrace("")
		set(traceButton, "Разрешить запись")
		logLine("Запись отключена.")
		return
	}
	id := strings.TrimSpace(get(traceCode))
	if len(id) != 32 || !transfer.ArmTrace(id) {
		logLine("Вставь 32 символа ID из режима разработчика Mac.")
		return
	}
	lastCode = id
	set(traceButton, "Отключить запись")
	logLine("Для этого ID запись разрешена на 2 ч. Во время сеанса сохраняются только технические показатели.")
}
func queueTraces() {
	if lastCode == "" || w.tx != nil || w.video != nil && w.video.IsViewing() {
		logLine("Сначала заверши запись этого сеанса.")
		return
	}
	path, e := cProfilePath()
	if e != nil {
		return
	}
	dir, e := localC(filepath.Join(filepath.Dir(path), "diagnostics"))
	if e != nil {
		return
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return
	}
	var files []string
	for _, item := range entries {
		if strings.HasPrefix(item.Name(), lastCode+"-host-") && strings.HasSuffix(item.Name(), ".ndjson.gz") && item.Type().IsRegular() {
			if p, e := localC(filepath.Join(dir, item.Name())); e == nil {
				files = append(files, p)
			}
		}
	}
	if len(files) == 0 || len(files) > 96 {
		logLine("Нет готовых сегментов журнала.")
		return
	}
	if len(w.selected) != 0 {
		logLine("Сначала освободи очередь файлов.")
		return
	}
	w.selected = files
	updateQueue()
	w.navigate(pageFiles)
	logLine("Проверь получателя и нажми «Отправить» для передачи журналов.")
}
