package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var primaryRequested atomic.Bool
var capturingDisplay atomic.Pointer[string]
var primaryRetryMu sync.Mutex
var primaryRetry *time.Timer
var lastPrimaryFailure atomic.Int64

func displayID(d displayRoute) string {
	if d.adapterHash == "" || d.monitorHash == "" {
		return ""
	}
	return displayPathHash(d.adapterHash + ":" + d.monitorHash)
}

func selectedDisplayRoute(routes []displayRoute, id string) (displayRoute, bool) {
	var out displayRoute
	found := false
	for _, d := range routes {
		if id == "" || displayID(d) != id {
			continue
		}
		if found {
			return displayRoute{}, false
		}
		out, found = d, true
	}
	return out, found
}

func usablePrimaryRoute(d displayRoute, err error) bool {
	if err != nil || d.modeErr != nil || !d.positionKnown || !d.hasSignalMode() {
		return false
	}
	if d.physical() {
		return true
	}
	a, err := readVirtualApproval()
	if err != nil || !d.virtual() || !same165Binding(a, a) ||
		!strings.EqualFold(d.adapterHash, a.AdapterSHA256) || !strings.EqualFold(d.monitorHash, a.MonitorSHA256) {
		return false
	}
	return verify165Driver(d.adapter) == nil
}

func primaryFile() (string, error) {
	p, err := cProfilePath()
	if err != nil {
		return "", err
	}
	return localC(filepath.Join(filepath.Dir(p), "primary-display"))
}

func preferredPrimary() string {
	p, err := primaryFile()
	if err != nil {
		return ""
	}
	if info, e := os.Stat(p); e != nil || !info.Mode().IsRegular() || info.Size() != 64 {
		return ""
	}
	b, err := os.ReadFile(p)
	raw, decodeErr := hex.DecodeString(string(b))
	if err != nil || decodeErr != nil || len(raw) != 32 {
		return ""
	}
	return string(b)
}

func storePrimary(id string) error {
	p, err := primaryFile()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".primary-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(id)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}

func currentPrimaryLayout() (wakeConfiguration, error) {
	p, m, err := queryDisplayPaths()
	return wakeConfiguration{p, m}, err
}

func preparePrimary(id string) (wakeConfiguration, wakeConfiguration, error) {
	if state, console := sessionFacts(); !console || state != "interactive" {
		return wakeConfiguration{}, wakeConfiguration{}, errors.New("Открой разблокированный локальный рабочий стол Windows.")
	}
	routes, err := activeDisplayRoutes()
	d, ok := selectedDisplayRoute(routes, id)
	if !ok || !usablePrimaryRoute(d, err) {
		return wakeConfiguration{}, wakeConfiguration{}, errors.New("Дисплей недоступен для выбора или его привязка изменилась.")
	}
	before, err := currentPrimaryLayout()
	if err != nil {
		return before, wakeConfiguration{}, err
	}
	for _, path := range before.paths {
		adapter, monitor := wakeVDDNames(wakeEndpoint{path.target.adapter, path.target.id})
		if displayID(displayRoute{adapterHash: displayPathHash(adapter), monitorHash: displayPathHash(monitor)}) == id {
			next, e := primaryLayout(before, wakeEndpoint{path.source.adapter, path.source.id})
			return before, next, e
		}
	}
	return before, wakeConfiguration{}, errPrimaryLayout
}

func applyPrimary(before, next wakeConfiguration) error {
	if err := setWakeVDD(next, false); err != nil {
		return err
	}
	current, err := currentPrimaryLayout()
	if err != nil || !samePrimaryLayout(before, current, true) {
		return errPrimaryLayout
	}
	return setWakeVDD(next, true)
}

func restorePrimary(before, applied wakeConfiguration) error {
	current, err := currentPrimaryLayout()
	if err != nil || !samePrimaryTargets(current, applied) {
		return errors.New("Состав экранов изменился. Верни основной дисплей в параметрах Windows.")
	}
	return applyPrimary(current, before)
}

func updatePrimary(ctx context.Context, id string, allowed func() bool) error {
	if !display165Lock.TryLock() {
		return errors.New("Windows уже меняет дисплеи.")
	}
	defer display165Lock.Unlock()
	if !allowed() || ctx.Err() != nil {
		return errors.New("Текущий сеанс завершился.")
	}
	before, next, err := preparePrimary(id)
	if err != nil {
		return err
	}
	prompt := "Назначить выбранный в LocalLink дисплей основным?"
	if samePrimaryLayout(before, next, true) {
		prompt = "Запомнить текущий основной дисплей для LocalLink?"
	}
	primaryConfirmation.Store(true)
	w.control.Release()
	defer primaryConfirmation.Store(false)
	if !confirmDisplay(prompt, "Продолжить") || !allowed() || ctx.Err() != nil {
		return errors.New("Запрос на смену основного экрана отменён.")
	}
	if samePrimaryLayout(before, next, true) {
		return storePrimary(id)
	}
	if err = applyPrimary(before, next); err != nil {
		return err
	}
	current, err := currentPrimaryLayout()
	if err == nil && samePrimaryLayout(current, next, true) &&
		confirmDisplay("Сохранить основной дисплей Windows?", "Сохранить") && ctx.Err() == nil {
		current, err = currentPrimaryLayout()
		if err == nil && samePrimaryLayout(current, next, true) {
			err = storePrimary(id)
			if err == nil {
				return nil
			}
		}
	}
	return errors.Join(errors.New("Смена основного дисплея не подтверждена."), err, restorePrimary(before, next))
}

var primaryConfirmation atomic.Bool

func requestPrimaryDisplay(ctx context.Context, id string, allowed func() bool) error {
	if !primaryRequested.CompareAndSwap(false, true) {
		return errors.New("Запрос уже ожидает подтверждения на ПК.")
	}
	done := make(chan error, 1)
	select {
	case w.ui <- func() {
		defer func() {
			primaryRequested.Store(false)
			schedulePreferredPrimary()
		}()
		done <- updatePrimary(ctx, id, allowed)
	}:
		postMessage.Call(w.hwnd, wmDispatch, 0, 0)
	default:
		primaryRequested.Store(false)
		return errors.New("Окно LocalLink занято.")
	}
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Reassert only a locally accepted VDD preference on a stable topology.
func schedulePreferredPrimary() {
	primaryRetryMu.Lock()
	defer primaryRetryMu.Unlock()
	if primaryRetry != nil {
		primaryRetry.Stop()
	}
	primaryRetry = time.AfterFunc(900*time.Millisecond, func() {
		if primaryRequested.Load() || time.Now().UnixNano() < lastPrimaryFailure.Load() {
			return
		}
		id := preferredPrimary()
		a, err := readVirtualApproval()
		if err != nil || !same165Binding(a, a) || id != displayID(displayRoute{adapterHash: a.AdapterSHA256, monitorHash: a.MonitorSHA256}) {
			return
		}
		if routes, e := activeDisplayRoutes(); e == nil {
			if _, e = approvedVirtualRoute(routes, a); errors.Is(e, errVirtualMissing) {
				ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
				e = wakeApprovedVDD(ctx, a)
				cancel()
				if e != nil {
					lastPrimaryFailure.Store(time.Now().Add(10 * time.Second).UnixNano())
				}
				// WM_DISPLAYCHANGE re-enumerates after Windows creates a source.
				return
			}
		}
		if !display165Lock.TryLock() {
			return
		}
		defer display165Lock.Unlock()
		if preferredPrimary() != id {
			return
		}
		before, next, err := preparePrimary(id)
		if err != nil || samePrimaryLayout(before, next, true) {
			return
		}
		if err = applyPrimary(before, next); err == nil {
			if current, e := currentPrimaryLayout(); e != nil || !samePrimaryLayout(current, next, true) {
				err = errors.Join(errPrimaryLayout, restorePrimary(before, next))
			}
		}
		if err != nil {
			lastPrimaryFailure.Store(time.Now().Add(10 * time.Second).UnixNano())
			message := fmt.Sprintf("Основной VDD: %v", err)
			ui(func() { logLine(message) })
		}
	})
}
