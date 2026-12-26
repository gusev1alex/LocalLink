package presence

import (
	"errors"
	"io"
	"os"
	"strings"
)

const Folder = `C:\Program Files\LocalLink Boot\Grants`

// A separate ACL-protected directory holds only presence keys. Neither the
// login password nor the user's TLS private key is available to the service.
func ReadGrants() []Key {
	root, err := os.OpenRoot(Folder)
	if err != nil {
		return nil
	}
	defer root.Close()
	f, err := root.Open("active.keys")
	if err != nil {
		return nil
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil || len(b) > 65536 {
		return nil
	}
	var result []Key
	for _, s := range strings.Fields(string(b)) {
		k, ok := Parse(s)
		if !ok {
			return nil
		}
		result = append(result, k)
	}
	return result
}
func SaveGrants(grants []string) error {
	if _, err := os.Stat(Folder); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	root, err := os.OpenRoot(Folder)
	if err != nil {
		return err
	}
	defer root.Close()
	name := New().String() + ".tmp"
	f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(name)
	_, werr := io.WriteString(f, strings.Join(grants, "\n"))
	if err = errors.Join(werr, f.Sync(), f.Close()); err != nil {
		return err
	}
	return root.Rename(name, "active.keys")
}
