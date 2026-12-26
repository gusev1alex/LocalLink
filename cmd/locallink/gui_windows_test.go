package main

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"locallink/internal/transfer"
)

func TestNativeHostFixture(t *testing.T) {
	if os.Getenv("LOCALLINK_NATIVE_FIXTURE") != "1" {
		t.Skip("requires a local Windows session; uses fake data and opens no listeners")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	w = windowState{}
	w.instance, _, _ = kernel32.NewProc("GetModuleHandleW").Call(0)
	if err := createHostWindow("LocalLinkNativeFixture", "LocalLink fixture"); err != nil {
		t.Fatal(err)
	}
	defer user32.NewProc("DestroyWindow").Call(w.hwnd)
	sizeHostWindow(w.hwnd)
	w.render("192.0.2.31")
	set(w.folder, `C:\Fixture\Incoming`)
	w.readiness = "Сессия открыта · активных дисплеев 1"
	w.startupStatus = "Автозапуск выключен."
	w.deviceEntries = []transfer.DeviceSettings{
		{Host: "192.0.2.30", Alias: "Demo Mac", Hint: "synthetic", Pin: strings.Repeat("a", 64)},
	}
	addComboItem(w.devicesCombo, "Выбери сохранённую пару")
	addComboItem(w.devicesCombo, "Demo Mac")
	sendMessage.Call(w.devicesCombo, 0x14e, 0, 0)
	if _, paired := selectedDeviceDetails(); paired {
		t.Fatal("initial dropdown selected the owner candidate")
	}
	sendMessage.Call(w.devicesCombo, 0x14e, 1, 0)

	var client winRect
	user32.NewProc("GetClientRect").Call(w.hwnd, uintptr(unsafe.Pointer(&client)))
	if int(client.right) < w.dp(clientWidth)-1 || int(client.bottom) < w.dp(clientHeight)-1 {
		t.Fatalf("minimum native client is too small: %+v", client)
	}
	for _, probe := range []struct {
		page  winPage
		first uintptr
		title string
	}{
		{pageHost, w.hostAction, "Открыть доступ к экрану"},
		{pageFiles, w.fileChoose, "Добавить файл…"},
		{pageLimits, w.sendRate, "0"},
		{pagePair, w.pairBtn, "Сопрячь…"},
		{pageAccess, w.devicesCombo, ""},
		{pageAudio, w.audioOutputs, ""},
		{pageVideo, w.outputIndex, "0"},
		{pageDiagnostics, w.status, ""},
		{pageSettings, w.startupButton, "Включить автозапуск"},
	} {
		w.showPage(probe.page, false)
		if probe.title != "" && get(probe.first) != probe.title {
			t.Errorf("page %d: native name %q", probe.page, get(probe.first))
		}
		style, _, _ := user32.NewProc("GetWindowLongW").Call(probe.first, ^uintptr(15))
		if style&tab == 0 || style&0x10000000 == 0 {
			t.Errorf("page %d: primary control is hidden or outside the tab order", probe.page)
		}
		for _, c := range w.theme.controls {
			var bounds winRect
			user32.NewProc("GetWindowRect").Call(c.handle, uintptr(unsafe.Pointer(&bounds)))
			user32.NewProc("MapWindowPoints").Call(0, w.hwnd, uintptr(unsafe.Pointer(&bounds)), 2)
			if bounds.right > client.right || bounds.top < 0 || bounds.left < 0 || bounds.bottom > client.bottom {
				t.Errorf("control %q outside compact client: %+v", get(c.handle), bounds)
			}
		}
	}
	w.showPage(pageHost, false)
	w.navigate(pageFiles)
	w.navigate(pagePair)
	w.goBack()
	if w.page != pageFiles {
		t.Fatalf("Back from devices returned to %d", w.page)
	}
	w.goBack()
	if w.page != pageHost || len(w.history) != 0 {
		t.Fatal("Back did not restore Home")
	}
	if !strings.Contains(get(w.receivingLabel), `C:\Fixture\Incoming`) || !strings.Contains(get(w.readinessLabel), "Ручной режим") {
		t.Fatal("Home did not show offline readiness and receive folder")
	}

	// Draw only this synthetic client into memory. No desktop capture is used.
	dc, _, _ := gdi32.NewProc("CreateCompatibleDC").Call(0)
	if dc == 0 {
		t.Fatal("GDI memory surface unavailable")
	}
	defer gdi32.NewProc("DeleteDC").Call(dc)
	info := struct {
		size          uint32
		width, height int32
		planes, bits  uint16
		rest          [6]uint32
	}{size: 40, width: client.right, height: client.bottom, planes: 1, bits: 32}
	var pixels uintptr
	bitmap, _, _ := gdi32.NewProc("CreateDIBSection").Call(dc, uintptr(unsafe.Pointer(&info)), 0, uintptr(unsafe.Pointer(&pixels)), 0, 0)
	if bitmap == 0 {
		t.Fatal("GDI fixture bitmap unavailable")
	}
	defer gdi32.NewProc("DeleteObject").Call(bitmap)
	old, _, _ := gdi32.NewProc("SelectObject").Call(dc, bitmap)
	defer gdi32.NewProc("SelectObject").Call(dc, old)
	w.drawShell(w.hwnd, dc)
	rail, _, _ := gdi32.NewProc("GetPixel").Call(dc, uintptr(w.dp(5)), uintptr(w.dp(310)))
	card, _, _ := gdi32.NewProc("GetPixel").Call(dc, uintptr(w.dp(180)), uintptr(w.dp(197)))
	if rail != w.theme.rail || card != w.theme.card {
		t.Fatalf("native drawing rail=%x card=%x", rail, card)
	}
}
