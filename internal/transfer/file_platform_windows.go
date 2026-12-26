package transfer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func lockFileAccount(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	until := time.Now().Add(2 * time.Second)
	for {
		h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if err == nil {
			return os.NewFile(uintptr(h), path), nil
		}
		if !errors.Is(err, syscall.Errno(32)) || time.Now().After(until) {
			return nil, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Reject UNC, drive-relative paths, device namespaces and alternate streams
// before filesystem access. Inspect each component without following a
// junction, a volume mount or another reparse point to a different drive.
func CheckLocalPath(path string) error {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.VolumeName(path), "C:") || strings.Contains(path[2:], ":") {
		return errors.New("разрешены только абсолютные пути на диске C:")
	}
	p := `C:\`
	for _, name := range strings.Split(filepath.Clean(path)[3:], `\`) {
		if name == "" {
			continue
		}
		if !filepath.IsLocal(name) || strings.HasSuffix(name, " ") || strings.HasSuffix(name, ".") {
			return errors.New("недопустимый путь на диске C:")
		}
		p = filepath.Join(p, name)
		ptr, err := syscall.UTF16PtrFromString(p)
		if err != nil {
			return err
		}
		attr, err := syscall.GetFileAttributes(ptr)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if attr&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return errors.New("перенаправленные пути и точки подключения не допускаются")
		}
	}
	return nil
}

func openReceiveFolder(path string) (*os.Root, error) {
	if err := CheckLocalPath(path); err != nil {
		return nil, err
	}
	volume, err := os.OpenRoot(`C:\`)
	if err != nil {
		return nil, err
	}
	defer volume.Close()
	return volume.OpenRoot(filepath.Clean(path[3:]))
}

func singleLink(file *os.File, info os.FileInfo) bool {
	var data syscall.ByHandleFileInformation
	return syscall.GetFileInformationByHandle(syscall.Handle(file.Fd()), &data) == nil && data.NumberOfLinks == 1
}
func openSource(path string) (*os.File, error) { return os.OpenInRoot(`C:\`, filepath.Clean(path[3:])) }
