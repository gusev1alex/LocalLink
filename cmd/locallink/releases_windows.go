package main

import (
	"context"
	"fmt"
	"locallink/internal/transfer"
	"locallink/internal/update"
	"os"
	"path/filepath"
)

const wmIdleUpdate = 0x8000 + 110

// UI thread owns all state below. A stale completion cannot replace a newer check.
var (
	releaseButton, releaseLabel, releaseAuto uintptr
	releaseCancel                            context.CancelFunc
	releaseGeneration                        uint64
	releaseBusy, automatic                   bool
	releaseInfo                              update.Progress
	releaseClient                            *update.Client
)

func initReleaseChecks() {
	c, e := update.New(transfer.Version)
	if e != nil {
		set(releaseLabel, e.Error())
		return
	}
	if _, e = localC(c.Dir); e != nil {
		set(releaseLabel, e.Error())
		return
	}
	releaseClient = c
	_, err := os.Stat(filepath.Join(c.Dir, "disabled"))
	automatic = os.IsNotExist(err)
	setAutoTitle()
	if automatic {
		startReleaseCheck(false)
	} else {
		set(releaseLabel, "Автопроверка отключена")
	}
}
func setAutoTitle() {
	if automatic {
		set(releaseAuto, "Авто: вкл.")
	} else {
		set(releaseAuto, "Авто: выкл.")
	}
}
func toggleReleaseChecks() {
	if releaseClient == nil {
		return
	}
	dir := releaseClient.Dir
	path := filepath.Join(dir, "disabled")
	var e error
	if automatic {
		if e = os.MkdirAll(dir, 0700); e == nil {
			var f *os.File
			f, e = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e == nil {
				e = f.Close()
			}
		}
	} else {
		e = os.Remove(path)
	}
	if e != nil {
		set(releaseLabel, "Не удалось изменить настройку")
		return
	}
	automatic = !automatic
	setAutoTitle()
	if automatic {
		startReleaseCheck(false)
	} else {
		stopReleaseCheck()
	}
}
func stopReleaseCheck() {
	releaseGeneration++
	if releaseCancel != nil {
		releaseCancel()
		releaseCancel = nil
	}
	releaseBusy = false
	set(releaseButton, "Проверить обновления")
	set(releaseLabel, "Проверка остановлена")
}
func startReleaseCheck(manual bool) {
	if releaseClient == nil {
		return
	}
	stopReleaseCheck()
	gen := releaseGeneration
	ctx, cancel := context.WithCancel(context.Background())
	releaseCancel = cancel
	once := manual && !automatic
	releaseBusy = true
	set(releaseButton, "Отменить")
	go releaseClient.Run(ctx, update.Channel(transfer.Version), once, func(p update.Progress) {
		ui(func() {
			if gen != releaseGeneration {
				return
			}
			releaseInfo = p
			releaseBusy = p.State == "checking" || p.State == "download"
			if releaseBusy {
				set(releaseButton, "Отменить")
			} else {
				set(releaseButton, "Проверить обновления")
			}
			msg := p.Message
			if p.State == "download" {
				msg = fmt.Sprintf("%s · %d / %d байт", p.Version, p.Received, p.Size)
			}
			if p.State == "ready" {
				msg = p.Version + " · Проверено. См. сведения"
			}
			set(releaseLabel, msg)
		})
	})
}
func showReleaseInfo() {
	p := releaseInfo
	info := "LocalLink " + transfer.Version + " · GitHub " + update.Repo + "\n" + p.Message
	if p.Size > 0 {
		info += fmt.Sprintf("\n%s · %d байт\nSHA-256: %s", p.Name, p.Size, p.SHA256)
	}
	if p.State == "ready" {
		info += "\n" + p.Path + "\nОткройте установщик вручную, когда нет подключений."
	}
	logLine(info)
	showAdvanced(pageDiagnostics)
}
