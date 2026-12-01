package pluginhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Store is the plugins installed on this computer, under root:
//
//	root/installed.json         which plugins, which version, on or off; the network the store uses
//	root/<id>/<version>/        a plugin's files
//	root/data/<id>/settings.json  its settings but passwords, which the credential store keeps
type Store struct {
	root string

	mu    sync.Mutex
	state State
	data  map[string]*Data
}

// State is installed.json.
type State struct {
	Plugins map[string]*Installed `json:"plugins"`
	// Via and ViaNode are the network the store downloads through, as a
	// subscription's (config.MihomoVia).
	Via     string `json:"via,omitempty"`
	ViaNode string `json:"viaNode,omitempty"`
}

// Installed is an installed plugin.
type Installed struct {
	Version  string `json:"version"`
	Disabled bool   `json:"disabled,omitempty"`
	// Dev is the folder a plugin loaded in developer mode runs from.
	Dev string `json:"dev,omitempty"`
}

// OpenStore reads the store in root, creating it.
func OpenStore(root string) (*Store, error) {
	s := &Store{root: root, data: map[string]*Data{}}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(root, "installed.json"))
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &s.state); err != nil {
			return nil, fmt.Errorf("plugins: installed.json: %w", err)
		}
	case !errors.Is(err, os.ErrNotExist):
		return nil, err
	}
	if s.state.Plugins == nil {
		s.state.Plugins = map[string]*Installed{}
	}
	return s, nil
}

// Root is the store's folder.
func (s *Store) Root() string { return s.root }

func (s *Store) save() error {
	data, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(s.root, "installed.json"), data)
}

// writeFile replaces name with data through a temporary file.
func writeFile(name string, data []byte) error {
	tmp := name + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, name)
}

// State is a copy of what is installed.
func (s *Store) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	st.Plugins = make(map[string]*Installed, len(s.state.Plugins))
	for id, p := range s.state.Plugins {
		c := *p
		st.Plugins[id] = &c
	}
	return st
}

// IDs are the installed plugins' IDs, sorted.
func (s *Store) IDs() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.state.Plugins))
}

// Load reads the installed plugin id.
func (s *Store) Load(id string) (*Plugin, error) {
	s.mu.Lock()
	in := s.state.Plugins[id]
	var dir string
	dev := false
	if in != nil {
		dir, dev = filepath.Join(s.root, id, in.Version), in.Dev != ""
		if dev {
			dir = in.Dev
		}
	}
	s.mu.Unlock()
	if in == nil {
		return nil, fmt.Errorf("plugin %s is not installed", id)
	}
	p, err := Load(dir)
	if err != nil {
		return nil, err
	}
	if p.ID != id {
		return nil, invalid("folder of %s holds %s", id, p.ID)
	}
	p.Dev = dev
	return p, nil
}

// Install installs the zip of a plugin, checked against v, replacing the
// version installed. It returns the plugin.
func (s *Store) Install(id string, v *IndexVersion, zipData []byte) (*Plugin, error) {
	if err := v.CheckSum(zipData); err != nil {
		return nil, err
	}
	if !idPattern.MatchString(id) || !versionPattern.MatchString(v.Version) {
		return nil, invalid("index entry %s %s", id, v.Version)
	}
	if err := os.MkdirAll(filepath.Join(s.root, id), 0o755); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(filepath.Join(s.root, id), ".new-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	dir := filepath.Join(tmp, "p")
	if err := Unpack(zipData, dir); err != nil {
		return nil, err
	}
	p, err := Load(dir)
	if err != nil {
		return nil, err
	}
	if p.ID != id || p.Version != v.Version {
		return nil, invalid("the zip holds %s %s, not %s %s", p.ID, p.Version, id, v.Version)
	}
	final := filepath.Join(s.root, id, v.Version)
	if err := os.RemoveAll(final); err != nil {
		return nil, err
	}
	if err := os.Rename(dir, final); err != nil {
		return nil, err
	}
	p.Dir = final
	s.mu.Lock()
	old := s.state.Plugins[id]
	s.state.Plugins[id] = &Installed{Version: v.Version, Disabled: old != nil && old.Disabled}
	err = s.save()
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	s.removeOther(id, v.Version)
	return p, nil
}

// removeOther removes the folders of id's versions but keep.
func (s *Store) removeOther(id, keep string) {
	entries, _ := os.ReadDir(filepath.Join(s.root, id))
	for _, e := range entries {
		if e.IsDir() && e.Name() != keep {
			os.RemoveAll(filepath.Join(s.root, id, e.Name()))
		}
	}
}

// AddDev installs the plugin in the user's folder dir in developer mode:
// it runs from there, unsigned, and reloads as it changes.
func (s *Store) AddDev(dir string) (*Plugin, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	p, err := Load(abs)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if in := s.state.Plugins[p.ID]; in != nil && in.Dev == "" {
		return nil, fmt.Errorf("plugin %s is installed from the store: uninstall it first", p.ID)
	}
	s.state.Plugins[p.ID] = &Installed{Version: p.Version, Dev: abs}
	p.Dev = true
	return p, s.save()
}

// SetDisabled turns the plugin id off or on.
func (s *Store) SetDisabled(id string, off bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	in := s.state.Plugins[id]
	if in == nil {
		return fmt.Errorf("plugin %s is not installed", id)
	}
	in.Disabled = off
	return s.save()
}

// SetVia keeps the network the store downloads through.
func (s *Store) SetVia(via, node string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Via, s.state.ViaNode = via, node
	return s.save()
}

// Uninstall removes the plugin id, and its settings with purge. It
// returns the credential store keys of its passwords, which the caller
// deletes when purging.
func (s *Store) Uninstall(id string, purge bool) ([]string, error) {
	s.mu.Lock()
	in := s.state.Plugins[id]
	delete(s.state.Plugins, id)
	err := s.save()
	s.mu.Unlock()
	if err != nil || in == nil {
		return nil, err
	}
	if in.Dev == "" {
		if err := os.RemoveAll(filepath.Join(s.root, id)); err != nil {
			return nil, err
		}
	}
	if !purge {
		return nil, nil
	}
	d := s.Data(id)
	keys := d.SecretKeys()
	s.mu.Lock()
	delete(s.data, id)
	s.mu.Unlock()
	return keys, os.RemoveAll(filepath.Join(s.root, "data", id))
}

// Data is the settings of the plugin id, shared by its instances.
func (s *Store) Data(id string) *Data {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.data[id]
	if d == nil {
		d = &Data{file: filepath.Join(s.root, "data", id, "settings.json"), id: id}
		s.data[id] = d
	}
	return d
}

// Data is a plugin's settings file: the values of its settings but
// passwords, global and per host, and the keys its passwords went under.
type Data struct {
	file, id string

	mu     sync.Mutex
	loaded bool
	err    error // why the file did not read
	values dataFile
}

type dataFile struct {
	Global  map[string]string            `json:"global,omitempty"`
	Hosts   map[string]map[string]string `json:"hosts,omitempty"`
	Secrets []string                     `json:"secrets,omitempty"`
}

func (d *Data) load() {
	if d.loaded {
		return
	}
	d.loaded = true
	data, err := os.ReadFile(d.file)
	if err == nil {
		err = json.Unmarshal(data, &d.values)
	} else if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	d.err = err
}

func (d *Data) save() error {
	data, err := json.MarshalIndent(d.values, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(d.file), 0o755); err != nil {
		return err
	}
	return writeFile(d.file, data)
}

// Get is the value of key for host ("" for a global setting).
func (d *Data) Get(host, key string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.load()
	m := d.values.Global
	if host != "" {
		m = d.values.Hosts[host]
	}
	v, ok := m[key]
	return v, ok
}

// Set keeps the value of key for host ("" for a global setting).
func (d *Data) Set(host, key, value string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.load()
	if host == "" {
		if d.values.Global == nil {
			d.values.Global = map[string]string{}
		}
		d.values.Global[key] = value
	} else {
		if d.values.Hosts == nil {
			d.values.Hosts = map[string]map[string]string{}
		}
		if d.values.Hosts[host] == nil {
			d.values.Hosts[host] = map[string]string{}
		}
		d.values.Hosts[host][key] = value
	}
	return d.save()
}

// SecretKey is the credential store key of the password setting key for
// host ("" for a global one); NoteSecret remembers it for Uninstall.
func (d *Data) SecretKey(host, key string) string {
	if host == "" {
		return "plugin/" + d.id + "/global/" + key
	}
	return "plugin/" + d.id + "/host/" + host + "/" + key
}

// NoteSecret remembers that the credential store holds secretKey.
func (d *Data) NoteSecret(secretKey string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.load()
	if slices.Contains(d.values.Secrets, secretKey) {
		return nil
	}
	d.values.Secrets = append(d.values.Secrets, secretKey)
	return d.save()
}

// SecretKeys are the credential store keys NoteSecret remembered.
func (d *Data) SecretKeys() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.load()
	return slices.Clone(d.values.Secrets)
}

// ForgetSecret forgets that the credential store holds secretKey, once it
// was deleted from it.
func (d *Data) ForgetSecret(secretKey string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.load()
	if !slices.Contains(d.values.Secrets, secretKey) {
		return nil
	}
	d.values.Secrets = slices.DeleteFunc(slices.Clone(d.values.Secrets), func(k string) bool { return k == secretKey })
	return d.save()
}

// Delete removes the value of key for host ("" for a global setting).
func (d *Data) Delete(host, key string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.load()
	m := d.values.Global
	if host != "" {
		m = d.values.Hosts[host]
	}
	if _, ok := m[key]; !ok {
		return nil
	}
	delete(m, key)
	if host != "" && len(m) == 0 {
		delete(d.values.Hosts, host)
	}
	return d.save()
}

// ForgetHost removes host's settings, as the host is deleted for good,
// and returns the credential store keys of its passwords.
func (d *Data) ForgetHost(host string) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.load()
	prefix := "plugin/" + d.id + "/host/" + host + "/"
	var gone []string
	d.values.Secrets = slices.DeleteFunc(d.values.Secrets, func(k string) bool {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			gone = append(gone, k)
			return true
		}
		return false
	})
	if _, ok := d.values.Hosts[host]; ok || len(gone) > 0 {
		delete(d.values.Hosts, host)
		_ = d.save()
	}
	return gone
}

// SyncValue is a plugin's setting but a password, as cloud sync carries
// it: Host is "" for a global setting.
type SyncValue struct {
	Plugin, Host, Key, Value string
}

// DataIDs are the plugins whose settings are kept, installed or not.
func (s *Store) DataIDs() []string {
	entries, _ := os.ReadDir(filepath.Join(s.root, "data"))
	var ids []string
	for _, e := range entries {
		if e.IsDir() && idPattern.MatchString(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	return ids
}

// SyncValues are every plugin's settings but passwords, sorted. It fails
// when a settings file does not read, rather than take it for none.
func (s *Store) SyncValues() ([]SyncValue, error) {
	var out []SyncValue
	for _, id := range s.DataIDs() {
		d := s.Data(id)
		d.mu.Lock()
		d.load()
		err := d.err
		for _, k := range slices.Sorted(maps.Keys(d.values.Global)) {
			out = append(out, SyncValue{Plugin: id, Key: k, Value: d.values.Global[k]})
		}
		for _, host := range slices.Sorted(maps.Keys(d.values.Hosts)) {
			for _, k := range slices.Sorted(maps.Keys(d.values.Hosts[host])) {
				out = append(out, SyncValue{Plugin: id, Host: host, Key: k, Value: d.values.Hosts[host][k]})
			}
		}
		d.mu.Unlock()
		if err != nil {
			return nil, fmt.Errorf("plugin %s settings: %w", id, err)
		}
	}
	return out, nil
}

// ApplySync makes every plugin's settings but passwords those of values,
// as another device synced them: a setting missing from values is
// deleted.
func (s *Store) ApplySync(values []SyncValue) error {
	type settings struct {
		global map[string]string
		hosts  map[string]map[string]string
	}
	next := map[string]*settings{}
	for _, v := range values {
		if !idPattern.MatchString(v.Plugin) || !keyPattern.MatchString(v.Key) || strings.ContainsAny(v.Host, "/\\") {
			continue
		}
		st := next[v.Plugin]
		if st == nil {
			st = &settings{global: map[string]string{}, hosts: map[string]map[string]string{}}
			next[v.Plugin] = st
		}
		if v.Host == "" {
			st.global[v.Key] = v.Value
		} else {
			if st.hosts[v.Host] == nil {
				st.hosts[v.Host] = map[string]string{}
			}
			st.hosts[v.Host][v.Key] = v.Value
		}
	}
	ids := s.DataIDs()
	for id := range next {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	var errs []error
	for _, id := range ids {
		st := next[id]
		if st == nil {
			st = &settings{}
		}
		if err := s.Data(id).replace(st.global, st.hosts); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// replace makes the settings global and hosts, keeping the passwords'
// keys, and writes the file only when they changed.
func (d *Data) replace(global map[string]string, hosts map[string]map[string]string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.load()
	if d.err != nil {
		return d.err
	}
	same := maps.Equal(d.values.Global, global) && len(d.values.Hosts) == len(hosts)
	for host, m := range hosts {
		same = same && maps.Equal(d.values.Hosts[host], m)
	}
	if same || len(d.values.Global) == 0 && len(global) == 0 && len(d.values.Hosts) == 0 && len(hosts) == 0 {
		return nil
	}
	d.values.Global, d.values.Hosts = global, hosts
	return d.save()
}
