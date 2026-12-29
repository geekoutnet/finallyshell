package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"finallyshell/internal/cloudsync"
)

// SyncProvider is where connections and settings are synced
// (SyncSettings.Provider).
type SyncProvider string

const (
	SyncOff    SyncProvider = ""       // not synced
	SyncGist   SyncProvider = "gist"   // a secret GitHub gist
	SyncWebDAV SyncProvider = "webdav" // a WebDAV folder
	SyncS3     SyncProvider = "s3"     // an S3-compatible bucket
)

// SyncSettings are the Sync page's settings. The provider's credential
// (a token, a password, a secret key) and the sync password are not
// here: the app keeps them in the system's credential store.
type SyncSettings struct {
	Provider SyncProvider `json:"provider,omitempty"`

	// GistID is the gist the file is in: "" to find it, by its file name,
	// or create it, and keep its ID here.
	GistID string `json:"gistId,omitempty"`

	// WebDAVURL is the folder the file is in, WebDAVUser who logs in.
	WebDAVURL  string `json:"webdavUrl,omitempty"`
	WebDAVUser string `json:"webdavUser,omitempty"`

	// The bucket the file is in: its endpoint, region ("" for
	// us-east-1), name, the file's key in it ("" for the default file
	// name) and the access key's ID.
	S3Endpoint    string `json:"s3Endpoint,omitempty"`
	S3Region      string `json:"s3Region,omitempty"`
	S3Bucket      string `json:"s3Bucket,omitempty"`
	S3Key         string `json:"s3Key,omitempty"`
	S3AccessKeyID string `json:"s3AccessKeyId,omitempty"`

	// Account is the signed-in account of the account's sync
	// (SyncAccount), as "provider:user ID": never saved, as
	// AccountSettings.SyncSettings makes those settings.
	Account string `json:"-"`

	// Passwords includes the saved passwords and key passphrases.
	Passwords bool `json:"passwords,omitempty"`
	// Auto syncs at start, after local changes and every Interval
	// minutes.
	Auto bool `json:"auto,omitempty"`
	// Interval is how many minutes apart automatic syncs look for others'
	// changes: 0 for DefaultSyncInterval.
	Interval           int `json:"interval,omitempty"`
	HistoryAllDays     int `json:"historyAllDays,omitempty"`
	HistoryDailyDays   int `json:"historyDailyDays,omitempty"`
	HistoryWeeklyWeeks int `json:"historyWeeklyWeeks,omitempty"`
	HistoryMax         int `json:"historyMax,omitempty"`
	LocalBackupCount   int `json:"localBackupCount,omitempty"`
	LocalBackupDays    int `json:"localBackupDays,omitempty"`
}

func (s SyncSettings) RemoteRetention() cloudsync.Retention {
	return (cloudsync.Retention{AllDays: s.HistoryAllDays, DailyDays: s.HistoryDailyDays, WeeklyWeeks: s.HistoryWeeklyWeeks, Max: s.HistoryMax}).Defaults()
}

func (s SyncSettings) LocalRetention() (count, days int) {
	count, days = s.LocalBackupCount, s.LocalBackupDays
	if count <= 0 {
		count = 50
	}
	if days <= 0 {
		days = 90
	}
	return count, days
}

// DefaultSyncInterval is the minutes between automatic syncs when
// SyncSettings.Interval is 0.
const DefaultSyncInterval = 15

// IntervalOrDefault is s.Interval, DefaultSyncInterval when unset.
func (s SyncSettings) IntervalOrDefault() int {
	if s.Interval <= 0 {
		return DefaultSyncInterval
	}
	return s.Interval
}

// Remote names the place the file is kept, to tell whether what was last
// synced was synced there: "" when sync is off.
func (s SyncSettings) Remote() string {
	switch s.Provider {
	case SyncGist:
		return "gist " + s.GistID
	case SyncWebDAV:
		return "webdav " + s.WebDAVUser + " " + s.WebDAVURL
	case SyncS3:
		return "s3 " + s.S3Endpoint + " " + s.S3Bucket + " " + s.S3Key
	case SyncAccount:
		return "account " + s.Account + " " + s.GistID
	}
	return ""
}

// The settings are synced by their key in settings.json. Those in
// localSettings stay on this device: pane sizes, folders and files of
// its own, and the Sync page itself. Every key is in one list or the
// other, as a test checks, so that each new setting is decided on.
var (
	syncedSettings = []string{
		"language", "appearance",
		"ai", // the API key is in each device's credential store
		"noAutoSelectTab", "minimizeToTray", "noConfirmClose", "keepAliveSeconds",
		"copyOnSelect", "rightClick", "noLinkClick", "wheelLines",
		"shortcuts", "optionAsAlt",
		"termBackspace", "termDelete", "termEncoding",
		"termFontFamily", "termFontSize", "termLineHeight", "termFontWeight", "termNoLigatures", "termTheme",
		"termBackgroundFit", "termBackgroundOpacity",
		"keepManagerOpen",
		"fileIconTheme", // only the themes every copy has: see portable
		"noFollowTerminalDir", "archiveTransfers", "noAgentIcons",
		"noCommandBar", "noCommandBarPaths", "noCommandBarHistory", "noCommandBarCommands", "noServerHistory",
		"terminalHighlight", // the keywords highlighted, a preference of the user's
		"alertRules",        // the limits alerts watch, by host
		"desktop",           // but a wallpaper image of this device's own: see deviceDesktop
	}
	localSettings = []string{
		"tunnelManager",
		"lockEnabled", "lockIdleMinutes", "lockOnMinimize",
		"sidebarWidth", "monitorPercent", "terminalPercent", "treeWidth",
		"procListPercent", "procFieldsPercent", "netListPercent",
		"monitorHidden", // what this device's monitor shows, as the pane sizes
		"dockerCtrHidden", "tunnelLayout",
		"bottomPanelHidden", "sidebarHidden", "bottomPanelSide", "rightPanelWidth",
		"monitorSide", "rightMonitorPercent",
		// The command editor's layout and options, with its text in a
		// file of this device's own.
		"commandEditorShown", "commandEditorWidth", "commandEditorPercent",
		"commandEditorNoEnter", "commandEditorClear",
		"codeEditorFontSize",
		"termBackground", // a file in this device's config folder
		"localShell",     // a program of this device's, whose path differs on others
		"sshAgent",       // this device's agent, a socket or pipe of its own
		"x11Display",
		"downloadDir", "askDownloadDir",
		"terminalRecording", // its folder is this device's
		"sync",
		"account", // who signed in here, and the account's sync
		// Agreeing to download the location data, or to send the
		// server's peers to an online service, is each device's own:
		// the data is downloaded on each, over its own network, and a
		// work computer may not send what a home one may.
		"geoLocations", "geoLocationsV6", "geoOnline",
		"dockerHubSearch",
		"rdpUseOpenH264", // the download and the user's opt-in are local
		// The left panel's page and the folders open in its tree are
		// where this device's window was left, as the pane sizes.
		"leftPanelPage", "connectionTreeExpanded", "managerTreeExpanded",
		// Whether the assistant uses the API or a command-line tool, and
		// which, is each device's choice; the API's settings sync as "ai",
		// for any device to switch to.
		"aiCli", "aiCurrent",
	}
)

// portable says whether a synced setting's value means the same on
// another device: an icon theme installed from a VSIX or found in an
// editor's extensions is not, and stays on this device.
func portable(key string, v json.RawMessage) bool {
	if key != "fileIconTheme" {
		return true
	}
	var name string
	json.Unmarshal(v, &name)
	return name == "" || name == "minimal" || strings.HasPrefix(name, "bundled:")
}

// deviceWallpaper says whether a desktop wallpaper is an image copied
// into this device's config folder, which other devices lack: a built-in
// one or a color is the same everywhere.
func deviceWallpaper(w string) bool {
	return w != "" && !strings.HasPrefix(w, "builtin:") && !strings.HasPrefix(w, "color:")
}

// deviceDesktop is the desktop setting v without what stays on this
// device: a wallpaper image of its own, and each host's server browser
// (a kernel or a program of this computer's).
func deviceDesktop(v json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(v, &m) != nil {
		return v
	}
	changed := false
	var w string
	json.Unmarshal(m["wallpaper"], &w)
	if deviceWallpaper(w) {
		delete(m, "wallpaper")
		changed = true
	}
	var hosts map[string]map[string]json.RawMessage
	if json.Unmarshal(m["hosts"], &hosts) == nil {
		for id, host := range hosts {
			if _, ok := host["browser"]; !ok {
				continue
			}
			delete(host, "browser")
			if len(host) == 0 {
				delete(hosts, id)
			}
			changed = true
		}
		if len(hosts) == 0 {
			delete(m, "hosts")
		} else if data, err := json.Marshal(hosts); err == nil {
			m["hosts"] = data
		}
	}
	if !changed {
		return v
	}
	out, _ := json.Marshal(m)
	return out
}

// SyncedSettings are the settings of s that are synced, by key. A
// setting at its default has no key, as in settings.json.
func SyncedSettings(s Settings) map[string]json.RawMessage {
	all := settingsMap(s)
	out := map[string]json.RawMessage{}
	for _, k := range syncedSettings {
		if v, ok := all[k]; ok && portable(k, v) {
			if k == "desktop" {
				v = deviceDesktop(v)
			}
			out[k] = v
		}
	}
	return out
}

// WithSyncedSettings is s with its synced settings replaced by synced: a
// key missing from synced is that setting's default. A setting of s
// that is not portable is kept, as it was not synced.
func WithSyncedSettings(s Settings, synced map[string]json.RawMessage) Settings {
	all := settingsMap(s)
	for _, k := range syncedSettings {
		if v, ok := all[k]; ok && !portable(k, v) {
			continue
		}
		delete(all, k)
		if v, ok := synced[k]; ok && portable(k, v) {
			all[k] = v
		}
	}
	data, _ := json.Marshal(all)
	var out Settings
	if err := json.Unmarshal(data, &out); err != nil {
		return s
	}
	// A wallpaper image of this device's own stays, unless the synced
	// desktop chose another wallpaper of its own.
	if s.Desktop != nil && deviceWallpaper(s.Desktop.Wallpaper) {
		var synced struct {
			Wallpaper *string `json:"wallpaper"`
		}
		json.Unmarshal(all["desktop"], &synced)
		if synced.Wallpaper == nil {
			if out.Desktop == nil {
				out.Desktop = &DesktopSettings{}
			}
			out.Desktop.Wallpaper = s.Desktop.Wallpaper
		}
	}
	// Each host's server browser is this device's, whatever came.
	keepDeviceBrowsers(s.Desktop, &out)
	// A device of before may have sent the one API of before.
	if out.AI != nil {
		out.AI.Normalize()
	}
	return out
}

func keepDeviceBrowsers(local *DesktopSettings, out *Settings) {
	if out.Desktop != nil {
		for id, host := range out.Desktop.Hosts {
			if host.Browser != "" {
				host.Browser = ""
				out.Desktop.Hosts[id] = host
			}
		}
	}
	if local == nil {
		return
	}
	for id, host := range local.Hosts {
		if host.Browser == "" {
			continue
		}
		if out.Desktop == nil {
			out.Desktop = &DesktopSettings{}
		}
		if out.Desktop.Hosts == nil {
			out.Desktop.Hosts = make(map[string]DesktopHost)
		}
		kept := out.Desktop.Hosts[id]
		kept.Browser = host.Browser
		out.Desktop.Hosts[id] = kept
	}
}

func settingsMap(s Settings) map[string]json.RawMessage {
	data, _ := json.Marshal(s)
	m := map[string]json.RawMessage{}
	json.Unmarshal(data, &m)
	return m
}

// SyncState is what this device keeps of its last sync, in
// sync-state.json.
type SyncState struct {
	// Remote is SyncSettings.Remote of where it synced.
	Remote string `json:"remote,omitempty"`
	// Base is the remote file as it was after the sync, still
	// encrypted: what the next sync compares both sides with.
	Base []byte `json:"base,omitempty"`
	// At is when it synced; Device is the device that wrote the file it
	// read, "" when this one wrote it first.
	At     time.Time `json:"at,omitzero"`
	Device string    `json:"device,omitempty"`
	// Secrets says whether this device included its saved passwords in
	// that sync, so that Base's passwords are its own.
	Secrets       bool `json:"secrets,omitempty"`
	RestorePaused bool `json:"restorePaused,omitempty"`
	// KeyFiles are the keys of the private key files this device had at
	// that sync (cloudsync.Request.HeldKeyFiles).
	KeyFiles []string `json:"keyFiles,omitempty"`
}

// SyncStateName is the Sync page's state file.
const SyncStateName = "sync-state.json"

// LoadSyncState reads sync-state.json: zero when there is none.
func LoadSyncState() SyncState { return LoadSyncStateFile(SyncStateName) }

// SaveSyncState writes sync-state.json.
func SaveSyncState(st SyncState) error { return SaveSyncStateFile(SyncStateName, st) }

// LoadSyncStateFile reads the state file of a sync, by its name in the
// config folder: zero when there is none.
func LoadSyncStateFile(name string) SyncState {
	var st SyncState
	if data, err := os.ReadFile(filepath.Join(Dir(), name)); err == nil {
		json.Unmarshal(data, &st)
	}
	return st
}

// SaveSyncStateFile writes the state file of a sync.
func SaveSyncStateFile(name string, st SyncState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(Dir(), name), append(data, '\n'))
}

// ForgetSyncSecrets has the Sync page's and the account's sync states no
// longer hold that their bases are this device's passwords, as when the
// credential store starts empty: the next sync then brings the remote's
// passwords back here, where it would otherwise take each one the store
// lacks for one deleted here, and delete it everywhere.
func ForgetSyncSecrets() error {
	for _, name := range []string{SyncStateName, AccountSyncStateName} {
		st := LoadSyncStateFile(name)
		if !st.Secrets && st.KeyFiles == nil {
			continue
		}
		st.Secrets, st.KeyFiles = false, nil
		if err := SaveSyncStateFile(name, st); err != nil {
			return err
		}
	}
	return nil
}

// DeleteSyncStateFile removes the state file of a sync.
func DeleteSyncStateFile(name string) error {
	err := os.Remove(filepath.Join(Dir(), name))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// HostsBeforeSyncName is the copy of hosts.json kept, next to it, before
// a sync changes it.
const HostsBeforeSyncName = "hosts.before-sync.json"

// BackupHostsBeforeSync copies s to HostsBeforeSyncName, replacing the
// last copy.
func BackupHostsBeforeSync(s *Store) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(Dir(), HostsBeforeSyncName), append(data, '\n'))
}
