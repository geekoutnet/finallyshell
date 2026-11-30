package baota

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Config holds installation metadata for inspection only. Unsupported lists
// capabilities that require separate interpretation, as well as parse issues.
type Config struct {
	Versions    []VersionGroup
	Fields      []FormField
	Env         []EnvVariable
	Depends     []Dependency
	Volumes     []Volume
	Unsupported []string
}

type VersionGroup struct {
	Name        string   // m_version
	SubVersions []string // s_version, as supplied
	Versions    []string // combined versions, or just Name when there are no subversions
}

type FormField struct {
	Name, Type, Label string // Name is field.attr; Label is field.name.
	Suffix, Unit      string
	Secret            bool
	Default           any // string, int64, bool, or nil when absent or sensitive
}

// EnvVariable keeps the source key. The catalog does not link it to a form field.
type EnvVariable struct {
	Key, Type, Description string
	Secret                 bool
	Default                any // string, int64, bool, or nil when absent or sensitive
}

// Dependency describes a reference without resolving or installing it.
type Dependency struct {
	Name, Category, CategoryTitle, Description string
	Versions                                   []string
}

// Volume describes an inert, named path or file resource.
type Volume struct {
	Name, Type, Description string
}

// ParseConfig reads the install metadata from an apps.json row. Malformed
// sections produce an error and reasons in Unsupported, alongside the usable
// metadata. The same parser is used by ParseCatalog for browsing.
func ParseConfig(input io.Reader) (Config, error) {
	data, err := readJSON(input)
	if err != nil {
		return Config{}, err
	}
	fields, err := jsonObject(data)
	if err != nil {
		return Config{}, err
	}
	return parseConfig(fields)
}

func parseConfig(fields map[string]json.RawMessage) (Config, error) {
	var config Config
	config.Unsupported = unknownKeys(fields,
		"appid", "appname", "appstatus", "apptitle", "appdesc", "apptype", "appTypeCN",
		"home", "help", "icon", "sort", "reuse", "installed", "cpu", "mem", "disk", "updateat",
		"appversion", "field", "env", "depend", "volumes", "scripts")
	var issues []error
	record := func(prefix string, err error) {
		if err != nil {
			issues = append(issues, err)
			config.Unsupported = append(config.Unsupported, prefix+": "+err.Error())
		}
	}
	var err error
	if raw := fields["appversion"]; hasValue(raw) {
		config.Versions, err = parseNamedArray(raw, "appversion", func(item json.RawMessage) (VersionGroup, string, error) {
			return parseVersionGroup(item, &config.Unsupported)
		})
		record("appversion", err)
	}
	if raw := fields["field"]; hasValue(raw) {
		config.Fields, err = parseNamedArray(raw, "field", func(item json.RawMessage) (FormField, string, error) {
			return parseFormField(item, &config.Unsupported, record)
		})
		record("field", err)
	}
	if raw := fields["env"]; hasValue(raw) {
		config.Env, err = parseNamedArray(raw, "env", func(item json.RawMessage) (EnvVariable, string, error) {
			return parseEnv(item, &config.Unsupported, record)
		})
		record("env", err)
	}
	if raw := fields["depend"]; hasValue(raw) {
		config.Depends, err = parseNamedArray(raw, "depend", func(item json.RawMessage) (Dependency, string, error) {
			return parseDependency(item, &config.Unsupported)
		})
		record("depend", err)
		if len(config.Depends) != 0 {
			config.Unsupported = append(config.Unsupported, "depend")
		}
	}
	if raw := fields["volumes"]; hasValue(raw) {
		config.Volumes, err = parseVolumes(raw, &config.Unsupported)
		record("volumes", err)
		if len(config.Volumes) != 0 {
			config.Unsupported = append(config.Unsupported, "volumes")
		}
	}
	if hasScripts(fields["scripts"]) {
		config.Unsupported = append(config.Unsupported, "scripts")
	}
	slices.Sort(config.Unsupported)
	config.Unsupported = slices.Compact(config.Unsupported)
	return config, errors.Join(issues...)
}

func hasValue(raw json.RawMessage) bool {
	return len(raw) != 0 && string(raw) != "null"
}

// Only check for empty declarations. No script fields or bodies are decoded.
func hasScripts(raw json.RawMessage) bool {
	if !hasValue(raw) || string(raw) == "false" || string(raw) == "0" {
		return false
	}
	switch raw[0] {
	case '{', '[', '"':
		return len(bytes.TrimSpace(raw[1:len(raw)-1])) != 0
	}
	return true
}

func parseNamedArray[T any](raw json.RawMessage, key string, parse func(json.RawMessage) (T, string, error)) ([]T, error) {
	items, err := jsonArray(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	values := make([]T, 0, len(items))
	seen := make(map[string]bool)
	for i, item := range items {
		value, name, err := parse(item)
		if err == nil {
			err = addUnique(seen, name)
		}
		if err != nil {
			return nil, fmt.Errorf("%s[%d]: %w", key, i, err)
		}
		values = append(values, value)
	}
	return values, nil
}

func parseVersionGroup(raw json.RawMessage, unsupported *[]string) (VersionGroup, string, error) {
	fields, err := jsonObject(raw)
	if err != nil {
		return VersionGroup{}, "", err
	}
	name, err := readName(fields["m_version"])
	if err != nil {
		return VersionGroup{}, "", fmt.Errorf("m_version: %w", err)
	}
	subs, err := parseVersions(fields["s_version"], "s_version")
	if err != nil {
		return VersionGroup{}, "", err
	}
	versions := make([]string, 0, len(subs))
	for _, sub := range subs {
		versions = append(versions, name+"."+sub)
	}
	if len(versions) == 0 {
		versions = append(versions, name)
	}
	markUnknown(unsupported, "appversion."+name, fields, "m_version", "s_version")
	return VersionGroup{Name: name, SubVersions: subs, Versions: versions}, name, nil
}

func parseVersions(raw json.RawMessage, key string) ([]string, error) {
	return parseNamedArray(raw, key, func(raw json.RawMessage) (string, string, error) {
		version, err := readName(raw)
		return version, version, err
	})
}

func parseFormField(raw json.RawMessage, unsupported *[]string, record func(string, error)) (FormField, string, error) {
	fields, err := jsonObject(raw)
	if err != nil {
		return FormField{}, "", err
	}
	name, nameErr := readName(fields["attr"])
	fieldType, typeErr := readName(fields["type"])
	if nameErr != nil || typeErr != nil {
		return FormField{}, "", fmt.Errorf("attr and type are required: %w", ErrInvalid)
	}
	prefix := "field." + name
	markUnknown(unsupported, prefix, fields, "attr", "name", "type", "default", "suffix", "unit")
	switch normalizedKind(fieldType) {
	case "text", "string", "number", "port", "url", "checkbox", "textarea", "ace:json", passwordKind:
	default:
		*unsupported = append(*unsupported, prefix+".type")
	}
	field := FormField{Name: name, Type: fieldType, Secret: secretField(name, fieldType)}
	record(prefix, decodeField(fields, "name", &field.Label))
	record(prefix, decodeField(fields, "suffix", &field.Suffix))
	record(prefix, decodeField(fields, "unit", &field.Unit))
	field.Default, err = metadataDefault(fields["default"], field.Secret)
	record(prefix+".default", err)
	return field, name, nil
}

func parseEnv(raw json.RawMessage, unsupported *[]string, record func(string, error)) (EnvVariable, string, error) {
	fields, err := jsonObject(raw)
	if err != nil {
		return EnvVariable{}, "", err
	}
	key, keyErr := readName(fields["key"])
	kind, typeErr := readName(fields["type"])
	if keyErr != nil || typeErr != nil {
		return EnvVariable{}, "", fmt.Errorf("key and type are required: %w", ErrInvalid)
	}
	prefix := "env." + key
	markUnknown(unsupported, prefix, fields, "key", "type", "default", "desc")
	variable := EnvVariable{Key: key, Type: kind, Secret: secretField(key, kind)}
	// Only these kinds describe independent scalar values. Panel-supplied
	// databases, accounts, paths, domains, and other types need a decision.
	switch normalizedKind(kind) {
	case "text", "string", "number", "port", "url", "checkbox", "textarea", "ace:json":
		if variable.Secret {
			*unsupported = append(*unsupported, prefix+".type")
		}
	default:
		*unsupported = append(*unsupported, prefix+".type")
	}
	record(prefix, decodeField(fields, "desc", &variable.Description))
	variable.Default, err = metadataDefault(fields["default"], variable.Secret)
	record(prefix+".default", err)
	return variable, key, nil
}

func normalizedKind(kind string) string {
	return strings.ToLower(strings.TrimSpace(kind))
}

const passwordKind = "password"

func secretField(name, kind string) bool {
	for _, value := range []string{name, kind} {
		value = normalizedKind(value)
		for _, marker := range []string{passwordKind, "passwd", "passphrase", "secret", "credential", "token", "apikey", "username", "defaultuser", "defaultaccount"} {
			if strings.Contains(value, marker) {
				return true
			}
		}
		parts := strings.FieldsFunc(value, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
		for _, part := range parts {
			switch part {
			case "pwd", "user", "account":
				return true
			}
		}
		if slices.Contains(parts, "key") && slices.Contains(parts, "api") {
			return true
		}
	}
	return false
}

func metadataDefault(raw json.RawMessage, secret bool) (any, error) {
	if secret || !hasValue(raw) {
		return nil, nil
	}
	switch string(raw) {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	if raw[0] == '"' {
		var value string
		err := decodeJSON(raw, &value)
		return value, err
	}
	if value, err := strconv.ParseInt(string(raw), 10, 64); err == nil {
		return value, nil
	}
	return nil, fmt.Errorf("expected a string, integer, or boolean: %w", ErrInvalid)
}

func parseDependency(raw json.RawMessage, unsupported *[]string) (Dependency, string, error) {
	fields, err := jsonObject(raw)
	if err != nil {
		return Dependency{}, "", err
	}
	name, err := readName(fields["appname"])
	if err != nil {
		return Dependency{}, "", fmt.Errorf("appname: %w", err)
	}
	dep := Dependency{Name: name}
	for _, display := range []struct {
		key string
		dst *string
	}{
		{"apptype", &dep.Category}, {"appTypeCN", &dep.CategoryTitle}, {"appDesc", &dep.Description},
	} {
		if err := decodeField(fields, display.key, display.dst); err != nil {
			return Dependency{}, "", err
		}
	}
	if raw := fields["appversion"]; hasValue(raw) {
		dep.Versions, err = parseVersions(raw, "appversion")
		if err != nil {
			return Dependency{}, "", err
		}
	}
	markUnknown(unsupported, "depend."+name, fields, "appname", "apptype", "appTypeCN", "appDesc", "appversion")
	return dep, name, nil
}

func parseVolumes(raw json.RawMessage, unsupported *[]string) ([]Volume, error) {
	resources, err := jsonObject(raw)
	if err != nil {
		return nil, err
	}
	volumes := make([]Volume, 0, len(resources))
	for _, name := range unknownKeys(resources) {
		prefix := "volumes." + name
		if !validName(name) {
			return nil, fmt.Errorf("invalid volume name: %w", ErrInvalid)
		}
		fields, err := jsonObject(resources[name])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", prefix, err)
		}
		kind, err := readName(fields["type"])
		if err != nil {
			return nil, fmt.Errorf("%s.type: %w", prefix, err)
		}
		volume := Volume{Name: name, Type: kind}
		if err := decodeField(fields, "desc", &volume.Description); err != nil {
			return nil, fmt.Errorf("%s: %w", prefix, err)
		}
		if kind != "path" && kind != "file" {
			*unsupported = append(*unsupported, prefix+".type")
		}
		markUnknown(unsupported, prefix, fields, "type", "desc")
		volumes = append(volumes, volume)
	}
	return volumes, nil
}

func markUnknown(unsupported *[]string, prefix string, fields map[string]json.RawMessage, known ...string) {
	for _, key := range unknownKeys(fields, known...) {
		*unsupported = append(*unsupported, prefix+"."+key)
	}
}
