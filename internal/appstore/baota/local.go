package baota

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"strings"
)

const (
	localAppsFile     = "apps.json"
	localTagsFile     = "apptags.json"
	localTemplatesDir = "templates"
	localZIPSuffix    = ".zip"
	maxLocalNameBytes = MaxZIPPathBytes - len("/"+composeFile)
)

var localAppName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// LocalCatalog contains the parsed catalog and ordinary template presence by App.ID.
// An absent Templates key means no matching regular file was found. Presence
// comes from directory metadata and says nothing about the ZIP contents.
type LocalCatalog struct {
	Catalog   Catalog
	Templates map[string]bool
}

// ReadLocalCatalog reads apps.json, optional apptags.json, and the entries of
// the optional templates directory. It leaves template files unopened.
// root must be a caller-provided private staging snapshot or a filesystem
// confined to the selected root, such as os.Root.FS. Entry matching assumes
// directory entries are stable for the duration of the call.
func ReadLocalCatalog(root fs.FS) (LocalCatalog, error) {
	entries, err := listLocalDir(root, ".")
	if err != nil {
		return LocalCatalog{}, err
	}
	apps, err := readLocalFile(root, localAppsFile, entries[localAppsFile], MaxJSONBytes)
	if err != nil {
		return LocalCatalog{}, err
	}
	var categories io.Reader
	if entry := entries[localTagsFile]; entry != nil {
		tags, err := readLocalFile(root, localTagsFile, entry, MaxJSONBytes)
		if err != nil {
			return LocalCatalog{}, err
		}
		categories = bytes.NewReader(tags)
	}
	catalog, err := ParseCatalog(bytes.NewReader(apps), categories)
	if err != nil {
		return LocalCatalog{}, err
	}
	templates, err := listLocalTemplates(root, entries[localTemplatesDir])
	if err != nil {
		return LocalCatalog{}, err
	}
	local := LocalCatalog{Catalog: catalog, Templates: make(map[string]bool)}
	for _, app := range catalog.Apps {
		if !ValidTemplateAppName(app.Name) {
			continue
		}
		if entry := templates[app.Name+localZIPSuffix]; entry != nil {
			if err := checkLocalType(entry, localTemplatesDir+"/"+entry.Name(), 0); err != nil {
				return LocalCatalog{}, err
			}
			local.Templates[app.ID] = true
		}
	}
	return local, nil
}

// ReadLocalArchive reads the ordinary template for an original App.Name and
// selects that exact name as the ZIP root. Names consist of ASCII lowercase
// letters, digits, underscores, and hyphens, starting with a letter or digit.
// The name plus the Compose path suffix must fit within MaxZIPPathBytes.
// The returned Archive owns a fixed snapshot independent of root after the
// call. root must meet the same requirements as for ReadLocalCatalog.
// A missing template file, ZIP root, or Compose file matches fs.ErrNotExist.
func ReadLocalArchive(root fs.FS, name string) (*Archive, error) {
	if !ValidTemplateAppName(name) {
		return nil, fmt.Errorf("local template appname: %w", ErrInvalid)
	}
	entries, err := listLocalDir(root, ".")
	if err != nil {
		return nil, err
	}
	templates, err := listLocalTemplates(root, entries[localTemplatesDir])
	if err != nil {
		return nil, err
	}
	file := name + localZIPSuffix
	data, err := readLocalFile(root, localTemplatesDir+"/"+file, templates[file], MaxArchiveBytes)
	if err != nil {
		return nil, err
	}
	archive, err := OpenArchive(bytes.NewReader(data), int64(len(data)), name)
	if err == nil {
		return archive, nil
	}
	// Keep the error class without echoing untrusted ZIP member names.
	for _, kind := range []error{fs.ErrNotExist, ErrLimit, ErrDuplicate} {
		if errors.Is(err, kind) {
			return nil, fmt.Errorf("local template ZIP: %w", kind)
		}
	}
	return nil, fmt.Errorf("local template ZIP: %w", ErrInvalid)
}

// ValidTemplateAppName reports whether name fits the ordinary template paths.
func ValidTemplateAppName(name string) bool {
	return len(name) <= maxLocalNameBytes && localAppName.MatchString(name)
}

func listLocalTemplates(root fs.FS, entry fs.DirEntry) (map[string]fs.DirEntry, error) {
	if entry == nil {
		return nil, nil
	}
	if err := checkLocalType(entry, localTemplatesDir, fs.ModeDir); err != nil {
		return nil, err
	}
	return listLocalDir(root, localTemplatesDir)
}

// Index the reported names literally before opening any child paths. Direct
// lookups can resolve a differently spelled entry on Windows filesystems.
func listLocalDir(root fs.FS, dir string) (map[string]fs.DirEntry, error) {
	if root == nil {
		return nil, fmt.Errorf("local root: %w", ErrInvalid)
	}
	entries, err := fs.ReadDir(root, dir)
	if err != nil {
		return nil, fmt.Errorf("cannot list local directory %q: %w", dir, ErrInvalid)
	}
	byName := make(map[string]fs.DirEntry, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
			return nil, fmt.Errorf("invalid entry in local directory %q: %w", dir, ErrInvalid)
		}
		if byName[name] != nil {
			return nil, fmt.Errorf("duplicate entry in local directory %q: %w", dir, ErrDuplicate)
		}
		byName[name] = entry
	}
	return byName, nil
}

func checkLocalType(entry fs.DirEntry, name string, want fs.FileMode) error {
	if entry.Type() != want {
		return fmt.Errorf("unexpected type for local entry %q: %w", name, ErrInvalid)
	}
	info, err := entry.Info()
	if err != nil || info.Mode().Type() != want {
		return fmt.Errorf("cannot verify local entry %q: %w", name, ErrInvalid)
	}
	return nil
}

func readLocalFile(root fs.FS, name string, entry fs.DirEntry, limit int64) ([]byte, error) {
	if entry == nil {
		return nil, fmt.Errorf("local file %q: %w", name, fs.ErrNotExist)
	}
	if err := checkLocalType(entry, name, 0); err != nil {
		return nil, err
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("cannot open local file %q: %w", name, ErrInvalid)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("cannot verify opened local file %q: %w", name, ErrInvalid)
	}
	data, err := readBounded(file, limit)
	if errors.Is(err, ErrLimit) {
		return nil, fmt.Errorf("local file %q: %w", name, ErrLimit)
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read local file %q: %w", name, ErrInvalid)
	}
	return data, nil
}
