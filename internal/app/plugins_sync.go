package app

import (
	"encoding/json"
	"strings"

	"finallyshell/internal/cloudsync"
	"finallyshell/internal/pluginhost"
)

// Cloud sync of the plugins' settings: their values but passwords are the
// list cloudsync.ListPluginSettings, their passwords are synced secrets
// under cloudsync.PluginSecretPrefix ("plugin/<id>/host/<host>/<key>" or
// "plugin/<id>/global/<key>"). A host deleted for good takes its plugin
// settings with it (forgetHostPlugins), and the sync carries that over.

// pluginSyncItem is an item of the list.
type pluginSyncItem struct {
	ID     string `json:"id"`
	Plugin string `json:"plugin"`
	Host   string `json:"host,omitempty"`
	Key    string `json:"key"`
	Value  string `json:"value"`
}

// pluginSyncList is the list of this device's plugin settings; ok is false
// when one does not read, so that the sync leaves them all.
func (a *App) pluginSyncList() (items []json.RawMessage, ok bool) {
	if a.plugins.store == nil {
		return nil, false
	}
	values, err := a.plugins.store.SyncValues()
	if err != nil {
		return nil, false
	}
	items = []json.RawMessage{}
	for _, v := range values {
		if v.Host != "" && !a.pluginHostKnown(v.Host) {
			continue
		}
		data, _ := json.Marshal(pluginSyncItem{ID: v.Plugin + "/" + v.Host + "/" + v.Key, Plugin: v.Plugin, Host: v.Host, Key: v.Key, Value: v.Value})
		items = append(items, data)
	}
	return items, true
}

// applyPluginSyncList makes this device's plugin settings those of items.
func (a *App) applyPluginSyncList(items []json.RawMessage) error {
	if a.plugins.store == nil {
		return nil
	}
	var values []pluginhost.SyncValue
	for _, raw := range items {
		var it pluginSyncItem
		if json.Unmarshal(raw, &it) == nil && it.Plugin != "" && it.Key != "" {
			values = append(values, pluginhost.SyncValue{Plugin: it.Plugin, Host: it.Host, Key: it.Key, Value: it.Value})
		}
	}
	return a.plugins.store.ApplySync(values)
}

// pluginHostKnown says whether id is a host this device has, not deleted.
func (a *App) pluginHostKnown(id string) bool {
	for _, h := range a.hosts.Hosts {
		if h.ID == id {
			return !h.Deleted()
		}
	}
	return false
}

// pluginSecretHost reads a plugin password's key: its plugin, its host
// ("" for a global one), and whether it is one.
func pluginSecretHost(key string) (plugin, host string, ok bool) {
	rest, found := strings.CutPrefix(key, cloudsync.PluginSecretPrefix)
	if !found {
		return "", "", false
	}
	parts := strings.Split(rest, "/")
	switch {
	case len(parts) == 3 && parts[1] == "global":
		return parts[0], "", parts[0] != "" && parts[2] != ""
	case len(parts) == 4 && parts[1] == "host":
		return parts[0], parts[2], parts[0] != "" && parts[2] != "" && parts[3] != ""
	}
	return "", "", false
}

// pluginSecretKeys are the keys of this device's plugin passwords, of
// hosts it has.
func (a *App) pluginSecretKeys() []string {
	if a.plugins.store == nil {
		return nil
	}
	var keys []string
	for _, id := range a.plugins.store.DataIDs() {
		for _, key := range a.plugins.store.Data(id).SecretKeys() {
			if _, host, ok := pluginSecretHost(key); ok && (host == "" || a.pluginHostKnown(host)) {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// pluginSecretAllowed says whether a sync may keep the plugin password of
// key here, which this device may not know yet: one of a plugin, global
// or of a host it has.
func (a *App) pluginSecretAllowed(key string) bool {
	_, host, ok := pluginSecretHost(key)
	return ok && (host == "" || a.pluginHostKnown(host))
}

// notePluginSecrets remembers the plugin passwords a sync brought, for
// uninstalling a plugin and deleting a host to delete them.
func (a *App) notePluginSecrets(secrets map[string]string) {
	if a.plugins.store == nil {
		return
	}
	for key := range secrets {
		if plugin, _, ok := pluginSecretHost(key); ok {
			_ = a.plugins.store.Data(plugin).NoteSecret(key)
		}
	}
}
