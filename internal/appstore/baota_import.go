package appstore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"finallyshell/internal/appstore/baota"
)

// OpenBaotaArchive reads the ordinary template for an original BaoTa app name
// in this catalog's persisted snapshot. The archive owns the template bytes.
// Missing snapshots and templates match fs.ErrNotExist. Template errors
// retain the classifications returned by baota.ReadLocalArchive.
func (c *Catalog) OpenBaotaArchive(originalName string) (*baota.Archive, error) {
	if c == nil || c.baotaRoot == "" {
		return nil, fmt.Errorf("no BaoTa catalog snapshot: %w", fs.ErrNotExist)
	}
	dir, name := filepath.Dir(c.baotaRoot), filepath.Base(c.baotaRoot)
	store, err := os.OpenRoot(dir)
	if err != nil {
		return nil, baotaSnapshotError(err)
	}
	defer store.Close()
	entries, err := fs.ReadDir(store.FS(), ".")
	if err != nil {
		return nil, baotaSnapshotError(err)
	}
	// A direct lookup could open a differently spelled source on Windows.
	for _, entry := range entries {
		if entry.Name() != name {
			continue
		}
		root, err := openImportRoot(store, name)
		if err != nil {
			return nil, baotaSnapshotError(err)
		}
		defer root.Close()
		return baota.ReadLocalArchive(baotaArchiveFS{root}, originalName)
	}
	return nil, baotaSnapshotError(fs.ErrNotExist)
}

// Pin the templates directory when opening a member. A replacement link to
// an in-root directory must not redirect the read after directory inspection.
type baotaArchiveFS struct{ root *os.Root }

func (f baotaArchiveFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, fs.ErrInvalid
	}
	dir, file := path.Split(name)
	if dir == "" {
		return openImportFile(f.root, file)
	}
	dir = strings.TrimSuffix(dir, "/")
	if strings.Contains(dir, "/") {
		return nil, fs.ErrInvalid
	}
	parent, err := openImportRoot(f.root, dir)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	return openImportFile(parent, file)
}

func baotaSnapshotError(err error) error {
	return baotaLocalError("cannot open BaoTa catalog snapshot", err)
}

func baotaLocalError(operation string, err error) error {
	for _, class := range []error{baota.ErrLimit, baota.ErrDuplicate, fs.ErrNotExist} {
		if errors.Is(err, class) {
			return fmt.Errorf("%s: %w", operation, class)
		}
	}
	return fmt.Errorf("%s: %w", operation, baota.ErrInvalid)
}
