// Package baota reads BaoTa application metadata and ZIP resources offline.
// Parsed metadata and files are for inspection only.
package baota

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// MaxJSONBytes is the input limit for each catalog, category, or configuration document.
const MaxJSONBytes = 4 << 20

var (
	ErrInvalid   = errors.New("invalid BaoTa data")
	ErrDuplicate = errors.New("duplicate BaoTa identifier or path")
	ErrLimit     = errors.New("BaoTa input limit exceeded")
)

// App describes a visible catalog row. Name is the original identifier, not a
// filesystem path. NumericID is informational and may be shared by other apps.
// ID encodes Name losslessly for the app store. Config is inspection metadata.
type App struct {
	ID, Name, Title, Description string
	Category, CategoryTitle      string
	NumericID                    int64
	Config                       Config
	Unsupported                  []string // includes Config.Unsupported and catalog-level reasons
}

// Category describes a catalog grouping by its original type.
type Category struct {
	Name, Title string
	Sort        int64
}

// Diagnostic identifies a discarded app by its zero-based position and, when available, name.
type Diagnostic struct {
	Index int
	Name  string
	Err   error
}

// Catalog contains visible apps, optional categories and discarded-row diagnostics.
type Catalog struct {
	Apps        []App
	Categories  []Category
	Diagnostics []Diagnostic
}

// ParseCatalog reads apps.json and optional apptags.json (nil if absent).
// App status 0 hides a row. Invalid rows are reported individually. All rows
// sharing an appname are discarded, including hidden or invalid rows. Install
// metadata is advisory, and malformed sections leave the app browsable.
func ParseCatalog(apps, categories io.Reader) (Catalog, error) {
	appRows, err := readArray(apps)
	if err != nil {
		return Catalog{}, fmt.Errorf("apps: %w", err)
	}
	var catalog Catalog
	categoryNames := make(map[string]bool)
	if categories != nil {
		catalog.Categories, err = parseCategories(categories)
		if err != nil {
			return Catalog{}, fmt.Errorf("categories: %w", err)
		}
		for _, category := range catalog.Categories {
			categoryNames[category.Name] = true
		}
	}
	type appRow struct {
		app  App
		show bool
		err  error
	}
	rows := make([]appRow, len(appRows))
	names := make(map[string]int)
	for i, raw := range appRows {
		// Reserve every name a row claims, even when its name key is repeated.
		claimed := make(map[string]bool)
		fields, err := scanObject(raw, func(key string, value json.RawMessage) {
			if key == "appname" {
				if name, err := readName(value); err == nil {
					claimed[name] = true
				}
			}
		})
		for name := range claimed {
			names[name]++
		}
		app, show, err := parseApp(fields, err)
		rows[i] = appRow{app, show, err}
	}
	for i, row := range rows {
		if names[row.app.Name] > 1 {
			row.err = errors.Join(row.err, fmt.Errorf("appname %q: %w", row.app.Name, ErrDuplicate))
		}
		switch {
		case row.err != nil:
			catalog.Diagnostics = append(catalog.Diagnostics, Diagnostic{i, row.app.Name, row.err})
		case row.show:
			if categories != nil && row.app.Category != "" && !categoryNames[row.app.Category] {
				row.app.Unsupported = append(slices.Clone(row.app.Unsupported), "apptype: unknown category")
				slices.Sort(row.app.Unsupported)
			}
			catalog.Apps = append(catalog.Apps, row.app)
		}
	}
	return catalog, nil
}

func parseApp(fields map[string]json.RawMessage, objectErr error) (App, bool, error) {
	name, nameErr := readName(fields["appname"])
	app := App{Name: name}
	if objectErr != nil {
		return app, false, objectErr
	}
	if nameErr != nil {
		return app, false, fmt.Errorf("appname: %w", nameErr)
	}
	if id := fields["appid"]; string(id) == "null" || decodeJSON(id, &app.NumericID) != nil {
		return app, false, fmt.Errorf("appid must be an integer: %w", ErrInvalid)
	}
	status := string(fields["appstatus"])
	if status != "0" && status != "1" {
		return app, false, fmt.Errorf("appstatus must be 0 or 1: %w", ErrInvalid)
	}
	for _, display := range []struct {
		key string
		dst *string
	}{
		{"apptitle", &app.Title}, {"appdesc", &app.Description},
		{"apptype", &app.Category}, {"appTypeCN", &app.CategoryTitle},
	} {
		if err := decodeField(fields, display.key, display.dst); err != nil {
			return app, false, err
		}
	}
	if status == "0" {
		return app, false, nil
	}
	app.ID = "baota-" + hex.EncodeToString([]byte(name))
	app.Config, _ = parseConfig(fields) // Configuration errors are recorded in Unsupported.
	app.Unsupported = app.Config.Unsupported
	return app, true, nil
}

func parseCategories(input io.Reader) ([]Category, error) {
	rows, err := readArray(input)
	if err != nil {
		return nil, err
	}
	keys := make(map[string]bool)
	categories := make([]Category, 0, len(rows))
	for i, raw := range rows {
		fields, err := jsonObject(raw)
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", i, err)
		}
		name, err := readName(fields["type"])
		if err != nil {
			return nil, fmt.Errorf("row %d type: %w", i, err)
		}
		if err := addUnique(keys, name); err != nil {
			return nil, fmt.Errorf("row %d: %w", i, err)
		}
		category := Category{Name: name}
		if err := decodeField(fields, "sort", &category.Sort); err != nil {
			return nil, fmt.Errorf("row %d: %w", i, err)
		}
		if err := decodeField(fields, "desc", &category.Title); err != nil {
			return nil, fmt.Errorf("row %d: %w", i, err)
		}
		categories = append(categories, category)
	}
	return categories, nil
}

func validName(name string) bool {
	return len(name) <= 255 && strings.TrimSpace(name) != "" && !strings.ContainsFunc(name, func(r rune) bool {
		return r < 0x20 || r == 0x7f || r == utf8.RuneError
	})
}

func addUnique(seen map[string]bool, name string) error {
	if seen[name] {
		return fmt.Errorf("%q: %w", name, ErrDuplicate)
	}
	seen[name] = true
	return nil
}

func readJSON(input io.Reader) ([]byte, error) {
	if input == nil {
		return nil, ErrInvalid
	}
	data, err := readBounded(input, MaxJSONBytes)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(data) || !json.Valid(data) {
		return nil, fmt.Errorf("expected UTF-8 JSON: %w", ErrInvalid)
	}
	return bytes.TrimSpace(data), nil
}

func readBounded(input io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(input, limit+1))
	if int64(len(data)) > limit {
		return nil, ErrLimit
	}
	return data, err
}

func readArray(input io.Reader) ([]json.RawMessage, error) {
	data, err := readJSON(input)
	if err != nil {
		return nil, err
	}
	return jsonArray(data)
}

func readName(raw json.RawMessage) (string, error) {
	var name string
	if err := decodeJSON(raw, &name); err != nil || !validName(name) {
		return "", ErrInvalid
	}
	return name, nil
}

func jsonArray(data []byte) ([]json.RawMessage, error) {
	if len(data) == 0 || data[0] != '[' {
		return nil, fmt.Errorf("expected array: %w", ErrInvalid)
	}
	var entries []json.RawMessage
	err := decodeJSON(data, &entries)
	return entries, err
}

// jsonObject retains the first value of each key and reports duplicate keys.
func jsonObject(data []byte) (map[string]json.RawMessage, error) {
	return scanObject(data, nil)
}

func scanObject(data []byte, visit func(string, json.RawMessage)) (map[string]json.RawMessage, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	start, err := decoder.Token()
	if err != nil || start != json.Delim('{') {
		return nil, fmt.Errorf("expected object: %w", ErrInvalid)
	}
	fields := make(map[string]json.RawMessage)
	var duplicate error
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, ErrInvalid
		}
		key, ok := token.(string)
		if !ok {
			return nil, ErrInvalid
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, ErrInvalid
		}
		if visit != nil {
			visit(key, value)
		}
		if _, exists := fields[key]; exists {
			if duplicate == nil {
				duplicate = fmt.Errorf("field %q: %w", key, ErrDuplicate)
			}
			continue
		}
		fields[key] = value
	}
	return fields, duplicate
}

func decodeJSON(input []byte, dst any) error {
	if err := json.Unmarshal(input, dst); err != nil {
		return ErrInvalid
	}
	return nil
}

func decodeField(fields map[string]json.RawMessage, key string, dst any) error {
	if raw, ok := fields[key]; ok {
		if string(raw) == "null" || decodeJSON(raw, dst) != nil {
			return fmt.Errorf("field %q: %w", key, ErrInvalid)
		}
	}
	return nil
}

func unknownKeys(fields map[string]json.RawMessage, known ...string) []string {
	var keys []string
	for key := range fields {
		if !slices.Contains(known, key) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}
