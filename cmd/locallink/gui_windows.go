package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"locallink/internal/transfer"
)

var fileTab uintptr
var (
	user32       = syscall.NewLazyDLL("user32.dll")
	kernel32     = syscall.NewLazyDLL("kernel32.dll")
	shell32      = syscall.NewLazyDLL("shell32.dll")
	comdlg32     = syscall.NewLazyDLL("comdlg32.dll")
	gdi32        = syscall.NewLazyDLL("gdi32.dll")
	createWindow = user32.NewProc("CreateWindowExW")
	sendMessage  = user32.NewProc("SendMessageW")
	postMessage  = user32.NewProc("PostMessageW")
	setText      = user32.NewProc("SetWindowTextW")
)

const (
	wmCommand  = 0x111
	wmDrop     = 0x233
	wmDispatch = 0x8001
	wmDestroy  = 2
	wmSetFont  = 0x30
	wmTimer    = 0x0113
)

type classEx struct {
	size, style                                           uint32
	cb                                                    uintptr
	extra, winExtra                                       int32
	instance, icon, cursor, background, menu, name, small uintptr
}
type message struct {
	hwnd           uintptr
	message        uint32
	wparam, lparam uintptr
	time           uint32
	x, y           int32
	priv           uint32
}
type openFileName struct {
	size                                         uint32
	owner, instance, filter, custom              uintptr
	maxCustom, filterIndex                       uint32
	file                                         uintptr
	maxFile                                      uint32
	title                                        uintptr
	maxTitle                                     uint32
	initial, caption                             uintptr
	flags                                        uint32
	fileOffset, fileExtension                    uint16
	defExt, customData, hook, template, reserved uintptr
	reservedInt, flagsEx                         uint32
}
type shellBrowse struct {
	owner, root, display, title uintptr
	flags                       uint32
	cb, lp                      uintptr
	image                       int32
}
type windowState struct {
	restoredPin                                                                     string
	micOutputs, quota, sendAllowed, historyText, standingToggle, manualIP, progress uintptr
	limitUI                                                                         []uintptr
	lastNetworkCheck                                                                time.Time

	hwnd, ip, folder, incomingLabel, peer, queue, status, receiveBtn, sendBtn, checkBtn, pairBtn                   uintptr
	instance, font                                                                                                 uintptr
	selected                                                                                                       []string
	rx, tx                                                                                                         context.CancelFunc
	receiver                                                                                                       *transfer.PairReceiver
	incoming                                                                                                       transfer.PairRequest
	dev                                                                                                            *transfer.Device
	pairing                                                                                                        bool
	video                                                                                                          *transfer.ScreenShare
	videoOn                                                                                                        bool
	ui                                                                                                             chan func()
	inputBtn                                                                                                       uintptr
	control                                                                                                        *transfer.Control
	inputOn, inputPaused                                                                                           bool
	manualScreenPeer, manualScreenHost, manualFilePeer                                                             string
	desktopStop                                                                                                    context.CancelFunc
	desktopReceiver                                                                                                *transfer.PairReceiver
	homeUI, fileUI, manualUI, pairingUI, settingsUI, deviceUI, audioUI, videoUI, diagnosticsUI                     []uintptr
	audio                                                                                                          *transfer.AudioShare
	audioBtn                                                                                                       uintptr
	audioOn                                                                                                        bool
	hostProfile, preferences                                                                                       *hostPreferences
	pairingOpen                                                                                                    bool
	devicesCombo                                                                                                   uintptr
	deviceEntries                                                                                                  []transfer.DeviceSettings
	deviceAlias, sendRate, receiveRate                                                                             uintptr
	audioOutputs                                                                                                   uintptr
	loopbacks                                                                                                      []loopbackDevice
	loadingLoopback                                                                                                bool
	rightChecks                                                                                                    [7]uintptr
	hostAction, hostState, hostDetail, notice, deviceAddress, pairingGate, settingsHeading, accessNote, fileChoose uintptr
	page                                                                                                           winPage
	hostPaused, hostEnded, wasViewing                                                                              bool
	hostRetry                                                                                                      *time.Timer
	hostGeneration                                                                                                 uint64
	hostRetryPending                                                                                               bool
	saveRights, outputIndex, displayPolicyLabel                                                                    uintptr
	back, homeNav, readinessLabel, receivingLabel, fileState, folderButton, pairIntro                              uintptr
	startupLabel, startupButton, ownerState, ownerButton, homeButton, revokeOwner                                  uintptr
	ownerVerified, startupConfigured                                                                               bool
	startupStatus, readiness                                                                                       string
	devicePickerUI                                                                                                 []uintptr
	history                                                                                                        []winPage
	theme                                                                                                          nativeTheme
}

var w windowState
var deviceRights = [...]struct {
	bit   transfer.Access
	label string
}{
	{transfer.AccessScreen, "Экран"},
	{transfer.AccessKeyboard, "Клавиатура"},
	{transfer.AccessMouse, "Мышь"},
	{transfer.AccessGamepad, "Геймпад"},
	{transfer.AccessMicrophone, "Микрофон"},
	{transfer.AccessAudio, "Звук"},
	{transfer.AccessFiles, "Приём файлов"},
}

func init()                { launchGUI = startWindow }
func str(s string) uintptr { p, _ := syscall.UTF16PtrFromString(s); return uintptr(unsafe.Pointer(p)) }
func set(h uintptr, s string) {
	p, _ := syscall.UTF16PtrFromString(s)
	setText.Call(h, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
}
func get(h uintptr) string {
	b := make([]uint16, 16384)
	n, _, _ := user32.NewProc("GetWindowTextW").Call(h, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	return string(utf16.Decode(b[:n]))
}
func child(kind, label string, x, y, ww, hh int, style uintptr, id uintptr) uintptr {
	k, _ := syscall.UTF16PtrFromString(kind)
	v, _ := syscall.UTF16PtrFromString(label)
	c, _, _ := createWindow.Call(0, uintptr(unsafe.Pointer(k)), uintptr(unsafe.Pointer(v)), 0x50000000|style, 0, 0, uintptr(w.dp(ww)), uintptr(w.dp(hh)), w.hwnd, id, w.instance, 0)
	w.theme.controls = append(w.theme.controls, nativeControl{handle: c, x: x, y: y, width: ww, height: hh})
	runtime.KeepAlive(k)
	runtime.KeepAlive(v)
	sendMessage.Call(c, wmSetFont, w.font, 1)
	return c
}

type winPage int

const (
	pageHost winPage = iota
	pageFiles
	pagePair
	pageAccess
	pageAudio
	pageVideo
	pageDiagnostics
	pageSettings
	pageLimits
)

const tab = 0x10000
const edit = 0x810080

func (s *windowState) render(localIP string) {
	s.installTheme()
	add := func(group *[]uintptr, kind, label string, x, y, width, height int, style, id uintptr) uintptr {
		h := child(kind, label, x, y, width, height, style, id)
		if group != nil {
			*group = append(*group, h)
		}
		return h
	}
	button := func(group *[]uintptr, label string, x, y, width, height int, id uintptr) uintptr {
		return add(group, "BUTTON", label, x, y, width, height, tab|0xB, id)
	}
	label := func(group *[]uintptr, title string, x, y, width, height int) uintptr {
		return add(group, "STATIC", title, x, y, width, height, 0, 0)
	}

	s.back = button(nil, "‹ Назад", 174, 22, 80, 35, 150)
	s.homeNav = button(nil, "&Экран", 258, 22, 145, 36, 114)
	fileTab = button(nil, "&Файлы", 407, 22, 105, 36, 113)
	button(nil, "+ Устройство", 518, 22, 139, 36, 138)
	button(nil, "&Настройки", 668, 22, 41, 37, 151)

	label(&s.devicePickerUI, "&Устройство", 185, 87, 181, 21)
	s.devicesCombo = add(&s.devicePickerUI, "COMBOBOX", "", 185, 110, 512, 214, 0x210003, 119)
	s.deviceAddress = label(&s.devicePickerUI, "", 185, 143, 512, 23)

	h := &s.homeUI
	s.hostState = label(h, "", 188, 193, 505, 26)
	s.emphasize(s.hostState)
	s.hostDetail = label(h, "", 188, 225, 508, 42)
	s.hostAction = button(h, "Открыть доступ к экрану", 188, 273, 233, 36, 139)
	s.inputBtn = button(h, "Разрешить ввод", 431, 273, 123, 36, 112)
	s.audioBtn = button(&s.manualUI, "Разрешить звук", 564, 273, 132, 36, 115)
	s.readinessLabel = label(h, "", 188, 351, 508, 54)
	s.receivingLabel = label(h, "", 188, 409, 510, 43)
	button(h, "Доступ…", 188, 460, 129, 35, 118)
	button(h, "Отправить файл", 325, 460, 164, 35, 113)
	button(h, "Стоп всех подключений", 499, 460, 197, 35, 152)

	f := &s.fileUI
	label(f, "Приём на Windows", 188, 188, 500, 22)
	s.folder = add(f, "EDIT", "", 188, 214, 365, 28, edit|0x800, 0)
	s.folderButton = button(f, "Папка приёма…", 563, 212, 133, 34, 105)
	s.receiveBtn = button(f, "Открыть приём", 188, 254, 174, 34, 101)
	s.fileState = label(f, "", 376, 258, 318, 42)
	label(f, "Отправка с Windows", 188, 323, 500, 22)
	s.queue = label(f, "Положите сюда файл", 188, 351, 507, 23)
	s.fileChoose = button(f, "Добавить файл…", 188, 401, 139, 34, 103)
	button(f, "Добавить папку…", 337, 401, 151, 34, 107)
	button(f, "Очистить", 499, 401, 92, 34, 108)
	s.checkBtn = button(f, "Тест файлов", 188, 450, 139, 35, 106)
	s.sendBtn = button(f, "Отправить", 337, 450, 151, 35, 104)
	button(f, "Лимиты и история", 499, 450, 197, 35, 182)
	s.progress = label(f, "", 188, 375, 508, 23)

	p := &s.pairingUI
	s.pairIntro = label(p, "Сравни метку на обоих экранах перед подтверждением пары.", 185, 91, 510, 41)
	label(p, "IPv4 &этого ПК", 188, 156, 154, 23)
	s.ip = add(p, "EDIT", localIP, 188, 180, 193, 28, edit, 0)
	s.pairingGate = button(p, "Открыть сопряжение", 396, 177, 194, 35, 141)
	s.incomingLabel = label(p, "Нет входящих запросов", 188, 228, 356, 43)
	button(p, "Сверить метку…", 552, 223, 143, 35, 102)
	label(p, "IPv4 &второго устройства", 188, 318, 260, 23)
	s.peer = add(p, "EDIT", "", 188, 345, 193, 28, edit, 0)
	s.pairBtn = button(p, "Сопрячь…", 396, 341, 194, 35, 109)
	button(p, "Права устройств", 188, 398, 192, 34, 118)
	label(p, "Для новой пары сверь метку один раз.", 396, 394, 292, 46)

	g := &s.settingsUI
	button(g, "Доступ и домашний режим", 188, 104, 247, 41, 118)
	button(g, "Звук Windows", 449, 104, 247, 41, 142)
	button(g, "Видео и дисплей", 188, 216, 247, 41, 143)
	button(g, "Диагностика", 449, 216, 247, 41, 144)
	label(g, "Владелец и права устройств", 188, 160, 247, 37)
	label(g, "Выход для системного звука", 449, 160, 247, 37)
	label(g, "Кодировщик и выход захвата", 188, 272, 247, 37)
	label(g, "Слушатели, дисплеи и журнал", 449, 272, 247, 37)
	themeButton = button(g, "Тема · "+schemeTitles[scheme], 188, 309, 167, 29, 196)
	tintEdit = add(g, "EDIT", "#58789B", 363, 311, 86, 26, edit, 0)
	sendMessage.Call(tintEdit, 0xc5, 7, 0)
	tintButton = button(g, "Применить", 457, 309, 110, 29, 197)
	button(g, "Системный", 575, 309, 120, 29, 198)
	s.startupLabel = label(g, "", 188, 359, 505, 25)
	s.startupButton = button(g, "Включить автозапуск", 188, 396, 221, 36, 148)
	button(g, "Убрать автозапуск", 420, 396, 178, 36, 149)
	releaseButton = button(g, "Проверить обновления", 188, 440, 208, 32, 193)
	button(g, "Сведения", 404, 440, 116, 32, 194)
	releaseAuto = button(g, "", 528, 440, 168, 32, 195)
	releaseLabel = label(g, "", 188, 475, 507, 22)

	d := &s.deviceUI
	s.ownerState = label(d, "", 188, 188, 508, 23)
	s.ownerButton = button(d, "Назначить владельца…", 188, 217, 183, 34, 145)
	s.homeButton = button(d, "Включить режим…", 381, 217, 164, 34, 146)
	s.revokeOwner = button(d, "Отозвать роль…", 555, 217, 141, 34, 147)
	s.accessNote = label(d, "", 188, 259, 506, 39)
	for i, right := range deviceRights {
		x := []int{188, 292, 427, 534, 188, 317, 428}[i]
		width := []int{100, 130, 100, 147, 125, 106, 121}[i]
		s.rightChecks[i] = add(d, "BUTTON", right.label, x, 310+(i/4)*29, width, 25, 0x10003, 170+uintptr(i))
	}
	s.saveRights = button(d, "Сохранить права", 551, 335, 146, 32, 131)
	label(d, "Имя", 188, 380, 46, 24)
	s.deviceAlias = add(d, "EDIT", "", 237, 375, 282, 28, edit, 0)
	button(d, "Сохранить имя", 527, 372, 170, 34, 133)
	button(d, "Удалить пару…", 188, 412, 150, 34, 110)
	s.standingToggle = button(d, "Включить постоянный доступ", 345, 412, 352, 34, 117)
	s.manualIP = add(d, "EDIT", "", 188, 456, 160, 29, edit, 0)
	button(d, "Проверить IP", 354, 454, 145, 32, 181)
	button(d, "Найти в сети", 506, 454, 191, 32, 180)

	l := &s.limitUI
	label(l, "КиБ/с", 188, 190, 52, 23)
	label(l, "Отпр.", 244, 190, 50, 23)
	s.sendRate = add(l, "EDIT", "0", 296, 186, 82, 28, edit, 0)
	label(l, "Приём", 394, 190, 62, 23)
	s.receiveRate = add(l, "EDIT", "0", 464, 186, 85, 28, edit, 0)
	label(l, "Приём за сутки, МиБ (UTC)", 188, 228, 203, 25)
	s.quota = add(l, "EDIT", "0", 397, 224, 105, 28, edit, 0)
	button(l, "Сохранить лимиты", 514, 222, 182, 34, 134)
	label(l, "0 — без лимита. При просмотре до 6 144 КиБ/с.", 188, 263, 505, 25)
	s.sendAllowed = add(l, "BUTTON", "Разрешить отправку с Windows для выбранной пары", 188, 290, 506, 27, 0x10003, 184)
	s.historyText = add(l, "EDIT", "", 188, 323, 508, 122, tab|0xA01844, 0)
	button(l, "Обновить историю", 188, 455, 181, 34, 183)
	button(l, "Права приёма", 383, 455, 145, 34, 118)
	button(l, "Продолжить…", 538, 455, 158, 34, 185)

	a := &s.audioUI
	label(a, "Устройство вывода WASAPI", 188, 139, 505, 25)
	s.audioOutputs = add(a, "COMBOBOX", "", 188, 170, 508, 145, 0x210003, 0)
	button(a, "Обновить список", 188, 214, 157, 35, 135)
	button(a, "Сохранить выход", 356, 214, 162, 35, 136)
	label(a, "Передаётся звук Windows с выбранного выхода. Настройка применяется при следующем подключении.", 188, 269, 507, 65)

	label(a, "Микрофон Mac → вход виртуального аудиокабеля", 188, 337, 507, 28)
	s.micOutputs = add(a, "COMBOBOX", "", 188, 370, 508, 145, 0x210003, 0)
	button(a, "Сохранить кабель", 188, 412, 173, 35, 178)
	label(a, "В игре выбери выход того же кабеля. Микрофон включается на Mac.", 373, 411, 319, 66)

	v := &s.videoUI
	label(v, "Начальный кодировщик готового режима 1080p60", 188, 139, 505, 23)
	button(v, "GPU · NVENC", 188, 175, 141, 35, 125)
	button(v, "CPU · 1080p60", 340, 175, 153, 35, 126)
	label(v, "1440p165 требует NVENC. Свои профили и Авто выбирай на Mac.", 188, 218, 508, 37)
	label(v, "Выход DXGI", 188, 268, 133, 24)
	s.outputIndex = add(v, "EDIT", "0", 325, 262, 81, 28, edit, 0)
	sendMessage.Call(s.outputIndex, 0x00C5, 10, 0)
	button(v, "Сохранить выход", 418, 259, 163, 35, 132)
	button(v, "Параметры дисплея Windows", 188, 305, 244, 36, 137)
	button(v, "Проверить и привязать VDD", 441, 305, 255, 36, 187)
	s.displayPolicyLabel = label(v, "", 188, 353, 505, 24)
	button(v, "Физический", 188, 386, 133, 34, 160)
	button(v, "Виртуальный", 332, 386, 136, 34, 161)
	button(v, "Авто без монитора", 479, 386, 193, 34, 162)
	button(v, "Настроить 1440p165…", 188, 435, 244, 36, 188)
	button(v, "Вернуть режим VDD", 441, 435, 255, 36, 189)

	x := &s.diagnosticsUI
	button(x, "Обновить диагностику", 188, 103, 217, 36, 116)
	button(x, "Журналы → Файлы", 422, 103, 263, 36, 200)
	label(x, "Режим разработчика · ID сеанса с Mac", 188, 150, 505, 21)
	traceCode = add(x, "EDIT", "", 188, 178, 327, 30, edit, 0)
	sendMessage.Call(traceCode, 0xC5, 32, 0)
	traceButton = button(x, "Разрешить запись", 522, 175, 174, 35, 199)
	label(x, "Только метки времени и счётчики. Подробности и графики на Mac.", 188, 218, 507, 40)
	s.status = add(x, "EDIT", "", 188, 262, 509, 225, tab|0xA01844, 0)
	s.notice = label(nil, "", 173, 523, 539, 35)
	startDrop()
	shell.ready = true
	openFront(pageHost)
	s.layout()
}

func (s *windowState) showPage(page winPage, focus bool) {
	s.page = page
	for _, c := range s.theme.controls {
		visible(c.handle, true)
	}
	if page == pageLimits {
		updateDeviceFields()
	}
	show := user32.NewProc("ShowWindow")
	groups := [...][]uintptr{s.homeUI, s.fileUI, s.pairingUI, s.deviceUI, s.audioUI, s.videoUI, s.diagnosticsUI, s.settingsUI, s.limitUI}
	for index, controls := range groups {
		for _, control := range controls {
			show.Call(control, boolMode(int(page) == index))
		}
	}
	for _, control := range s.devicePickerUI {
		show.Call(control, boolMode(page == pageHost || page == pageFiles || page == pageAccess || page == pageLimits))
	}
	show.Call(s.back, 1)
	s.updateHostUI()
	s.repaint()
	if focus {
		first := [...]uintptr{s.hostAction, s.fileChoose, s.ip, s.devicesCombo, s.audioOutputs, s.outputIndex, s.status, s.startupButton, s.sendRate}
		h := first[page]
		if enabled, _, _ := user32.NewProc("IsWindowEnabled").Call(h); enabled == 0 {
			h = s.homeNav
			if len(s.history) > 0 {
				h = s.back
			}
		}
		user32.NewProc("SetFocus").Call(h)
	}
}

func (s *windowState) navigate(page winPage) {
	if !shell.advanced {
		if page == pageHost || page == pageFiles || page == pageSettings {
			openFront(page)
		} else {
			showAdvanced(page)
		}
		return
	}
	if page == s.page {
		return
	}
	if len(s.history) == 16 {
		s.history = s.history[1:]
	}
	s.history = append(s.history, s.page)
	s.showPage(page, true)
	if page == pageAudio {
		refreshLoopback()
	}
	if page == pageVideo {
		set(s.outputIndex, strconv.FormatUint(uint64(dxgiOutput.Load()), 10))
		set(s.displayPolicyLabel, displayPolicyText(displayPolicy()))
	}
	if page == pageSettings {
		refreshStartup()
		s.updateHostUI()
	}
}

func (s *windowState) goBack() {
	if len(s.history) == 0 {
		openFront(shell.lastPage)
		return
	}
	if n := len(s.history); n > 0 {
		page := s.history[n-1]
		s.history = s.history[:n-1]
		s.showPage(page, true)
	}
}

func boolMode(show bool) uintptr {
	if show {
		return 5
	}
	return 0
}

func setChanged(control uintptr, value string) {
	if get(control) != value {
		set(control, value)
	}
}

func (s *windowState) updateHostUI() {
	viewing := s.video != nil && s.video.IsViewing()
	if s.wasViewing && !viewing {
		s.hostEnded = true
	}
	if viewing {
		s.hostEnded = false
	}
	s.wasViewing = viewing
	device, paired := selectedDeviceDetails()
	rights := savedRights(device.Host)
	if s.selectedOwner() && !s.preferences.Home {
		rights = 0
	}
	state, detail, action := "Доступ закрыт", "Выбери подтверждённое устройство или добавь новую пару.", "Открыть доступ к экрану"
	switch {
	case s.hostPaused:
		state = "Подключения остановлены"
	case viewing && !s.video.IsStreaming():
		state = "Подключение к рабочему столу"
	case viewing && s.video.ViewingDevice(device.Pin):
		state = "Рабочий стол в эфире"
	case viewing:
		state = "Рабочий стол открыт другому устройству"
	case s.hostRetryPending:
		state = "Проверка служб"
	case s.hostProfile != nil && s.desktopStop != nil && paired && rights&transfer.AccessScreen == 0:
		state = "У выбранного устройства нет права на экран"
	case s.hostEnded:
		state = "Просмотр завершён"
	case s.desktopStop != nil && (s.hostProfile != nil || s.videoOn):
		state = "Ожидает подключения"
	case s.hostProfile != nil:
		state = "Порт рабочего стола закрыт"
	}
	if s.hostProfile != nil {

		action = "Возобновить подключения"
		if !s.hostPaused && (s.desktopStop != nil || s.hostRetryPending) {
			action = "Остановить рабочий стол"
		}
		detail = "Постоянные права выбранного устройства: " + rightsLabel(rights) + "."
	} else if paired {
		detail = "Ручной режим. Открой экран здесь, затем подключись с Mac."
		if s.videoOn {
			detail = "Экран открыт для " + s.manualScreenHost + ". Ввод и звук включаются отдельно."
			action = "Остановить показ"
		}
	}
	setChanged(s.hostState, state)
	setChanged(s.hostDetail, detail)
	setChanged(s.hostAction, action)
	setChanged(s.deviceAddress, deviceDescription(device, paired))
	listener := func(open bool) string {
		if open {
			return "открыт"
		}
		return "закрыт"
	}
	mode := "Ручной режим"
	home := false
	if s.preferences != nil {
		home = s.preferences.Home
		switch {
		case home && s.ownerVerified:
			mode = "Домашний режим"
		case home:
			mode = "Домашний режим · проверь сертификат владельца"
		case s.hostProfile != nil:
			mode = "Постоянный доступ для отдельных устройств"
		}
	}
	setChanged(s.readinessLabel, mode+"\r\n"+s.readiness+"\r\n"+s.startupStatus)
	setChanged(s.receivingLabel, "Рабочий стол "+listener(s.desktopStop != nil)+" · Приём "+listener(s.rx != nil && (!s.pairingOpen || s.hostProfile != nil))+"\r\n"+get(s.folder))
	fileState, receiveAction := "Сохранённая пара нужна для приёма.", "Открыть приём"
	if s.hostProfile != nil {
		fileState = "Приём " + listener(s.rx != nil) + ". Права задаются в разделе «Доступ»."
		receiveAction = "Постоянный приём"
	} else if s.rx != nil {
		if s.pairingOpen {
			fileState = "Открыто сопряжение. Закрой его перед приёмом."
		} else {
			fileState = "Приём для " + s.manualFilePeer
		}
		receiveAction = "Закрыть порт"
	}
	setChanged(s.fileState, fileState)
	setChanged(s.receiveBtn, receiveAction)

	ownerState, ownerAction := "Владелец LocalLink не назначен", "Назначить владельца…"
	ownerSet := s.preferences != nil && s.preferences.Owner != nil
	if ownerSet {
		owner := s.preferences.Owner
		ownerState = "Владелец · " + owner.Host + " · " + owner.Pin[:min(12, len(owner.Pin))]
		if !s.ownerVerified {
			ownerState += " · пара недоступна"
		}
		ownerAction = "Заменить владельца…"
	}
	setChanged(s.ownerState, ownerState)
	setChanged(s.ownerButton, ownerAction)
	homeAction, access := "Включить режим…", "Обычные права действуют при постоянном доступе. Ввод требует экрана."
	if home {
		homeAction = "Выключить режим"
	}
	if s.selectedOwner() {
		access = "Права владельца действуют в домашнем режиме. Отключение экрана останавливает ввод и микрофон."
	}
	standingLabel := "Включить постоянный доступ…"
	if s.preferences != nil && s.preferences.Active() {
		standingLabel = "Выключить постоянный доступ…"
	}
	setChanged(s.standingToggle, standingLabel)
	setChanged(s.homeButton, homeAction)
	setChanged(s.accessNote, access)
	setChanged(s.startupLabel, s.startupStatus)
	startupAction := "Включить автозапуск"
	if s.startupConfigured {
		startupAction = "Запускать эту копию…"
	}
	setChanged(s.startupButton, startupAction)

	enable := user32.NewProc("EnableWindow")
	enable.Call(s.hostAction, boolMode(paired || s.hostProfile != nil))
	enable.Call(s.sendBtn, boolMode((paired && device.SendFiles) || s.tx != nil))
	enable.Call(s.checkBtn, boolMode(paired && device.SendFiles))
	enable.Call(s.receiveBtn, boolMode(s.hostProfile == nil && (paired || s.rx != nil)))
	enable.Call(s.inputBtn, boolMode(s.videoOn))
	enable.Call(s.ip, boolMode(s.rx == nil && s.desktopStop == nil && s.hostProfile == nil))
	enable.Call(s.ownerButton, boolMode(paired && !s.selectedOwner() && s.preferences != nil))
	enable.Call(s.homeButton, boolMode(home || s.ownerVerified))
	enable.Call(s.revokeOwner, boolMode(ownerSet))
	pairAction := "Открыть сопряжение"
	if s.rx != nil && s.hostProfile == nil && !s.pairingOpen {
		pairAction = "Остановить приём"
	}
	if s.pairingOpen {
		pairAction = "Закрыть сопряжение"
	}
	setChanged(s.pairingGate, pairAction)
	if s.incoming.ID != "" && s.page != pagePair {
		setChanged(s.notice, "Новый запрос на сопряжение. Открой «Устройства».")
	}
	for _, control := range s.manualUI {
		user32.NewProc("ShowWindow").Call(control, boolMode(shell.advanced && s.page == pageHost && s.hostProfile == nil))
	}
}

func deviceDescription(d transfer.DeviceSettings, ok bool) string {
	if !ok {
		return "Выбери пару или добавь устройство."
	}
	ip := d.Host
	if w.dev != nil {
		ip = w.dev.CurrentIP(d.Pin, d.Host)
	}
	return "Последний IP " + ip + "   ·   Сертификат " + d.Pin[:min(12, len(d.Pin))]
}
func ui(fn func()) { w.ui <- fn; postMessage.Call(w.hwnd, wmDispatch, 0, 0) }
func logLine(line string) {
	set(w.notice, strings.ReplaceAll(line, "\n", " "))
	old := get(w.status)
	if len(old) > 7000 {
		old = ""
	}
	set(w.status, old+"\r\n"+strings.ReplaceAll(line, "\n", " "))
	sendMessage.Call(w.status, 0xB1, ^uintptr(0), ^uintptr(0))
	sendMessage.Call(w.status, 0xB7, 0, 0)
}
func chooseFile() string {
	f := make([]uint16, 32768)
	initial, _ := syscall.UTF16PtrFromString(`C:\`)
	dialog := openFileName{owner: w.hwnd, initial: uintptr(unsafe.Pointer(initial)), file: uintptr(unsafe.Pointer(&f[0])), maxFile: uint32(len(f)), flags: 0x1000 | 0x800 | 0x8 | 0x200000 | 0x100000 | 0x2000000}
	dialog.size = uint32(unsafe.Sizeof(dialog))
	ok, _, _ := comdlg32.NewProc("GetOpenFileNameW").Call(uintptr(unsafe.Pointer(&dialog)))
	runtime.KeepAlive(initial)
	runtime.KeepAlive(f)
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(f)
}
func chooseFolder() string {
	drive, _ := syscall.UTF16PtrFromString(`C:\`)
	var root uintptr
	hr, _, _ := shell32.NewProc("SHParseDisplayName").Call(uintptr(unsafe.Pointer(drive)), 0, uintptr(unsafe.Pointer(&root)), 0, 0)
	runtime.KeepAlive(drive)
	if int32(hr) < 0 || root == 0 {
		logLine("Не удалось открыть выбор папки на C:")
		return ""
	}
	defer syscall.NewLazyDLL("ole32.dll").NewProc("CoTaskMemFree").Call(root)
	display := make([]uint16, 1024)
	title, _ := syscall.UTF16PtrFromString("Выбери папку на C:")
	p := shellBrowse{owner: w.hwnd, root: root, display: uintptr(unsafe.Pointer(&display[0])), title: uintptr(unsafe.Pointer(title)), flags: 0x1 | 0x40}
	id, _, _ := shell32.NewProc("SHBrowseForFolderW").Call(uintptr(unsafe.Pointer(&p)))
	runtime.KeepAlive(title)
	if id == 0 {
		return ""
	}
	defer syscall.NewLazyDLL("ole32.dll").NewProc("CoTaskMemFree").Call(id)
	out := make([]uint16, 32768)
	ok, _, _ := shell32.NewProc("SHGetPathFromIDListW").Call(id, uintptr(unsafe.Pointer(&out[0])))
	runtime.KeepAlive(display)
	if ok == 0 {
		return ""
	}
	return syscall.UTF16ToString(out)
}
func updateQueue() {
	names := make([]string, 0, len(w.selected))
	for _, p := range w.selected {
		names = append(names, filepath.Base(p))
	}
	label := strings.Join(names, ", ")
	if len(names) == 0 {
		label = "Положите сюда файл"
	}
	set(w.queue, label)
}
func stopInput() {
	if w.control != nil {
		w.control.Stop()
	}
	w.inputOn = false
	if w.hostProfile != nil {
		set(w.inputBtn, "Возобновить ввод")
	} else {
		set(w.inputBtn, "Разрешить ввод")
	}
}
func stopVideo() {
	stopInput()
	if w.video != nil {
		w.video.Stop()
	}
	w.videoOn = false
	w.manualScreenPeer = ""
	w.manualScreenHost = ""
	w.updateHostUI()
}
func stopDesktopSharing() {
	stopVideo()
	if w.audio != nil {
		w.audio.Stop()
	}
	w.audioOn = false
	set(w.audioBtn, "Разрешить звук")
}

func stopDesktop() {
	stopDesktopSharing()
	if w.desktopStop != nil {
		w.desktopStop()
		w.desktopStop = nil
		w.desktopReceiver = nil
		desktopListener.Store(nil)
	}
	w.updateHostUI()
}

func stopFiles() {
	if w.rx != nil {
		w.rx()
		w.rx = nil
		w.receiver = nil
		filesListener.Store(nil)
	}
	w.incoming = transfer.PairRequest{}
	w.pairingOpen = false
	w.manualFilePeer = ""
	set(w.incomingLabel, "Нет входящих запросов")
	w.updateHostUI()
}

func ensureDesktop() error {
	if w.desktopStop != nil {
		return nil
	}
	if w.dev == nil {
		return fmt.Errorf("хранилище LocalLink недоступно")
	}
	ctx, cancel := context.WithCancel(context.Background())
	receiver := w.dev.Receiver(nil)
	receiver.UseCertificateDesktop()
	if w.hostProfile != nil {
		policy, e := w.hostProfile.Policy()
		if e != nil {
			cancel()
			return e
		}
		receiver.UseAccessPolicy(policy)
		w.video.EnableManaged()
		w.audio.EnableManaged()
	}
	receiver.DescribeHost(displayFacts)
	receiver.ReportFilesFrom(filesListener.Load)
	receiver.AllowVideo(w.video)
	receiver.AllowControl(w.control)
	receiver.AllowPrimaryDisplay(requestPrimaryDisplay)
	receiver.AllowAudio(w.audio)
	receiver.AllowMicrophone(transfer.NewMicrophone(renderMicrophone))
	ip := strings.TrimSpace(get(w.ip))
	done, e := receiver.ListenDesktop(ctx, net.JoinHostPort(ip, strconv.Itoa(transfer.DesktopPort)), func(line string) { ui(func() { logLine(line) }) })
	if e != nil {
		cancel()
		return e
	}
	w.desktopStop = cancel
	w.desktopReceiver = receiver
	desktopListener.Store(receiver)
	w.updateHostUI()
	logLine("Рабочий стол открыт на " + ip + ":43135 независимо от файлов.")
	go func() {
		e := <-done
		ui(func() {
			if w.desktopReceiver == receiver {
				stopDesktop()
				if e != nil {
					logLine("Рабочий стол: " + e.Error())
					retryLostHost()
				}
			}
		})
	}()
	return nil
}
func selectedDeviceDetails() (transfer.DeviceSettings, bool) {
	index, _, _ := sendMessage.Call(w.devicesCombo, 0x147, 0, 0) // CB_GETCURSEL
	if index == 0 || index > uintptr(len(w.deviceEntries)) {
		return transfer.DeviceSettings{}, false
	}
	return w.deviceEntries[index-1], true
}

func selectedDevice() string {
	d, _ := selectedDeviceDetails()
	return d.Host
}

func updateDeviceFields() {
	d, _ := selectedDeviceDetails()
	set(w.deviceAlias, d.Alias)
	set(w.manualIP, d.CurrentIP)
	set(w.quota, strconv.FormatInt(d.QuotaMiB, 10))
	sendMessage.Call(w.sendAllowed, 0x00F1, boolMode(d.SendFiles), 0)
	if w.page == pageLimits {
		refreshRecords()
	}
	set(w.sendRate, strconv.FormatInt(d.SendKiB, 10))
	set(w.receiveRate, strconv.FormatInt(d.ReceiveKiB, 10))
}

func addComboItem(h uintptr, label string) {
	t, err := syscall.UTF16PtrFromString(label)
	if err == nil {
		sendMessage.Call(h, 0x143, 0, uintptr(unsafe.Pointer(t)))
		runtime.KeepAlive(t)
	}
}

func refreshLoopback() {
	if w.dev == nil || w.loadingLoopback {
		return
	}
	w.loadingLoopback = true
	go func() {
		outputs, err := listLoopback()
		saved, readErr := w.dev.LocalAudioOutput()
		ui(func() {
			w.loadingLoopback = false
			w.loopbacks = append([]loopbackDevice{{name: "Системный выход Windows"}}, outputs...)
			sendMessage.Call(w.audioOutputs, 0x14b, 0, 0)
			sendMessage.Call(w.micOutputs, 0x14b, 0, 0)
			micIndex := 0
			cable := microphoneCable()
			index := 0
			for i, output := range w.loopbacks {
				addComboItem(w.audioOutputs, output.name)
				if i == 0 {
					addComboItem(w.micOutputs, "Микрофон выключен")
				} else {
					addComboItem(w.micOutputs, output.name)
				}
				if output.id == cable {
					micIndex = i
				}
				if output.id == saved {
					index = i
				}
			}
			if saved != "" && index == 0 {
				addComboItem(w.audioOutputs, "Сохранённый выход недоступен")
				index = len(w.loopbacks)
			}
			sendMessage.Call(w.audioOutputs, 0x14e, uintptr(index), 0)
			if cable != "" && micIndex == 0 {
				addComboItem(w.micOutputs, "Кабель недоступен")
				micIndex = len(w.loopbacks)
			}
			sendMessage.Call(w.micOutputs, 0x14e, uintptr(micIndex), 0)
			if err != nil {
				logLine("Звук: " + err.Error() + ". Проверь, что папка helpers полностью распакована.")
			}
			if readErr != nil {
				logLine("Звук: " + readErr.Error())
			}
		})
	}()
}

func savedRights(host string) transfer.Access {
	if host == "" || w.preferences == nil || w.dev == nil {
		return 0
	}
	paired, e := w.dev.Grant(host, 0)
	if e == nil {
		if w.preferences.Owner != nil && w.preferences.Owner.Pin == paired.Pin {
			if w.preferences.OwnerRights != nil {
				return w.preferences.OwnerRights.Expanded()
			}
			return transfer.AccessFull.Expanded()
		}
		for _, grant := range w.preferences.Devices {
			if accessHost(grant.Host) == accessHost(host) && grant.Pin == paired.Pin {
				return grant.Rights.Expanded()
			}
		}
	}
	return 0
}

func accessHost(host string) string {
	return strings.TrimSuffix(strings.TrimSpace(host), ":"+strconv.Itoa(transfer.Port))
}

func rightsLabel(rights transfer.Access) string {
	var labels []string
	for _, right := range deviceRights {
		if rights&right.bit != 0 {
			labels = append(labels, strings.ToLower(right.label))
		}
	}
	if len(labels) == 0 {
		return "нет прав"
	}
	return strings.Join(labels, ", ")
}

func checkedRights() transfer.Access {
	var rights transfer.Access
	for i, right := range deviceRights {
		if checked, _, _ := sendMessage.Call(w.rightChecks[i], 0x00F0, 0, 0); checked == 1 {
			rights |= right.bit
		}
	}
	return rights
}

func updateRightChecks(rights transfer.Access) {
	enable := user32.NewProc("EnableWindow")
	editable := selectedDevice() != "" && w.preferences != nil
	for i, right := range deviceRights {
		var checked, enabled uintptr
		if rights&right.bit != 0 {
			checked = 1
		}
		if editable && (right.bit&(transfer.AccessControls|transfer.AccessMicrophone) == 0 || rights&transfer.AccessScreen != 0) {
			enabled = 1
		}
		sendMessage.Call(w.rightChecks[i], 0x00F1, checked, 0)
		enable.Call(w.rightChecks[i], enabled)
	}
	var changed uintptr
	if editable && rights != savedRights(selectedDevice()) {
		changed = 1
	}
	enable.Call(w.saveRights, changed)
}

func refreshDeviceList() {
	w.ownerVerified = w.preferences != nil && w.preferences.VerifiedOwner(w.dev)
	if w.dev == nil {
		return
	}
	old, _ := selectedDeviceDetails()
	var index uintptr
	w.deviceEntries = w.dev.Devices()
	sendMessage.Call(w.devicesCombo, 0x14b, 0, 0)
	addComboItem(w.devicesCombo, "Выбери сохранённую пару")
	for i, device := range w.deviceEntries {
		if device.Pin == old.Pin && device.Host == old.Host {
			index = uintptr(i + 1)
		}
		label := "Устройство · " + device.Pin[:min(8, len(device.Pin))]
		if device.Alias != "" {
			label = device.Alias
		} else if device.Hint != "" {
			label = device.Hint + " · имя устройства"
		}
		addComboItem(w.devicesCombo, label)
	}
	if index == 0 && len(w.deviceEntries) == 1 {
		index = 1
	}
	sendMessage.Call(w.devicesCombo, 0x14e, index, 0)
	updateDeviceFields()
	updateRightChecks(savedRights(selectedDevice()))
	w.updateHostUI()
}

func (s *windowState) selectedOwner() bool {
	d, ok := selectedDeviceDetails()
	return ok && s.preferences != nil && s.preferences.Owner != nil && s.preferences.Owner.Pin == d.Pin
}

func (s *windowState) storePreferences(p *hostPreferences) error {
	if err := saveHostAccess(p); err != nil {
		return err
	}
	s.preferences = p
	syncBootStatus(p)
	return nil
}

func (s *windowState) applyAccess(p *hostPreferences) {
	if !p.Active() {
		if s.hostProfile != nil {
			stopTrusted()
		}
		return
	}
	if s.hostProfile == nil {
		stopFiles()
		stopDesktop()
		s.pairingOpen = false
		configureTrusted(p, 0)
		return
	}
	if !s.hostPaused && (s.rx != nil || s.desktopStop != nil) && hostBind(p) != strings.TrimSpace(get(s.ip)) {
		stopFiles()
		stopDesktop()
		configureTrusted(p, 0)
		return
	}
	policy, err := p.Policy()
	if err != nil {
		logLine(err.Error())
		return
	}
	s.hostProfile = p
	if s.desktopReceiver != nil {
		s.desktopReceiver.UseAccessPolicy(policy)
	}
	if s.receiver != nil {
		s.receiver.UseAccessPolicy(policy)
	}
	if !s.hostPaused && (s.receiver == nil || s.desktopReceiver == nil) {
		configureTrusted(p, 0)
	}
}

func editDeviceAccess(rights transfer.Access) {
	selected, ok := selectedDeviceDetails()
	if !ok || w.preferences == nil {
		return
	}
	p := *w.preferences
	host := selected.Host
	grant, err := w.dev.Grant(host, rights)
	if err != nil || grant.Pin != selected.Pin {
		logLine("Сохранённая пара изменилась. Выбери устройство снова.")
		refreshDeviceList()
		return
	}
	if rights == savedRights(host) {
		updateRightChecks(rights)
		return
	}
	if rights&^savedRights(host) != 0 && !yesNo("Сохранить права до отзыва?\n"+selected.CurrentIP+" · "+selected.Pin+"\n"+rightsLabel(rights)) {
		updateRightChecks(savedRights(host))
		return
	}
	if w.selectedOwner() {
		p.OwnerRights = &rights
	} else {
		grants := make([]transfer.DeviceAccess, 0, len(p.Devices)+1)
		for _, d := range p.Devices {
			if d.Pin != selected.Pin && accessHost(d.Host) != accessHost(host) {
				grants = append(grants, d)
			}
		}
		if rights != 0 {
			if !p.Active() && len(grants) > 0 && !yesNo("Восстановить постоянный доступ в том числе для остальных сохранённых устройств?") {
				return
			}
			enabled := true
			p.Standing = &enabled
			grants = append(grants, grant)
		}
		p.Devices = grants
	}
	if err := w.storePreferences(&p); err != nil {
		logLine(err.Error())
		return
	}
	w.applyAccess(&p)
	refreshDeviceList()
	logLine("Права сохранены.")
}

func assignOwner() {
	d, ok := selectedDeviceDetails()
	if !ok || w.preferences == nil || w.selectedOwner() {
		return
	}
	action := "Назначить владельцем LocalLink"
	if w.preferences.Owner != nil {
		action = "Заменить владельца LocalLink и отозвать доступ прежнего владельца"
	}
	if !yesNo(action + "?\n\n" + d.Host + "\nSHA-256: " + d.Pin +
		"\n\nВ домашнем режиме этот сертификат получает доступ к экрану, вводу, звуку и папке приёма.") {
		return
	}
	p := *w.preferences
	selection := transfer.VerifiedDevice{Host: d.Host, Pin: d.Pin}
	if err := p.AssignOwner(w.dev, selection); err != nil {
		logLine(err.Error())
		return
	}
	if err := w.storePreferences(&p); err != nil {
		logLine(err.Error())
		return
	}
	w.applyAccess(&p)
	refreshDeviceList()
	logLine("Владелец LocalLink сохранён.")
}

func toggleHome() {
	if w.dev == nil || w.preferences == nil {
		return
	}
	p := *w.preferences
	if !p.Home && !yesNo("Включить домашний режим для назначенного владельца? Подключения будут доступны после обычного входа в Windows, пока запущен LocalLink.") {
		return
	}
	if err := p.SetHome(w.dev, !p.Home); err != nil {
		logLine(err.Error())
		return
	}
	if p.Home {
		if err := transfer.CheckLocalPath(p.Folder); err != nil {
			logLine("Папка приёма: " + err.Error())
			return
		}
		if err := os.MkdirAll(p.Folder, 0700); err != nil {
			logLine("Папка приёма: " + err.Error())
			return
		}
	}
	if err := w.storePreferences(&p); err != nil {
		logLine(err.Error())
		return
	}
	w.applyAccess(&p)
	refreshDeviceList()
	if !p.Home {
		logLine("Домашний режим выключен. Доступ владельца отозван.")
	}
}

func removeOwner() {
	if w.preferences == nil || w.preferences.Owner == nil || !yesNo("Отозвать роль владельца и выключить домашний режим? Сохранённая пара останется.") {
		return
	}
	p := *w.preferences
	p.RemoveDevice(p.Owner.Pin)
	if err := w.storePreferences(&p); err != nil {
		logLine(err.Error())
		return
	}
	w.applyAccess(&p)
	refreshDeviceList()
	logLine("Роль владельца отозвана.")
}

func refreshStartup() {
	path, err := startupPath()
	w.startupConfigured = path != ""
	switch {
	case err != nil:
		w.startupStatus = "Не удалось проверить автозапуск."
	case path == "":
		w.startupStatus = "Автозапуск выключен."
	case transfer.CheckLocalPath(path) != nil:
		w.startupStatus = "Для автозапуска нужна копия в обычной папке на C:."
	default:
		now, _ := os.Executable()
		_, pathErr := os.Stat(path)
		switch {
		case pathErr != nil:
			w.startupStatus = "Копия из автозапуска недоступна."
		case strings.EqualFold(now, path):
			w.startupStatus = "Автозапуск включён для этой копии."
		default:
			w.startupStatus = "Автозапуск указывает на другую копию."
		}
	}
}

func wndProc(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	if msg != 0 && uintptr(msg) == tray.created {
		tray.present = false
		ensureTray()
		return 0
	}
	if shell.ready && confirming && routeConfirm(hwnd, msg, wp, lp) {
		return 0
	}
	switch msg {
	case 0x10: // WM_CLOSE
		if !tray.present {
			ensureTray()
		}
		if tray.present {
			visible(hwnd, false)
		} else {
			user32.NewProc("ShowWindow").Call(hwnd, 6)
		}
		return 0
	case trayCallback:
		if lp == 0x202 {
			bringForward(hwnd)
		} else if lp == 0x205 || lp == 0x7b {
			trayMenu()
		}
		return 0
	case 0x84: // hit-test empty glass and resize edges
		return chromeHit(hwnd, lp)
	case 0x2e0:
		if shell.ready {
			w.theme.dpi = int(wp & 0xffff)
			w.refreshFonts()
			r := (*winRect)(*(*unsafe.Pointer)(unsafe.Pointer(&lp)))
			user32.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(r.left), uintptr(r.top), uintptr(r.right-r.left), uintptr(r.bottom-r.top), 0x14)
			w.layout()
			redrawFront()
			ensureTray()
		}
		return 0
	case 0x214: // WM_SIZING
		r := (*winRect)(*(*unsafe.Pointer)(unsafe.Pointer(&lp)))
		if wp == 3 || wp == 6 {
			r.right = r.left + (r.bottom-r.top)*8/5
		} else if wp == 4 || wp == 5 {
			r.top = r.bottom - (r.right-r.left)*5/8
		} else {
			r.bottom = r.top + (r.right-r.left)*5/8
		}
		return 1
	case 0x007e: // WM_DISPLAYCHANGE
		schedulePreferredPrimary()
	case 0x0005: // WM_SIZE
		if w.hwnd != 0 && shell.ready {
			w.layout()
			redrawFront()
		}
	case 0x000F: // WM_PAINT
		return w.paint(hwnd)
	case 0x0014: // WM_ERASEBKGND
		return 1
	case 0x0024: // WM_GETMINMAXINFO
		setMinClient(hwnd, lp)
		return 0
	case 0x002B: // WM_DRAWITEM
		return w.paintButton(lp)
	case 0x0138: // WM_CTLCOLORSTATIC
		return w.paintLabel(wp, lp)
	case 0x001C: // WM_ACTIVATEAPP
		if wp != 0 && w.dev != nil {
			refreshReadiness()
		}
	case 0x0015, 0x001A: // system colors or settings changed
		if w.hwnd != 0 && shell.ready {
			setOSMode()
			ensureTray()
			redrawFront()
			w.updatePalette()
			w.repaint()
		}
	case wmCommand:
		if v := wp & 0xffff; v >= 400 && v < 500 {
			if wp>>16 == 0 {
				canvasClick(int(v - 400))
			}
			return 0
		}
		switch wp & 0xffff {
		case 196:
			scheme = (scheme + 1) % 6
			shell.mode = scheme%2 + 1
			saveAppearance()
		case 197:
			chooseTint()
		case 198:
			shell.system = true
			tint = 0
			if scheme < 2 {
				scheme += 2
			}
			saveAppearance()
		case 199:
			toggleDeveloper()
		case 200:
			queueTraces()
		case 193:
			if releaseBusy {
				stopReleaseCheck()
			} else {
				startReleaseCheck(true)
			}
		case 194:
			showReleaseInfo()
		case 195:
			toggleReleaseChecks()
		case 150:
			w.goBack()
		case 151:
			openFront(pageSettings)
		case 152:
			cancelHostRetry()
			stopFiles()
			stopDesktop()
			if w.tx != nil {
				w.tx()
			}
			w.hostPaused = w.hostProfile != nil
			syncBootStatus(nil)
			w.updateHostUI()
			logLine("Все подключения остановлены на этом ПК.")
		case 145:
			assignOwner()
		case 146:
			toggleHome()
		case 147:
			removeOwner()
		case 148, 149:
			var path string
			var err error
			if wp&0xffff == 148 {
				path, err = os.Executable()
				if err == nil {
					path, err = localC(path)
				}
				if err == nil && !yesNo("Запускать эту копию LocalLink после входа в Windows?\n\n"+path) {
					return 0
				}
			}
			if err == nil {
				err = setStartup(path)
			}
			if err != nil {
				logLine(err.Error())
			}
			refreshStartup()
			w.updateHostUI()
		case 118, 142, 143, 144:
			page := map[uintptr]winPage{118: pageAccess, 142: pageAudio, 143: pageVideo, 144: pageDiagnostics}[wp&0xffff]
			w.navigate(page)
		case 138:
			w.navigate(pagePair)
		case 139:
			w.hostEnded = false
			if w.hostProfile == nil {
				return wndProc(hwnd, wmCommand, 111, 0)
			}
			if !w.hostPaused && (w.desktopStop != nil || w.hostRetryPending) {
				w.hostPaused = true
				cancelHostRetry()
				// Keep the listener available to finish the active streams
				// cleanly and reject access until the host resumes.
				stopDesktopSharing()
				logLine("Рабочий стол остановлен. Приём файлов и сохранённые права доступны.")
			} else {
				w.hostPaused = false
				syncBootStatus(w.hostProfile)
				configureTrusted(w.hostProfile, 0)
			}
			w.updateHostUI()
		case 141:
			if w.receiver != nil && w.hostProfile != nil {
				w.pairingOpen = !w.pairingOpen
				w.receiver.SetPairingOpen(w.pairingOpen)
				if !w.pairingOpen {
					w.incoming = transfer.PairRequest{}
					set(w.incomingLabel, "Нет входящих запросов")
				}
				w.updateHostUI()
				return 0
			}
			return wndProc(hwnd, wmCommand, 101, 0)
		case 119:
			if (wp>>16)&0xffff == 1 { // CBN_SELCHANGE
				updateDeviceFields()
				updateRightChecks(savedRights(selectedDevice()))
				w.updateHostUI()
			}
		case 178:
			idx, _, _ := sendMessage.Call(w.micOutputs, 0x147, 0, 0)
			if idx >= uintptr(len(w.loopbacks)) || w.loadingLoopback {
				return 0
			}
			if err := setMicrophoneCable(w.loopbacks[idx].id); err != nil {
				logLine(err.Error())
			} else {
				logLine("Настройка аудиокабеля сохранена.")
			}
		case 180, 181:
			device, ok := selectedDeviceDetails()
			if !ok {
				return 0
			}
			ip := ""
			if wp&0xffff == 181 {
				ip = strings.TrimSpace(get(w.manualIP))
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				defer cancel()
				found, err := w.dev.Locate(ctx, device.Host, device.Pin, ip, false)
				ui(func() {
					if err != nil {
						logLine(err.Error())
						return
					}
					refreshDeviceList()
					logLine("Сертификат подтверждён · " + found)
				})
			}()
		case 182:
			w.navigate(pageLimits)
		case 183:
			refreshRecords()
		case 184:
			if d, ok := selectedDeviceDetails(); ok {
				checked, _, _ := sendMessage.Call(w.sendAllowed, 0x00F0, 0, 0)
				if err := w.dev.SetSendFiles(d.Host, d.Pin, checked == 1); err != nil {
					logLine(err.Error())
				}
				refreshDeviceList()
			}
		case 185:
			if d, ok := selectedDeviceDetails(); ok && w.tx == nil {
				if w.restoredPin != "" && w.restoredPin != d.Pin {
					logLine("Сначала очисти очередь другого устройства.")
					return 0
				}
				paths := w.dev.PendingPaths(d.Pin)
				if len(paths) == 0 {
					logLine("Нет незавершённых отправок этой паре.")
					return 0
				}
				w.selected = paths
				w.restoredPin = d.Pin
				updateQueue()
				w.navigate(pageFiles)
				logLine("Очередь восстановлена. Проверь файлы и нажми «Отправить».")
			}
		case 133, 134:
			device, ok := selectedDeviceDetails()
			if !ok {
				logLine("Сначала выбери сохранённую пару.")
				return 0
			}
			if wp&0xffff == 133 {
				if err := w.dev.SetDeviceAlias(device.Host, device.Pin, get(w.deviceAlias)); err != nil {
					logLine(err.Error())
					return 0
				}
			} else {
				tx, e1 := strconv.ParseInt(strings.TrimSpace(get(w.sendRate)), 10, 64)
				rx, e2 := strconv.ParseInt(strings.TrimSpace(get(w.receiveRate)), 10, 64)
				q, e3 := strconv.ParseInt(strings.TrimSpace(get(w.quota)), 10, 64)
				if e1 != nil || e2 != nil || e3 != nil || q < 0 || q > 1048576 || tx < 0 || rx < 0 || tx > transfer.MaxRateKiB || rx > transfer.MaxRateKiB {
					logLine("Введи целый лимит от 0 до 1048576 КиБ/с.")
					return 0
				}
				if err := w.dev.SetFileQuota(device.Host, device.Pin, q); err != nil {
					logLine(err.Error())
					return 0
				}
				if err := w.dev.SetFileSettings(device.Host, device.Pin, transfer.FileSettings{SendKiB: tx, ReceiveKiB: rx}); err != nil {
					logLine(err.Error())
					return 0
				}
			}
			refreshDeviceList()
			logLine("Настройки устройства сохранены.")
		case 188:
			beginDisplayWizard()
		case 191:
			if os.Getenv("LOCALLINK_SETUP_VDD") == "1" {
				_ = os.Unsetenv("LOCALLINK_SETUP_VDD")
				runDisplayWizard(true)
			}
		case 192:
			if os.Getenv("LOCALLINK_SETUP_BOOT") == "1" {
				_ = os.Unsetenv("LOCALLINK_SETUP_BOOT")
				syncBootStatus(w.preferences)
			}
		case 189:
			if !displayWizardBusy {
				displayWizardBusy = true
				err := restoreApproved165()
				if err == nil {
					logLine("Прежний режим VDD восстановлен.")
				}
				displayResult(err)
			}
		case 187:
			if displayWizardBusy {
				return 0
			}
			if err := approveInstalledVirtual(); err != nil {
				logLine(err.Error())
			}
		case 137:
			// A local UI shortcut to Settings. The operator selects the display there.
			uri, _ := syscall.UTF16PtrFromString("ms-settings:display")
			result, _, _ := shell32.NewProc("ShellExecuteW").Call(hwnd, 0, uintptr(unsafe.Pointer(uri)), 0, 0, 1)
			runtime.KeepAlive(uri)
			if result <= 32 {
				logLine("Открой «Параметры → Система → Дисплей» в Windows.")
			}
		case 135:
			refreshLoopback()
		case 136:
			index, _, _ := sendMessage.Call(w.audioOutputs, 0x147, 0, 0)
			if w.loadingLoopback || index >= uintptr(len(w.loopbacks)) || w.dev == nil {
				logLine("Выбери доступный выход Windows.")
				return 0
			}
			if w.loopbacks[index].id != "" && w.loopbacks[index].id == microphoneCable() {
				logLine("Для микрофона выбери отдельный выход.")
				return 0
			}
			if err := w.dev.SetLocalAudioOutput(w.loopbacks[index].id); err != nil {
				logLine(err.Error())
			} else {
				logLine("Выход WASAPI сохранён. Применится при следующем включении звука.")
			}
		case 170, 171, 172, 173, 174, 175, 176:
			rights := checkedRights()
			if rights&transfer.AccessScreen == 0 {
				rights &^= transfer.AccessControls | transfer.AccessMicrophone
			}
			updateRightChecks(rights)
		case 131:
			if w.dev != nil {
				editDeviceAccess(checkedRights())
			}
		case 125, 126, 132, 160, 161, 162:
			if w.preferences == nil {
				return 0
			}
			p := *w.preferences
			switch wp & 0xffff {
			case 125:
				p.Encoder = "gpu"
			case 126:
				p.Encoder = "cpu"
			case 132:
				index, err := strconv.Atoi(strings.TrimSpace(get(w.outputIndex)))
				if err != nil || index < 0 || index > transfer.MaxDXGIOutput {
					logLine("Введи целый индекс DXGI от 0 до 31.")
					return 0
				}
				if state, _ := sessionFacts(); state != "interactive" {
					logLine("Для выбора выхода DXGI открой рабочий стол локальной сессии Windows.")
					return 0
				}
				routes, err := activeDisplayRoutes()
				if err != nil {
					logLine("Не удалось прочитать топологию Windows: " + err.Error())
					return 0
				}
				if _, err = resolveConfiguredOutput(index, routes); err != nil {
					logLine(err.Error())
					return 0
				}
				p.DXGIOutput = uint32(index)
			case 160:
				p.Display = displayConfigured
			case 161, 162:
				if _, err := readVirtualApproval(); err != nil {
					logLine(err.Error())
					return 0
				}
				p.Display = displayVirtual
				if wp&0xffff == 162 {
					p.Display = displayAuto
				}
			}
			if e := w.storePreferences(&p); e != nil {
				logLine(e.Error())
				return 0
			}
			softwareVideo.Store(p.Encoder == "cpu")
			dxgiOutput.Store(p.DXGIOutput)
			setDisplayPolicy(p.Display)
			set(w.displayPolicyLabel, displayPolicyText(p.Display))
			if w.hostProfile != nil {
				w.hostProfile.Encoder = p.Encoder
				w.hostProfile.DXGIOutput = p.DXGIOutput
				w.hostProfile.Display = p.Display
			}
			if wp&0xffff == 132 {
				logLine(fmt.Sprintf("Выход DXGI %d на адаптере захвата сохранён. Применится со следующего просмотра.", p.DXGIOutput))
			} else if wp&0xffff < 160 {
				logLine("Режим " + p.Encoder + " сохранён. Применится со следующего просмотра. Для CPU выбери 1080p60 на Mac.")
			} else {
				logLine(displayPolicyText(p.Display) + ". Применится со следующего просмотра.")
			}
		case 124:
			if w.dev != nil {
				editDeviceAccess(0)
			}
		case 113:
			openFront(pageFiles)
		case 114:
			openFront(pageHost)
		case 101:
			if w.hostProfile != nil {
				logLine("Приёмом управляет постоянный профиль. Права в разделе «Доступ».")
				return 0
			}
			if w.rx != nil {
				stopFiles()
				return 0
			}
			if w.dev == nil {
				logLine("Не удалось открыть хранилище LocalLink.")
				return 0
			}
			ip, dir := strings.TrimSpace(get(w.ip)), strings.TrimSpace(get(w.folder))
			device, paired := selectedDeviceDetails()
			peer := device.Host
			var grants []transfer.DeviceAccess
			if w.page != pagePair {
				grant, err := w.dev.Grant(peer, transfer.AccessFiles)
				if !paired || err != nil || grant.Pin != device.Pin {
					logLine("Выбери актуальную подтверждённую пару для приёма.")
					refreshDeviceList()
					return 0
				}
				grants = append(grants, grant)
			}
			dir, pathErr := localC(dir)
			if pathErr == nil {
				pathErr = os.MkdirAll(dir, 0700)
			}
			if pathErr != nil {
				logLine("Папка приёма: " + pathErr.Error())
				return 0
			}
			policy, e := transfer.NewAccessPolicy(grants)
			if e != nil {
				logLine(e.Error())
				return 0
			}
			ctx, cancel := context.WithCancel(context.Background())
			var receiver *transfer.PairReceiver
			receiver = w.dev.Receiver(func(q transfer.PairRequest) {
				ui(func() {
					if w.receiver != receiver || !w.pairingOpen {
						return
					}
					w.incoming = q
					set(w.incomingLabel, "Запрос от "+q.Endpoint+" · "+q.Comparison)
				})
			})
			receiver.UseManualAccessPolicy(policy)
			receiver.SetPairingOpen(w.page == pagePair)
			receiver.DescribeHost(displayFacts)
			receiver.ConfigureFiles(w.video.ViewingDevice, false, showFileProgress)
			receiver.LimitHostFiles()
			done, e := receiver.ListenFiles(ctx, net.JoinHostPort(ip, strconv.Itoa(transfer.Port)), dir, func(line string) { ui(func() { logLine(line) }) })
			if e != nil {
				cancel()
				logLine(e.Error())
				return 0
			}
			receiver.ServeDiscovery(ctx, func(line string) { ui(func() { logLine(line) }) })
			w.rx = cancel
			w.pairingOpen = w.page == pagePair
			w.receiver = receiver
			filesListener.Store(receiver)
			w.updateHostUI()
			if len(grants) == 0 {
				logLine("Сопряжение открыто. Для приёма файлов выбери доверенное устройство в разделе «Файлы».")
			} else {
				w.manualFilePeer = peer + " · " + device.Pin[:min(12, len(device.Pin))]
				logLine("Приём открыт на " + ip + " для " + peer + " до закрытия.")
			}
			w.updateHostUI()
			go func() {
				e := <-done
				ui(func() {
					if w.receiver == receiver {
						stopFiles()
					}
					if e != nil {
						logLine(e.Error())
					}
				})
			}()
		case 102:
			if w.incoming.ID == "" || w.receiver == nil {
				logLine("Нет нового запроса на сопряжение.")
				return 0
			}
			q := w.incoming
			receiver := w.receiver
			ok := yesNo("Устройство: " + q.Endpoint + "\nМетка: " + q.Comparison + "\nМетка совпадает на втором экране?")
			if ok {
				if e := receiver.Approve(q.ID); e != nil {
					logLine(e.Error())
				} else {
					if w.hostProfile != nil {
						logLine("Устройство сохранено. Постоянные права задаются в настройках доступа.")
					} else {
						logLine("Устройство сохранено. Для приёма файлов выбери пару в разделе «Файлы».")
					}
					refreshDeviceList()
				}
			} else {
				receiver.Reject(q.ID)
			}
			if w.incoming.ID == q.ID {
				w.incoming = transfer.PairRequest{}
				set(w.incomingLabel, "Нет входящих запросов")
			}
		case 109:
			if w.pairing || w.dev == nil {
				return 0
			}
			ip := get(w.peer)
			w.pairing = true
			set(w.pairBtn, "Сопрягаю…")
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 85*time.Second)
				defer cancel()
				pending, e := w.dev.Pair(ctx, ip)
				if e == nil && !pending.Already() {
					answer := make(chan bool, 1)
					ui(func() {
						answer <- yesNo("Метка: " + pending.Comparison + "\nМетка совпадает на втором экране?")
					})
					select {
					case ok := <-answer:
						if ok {
							e = pending.Confirm(ctx)
						} else {
							e = fmt.Errorf("сопряжение отменено")
						}
					case <-ctx.Done():
						e = ctx.Err()
					}
				}
				ui(func() {
					w.pairing = false
					set(w.pairBtn, "Сопрячь…")
					if e != nil {
						logLine(e.Error())
					} else {
						logLine("Пара сохранена. Выбери устройство для работы.")
						refreshDeviceList()
					}
				})
			}()
		case 111:
			if w.dev == nil {
				return 0
			}
			if w.hostProfile != nil {
				logLine("Постоянные права меняются в настройках доступа.")
				return 0
			}
			if w.videoOn {
				if w.audioOn {
					stopVideo()
				} else {
					stopDesktop()
				}
				logLine("Показ экрана и управление закрыты.")
				return 0
			}
			if _, e := captureBinary(); e != nil {
				logLine(e.Error())
				return 0
			}
			device, paired := selectedDeviceDetails()
			if !paired {
				logLine("Укажи адрес сохранённой пары Mac.")
				return 0
			}
			if e := ensureDesktop(); e != nil {
				logLine("Рабочий стол: " + e.Error())
				return 0
			}
			w.video.EnableCertificate(device.Pin)
			w.videoOn = true
			w.manualScreenPeer = device.Pin
			w.manualScreenHost = device.Host
			w.updateHostUI()
			logLine("Экран разрешён для " + device.Host + ".")
		case 117:
			if w.preferences != nil && !w.preferences.Active() {
				if len(w.preferences.Devices) == 0 {
					logLine("Выбери права и нажми «Сохранить права» или включи режим владельца.")
					return 0
				}
				if !yesNo("Включить постоянный доступ для всех сохранённых разрешений?") {
					return 0
				}
				p := *w.preferences
				enabled := true
				p.Standing = &enabled
				if err := w.storePreferences(&p); err != nil {
					logLine(err.Error())
					return 0
				}
				w.applyAccess(&p)
				refreshDeviceList()
				return 0
			}
			if w.preferences == nil || !yesNo("Выключить все постоянные подключения? Пары и настройки устройств сохранятся.") {
				return 0
			}
			p := *w.preferences
			disabled := false
			p.Standing, p.Home = &disabled, false
			if err := w.storePreferences(&p); err != nil {
				logLine(err.Error())
				return 0
			}
			w.applyAccess(&p)
			refreshDeviceList()
			logLine("Постоянные подключения выключены.")
		case 116:
			if host := selectedDevice(); w.hostProfile != nil && host != "" {
				logLine("Сохранённые права " + host + " · " + rightsLabel(savedRights(host)))
			}
			refreshReadiness()
			go func() {
				report := hostReadiness()
				ui(func() {
					for _, line := range report {
						logLine(line)
					}
				})
			}()
		case 115:
			if w.dev == nil {
				return 0
			}
			if w.hostProfile != nil {
				logLine("Постоянные права меняются в настройках доступа.")
				return 0
			}
			if w.audioOn {
				if w.videoOn {
					w.audio.Stop()
					w.audioOn = false
					set(w.audioBtn, "Разрешить звук")
				} else {
					stopDesktop()
				}
				logLine("Звук Windows выключен.")
				return 0
			}
			if _, e := audioHelper(); e != nil {
				logLine(e.Error())
				return 0
			}
			device, paired := selectedDeviceDetails()
			if !paired {
				logLine("Укажи адрес сохранённой пары Mac.")
				return 0
			}
			if e := ensureDesktop(); e != nil {
				logLine("Звук: " + e.Error())
				return 0
			}
			w.audio.EnableCertificate(device.Pin)
			w.audioOn = true
			set(w.audioBtn, "Остановить звук")
			logLine("Звук разрешён только подтверждённому Mac.")
		case 112:
			if w.dev == nil {
				return 0
			}
			if w.hostProfile != nil {
				if w.inputOn {
					w.inputPaused = true
					stopInput()
					logLine("Ввод остановлен для всех подключений. Сохранённые права действуют после возобновления.")
				} else if w.videoOn && !w.hostPaused && w.desktopStop != nil {
					w.inputPaused = false
					w.control.EnableManaged()
					w.inputOn = true
					set(w.inputBtn, "Стоп ввода")
					logLine("Ввод возобновлён для устройств с сохранённым правом ввода.")
				}
				return 0
			}
			if w.inputOn {
				stopInput()
				logLine("Управление выключено.")
				return 0
			}
			device, paired := selectedDeviceDetails()
			if !paired || w.manualScreenPeer != device.Pin {
				logLine("Сначала открой показ экрана для этого сопряжённого Mac.")
				return 0
			}
			if e := ensureDesktop(); e != nil {
				logLine("Управление: " + e.Error())
				return 0
			}
			w.control.EnableCertificate(device.Pin)
			w.inputOn = true
			set(w.inputBtn, "Стоп ввода")
			logLine("Управление разрешено для " + device.Host + " при открытом просмотре. Для отзыва нажми «Стоп ввода».")
		case 110:
			if w.dev == nil {
				return 0
			}
			device, ok := selectedDeviceDetails()
			if !ok {
				return 0
			}
			if !yesNo("Удалить пару " + device.Host + ", отозвать её права и роль владельца?") {
				return 0
			}
			if w.preferences != nil {
				p := *w.preferences
				p.RemoveDevice(device.Pin)
				if err := w.storePreferences(&p); err != nil {
					logLine(err.Error())
					return 0
				}
				w.applyAccess(&p)
			}
			if w.tx != nil {
				w.tx()
			}
			if w.hostProfile == nil {
				stopFiles()
				stopDesktop()
			}
			if err := w.dev.ForgetDevice(device.Host, device.Pin); err != nil {
				logLine(err.Error())
			} else {
				logLine("Пара удалена. Для нового сертификата сравни новую метку.")
			}
			refreshDeviceList()
		case 103:
			if p := chooseFile(); p != "" {
				if err := transfer.CheckLocalPath(p); err != nil {
					logLine(err.Error())
					return 0
				}
				w.selected = append(w.selected, p)
				updateQueue()
			}
		case 107:
			if p := chooseFolder(); p != "" {
				if err := transfer.CheckLocalPath(p); err != nil {
					logLine(err.Error())
					return 0
				}
				w.selected = append(w.selected, p)
				updateQueue()
			}
		case 108:
			if w.tx != nil {
				logLine("Останови отправку перед очисткой очереди.")
				return 0
			}
			if w.restoredPin != "" && w.dev != nil {
				_ = w.dev.SavePending(w.restoredPin, nil)
			} else if d, ok := selectedDeviceDetails(); ok {
				_ = w.dev.SavePending(d.Pin, nil)
			}
			w.restoredPin = ""
			w.selected = nil
			updateQueue()
		case 105:
			if folder := chooseFolder(); folder != "" && w.preferences != nil {
				p := *w.preferences
				p.Folder = folder
				if err := w.storePreferences(&p); err != nil {
					logLine(err.Error())
					return 0
				}
				set(w.folder, folder)
				if w.hostProfile != nil {
					stopFiles()
					w.hostProfile = &p
					if !w.hostPaused {
						configureTrusted(&p, 0)
					}
				} else if w.rx != nil {
					stopFiles()
				}
				w.updateHostUI()
			}
		case 104:
			if w.dev == nil {
				return 0
			}
			if w.tx != nil {
				w.tx()
				return 0
			}
			if len(w.selected) == 0 {
				logLine("Выбери файл или папку.")
				return 0
			}
			device, paired := selectedDeviceDetails()
			if !paired {
				return 0
			}
			if w.restoredPin != "" && w.restoredPin != device.Pin {
				logLine("Очередь относится к другому устройству. Выбери его или очисти очередь.")
				return 0
			}
			w.restoredPin = device.Pin
			paths := append([]string(nil), w.selected...)
			ctx, cancel := context.WithCancel(context.Background())
			ctx = transfer.WithExpectedPeer(ctx, device.Pin)
			w.tx = cancel
			if err := w.dev.SavePending(device.Pin, paths); err != nil {
				logLine(err.Error())
			}
			set(w.sendBtn, "Отменить")
			go func() {
				defer cancel()
				e := w.dev.SendFiles(ctx, device.Host, paths, func(line string) { ui(func() { logLine(line) }) }, w.video.ViewingDevice, showFileProgress)
				ui(func() {
					if e == nil {
						_ = w.dev.SavePending(device.Pin, nil)
						if reflect.DeepEqual(w.selected, paths) {
							w.restoredPin = ""
							w.selected = nil
							updateQueue()
						}
					}
					if e != nil {
						logLine("Ошибка: " + e.Error())
					}
					w.tx = nil
					shell.latest = transfer.FileProgress{}
					if w.page == pageFiles {
						loadHistory()
					}
					set(w.sendBtn, "Отправить")
				})
			}()
		case 106:
			if w.dev == nil {
				return 0
			}
			device, paired := selectedDeviceDetails()
			if !paired {
				return 0
			}
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				defer cancel()
				ctx = transfer.WithExpectedPeer(ctx, device.Pin)
				line, e := w.dev.Check(ctx, device.Host)
				if e != nil {
					line = "Ошибка теста: " + e.Error()
				}
				ui(func() { logLine(line) })
			}()
		}
		return 0
	case wmDrop:
		openFront(pageFiles)
		defer shell32.NewProc("DragFinish").Call(wp)
		queueDrop(wp)
		return 0
	case wmDispatch:
		for {
			select {
			case f := <-w.ui:
				f()
			default:
				return 0
			}
		}
	case 0x0312:
		if wp == 112 {
			if w.hostProfile != nil {
				w.inputPaused = true
			}
			stopInput()
			logLine("Управление остановлено сочетанием Ctrl+Alt+F12.")
			return 0
		}
	case wmTimer:
		if shell.ready && !shell.advanced {
			redrawFront()
		}
		if traceButton != 0 && !transfer.TraceArmed() {
			setChanged(traceButton, "Разрешить запись")
		}
		if w.hostProfile != nil && !w.hostPaused && !w.hostRetryPending && time.Since(w.lastNetworkCheck) > 5*time.Second {
			w.lastNetworkCheck = time.Now()
			if ip := hostBind(w.hostProfile); ip != "" && ip != get(w.ip) {
				stopDesktop()
				stopFiles()
				configureTrusted(w.hostProfile, 0)
			}
		}
		w.updateHostUI()
		return 0
	case wmIdleUpdate:
		if w.tx != nil || !transfer.ReserveHostUpdate(w.receiver, w.video) {
			return 0
		}
		user32.NewProc("DestroyWindow").Call(hwnd)
		return 1
	case wmDestroy:
		closeTray()
		endDrop()
		stopReleaseCheck()
		w.closeTheme()
		cancelHostRetry()
		stopInput()
		user32.NewProc("UnregisterHotKey").Call(hwnd, 112)
		stopDesktop()
		if w.rx != nil {
			w.rx()
		}
		if w.tx != nil {
			w.tx()
		}
		user32.NewProc("PostQuitMessage").Call(0)
		return 0
	}
	ret, _, _ := user32.NewProc("DefWindowProcW").Call(hwnd, uintptr(msg), wp, lp)
	return ret
}

func sameHostNetwork(a, b *hostPreferences) bool {
	return a.Peer == b.Peer && a.Folder == b.Folder && reflect.DeepEqual(a.HostAccess, b.HostAccess)
}
func cancelHostRetry() {
	w.hostGeneration++
	if w.hostRetry != nil {
		w.hostRetry.Stop()
	}
	w.hostRetry = nil
	w.hostRetryPending = false
}

func retryLostHost() {
	if w.hostProfile != nil && !w.hostPaused && !w.hostRetryPending {
		configureTrusted(w.hostProfile, 0)
	}
}

func configureTrusted(p *hostPreferences, attempt int) {
	if attempt == 0 {
		cancelHostRetry()
	}
	w.hostRetryPending = false
	saved, e := loadPreferences()
	if w.hostPaused || e != nil || saved == nil || !saved.Active() || !sameHostNetwork(saved, p) {
		return
	}
	if e := startTrusted(saved); e != nil {
		if attempt == 0 || attempt == 5 {
			logLine("Службы недоступны: " + e.Error() + " LocalLink повторит попытку.")
		}
		generation := w.hostGeneration
		w.hostRetryPending = true
		w.hostRetry = time.AfterFunc(time.Duration(1<<min(attempt, 5))*time.Second, func() {
			ui(func() {
				if generation == w.hostGeneration {
					configureTrusted(p, min(attempt+1, 6))
				}
			})
		})
	} else {
		signalSetupReady()
	}
	w.updateHostUI()
}
func createHostWindow(className, caption string) error {
	name, _ := syscall.UTF16PtrFromString(className)
	title, _ := syscall.UTF16PtrFromString(caption)
	cursor, _, _ := user32.NewProc("LoadCursorW").Call(0, 32512)
	cls := classEx{cb: syscall.NewCallback(wndProc), instance: w.instance, cursor: cursor, name: uintptr(unsafe.Pointer(name))}
	cls.size = uint32(unsafe.Sizeof(cls))
	a, _, err := user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&cls)))
	if a == 0 {
		return err
	}
	useDefault := uintptr(0x80000000)
	w.hwnd, _, err = createWindow.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(title)), hostWindowStyle, useDefault, useDefault, 752, 624, 0, 0, w.instance, 0)
	runtime.KeepAlive(name)
	runtime.KeepAlive(title)
	if w.hwnd == 0 {
		return err
	}
	return nil
}

func startWindow() {
	runtime.LockOSThread()
	slot := takeWindowSlot()
	if slot == 0 {
		return
	}
	defer kernel32.NewProc("CloseHandle").Call(slot)
	enablePerMonitorDPI()
	ole := syscall.NewLazyDLL("ole32.dll")
	ole.NewProc("OleInitialize").Call(0)
	defer ole.NewProc("OleUninitialize").Call()
	w.ui = make(chan func(), 128)
	w.instance, _, _ = kernel32.NewProc("GetModuleHandleW").Call(0)
	if err := createHostWindow("LocalLinkV1Window", "LocalLink "+transfer.Version); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	if w.hwnd == 0 {
		return
	}
	localIP := ""
	if ips := transfer.LocalIPs(); len(ips) > 0 {
		localIP = ips[0]
	}
	sizeHostWindow(w.hwnd)
	w.render(localIP)
	if hot, _, _ := user32.NewProc("RegisterHotKey").Call(w.hwnd, 112, 0x4003, 0x7B); hot == 0 {
		logLine("Ctrl+Alt+F12 недоступно; для остановки используй «Стоп ввода».")
	}
	var err error
	if exe, e := os.Executable(); e != nil || transfer.CheckLocalPath(exe) != nil {
		showSetup("Распакуй LocalLink целиком в обычную папку на C:.")
		return
	}
	w.dev, err = transfer.DeviceForUser()
	if err != nil {
		logLine("Хранилище: " + err.Error())
	}
	w.video = transfer.NewModeScreenShare(func(ctx context.Context, mode transfer.VideoMode, dst io.Writer) error {
		return captureDesktop(ctx, mode, dst, func(line string) { ui(func() { logLine(line) }) })
	}, func(line string) { ui(func() { logLine(line) }) })
	w.video.CaptureProfiles(func(ctx context.Context, profile transfer.VideoProfile, dst io.Writer) error {
		return captureVideoProfile(ctx, profile, dst, func(line string) { ui(func() { logLine(line) }) })
	})
	w.control = transfer.NewControl(deliverInput)
	w.video.OnEnd(w.control.Release)
	w.audio = transfer.NewAudioShare(captureAudio, func(line string) { ui(func() { logLine(line) }) })

	if p, err := loadPreferences(); err != nil {
		logLine(err.Error())
	} else if p != nil {
		w.preferences = p
	} else {
		w.preferences = defaultHostPreferences()
	}
	refreshStartup()
	if p := w.preferences; p != nil {
		set(w.folder, p.Folder)
		softwareVideo.Store(p.Encoder == "cpu")
		dxgiOutput.Store(p.DXGIOutput)
		setDisplayPolicy(p.Display)
	}
	refreshDeviceList()
	initTray()
	openFront(pageHost)
	user32.NewProc("ShowWindow").Call(w.hwnd, 5)
	if os.Getenv("LOCALLINK_SETUP_WINDOW_ONLY") == "1" {
		_ = os.Unsetenv("LOCALLINK_SETUP_WINDOW_ONLY")
		signalSetupState("window")
	}
	user32.NewProc("SetTimer").Call(w.hwnd, 1, 500, 0)
	syncBootStatus(w.preferences)
	if w.dev != nil && w.preferences != nil && w.preferences.Active() {
		configureTrusted(w.preferences, 0)
	}
	refreshReadiness()
	schedulePreferredPrimary()

	initReleaseChecks()
	var m message
	for {
		ret, _, _ := user32.NewProc("GetMessageW").Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		if handled, _, _ := user32.NewProc("IsDialogMessageW").Call(w.hwnd, uintptr(unsafe.Pointer(&m))); handled != 0 {
			continue
		}
		user32.NewProc("TranslateMessage").Call(uintptr(unsafe.Pointer(&m)))
		user32.NewProc("DispatchMessageW").Call(uintptr(unsafe.Pointer(&m)))
	}
}

func refreshRecords() {
	d, ok := selectedDeviceDetails()
	if !ok || w.dev == nil {
		set(w.historyText, "Сначала выбери устройство.")
		return
	}
	records, e := w.dev.FileHistory(d.Pin)
	if e != nil {
		set(w.historyText, e.Error())
		return
	}
	var lines []string
	for i := 0; i < len(records) && len(lines) < 40; i++ {
		r := records[i]
		direction := "Получено"
		if r.Direction == "send" {
			direction = "Отправлено"
		}
		lines = append(lines, fmt.Sprintf("%s · %s · %d Б · %s\r\nSHA-256 %s", time.Unix(r.At, 0).Format("02.01 15:04"), direction, r.Size, r.Name, r.Hash))
	}
	if len(lines) == 0 {
		lines = append(lines, "Нет завершённых передач для этой пары.")
	}
	set(w.historyText, strings.Join(lines, "\r\n"))
}
func showFileProgress(p transfer.FileProgress) {
	ui(func() {
		shell.latest = p
		set(w.progress, fmt.Sprintf("%.1f / %.1f МиБ · %.1f МиБ/с", float64(p.Bytes)/(1<<20), float64(p.Total)/(1<<20), float64(p.BytesPerSecond)/(1<<20)))
	})
}

func queueDrop(wp uintptr) {
	q := shell32.NewProc("DragQueryFileW")
	count, _, _ := q.Call(wp, 0xffffffff, 0, 0)
	for i := uintptr(0); i < count; i++ {
		n, _, _ := q.Call(wp, i, 0, 0)
		b := make([]uint16, n+1)
		q.Call(wp, i, uintptr(unsafe.Pointer(&b[0])), n+1)
		path := syscall.UTF16ToString(b)
		if e := transfer.CheckLocalPath(path); e != nil {
			logLine(e.Error())
			continue
		}
		w.selected = append(w.selected, path)
	}
	updateQueue()
}
