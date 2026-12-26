package main

import (
	"encoding/json"
	"fmt"
	"locallink/internal/canvas"
	"locallink/internal/transfer"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

type bitmapHeader struct {
	Size          uint32
	Width, Height int32
	Planes, Bits  uint16
	Other         [6]uint32
}
type screenButton struct {
	hwnd                uintptr
	hit                 canvas.Hit
	x, y, width, height int
}

var shell struct {
	contrast, ready, advanced, dragging, system bool
	mode, transparency, offset, angle           int
	key                                         string
	buttons                                     []screenButton
	pixels                                      []byte
	header                                      bitmapHeader
	width, height, left, top                    int
	latest                                      transfer.FileProgress
	history                                     []canvas.Item
	historyPin                                  string
	lastPage                                    winPage
}

func command(id uintptr)           { sendMessage.Call(w.hwnd, wmCommand, id, 0) }
func visible(h uintptr, show bool) { user32.NewProc("ShowWindow").Call(h, boolMode(show)) }
func showAdvanced(page winPage) {
	if !shell.advanced {
		shell.lastPage = w.page
		w.history = nil
	}
	shell.advanced = true
	for _, b := range shell.buttons {
		visible(b.hwnd, false)
	}
	shell.key = ""
	w.showPage(page, true)
	if page == pageAudio {
		refreshLoopback()
	}
	if page == pageSettings {
		refreshStartup()
	}
	if page == pageVideo {
		set(w.outputIndex, strconv.FormatUint(uint64(dxgiOutput.Load()), 10))
	}
}
func openFront(page winPage) {
	shell.advanced = false
	w.history = nil
	w.page = page
	for _, c := range w.theme.controls {
		visible(c.handle, false)
	}
	if page == pageSettings {
		refreshStartup()
	}
	if page == pageFiles {
		loadHistory()
	}
	w.updateHostUI()
	shell.key = ""
	redrawFront()
}
func loadHistory() {
	shell.history = nil
	shell.historyPin = ""
	d, ok := selectedDeviceDetails()
	if !ok || w.dev == nil {
		return
	}
	shell.historyPin = d.Pin
	if rows, e := w.dev.FileHistory(d.Pin); e == nil {
		for _, r := range rows[:min(4, len(rows))] {
			shell.history = append(shell.history, canvas.Item{Name: r.Name, Size: readableSize(r.Size)})
		}
	}
}
func readableSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d Б", n)
	}
	if n < 1<<20 {
		return fmt.Sprintf("%.1f КБ", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f МБ", float64(n)/(1<<20))
}
func selectedIndex() int {
	v, _, _ := sendMessage.Call(w.devicesCombo, 0x147, 0, 0)
	return int(int32(v)) - 1
}
func setIndex(i int) {
	if i < 0 || i >= len(w.deviceEntries) {
		return
	}
	sendMessage.Call(w.devicesCombo, 0x14e, uintptr(i+1), 0)
	command(119 | 1<<16)
	if w.page == pageFiles {
		loadHistory()
	}
}
func frontState() canvas.State {
	d, ok := selectedDeviceDetails()
	s := canvas.State{HighContrast: shell.contrast, Host: true, Local: "Этот ПК", Selected: selectedIndex(), Theme: scheme, Mode: shell.mode, System: shell.system, Startup: w.startupConfigured, Transparency: shell.transparency, Offset: shell.offset, Peer: "Не выбрано"}
	if s.Offset >= len(w.deviceEntries) {
		s.Offset = 0
		shell.offset = 0
	}
	if shell.system {
		c, _, _ := user32.NewProc("GetSysColor").Call(13)
		s.Accent = uint32(color(c)) + 1
	} else if tint != 0 {
		s.Accent = uint32(color(uintptr(tint-1))) + 1
	}
	for _, dev := range w.deviceEntries {
		name := dev.Alias
		if name == "" {
			name = dev.Hint
		}
		if name == "" {
			name = "Устройство"
		}
		live := w.video != nil && w.video.ViewingDevice(dev.Pin)
		state := "Нет сеанса"
		if live {
			state = "В сети"
		}
		action := "Управление доступом"
		if ok && dev.Pin == d.Pin {
			s.Peer = name
			action = get(w.hostAction)
		}
		hint := "Mac · доверенная пара"
		if (w.preferences == nil || w.preferences.Owner == nil || dev.Pin != w.preferences.Owner.Pin || w.preferences.Home) && savedRights(dev.Host)&transfer.AccessScreen != 0 {
			hint = "Mac · доступ разрешён"
		}
		s.Devices = append(s.Devices, canvas.Device{Name: name, Hint: hint, Online: live, Enabled: true, Status: state, Action: action})
	}
	switch w.page {
	case pageFiles:
		s.Page = 1
		s.Angle = shell.angle
		if shell.dragging {
			s.Page = 2
		}
		s.Path = "+  Выбрать файлы"
		s.Destination = "История передач этой пары"
		if ok && shell.historyPin == d.Pin {
			s.Right = shell.history
		}
		for _, path := range w.selected[:min(len(w.selected), 4)] {
			it := canvas.Item{Name: filepath.Base(path), Size: "—"}
			if info, err := os.Stat(path); err == nil {
				it.Folder = info.IsDir()
				if !it.Folder {
					it.Size = readableSize(info.Size())
				}
			}
			s.Left = append(s.Left, it)
		}
		s.Sending = w.tx != nil
		s.Receiving = w.rx != nil
		s.CanSend = len(s.Left) > 0 && ok && d.SendFiles
		s.CanReceive = w.hostProfile == nil && ok
		if w.hostProfile != nil {
			s.Receiving = false
			s.CanReceive = false
		}
		s.Progress = get(w.notice)
		if p := shell.latest; p.Total > 0 && (w.tx != nil || p.Bytes < p.Total) {
			s.Progress = p.Name
			s.Fraction = float64(p.Bytes) / float64(p.Total)
			s.Rate = fmt.Sprintf("%.0f%% · %s/с", s.Fraction*100, readableSize(p.BytesPerSecond))
		}
	case pageSettings:
		s.Page = 3
		rights := savedRights(d.Host).Expanded()
		if w.selectedOwner() && !w.preferences.Home {
			rights = 0
		}
		for i, mask := range []transfer.Access{transfer.AccessScreen | transfer.AccessKeyboard | transfer.AccessMouse, transfer.AccessFiles, transfer.AccessAudio, transfer.AccessMicrophone} {
			if rights&mask == mask {
				s.Rights[i] = 1
			}
		}
	default:
		s.Note = get(w.hostState)
		if w.incoming.ID != "" {
			s.Note = "Запрос сопряжения · откройте «Управление»"
		}
	}
	return s
}
func redrawFront() {
	if !shell.ready || shell.advanced {
		return
	}
	show, _, _ := user32.NewProc("IsWindowVisible").Call(w.hwnd)
	if show == 0 && shell.key != "" {
		return
	}
	var rect winRect
	user32.NewProc("GetClientRect").Call(w.hwnd, uintptr(unsafe.Pointer(&rect)))
	if rect.right < 1 || rect.bottom < 1 {
		return
	}
	width := min(int(rect.right), int(rect.bottom)*8/5)
	height := width * 5 / 8
	left, top := (int(rect.right)-width)/2, (int(rect.bottom)-height)/2
	state := frontState()
	bytes, _ := json.Marshal(state)
	key := fmt.Sprintf("%d/%d/%d/%s", width, left, top, bytes)
	if key == shell.key {
		return
	}
	shell.key = key
	img, hits := canvas.Render(state, width)
	shell.pixels = img.Pix
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
	}
	shell.header = bitmapHeader{Size: 40, Width: int32(img.Rect.Dx()), Height: -int32(img.Rect.Dy()), Planes: 1, Bits: 32}
	shell.width, shell.height, shell.left, shell.top = width, height, left, top
	hits = append(hits, canvas.Hit{ID: "hide", Label: "Свернуть в трей", X: 6, Y: 4, W: 31, H: 26})
	for i, h := range hits {
		if i >= len(shell.buttons) {
			class, _ := syscall.UTF16PtrFromString("BUTTON")
			hwnd, _, _ := createWindow.Call(0, uintptr(unsafe.Pointer(class)), 0, 0x4001000b, 0, 0, 1, 1, w.hwnd, uintptr(400+i), w.instance, 0)
			runtime.KeepAlive(class)
			shell.buttons = append(shell.buttons, screenButton{hwnd: hwnd})
		}
		b := &shell.buttons[i]
		b.hit = h
		b.x = left + int(h.X*float64(width)/1100)
		b.y = top + int(h.Y*float64(width)/1100)
		b.width = int(h.W * float64(width) / 1100)
		b.height = int(h.H * float64(width) / 1100)
		setChanged(b.hwnd, h.Label)
		user32.NewProc("EnableWindow").Call(b.hwnd, boolMode(!h.Disabled))
		user32.NewProc("MoveWindow").Call(b.hwnd, uintptr(b.x), uintptr(b.y), uintptr(b.width), uintptr(b.height), 0)
		visible(b.hwnd, true)
	}
	for i := len(hits); i < len(shell.buttons); i++ {
		shell.buttons[i].hit = canvas.Hit{}
		visible(shell.buttons[i].hwnd, false)
	}
	w.repaint()
}
func blitFront(dc uintptr, left, top int) {
	if len(shell.pixels) == 0 {
		return
	}
	gdi32.NewProc("StretchDIBits").Call(dc, uintptr(shell.left-left), uintptr(shell.top-top), uintptr(shell.width), uintptr(shell.height), 0, 0, uintptr(shell.header.Width), uintptr(-shell.header.Height), uintptr(unsafe.Pointer(&shell.pixels[0])), uintptr(unsafe.Pointer(&shell.header)), 0, 0xcc0020)
}
func drawFrontButton(i int, d *drawItem) uintptr {
	if i < 0 || i >= len(shell.buttons) {
		return 0
	}
	b := shell.buttons[i]
	blitFront(d.dc, b.x, b.y)
	if b.hit.ID == "hide" {
		drawText(d.dc, w.font, w.theme.muted, d.rect, "×", 0x25)
	}
	if d.state&0x11 != 0 {
		user32.NewProc("DrawFocusRect").Call(d.dc, uintptr(unsafe.Pointer(&d.rect)))
	}
	return 1
}
func setOSMode() {
	dark := shell.mode == 2 || shell.mode == 0 && !usesLight(false)
	scheme = scheme / 2 * 2
	if dark {
		scheme++
	}
}
func canvasClick(i int) {
	if shell.advanced || i < 0 || i >= len(shell.buttons) {
		return
	}
	b := shell.buttons[i]
	if b.hit.Disabled {
		return
	}
	id := b.hit.ID
	defer redrawFront()
	switch {
	case id == "hide":
		postMessage.Call(w.hwnd, 0x10, 0, 0)
	case id == "home":
		openFront(pageHost)
	case id == "files":
		openFront(pageFiles)
	case id == "settings":
		openFront(pageSettings)
	case id == "back":
		openFront(pageHost)
	case id == "next":
		shell.offset += 2
	case id == "add":
		showAdvanced(pagePair)
	case id == "advanced":
		if w.page == pageSettings {
			showAdvanced(pageSettings)
		} else if w.incoming.ID != "" {
			showAdvanced(pagePair)
		} else {
			showAdvanced(pageHost)
		}
	case strings.HasPrefix(id, "select") || strings.HasPrefix(id, "open"):
		n, e := strconv.Atoi(strings.TrimPrefix(strings.TrimPrefix(id, "open"), "select"))
		if e != nil || n < 0 || n >= len(w.deviceEntries) {
			return
		}
		same := selectedIndex() == n
		setIndex(n)
		if strings.HasPrefix(id, "open") {
			if same {
				command(139)
			} else {
				showAdvanced(pageHost)
			}
		}
	case id == "cycle" || id == "peer":
		if len(w.deviceEntries) > 0 {
			setIndex((selectedIndex() + 1) % len(w.deviceEntries))
		}
	case id == "device" || strings.HasPrefix(id, "right"):
		showAdvanced(pageAccess)
	case id == "revoke":
		if d, ok := selectedDeviceDetails(); ok && yesNo("Отозвать постоянные права выбранного устройства?\n"+d.CurrentIP+" · "+d.Pin) {
			command(124)
		}
	case strings.HasPrefix(id, "mode"):
		n := int(id[4] - '0')
		if n < 3 {
			shell.mode = n
		} else {
			scheme = (n - 3) * 2
			tint = 0
			shell.system = false
		}
		setOSMode()
		saveAppearance()
	case id == "system":
		shell.system = !shell.system
		tint = 0
		saveAppearance()
	case strings.HasPrefix(id, "color"):
		shell.system = false
		tint = uint32(color(uintptr(canvas.Swatch(scheme, int(id[5]-'0'))))) + 1
		saveAppearance()
	case id == "custom":
		showAdvanced(pageSettings)
		c := canvas.Swatch(scheme, 0)
		if tint != 0 {
			c = uint32(color(uintptr(tint - 1)))
		}
		set(tintEdit, fmt.Sprintf("#%06X", c))
		user32.NewProc("SetFocus").Call(tintEdit)
		sendMessage.Call(tintEdit, 0xb1, 0, ^uintptr(0))
	case id == "startup":
		if w.startupConfigured {
			command(149)
		} else {
			command(148)
		}
	case id == "slider":
		var pt winPoint
		user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
		user32.NewProc("ScreenToClient").Call(b.hwnd, uintptr(unsafe.Pointer(&pt)))
		if pt.x >= 0 && int(pt.x) < b.width && pt.y >= 0 && int(pt.y) < b.height {
			shell.transparency = min(100, max(0, int(pt.x)*100/max(1, b.width)))
		} else {
			shell.transparency = (shell.transparency + 5) % 105
		}
		saveAppearance()
	case id == "choose" || id == "chooseMore":
		command(103)
	case id == "send":
		command(104)
	case id == "receive":
		command(101)
	case id == "details" || id == "history" || strings.HasPrefix(id, "item1"):
		showAdvanced(pageLimits)
		refreshRecords()
	case id == "more" || strings.HasPrefix(id, "item0"):
		showAdvanced(pageFiles)
	}
}
