package appstore

import (
	"archive/zip"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"finallyshell/internal/appstore/baota"
)

const (
	importMaxEntries = 4096
	importMaxBytes   = 32 << 20
)

var errImportEntry = errors.New("catalog entries must be regular files or directories")

// Import snapshots a local catalog before publishing it under a unique name.
func Import(dir, source string, zipped bool) (*Catalog, error) {
	if source == "" {
		return nil, fmt.Errorf("no catalog source selected: %w", fs.ErrNotExist)
	}
	selection, err := filepath.Abs(source)
	if err != nil {
		return nil, safeImportError("cannot locate catalog source", err)
	}
	// Open the selection relative to its parent so a replaced leaf cannot
	// redirect reads outside that directory.
	dirname, basename := filepath.Split(selection)
	parent, err := os.OpenRoot(dirname)
	if err != nil {
		return nil, safeImportError("cannot open catalog source parent", err)
	}
	defer parent.Close()
	var input fs.FS
	if zipped {
		file, err := openImportFile(parent, basename)
		if err != nil {
			return nil, safeImportError("cannot open catalog ZIP", err)
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return nil, safeImportError("cannot inspect catalog ZIP", err)
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("catalog ZIP source must be a regular file")
		}
		archive, err := zip.NewReader(file, info.Size())
		if err != nil {
			return nil, safeImportError("cannot read catalog ZIP", err)
		}
		if err := checkImportZIP(archive); err != nil {
			return nil, err
		}
		input = archive
	} else {
		if basename == "" {
			basename = "."
		}
		root, err := openImportRoot(parent, basename)
		if err != nil {
			return nil, safeImportError("cannot open catalog folder", err)
		}
		defer root.Close()
		input = regularImportFS{root}
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, safeImportError("cannot locate catalog store", err)
	}
	name := importSourceName(source, zipped)
	published := filepath.Join(dir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, safeImportError("cannot create catalog store", err)
	}
	tmp, err := os.MkdirTemp(dir, ".import-")
	if err != nil {
		return nil, safeImportError("cannot create catalog staging directory", err)
	}
	defer os.RemoveAll(tmp)
	if err := copyImport(input, tmp); err != nil {
		return nil, safeImportError("cannot stage catalog", err)
	}
	// Staging contains only files and directories created by copyImport.
	catalog, err := loadImportedCatalog(os.DirFS(tmp), name, published)
	if err != nil {
		return nil, err
	}
	if catalog.Baota == nil && len(catalog.Apps) == 0 {
		return nil, errors.New("catalog contains no applications")
	}
	if err := os.Rename(tmp, published); err != nil {
		return nil, safeImportError("cannot publish catalog", err)
	}
	return catalog, nil
}

func checkImportZIP(archive *zip.Reader) error {
	if len(archive.File) > importMaxEntries {
		return errors.New("invalid catalog path or too many entries")
	}
	seen := make(map[string]bool, len(archive.File))
	for _, file := range archive.File {
		name, directory := strings.CutSuffix(file.Name, "/")
		if seen[name] || !ValidRelative(name) || !fs.ValidPath(name) ||
			directory != file.Mode().IsDir() || !directory && !file.Mode().IsRegular() {
			return errors.New("invalid catalog archive entry")
		}
		seen[name] = true
	}
	return nil
}

func importSourceName(source string, zipped bool) string {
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
	return label[:min(len(label), 50)] + "-" + strings.ToLower(rand.Text())
}

func copyImport(input fs.FS, tmp string) error {
	left, entries := int64(importMaxBytes), 0
	return fs.WalkDir(input, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		entries++
		native, err := filepath.Localize(name)
		if err != nil || !ValidRelative(name) || entries > importMaxEntries {
			return errors.New("invalid catalog path or too many entries")
		}
		if runtime.GOOS == "windows" && strings.TrimRight(entry.Name(), ". ") != entry.Name() {
			return errors.New("invalid catalog path")
		}
		out := filepath.Join(tmp, native)
		if entry.IsDir() {
			return os.Mkdir(out, 0o700)
		}
		if !entry.Type().IsRegular() {
			return errImportEntry
		}
		file, err := input.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errImportEntry
		}
		if info.Size() > left {
			return errors.New("catalog exceeds 32 MiB")
		}
		content, err := io.ReadAll(io.LimitReader(file, left+1))
		left -= int64(len(content))
		if left < 0 {
			return errors.New("catalog exceeds 32 MiB")
		}
		if err != nil {
			return err
		}
		// Exclusive creation also rejects names that alias on the destination.
		dst, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, err = dst.Write(content)
		closeErr := dst.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
}

func loadImportedCatalog(root fs.FS, name, published string) (*Catalog, error) {
	entries, err := fs.ReadDir(root, ".")
	if err != nil {
		return nil, safeImportError("cannot list catalog root", err)
	}
	var apps, index bool
	for _, entry := range entries {
		switch entry.Name() {
		case "apps.json":
			apps = true
		case "index.json":
			index = true
		}
	}
	switch {
	case apps && index:
		return nil, errors.New("ambiguous catalog format: both apps.json and index.json are present")
	case apps:
		local, err := baota.ReadLocalCatalog(root)
		if err != nil {
			return nil, baotaLocalError("cannot read BaoTa catalog", err)
		}
		return &Catalog{Baota: &local, Source: name, baotaRoot: published}, nil
	case index:
		catalog, err := Load(root, ".", name)
		if err != nil {
			return nil, err
		}
		catalog.Source = name
		return catalog, nil
	default:
		return nil, errors.New("catalog root needs apps.json or index.json")
	}
}

func Imports(dir string) ([]*Catalog, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, safeImportError("cannot locate catalog store", err)
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, safeImportError("cannot open catalog store", err)
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, safeImportError("cannot list catalog store", err)
	}
	var catalogs []*Catalog
	var problems error
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !idPattern.MatchString(name) {
			continue
		}
		catalog, err := loadPublishedCatalog(root, name)
		if err == nil {
			catalogs = append(catalogs, catalog)
		} else {
			problems = errors.Join(problems, err)
		}
	}
	return catalogs, problems
}

func loadPublishedCatalog(store *os.Root, name string) (*Catalog, error) {
	root, err := openImportRoot(store, name)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return loadImportedCatalog(regularImportFS{root}, name, filepath.Join(store.Name(), name))
}

func openImportRoot(store *os.Root, name string) (*os.Root, error) {
	info, err := store.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fs.ErrInvalid
	}
	root, err := store.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) {
		root.Close()
		return nil, fs.ErrInvalid
	}
	return root, nil
}

func openImportFile(root *os.Root, name string) (*os.File, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() && !before.Mode().IsRegular() {
		return nil, errImportEntry
	}
	// Avoid blocking if a file is exchanged for a named pipe before opening.
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil || !os.SameFile(before, after) {
		file.Close()
		return nil, fmt.Errorf("catalog entry changed while opening: %w", fs.ErrInvalid)
	}
	return file, nil
}

// os.Root.FS confines paths but allows opening devices and following in-root
// links. Guard each open before a reader can access file data.
type regularImportFS struct{ root *os.Root }

func (f regularImportFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, fs.ErrInvalid
	}
	return openImportFile(f.root, name)
}

// OS errors may include the original selection or staging paths.
func safeImportError(message string, err error) error {
	switch e := err.(type) {
	case *fs.PathError:
		return safeImportError(message, e.Err)
	case *os.LinkError:
		return safeImportError(message, e.Err)
	default:
		return fmt.Errorf("%s: %w", message, err)
	}
}
