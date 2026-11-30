//go:build linux || darwin

package config

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func tryNginxLedgerLock(f *os.File) (bool, error) {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EINTR) {
		return false, nil
	}
	return err == nil, err
}

func replaceNginxLedgerFile(src, dst string) error {
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	return syncNginxLedgerDirectory(filepath.Dir(dst))
}

func syncNginxLedgerDirectory(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
