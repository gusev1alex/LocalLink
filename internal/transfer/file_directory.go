package transfer

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
)

// Empty directories need an explicit request. Old hosts must report that
// they cannot preserve them instead of receiving a placeholder file.
func sendDirectory(ctx context.Context, c *http.Client, v Invite, batch, name string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+v.Endpoint+"/v3/directory", http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+v.Token)
	req.Header.Set("X-LocalLink-Path", base64.RawURLEncoding.EncodeToString([]byte(name)))
	req.Header.Set("X-LocalLink-Batch", batch)
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return errors.New("обнови LocalLink получателя для передачи пустых папок")
	}
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("не удалось передать папку: %s", resp.Status)
	}
	return nil
}

func makeDirectory(root *os.Root, pairing *PairReceiver, w http.ResponseWriter, r *http.Request) {
	name, err := base64.RawURLEncoding.DecodeString(r.Header.Get("X-LocalLink-Path"))
	batch := r.Header.Get("X-LocalLink-Batch")
	if err != nil || !safeRelative(string(name)) || !folderPattern.MatchString(batch) || r.ContentLength != 0 {
		http.Error(w, "invalid directory metadata", http.StatusBadRequest)
		return
	}
	dir := path.Join("LocalLink-"+batch, string(name))
	err = pairing.commitFile(r, func() error {
		if info, e := root.Lstat(dir); e == nil && !info.IsDir() {
			return errors.New("conflict with existing output")
		}
		return root.MkdirAll(dir, 0700)
	})
	if errors.Is(err, errReceiveRevoked) {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if err != nil {
		http.Error(w, "cannot create directory without overwriting", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
