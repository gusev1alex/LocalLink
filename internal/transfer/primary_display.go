package transfer

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// PrimaryDisplayChange requests a local, time-limited display confirmation.
type PrimaryDisplayChange func(context.Context, string, func() bool) error

func (p *PairReceiver) AllowPrimaryDisplay(change PrimaryDisplayChange) {
	p.changePrimary = change
}

func validDisplayID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 32 && id == strings.ToLower(id)
}

func (p *PairReceiver) servePrimaryDisplay(w http.ResponseWriter, r *http.Request) {
	peer := p.desktopPeer(r)
	if p.changePrimary == nil {
		http.Error(w, "Хост не поддерживает выбор основного дисплея.", http.StatusNotImplemented)
		return
	}
	const rights = AccessScreen | AccessMouse | AccessKeyboard
	allowed := func() bool {
		return p.video != nil && p.control != nil && p.video.ActiveFor(peer) && p.control.enabledFor(peer) && p.permits(r, rights)
	}
	if !allowed() {
		http.Error(w, "Нужен активный сеанс с разрешением мыши и клавиатуры.", http.StatusForbidden)
		return
	}
	ctrl := http.NewResponseController(w)
	_ = ctrl.SetReadDeadline(time.Now().Add(2 * time.Second))
	_ = ctrl.SetWriteDeadline(time.Now().Add(50 * time.Second))
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64))
	if err != nil || !validDisplayID(string(data)) {
		http.Error(w, "Некорректный идентификатор дисплея.", http.StatusBadRequest)
		return
	}
	if err = p.changePrimary(r.Context(), string(data), allowed); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (d *Device) SetPrimaryDisplay(ctx context.Context, host, id string) error {
	if !validDisplayID(id) {
		return errors.New("Некорректный идентификатор дисплея.")
	}
	v, c, err := d.desktopConnectionTo(host)
	if err != nil {
		return err
	}
	defer c.CloseIdleConnections()
	if err = verifySelectedPeer(ctx, v.Pin); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+v.Endpoint+"/v3/primary-display", bytes.NewBufferString(id))
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errors.New("Установи хост с поддержкой выбора основного дисплея.")
	}
	if resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("Дисплей Windows · %s", strings.TrimSpace(string(body)))
	}
	return nil
}
