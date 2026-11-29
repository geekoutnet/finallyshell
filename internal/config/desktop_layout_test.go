package config

import (
	"encoding/json"
	"testing"
)

// An older version knows hosts' layouts but not the shared layout or the
// mode used last: saving and syncing what it read keeps the shared layout,
// an entry of hosts like any other.
func TestDesktopSharedLayoutSurvivesOlderVersions(t *testing.T) {
	type oldHost struct {
		Icons           []DesktopIcon   `json:"icons,omitempty"`
		IconsConfigured bool            `json:"iconsConfigured,omitempty"`
		AutoArrange     bool            `json:"autoArrange,omitempty"`
		Folders         []DesktopFolder `json:"folders,omitempty"`
		Favorites       []string        `json:"favorites,omitempty"`
		Browser         string          `json:"browser,omitempty"`
	}
	type oldDesktop struct {
		Wallpaper string             `json:"wallpaper,omitempty"`
		Hosts     map[string]oldHost `json:"hosts,omitempty"`
	}
	shared := DesktopHost{
		Icons:           []DesktopIcon{{App: "folder:preset-apps", Col: -1, Row: -1}, {App: "srv-docker", Col: -1, Row: -1, Folder: "preset-apps"}},
		Folders:         []DesktopFolder{{ID: "preset-apps", Name: "Apps"}},
		IconsConfigured: true,
	}
	s := Settings{Desktop: &DesktopSettings{Hosts: map[string]DesktopHost{
		DesktopSharedLayout: shared,
		"h1":                {LastMode: "desktop", Favorites: []string{"/srv"}},
	}}}
	// Through sync, as this version sends it.
	synced := SyncedSettings(s)
	// Read and written back by the older version.
	var old oldDesktop
	if err := json.Unmarshal(synced["desktop"], &old); err != nil {
		t.Fatal(err)
	}
	back, err := json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	got := WithSyncedSettings(Settings{}, map[string]json.RawMessage{"desktop": back})
	if got.Desktop == nil {
		t.Fatal("desktop lost")
	}
	h, ok := got.Desktop.Hosts[DesktopSharedLayout]
	if !ok || !h.HasOwnLayout() || len(h.Icons) != 2 || len(h.Folders) != 1 || h.Icons[1].Folder != "preset-apps" {
		t.Fatalf("shared layout after an older version: %+v", h)
	}
	if h1 := got.Desktop.Hosts["h1"]; h1.HasOwnLayout() || len(h1.Favorites) != 1 {
		t.Fatalf("host after an older version: %+v", h1)
	}
	// This version's own round trip keeps the mode used last.
	if got := WithSyncedSettings(Settings{}, synced); got.Desktop.Hosts["h1"].LastMode != "desktop" {
		t.Fatal("sync lost the mode used last")
	}
}

// The entry mode of a host survives an older version, which keeps the
// keys it does not know.
func TestHostEntryModeKeptByOlderVersions(t *testing.T) {
	h := Host{ID: "a", Name: "web", Addr: "10.0.0.1", User: "root", EntryMode: EntryLast}
	data, err := json.Marshal(&h)
	if err != nil {
		t.Fatal(err)
	}
	var back Host
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.EntryMode != EntryLast {
		t.Fatalf("entry mode %q", back.EntryMode)
	}
	var plain Host
	if err := json.Unmarshal([]byte(`{"id":"b","name":"x","addr":"y","user":"root"}`), &plain); err != nil || plain.EntryMode != EntryTerminal {
		t.Fatalf("default entry mode %q, %v", plain.EntryMode, err)
	}
}

// The one API of before becomes a provider, once; the device's choice of
// provider stays on the device while the providers sync.
func TestAIProvidersMigrateAndSync(t *testing.T) {
	old := AISettings{Provider: "magpie", Endpoint: "http://127.0.0.1:3425/v1", Model: "m1", Models: []string{"m2"}, SystemPrompt: "be brief"}
	old.Normalize()
	want := AIProvider{ID: AILegacyProviderID, Preset: "magpie", Endpoint: "http://127.0.0.1:3425/v1", Model: "m1", Models: []string{"m2"}}
	if len(old.Providers) != 1 || !old.Providers[0].Equal(want) || old.Endpoint != "" || old.Model != "" || old.Models != nil || old.SystemPrompt != "be brief" {
		t.Fatalf("migrated %+v", old)
	}
	again := old
	again.Normalize()
	if !again.Equal(old) {
		t.Fatalf("migrated twice: %+v", again)
	}
	empty := AISettings{SystemPrompt: "x"}
	empty.Normalize()
	if len(empty.Providers) != 0 {
		t.Fatalf("no API made a provider: %+v", empty.Providers)
	}
	// The providers sync; which one a device uses does not.
	claude := AIProvider{ID: "p2", Name: "Relay", Protocol: "anthropic", Endpoint: "https://relay.example.com/v1", Model: "claude-x"}
	here := Settings{AI: &AISettings{Providers: []AIProvider{want, claude}}, AICurrent: "p2"}
	synced := SyncedSettings(here)
	if _, ok := synced["aiCurrent"]; ok {
		t.Fatal("the device's provider is synced")
	}
	got := WithSyncedSettings(Settings{AICurrent: AICurrentCLI}, synced)
	if got.AICurrent != AICurrentCLI || got.AI == nil || len(got.AI.Providers) != 2 || got.AI.ProviderByID("p2") == nil || got.AI.ProviderByID("p2").Protocol != "anthropic" {
		t.Fatalf("synced %+v, current %q", got.AI, got.AICurrent)
	}
	// A device of before sends the one API: it arrives as a provider.
	legacy, _ := json.Marshal(AISettings{Endpoint: "https://api.example.com/v1", Model: "gpt"})
	got = WithSyncedSettings(Settings{}, map[string]json.RawMessage{"ai": legacy})
	if got.AI == nil || len(got.AI.Providers) != 1 || got.AI.Providers[0].Endpoint != "https://api.example.com/v1" || got.AI.Endpoint != "" {
		t.Fatalf("legacy sync: %+v", got.AI)
	}
}

// The assistant's connection, the API or a command-line tool, is each
// device's own: sync neither sends nor replaces it. The API's settings
// sync, for a device to switch to.
func TestAICLIStaysOnDevice(t *testing.T) {
	api := &AISettings{Providers: []AIProvider{{ID: "p1", Endpoint: "https://api.example.com/v1", Model: "m"}}}
	here := Settings{AICLI: &AICLISettings{Agent: "codex", Path: `C:\tools\codex.cmd`, Model: "gpt-x"}, AI: api}
	synced := SyncedSettings(here)
	if v, ok := synced["aiCli"]; ok {
		t.Fatalf("the tool is synced: %s", v)
	}
	if _, ok := synced["ai"]; !ok {
		t.Fatal("the API's settings are not synced")
	}
	model := func(s *AISettings) string {
		if s == nil || len(s.Providers) == 0 {
			return ""
		}
		return s.Providers[0].Model
	}
	// A device on the API stays on it, with the API's settings.
	got := WithSyncedSettings(Settings{}, synced)
	if got.AICLI != nil || model(got.AI) != "m" {
		t.Fatalf("API device: %+v %+v", got.AICLI, got.AI)
	}
	// A device on another tool keeps it, the API's settings there to switch to.
	other := Settings{AICLI: &AICLISettings{Agent: "claude", Path: "/x/claude", Model: "opus"}}
	got = WithSyncedSettings(other, synced)
	if got.AICLI == nil || *got.AICLI != *other.AICLI || model(got.AI) != "m" {
		t.Fatalf("tool device: %+v %+v", got.AICLI, got.AI)
	}
	// A device on a tool keeps it when another device uses the API.
	got = WithSyncedSettings(here, SyncedSettings(Settings{AI: &AISettings{Providers: []AIProvider{{ID: "p1", Endpoint: "https://api.example.com/v1", Model: "n"}}}}))
	if got.AICLI == nil || *got.AICLI != *here.AICLI || model(got.AI) != "n" {
		t.Fatalf("API elsewhere: %+v %+v", got.AICLI, got.AI)
	}
}
