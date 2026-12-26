package transfer

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const MaxQuotaMiB int64 = 1 << 20
const historyLimit = 100

// Quotas and receipts are kept outside the receive folder, keyed solely by
// the authenticated peer certificate. An alias, IP or destination change must
// not reset the allowance. Zero disables charging new requests.
func (d *Device) SetFileQuota(host, pin string, mib int64) error {
	if mib < 0 || mib > MaxQuotaMiB {
		return errors.New("квота приёма за сутки должна быть от 0 до 1048576 МиБ")
	}
	return d.setForDevice(host, pin, "quota", mib)
}

func (d *Device) fileQuota(pin string) (int64, error) {
	var mib *int64
	err := d.readSetting(pin, "quota", &mib)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil || mib == nil || *mib < 0 || *mib > MaxQuotaMiB {
		return 0, errors.New("повреждена квота приёма, задай её заново")
	}
	return *mib, nil
}

// FileRecord is an acknowledged SHA-256 receipt, newest first. Only the
// relative wire name is kept, never a sender's absolute path or a token.
type FileRecord struct {
	Name      string `json:"name"`
	Direction string `json:"direction"`
	Size      int64  `json:"size"`
	Hash      string `json:"sha256"`
	At        int64  `json:"at"`
}

func (d *Device) FileHistory(pin string) ([]FileRecord, error) {
	if !isHex(pin, 32) {
		return nil, errors.New("некорректный отпечаток устройства")
	}
	var records []FileRecord
	if err := d.readSetting(pin, "history", &records); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if records == nil {
		return []FileRecord{}, nil
	}
	return records, nil
}

// Different helpers on the Mac can receive and send simultaneously. Lock
// only small metadata updates. Nothing here holds a lock across network I/O.
var fileAccountMu sync.Mutex

func (d *Device) updateFileAccount(pin string, fn func() error) error {
	if !isHex(pin, 32) {
		return errors.New("invalid peer fingerprint")
	}
	p := d.settingPath(pin, "file-lock")
	if err := CheckLocalPath(p); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return err
	}
	fileAccountMu.Lock()
	defer fileAccountMu.Unlock()
	f, err := lockFileAccount(p)
	if err != nil {
		return err
	}
	defer f.Close()
	return fn()
}

func (d *Device) recordFile(pin, direction, name string, receipt Receipt, log Message) {
	if d == nil {
		return
	}
	err := d.updateFileAccount(pin, func() error {
		prior, err := d.FileHistory(pin)
		if err != nil {
			return err
		}
		record := FileRecord{name, direction, receipt.Size, receipt.Hash, time.Now().Unix()}
		prior = prior[:min(len(prior), historyLimit-1)]
		return d.writeSetting(pin, "history", append([]FileRecord{record}, prior...))
	})
	if err != nil && log != nil {
		log("Файл подтверждён, но запись истории не удалась.")
	}
}

type quotaHold struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}
type quotaLedger struct {
	Day     string               `json:"day"`
	Charged int64                `json:"charged"`
	Pending map[string]quotaHold `json:"pending,omitempty"`
}

func (d *Device) readQuotaLedger(pin string) (quotaLedger, error) {
	var ledger quotaLedger
	err := d.readSetting(pin, "usage", &ledger)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return quotaLedger{}, err
	}
	if ledger.Charged < 0 || ledger.Charged > MaxQuotaMiB<<20 {
		return quotaLedger{}, errors.New("invalid usage ledger")
	}
	return ledger, nil
}

var errDailyQuota = errors.New("исчерпана суточная квота приёма для устройства (сброс в 00:00 UTC)")

// Reserve the remaining payload before taking bytes. An interrupted request
// consumes only what reached staging. The reservation survives a helper crash,
// so reopening the same verified manifest can reclaim its unreceived tail.
func (d *Device) reserveUpload(w http.ResponseWriter, req *http.Request, id string, offset int64, log Message) (func(int64), bool) {
	noCharge := func(int64) {}
	if d == nil || req.ContentLength == 0 {
		return noCharge, true
	}
	_, pin, ok := remote(req)
	if !ok || req.ContentLength < 0 || offset < 0 {
		http.Error(w, "invalid file request", http.StatusBadRequest)
		return nil, false
	}
	mib, err := d.fileQuota(pin)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInsufficientStorage)
		return nil, false
	}
	if mib == 0 {
		return noCharge, true
	}
	size := req.ContentLength
	day := time.Now().UTC().Format(time.DateOnly)
	err = d.updateFileAccount(pin, func() error {
		ledger, err := d.readQuotaLedger(pin)
		if err != nil {
			return err
		}
		if ledger.Day != day {
			ledger = quotaLedger{Day: day}
		}
		if id != "" {
			if prior, ok := ledger.Pending[id]; ok && prior.End == offset+size && prior.Start >= 0 && prior.Start <= offset {
				ledger.Charged -= size
			}
			if ledger.Pending == nil {
				ledger.Pending = make(map[string]quotaHold)
			}
			if len(ledger.Pending) < hostMaxParts {
				ledger.Pending[id] = quotaHold{offset, offset + size}
			}
		}
		if ledger.Charged < 0 || size > (mib<<20)-ledger.Charged {
			return errDailyQuota
		}
		ledger.Charged += size
		return d.writeSetting(pin, "usage", ledger)
	})
	if err != nil {
		msg := "не удалось проверить суточную квоту"
		if errors.Is(err, errDailyQuota) {
			msg = err.Error()
		}
		http.Error(w, msg, http.StatusInsufficientStorage)
		return nil, false
	}
	return func(actual int64) {
		if actual == size && id == "" {
			return
		}
		err := d.updateFileAccount(pin, func() error {
			ledger, err := d.readQuotaLedger(pin)
			if err != nil || ledger.Day != day {
				return err
			}
			delete(ledger.Pending, id)
			ledger.Charged -= size - min(size, max(actual, 0))
			if ledger.Charged < 0 {
				return errors.New("invalid usage balance")
			}
			return d.writeSetting(pin, "usage", ledger)
		})
		if err != nil && log != nil {
			log("Не удалось обновить остаток суточной квоты.")
		}
	}, true
}
