package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"locallink/internal/transfer"
)

// All UI state is confined to the main window thread. Signing checks, device
// enumeration and waiting for PnP run outside its message pump.
var displayWizardBusy bool

func displayResult(err error) {
	displayWizardBusy = false
	if err != nil {
		logLine(err.Error())
		showSetup(err.Error())
	}
}

func beginDisplayWizard() { runDisplayWizard(false) }

func runDisplayWizard(priorConsent bool) {
	if displayWizardBusy {
		return
	}
	if w.preferences == nil || vddElevated() {
		displayResult(errors.New("Нужен обычный запуск LocalLink в сеансе пользователя Windows."))
		return
	}
	displayWizardBusy = true
	if w.page != pageVideo {
		w.navigate(pageVideo)
	}
	approval, signer, err := installedVDDBinding()
	if err != nil {
		displayResult(err)
		return
	}
	if !priorConsent {
		question := "Привязать проверенный VDD и проверить 2560×1440 при 165 Гц?\n\n" +
			"Подписанный VirtualDrivers 26.12.3 x64 · " + signer +
			"\nLocalLink использует проверенный VDD. Если режим 165 Гц доступен, потребуется подтвердить его на ПК за 20 секунд. Физический экран оставь подключённым."
		if !yesNo(question) {
			displayResult(nil)
			return
		}
	}
	if err = saveVirtualApproval(approval); err != nil {
		displayResult(err)
		return
	}
	logLine("Проверяю одобренный VDD в режиме 1920×1080 при 60 Гц.")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		basic := transfer.VideoProfile{Height: 1080, FPS: 60}
		out, _, err := resolveSessionOutput(ctx, basic, displayVirtual, true)
		ui(func() {
			if err != nil {
				displayResult(err)
				return
			}
			displayResult(finishDisplayWizard(out))
		})
	}()
}

func finishDisplayWizard(out captureOutput) error {
	if w.preferences == nil {
		return errors.New("Проверь сохранённый профиль хоста.")
	}
	p := *w.preferences
	p.Display = displayVirtual
	if err := w.storePreferences(&p); err != nil {
		return err
	}
	setDisplayPolicy(p.Display)
	set(w.displayPolicyLabel, displayPolicyText(p.Display))
	if w.hostProfile != nil {
		w.hostProfile.Display = p.Display
	}
	logLine(fmt.Sprintf("Выбран одобренный VDD, %d×%d, %.2f Гц.", out.Width, out.Height, out.RefreshHz))
	if err := applyApproved165(); err != nil {
		return fmt.Errorf("Режим 165 Гц не применён. Для просмотра выбери 1080p60. %w", err)
	}
	if err := rememberApproved165(); err != nil {
		return err
	}
	logLine("Windows подтвердила 2560×1440 при 165 Гц на VDD. Проверь частоту кадров потока с Mac.")
	return nil
}
