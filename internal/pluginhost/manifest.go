// Package pluginhost loads and runs the app's plugins, apart from the UI.
//
// A plugin is a folder (or the zip of one, as published):
//
//	plugin.json   the manifest: id, name, version, permissions, settings
//	ui.json       the declarative UI the app draws: menu, toolbar, table, forms
//	main.js       the logic, run in an embedded JavaScript engine (goja)
//	scripts/      shell scripts its actions run on the server
//
// manifest.go reads the manifest and the UI, index.go the signed index of
// published plugins, store.go the plugins installed on this computer and
// their settings, runtime.go runs main.js with the host's API, zip.go
// packs and safely unpacks plugins.
package pluginhost

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/dop251/goja"
)

// Text is a string in several languages: {"en": "Mount", "zh-Hans": "挂载"},
// or one string for all.
type Text map[string]string

// UnmarshalJSON reads a string or an object of languages.
func (t *Text) UnmarshalJSON(data []byte) error {
	var s string
	if json.Unmarshal(data, &s) == nil {
		*t = Text{"": s}
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err != nil {
		return err
	}
	*t = m
	return nil
}

// In is the text in lang ("zh-Hans", "en"…): that language, one of the
// same base ("zh"), the one for all, English, or any.
func (t Text) In(lang string) string {
	if v, ok := t[lang]; ok {
		return v
	}
	base, _, _ := strings.Cut(lang, "-")
	for k, v := range t {
		if k != "" && (k == base || strings.HasPrefix(k, base+"-")) {
			return v
		}
	}
	for _, k := range []string{"", "en"} {
		if v, ok := t[k]; ok {
			return v
		}
	}
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if len(keys) > 0 {
		return t[keys[0]]
	}
	return ""
}

// Manifest is a plugin's plugin.json.
type Manifest struct {
	ID          string `json:"id"`
	Name        Text   `json:"name"`
	Description Text   `json:"description"`
	Version     string `json:"version"`
	// App is the oldest app version the plugin runs on, as "2.0.70".
	App string `json:"app,omitempty"`
	// Icon is a Lucide icon's name the app has; Tint its tile's color.
	Icon string `json:"icon,omitempty"`
	Tint string `json:"tint,omitempty"`
	// Scope is ScopeServer for a plugin a connection's window shows, or
	// ScopeGlobal.
	Scope       string      `json:"scope"`
	Permissions Permissions `json:"permissions"`
	Settings    []Setting   `json:"settings,omitempty"`
	// Window is its window's size.
	Window struct {
		Width  float32 `json:"width,omitempty"`
		Height float32 `json:"height,omitempty"`
	} `json:"window"`
}

// The scopes of plugins and settings.
const (
	ScopeServer = "server"
	ScopeGlobal = "global"
	ScopeHost   = "host"
)

// Permissions are what a plugin may do, shown before it is installed and
// enforced as it runs.
type Permissions struct {
	// SSH holds "exec" to run commands on the server, and "root" to run
	// them as root.
	SSH []string `json:"ssh,omitempty"`
	// HTTP are the hosts it may reach: "api.example.com", or
	// "*.example.com" for its subdomains.
	HTTP []string `json:"http,omitempty"`
}

// Can says whether p holds the SSH permission name.
func (p Permissions) Can(name string) bool { return slices.Contains(p.SSH, name) }

// AllowsHost says whether p lets a plugin reach host.
func (p Permissions) AllowsHost(host string) bool {
	host = strings.ToLower(host)
	for _, pattern := range p.HTTP {
		pattern = strings.ToLower(pattern)
		if suffix, ok := strings.CutPrefix(pattern, "*."); ok {
			if strings.HasSuffix(host, "."+suffix) {
				return true
			}
		} else if host == pattern {
			return true
		}
	}
	return false
}

// Setting is a setting a plugin declares: the app draws its form and keeps
// its value, in the settings file, or in the system's credential store
// for a password.
type Setting struct {
	Key         string   `json:"key"`
	Label       Text     `json:"label"`
	Type        string   `json:"type"` // FieldText, FieldPassword, FieldSelect, FieldCheckbox, FieldNumber
	Scope       string   `json:"scope,omitempty"`
	Placeholder Text     `json:"placeholder,omitempty"`
	Help        Text     `json:"help,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Default     string   `json:"default,omitempty"`
	Options     []Option `json:"options,omitempty"`
}

// Secret says whether the setting goes into the credential store.
func (s Setting) Secret() bool { return s.Type == FieldPassword }

// The types of fields and settings.
const (
	FieldText     = "text"
	FieldPassword = "password"
	FieldSelect   = "select"
	FieldCheckbox = "checkbox"
	FieldNumber   = "number"
	FieldTextarea = "textarea"
)

// Plugin is a plugin read from its folder.
type Plugin struct {
	Manifest
	UI UI
	// Script is main.js.
	Script string
	// Dir is its folder.
	Dir string
	// Dev says it was loaded from the user's folder in developer mode,
	// unsigned.
	Dev bool
}

// File reads name, a slash-separated path inside the plugin's folder.
func (p *Plugin) File(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, fmt.Errorf("plugin %s: bad file name %q", p.ID, name)
	}
	return os.ReadFile(filepath.Join(p.Dir, filepath.FromSlash(name)))
}

var (
	idPattern      = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)
	versionPattern = regexp.MustCompile(`^\d{1,4}\.\d{1,4}\.\d{1,4}$`)
	keyPattern     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]{0,63}$`)
)

// ErrInvalid is wrapped by the errors of a plugin that does not load.
var ErrInvalid = errors.New("invalid plugin")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Load reads the plugin in dir and checks it: its manifest, its UI, and
// that main.js compiles.
func Load(dir string) (*Plugin, error) {
	p := &Plugin{Dir: dir}
	data, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return nil, invalid("no plugin.json: %v", err)
	}
	if err := json.Unmarshal(data, &p.Manifest); err != nil {
		return nil, invalid("plugin.json: %v", err)
	}
	if data, err = os.ReadFile(filepath.Join(dir, "ui.json")); err == nil {
		if err := json.Unmarshal(data, &p.UI); err != nil {
			return nil, invalid("ui.json: %v", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, invalid("ui.json: %v", err)
	}
	script, err := os.ReadFile(filepath.Join(dir, "main.js"))
	if err != nil {
		return nil, invalid("no main.js: %v", err)
	}
	p.Script = string(bytes.TrimPrefix(script, []byte("\ufeff")))
	if err := p.check(); err != nil {
		return nil, err
	}
	if _, err := goja.Compile("main.js", p.Script, true); err != nil {
		return nil, invalid("main.js: %v", err)
	}
	return p, nil
}

func (p *Plugin) check() error {
	m := &p.Manifest
	switch {
	case !idPattern.MatchString(m.ID):
		return invalid("id %q: lowercase letters, digits and hyphens", m.ID)
	case !versionPattern.MatchString(m.Version):
		return invalid("version %q: as 1.2.3", m.Version)
	case m.App != "" && !versionPattern.MatchString(strings.TrimPrefix(m.App, "v")):
		return invalid("app %q: as 2.0.70", m.App)
	case m.Name.In("en") == "":
		return invalid("no name")
	case m.Scope != ScopeServer && m.Scope != ScopeGlobal:
		return invalid("scope %q: server or global", m.Scope)
	}
	for _, perm := range m.Permissions.SSH {
		if perm != "exec" && perm != "root" {
			return invalid("ssh permission %q", perm)
		}
	}
	if m.Scope == ScopeGlobal && len(m.Permissions.SSH) > 0 {
		return invalid("a global plugin has no server to run commands on")
	}
	seen := map[string]bool{}
	for _, s := range m.Settings {
		if !keyPattern.MatchString(s.Key) || seen[s.Key] {
			return invalid("setting %q", s.Key)
		}
		seen[s.Key] = true
		if !validField(s.Type) || s.Type == FieldTextarea {
			return invalid("setting %s: type %q", s.Key, s.Type)
		}
		if s.Scope != "" && s.Scope != ScopeHost && s.Scope != ScopeGlobal || s.Scope == ScopeHost && m.Scope == ScopeGlobal {
			return invalid("setting %s: scope %q", s.Key, s.Scope)
		}
	}
	return p.UI.check()
}

func validField(t string) bool {
	switch t {
	case FieldText, FieldPassword, FieldSelect, FieldCheckbox, FieldNumber, FieldTextarea:
		return true
	}
	return false
}

// SettingScope is the scope of the setting s of p: ScopeHost or
// ScopeGlobal. A server plugin's settings are per host unless they say.
func (p *Plugin) SettingScope(s Setting) string {
	if s.Scope != "" {
		return s.Scope
	}
	if p.Scope == ScopeServer {
		return ScopeHost
	}
	return ScopeGlobal
}

// Setting is the setting called key, nil for none.
func (p *Plugin) Setting(key string) *Setting {
	for i := range p.Settings {
		if p.Settings[i].Key == key {
			return &p.Settings[i]
		}
	}
	return nil
}
