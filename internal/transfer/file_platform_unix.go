//go:build !windows

package transfer

import (
	"os"
	"syscall"
)

func lockFileAccount(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func CheckLocalPath(path string) error { return nil }

func openReceiveFolder(path string) (*os.Root, error) { return os.OpenRoot(path) }

func singleLink(file *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
func openSource(path string) (*os.File, error) { return os.Open(path) }
