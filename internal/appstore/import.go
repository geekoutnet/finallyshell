package appstore

import (
	"archive/zip"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Import snapshots a local catalog before publishing it under a unique name.
func Import(dir, source string, zipped bool) (*Catalog, error) {
	var input fs.FS = os.DirFS(source)
	if zipped {
		archive, err := zip.OpenReader(source)
		if err != nil {
			return nil, err
		}
		defer archive.Close()
		seen := make(map[string]bool)
		for _, file := range archive.File {
			name := strings.TrimSuffix(file.Name, "/")
			if seen[name] || !ValidRelative(name) || !file.Mode().IsRegular() && !file.Mode().IsDir() {
				return nil, errors.New("invalid catalog archive entry")
			}
			seen[name] = true
		}
		input = &archive.Reader
	}
	label := filepath.Base(filepath.Clean(source))
	if zipped {
		label = strings.TrimSuffix(label, filepath.Ext(label))
	}
	label = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '-'
	}, strings.ToLower(label))
	label = strings.Trim(label, "-")
	if label == "" {
		label = "catalog"
	}
	name := label[:min(len(label), 50)] + "-" + strings.ToLower(rand.Text())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(dir, ".import-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	left, entries := int64(32<<20), 0
	err = fs.WalkDir(input, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		entries++
		if !ValidRelative(name) || entries > 4096 {
			return errors.New("invalid catalog path or too many entries")
		}
		out := filepath.Join(tmp, filepath.FromSlash(name))
		if entry.IsDir() {
			return os.Mkdir(out, 0o700)
		}
		if !entry.Type().IsRegular() {
			return errors.New("catalog entries must be regular files")
		}
		file, err := input.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		content, err := io.ReadAll(io.LimitReader(file, left+1))
		left -= int64(len(content))
		if left < 0 {
			return errors.New("catalog exceeds 32 MiB")
		}
		if err != nil {
			return err
		}
		return os.WriteFile(out, content, 0o600)
	})
	if err != nil {
		return nil, err
	}
	catalog, err := Load(os.DirFS(tmp), ".", name)
	if err != nil {
		return nil, err
	}
	if len(catalog.Apps) == 0 {
		return nil, errors.New("catalog contains no applications")
	}
	return catalog, os.Rename(tmp, filepath.Join(dir, name))
}

func Imports(dir string) ([]*Catalog, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var catalogs []*Catalog
	var problems error
	for _, entry := range entries {
		if entry.IsDir() && idPattern.MatchString(entry.Name()) {
			catalog, err := Load(os.DirFS(dir), entry.Name(), entry.Name())
			if err == nil {
				catalogs = append(catalogs, catalog)
			} else {
				problems = errors.Join(problems, err)
			}
		}
	}
	return catalogs, problems
}
