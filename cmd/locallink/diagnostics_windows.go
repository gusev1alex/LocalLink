package main

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"locallink/internal/transfer"
)

// Read-only readiness facts. It does not configure a monitor, enumerate personal
// applications, log in, change power settings, or open a capture stream.
func hostReadiness() []string {
	facts := displayFacts()
	width, _, _ := user32.NewProc("GetSystemMetrics").Call(0)
	height, _, _ := user32.NewProc("GetSystemMetrics").Call(1)
	listenerState := func(listening bool) string {
		if listening {
			return "слушает"
		}
		return "закрыт"
	}
	out := []string{
		fmt.Sprintf("LocalLink %s · файловый порт %s · порт рабочего стола %s.", transfer.Version,
			listenerState(facts.Listeners.Files), listenerState(facts.Listeners.Desktop)),
		fmt.Sprintf("Мониторов по Win32: %d · основной рабочий стол %d×%d · %s · сохранённый физический DXGI %d.", facts.ActiveDisplays, width, height, facts.Encoder, *facts.DXGIOutput),
		displayPolicyText(displayPolicy()),
	}
	if facts.DXGIOutputs != nil {
		for _, output := range *facts.DXGIOutputs {
			out = append(out, fmt.Sprintf("DXGI %d · %d×%d · %s", output.Index, output.Width, output.Height, output.Color))
		}
	}
	switch facts.DisplayState {
	case "none":
		out = append(out, "Нет активных путей дисплея. Для захвата нужен активный дисплей Windows.")
	case "active_other":
		out = append(out, "Windows сообщает об активных путях дисплея без косвенного выхода.")
	case "unknown":
		out = append(out, "Топология дисплеев недоступна в этой сессии.")
	}
	if facts.IndirectDisplays != nil {
		out = append(out, fmt.Sprintf("Косвенные дисплеи (виртуальные или адаптеры): %d; максимум %.2f Гц.", *facts.IndirectDisplays, facts.MaxIndirectHz))
	}
	if facts.SessionState == "interactive" {
		if routes, err := activeDisplayRoutes(); err == nil {
			for _, route := range routes {
				if !route.virtual() || route.adapterHash == "" || route.monitorHash == "" {
					continue
				}
				out = append(out, fmt.Sprintf("Виртуальный выход %s · %.2f Гц · adapter_sha256=%s · monitor_sha256=%s",
					route.source, route.activeHz, route.adapterHash, route.monitorHash))
				if hash, signer, err := driverCatalog(route.adapter); err != nil {
					out = append(out, "Проверка каталога виртуального дисплея · "+err.Error())
				} else {
					out = append(out, fmt.Sprintf("Каталог подтверждён Windows · %s · catalog_sha256=%s", signer, hash))
				}
			}
		}
	}
	session := map[string]string{
		"interactive":          "доступен интерактивный рабочий стол",
		"other_desktop":        "локальная сессия использует другой рабочий стол",
		"desktop_inaccessible": "рабочий стол локальной сессии недоступен, возможна блокировка",
		"console_inactive":     "локальная сессия неактивна",
		"other_session":        "хост запущен вне локальной сессии",
		"no_console":           "Windows не сообщает об активной локальной сессии",
		"session_zero":         "хост запущен в системной сессии 0",
		"unknown":              "состояние неизвестно",
	}
	out = append(out, "Сессия Windows · "+session[facts.SessionState]+".")
	if _, e := captureBinary(); e != nil {
		out = append(out, e.Error())
	}
	helper, e := audioHelper()
	if e != nil {
		return append(out, "Звуковой помощник не найден.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	args, e := audioArguments("--probe")
	if e != nil {
		return append(out, e.Error())
	}
	cmd := exec.CommandContext(ctx, helper, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	b, e := cmd.CombinedOutput()
	line := strings.TrimSpace(string(b))
	if e != nil {
		if line == "" {
			line = e.Error()
		}
		return append(out, "Проверка звука Windows · "+line)
	}
	return append(out, line)
}

func refreshReadiness() {
	go func() {
		facts := displayFacts()
		line := "Войди в Windows и открой локальный рабочий стол."
		if facts.SessionState == "interactive" {
			line = fmt.Sprintf("Сессия открыта · активных дисплеев %d", facts.ActiveDisplays)
			if facts.IndirectDisplays != nil {
				line += fmt.Sprintf(" · косвенных %d", *facts.IndirectDisplays)
			}
		}
		ui(func() {
			w.readiness = line
			w.updateHostUI()
		})
	}()
}
