package appstore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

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
		return baota.ReadLocalArchive(regularImportFS{root}, originalName)
	}
	return nil, baotaSnapshotError(fs.ErrNotExist)
}

func baotaSnapshotError(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("BaoTa catalog snapshot: %w", fs.ErrNotExist)
	}
	return fmt.Errorf("cannot open BaoTa catalog snapshot: %w", baota.ErrInvalid)
}
