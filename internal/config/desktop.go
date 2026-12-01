package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const desktopWallpaperPrefix = "desktop-wallpaper-"

func DesktopWallpaperPath(name string) (string, error) {
	if !strings.HasPrefix(name, desktopWallpaperPrefix) || filepath.Base(name) != name || strings.ContainsAny(name, "/\\:\x00\r\n") {
		return "", ErrNoBackground
	}
	return filepath.Join(Dir(), name), nil
}

func SaveDesktopWallpaper(data []byte, src string) (string, error) {
	ext := strings.ToLower(filepath.Ext(src))
	if !slices.Contains([]string{".png", ".jpg", ".jpeg", ".gif", ".webp"}, ext) {
		ext = ".img"
	}
	name := fmt.Sprintf("%s%d%s", desktopWallpaperPrefix, time.Now().UnixNano(), ext)
	return name, writeFileAtomic(filepath.Join(Dir(), name), data)
}

func RemoveDesktopWallpaper(name string) {
	if file, err := DesktopWallpaperPath(name); err == nil {
		_ = os.Remove(file)
	}
}

// DesktopSettings is the desktop mode's settings (internal/app/desktop*.go):
// how the desktop looks and behaves, and each host's own layout. It is
// this device's own (localSettings): the wallpaper is a file in this
// device's config folder. Settings keeps a pointer to it, replaced and
// never changed through, so that Settings stays comparable.
type DesktopSettings struct {
	// Wallpaper is the desktop's background: "" for the default built-in
	// one, "builtin:<id>" for another built-in one, "color:#rrggbb" for a
	// plain color, or the name of an image copied into the config folder
	// (png, jpg, gif or webp).
	Wallpaper string `json:"wallpaper,omitempty"`
	// SingleClick opens desktop icons with one click instead of two.
	SingleClick bool `json:"singleClick,omitempty"`
	// StackWindows opens an app's new windows on top of each other
	// instead of cascading them.
	StackWindows bool `json:"stackWindows,omitempty"`
	// CoverDock lets maximized windows cover the dock (full-screen mode)
	// instead of leaving it visible.
	CoverDock bool `json:"coverDock,omitempty"`
	// HideServerInfo folds the server's details on the right of the
	// desktop to the server's name.
	HideServerInfo bool `json:"hideServerInfo,omitempty"`
	// IconSize is the desktop icons' size: "" for medium, "small" or
	// "large".
	IconSize string `json:"iconSize,omitempty"`
	// Pinned are the IDs of the apps pinned to the dock, in order; nil
	// for the default ones.
	Pinned *[]string `json:"pinned,omitempty"`
	// Hosts is each host's own desktop, by Host.ID.
	Hosts map[string]DesktopHost `json:"hosts,omitempty"`
}

// DesktopHost is one host's desktop: where its icons are, its icon
// folders, and the file manager's favorites, recent places and notes.
type DesktopHost struct {
	// Icons are the desktop's icons the user moved or added, in order; nil
	// for the default layout.
	Icons           []DesktopIcon `json:"icons,omitempty"`
	IconsConfigured bool          `json:"iconsConfigured,omitempty"`
	AutoArrange     bool          `json:"autoArrange,omitempty"`
	// Offered are the apps added to the default desktop after this layout
	// was saved that were put on it once: removed, they stay off.
	Offered []string `json:"offered,omitempty"`
	// Folders are the desktop's icon folders.
	Folders []DesktopFolder `json:"folders,omitempty"`
	// Favorites are the file manager's favorite folders (absolute paths).
	Favorites []string `json:"favorites,omitempty"`
	// Recent are the files and folders opened last, newest first.
	Recent []string `json:"recent,omitempty"`
	// Notes are the notes the user wrote on files, by absolute path.
	Notes map[string]string `json:"notes,omitempty"`
	// Browser is the server browser this host uses: "kernel:<kind>" for a
	// downloaded browser kernel (chrome, firefox or camoufox), the
	// absolute path of a browser installed on this computer, or "" for
	// the first one found. It stays on this device: sync leaves it out
	// (deviceDesktop) and keeps it (WithSyncedSettings).
	Browser string `json:"browser,omitempty"`
	// LastMode is the mode the host's session was last left in, "desktop"
	// or "" for the terminal, for a host whose EntryMode is EntryLast.
	LastMode string `json:"lastMode,omitempty"`
}

// DesktopSharedLayout is the key in DesktopSettings.Hosts of the shared
// desktop layout: the icons, folders and arrangement of every host that
// has no layout of its own. It is an entry like a host's, so that an
// older version, which knows only hosts, keeps it when it saves and syncs.
const DesktopSharedLayout = "*"

// HasOwnLayout reports whether h has a desktop layout of its own, rather
// than using the shared one.
func (h DesktopHost) HasOwnLayout() bool {
	return h.IconsConfigured || h.Icons != nil || len(h.Folders) > 0
}

// DesktopIcon is an icon on the desktop: an app, a folder of icons, or a
// shortcut to a remote path, at a cell of the desktop's grid.
type DesktopIcon struct {
	// App is the app's ID, "folder:<id>" for an icon folder, or
	// "path:<absolute path>" for a shortcut to a remote file or folder.
	App string `json:"app"`
	// Col and Row are the cell of the grid, from the top left; -1 places
	// it in the first free cell.
	Col int `json:"col"`
	Row int `json:"row"`
	// Folder is the ID of the icon folder it is in, "" on the desktop.
	Folder string `json:"folder,omitempty"`
}

// DesktopFolder is an icon folder on the desktop.
type DesktopFolder struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// AISettings is the AI assistant's settings (internal/app/desktop_ai*.go).
// The API keys are in the system's credential store, never here.
type AISettings struct {
	// Providers are the APIs the assistant can use, each named; which one
	// this device uses is its own (Settings.AICurrent), and a conversation
	// switches among them.
	Providers []AIProvider `json:"providers,omitempty"`
	// Provider, Endpoint, Model and Models are the one API of the settings
	// of before (2.0.53 and earlier): Normalize makes them a provider.
	Provider string   `json:"provider,omitempty"`
	Endpoint string   `json:"endpoint,omitempty"`
	Model    string   `json:"model,omitempty"`
	Models   []string `json:"models,omitempty"`
	// SystemPrompt is added before the assistant's own instructions.
	SystemPrompt string `json:"systemPrompt,omitempty"`
	// SendContext lets the assistant send the server's OS, the current
	// folder and the last lines of the terminal with a question.
	SendContext bool `json:"sendContext,omitempty"`
	// ContextTokens is how much of a conversation the model gets, in
	// tokens: 0 for the default (ai.DefaultContextTokens). Past it, the
	// earlier part of the conversation is summarized.
	ContextTokens int `json:"contextTokens,omitempty"`
	// DenyCommands are regular expressions: a command the model calls that
	// matches one is never run, whatever else would let it.
	DenyCommands []string `json:"denyCommands,omitempty"`
	// NoServerProfile keeps the server profile (what the server is and
	// runs, read once per connection) from going with the questions.
	NoServerProfile bool `json:"noServerProfile,omitempty"`
}

// Equal reports whether s and o are the same settings.
func (s AISettings) Equal(o AISettings) bool {
	return slices.EqualFunc(s.Providers, o.Providers, AIProvider.Equal) &&
		s.Provider == o.Provider && s.Endpoint == o.Endpoint && s.Model == o.Model && slices.Equal(s.Models, o.Models) &&
		s.SystemPrompt == o.SystemPrompt && s.SendContext == o.SendContext && s.ContextTokens == o.ContextTokens &&
		slices.Equal(s.DenyCommands, o.DenyCommands) &&
		s.NoServerProfile == o.NoServerProfile
}

// ProviderByID is the provider with id, nil for none.
func (s AISettings) ProviderByID(id string) *AIProvider {
	for i := range s.Providers {
		if s.Providers[i].ID == id {
			return &s.Providers[i]
		}
	}
	return nil
}

// AILegacyProviderID is the ID of the provider the one API of the
// settings of before becomes: its key is still the endpoint's.
const AILegacyProviderID = "default"

// Normalize makes the one API of the settings of before (Endpoint and its
// models) a provider, in front of any others, and clears those fields.
func (s *AISettings) Normalize() {
	if s.Endpoint == "" {
		s.Provider, s.Model, s.Models = "", "", nil
		return
	}
	if s.ProviderByID(AILegacyProviderID) == nil {
		p := AIProvider{ID: AILegacyProviderID, Preset: s.Provider, Endpoint: s.Endpoint, Model: s.Model, Models: s.Models}
		s.Providers = append([]AIProvider{p}, s.Providers...)
	}
	s.Provider, s.Endpoint, s.Model, s.Models = "", "", "", nil
}

// AIProvider is an API the assistant can use: an OpenAI-compatible one
// (chat completions or responses) or Anthropic's Messages API, at its base
// URL, with its models. Its key is in the credential store, by its ID.
type AIProvider struct {
	// ID names it in the settings and the credential store; it never
	// changes.
	ID string `json:"id"`
	// Name is the user's name for it, "" for its preset's.
	Name string `json:"name,omitempty"`
	// Preset is the preset it was made from ("openai", "anthropic",
	// "custom"...).
	Preset string `json:"preset,omitempty"`
	// Protocol is how it is spoken to: "" for OpenAI's chat completions,
	// "responses" for OpenAI's Responses API, "anthropic" for Anthropic's
	// Messages API (ai.Protocol*).
	Protocol string `json:"protocol,omitempty"`
	// Endpoint is its base URL, such as https://api.openai.com/v1.
	Endpoint string `json:"endpoint,omitempty"`
	// Model is the default model's name, which new conversations use.
	Model string `json:"model,omitempty"`
	// Models are the other models a conversation can switch to.
	Models []string `json:"models,omitempty"`
}

// Equal reports whether p and o are the same provider.
func (p AIProvider) Equal(o AIProvider) bool {
	return p.ID == o.ID && p.Name == o.Name && p.Preset == o.Preset && p.Protocol == o.Protocol &&
		p.Endpoint == o.Endpoint && p.Model == o.Model && slices.Equal(p.Models, o.Models)
}

// HasModel reports whether model is the default model or one of the
// others.
func (p AIProvider) HasModel(model string) bool {
	return model != "" && (model == p.Model || slices.Contains(p.Models, model))
}

// AICLISettings has the AI assistant use a coding agent's command-line
// tool (internal/aicli), logged in on its own, in place of an API; the
// rest of AISettings (the system prompt, what goes with questions, the
// rules) still applies. It stays on this device, as Settings.AICurrent.
type AICLISettings struct {
	// Agent is the tool, an aicli.Known ID ("claude", "codex", "agy",
	// "opencode", ...) or "custom" for Command; "" for the API.
	Agent string `json:"agent,omitempty"`
	// Path is the tool's program where it is not found by itself.
	Path string `json:"path,omitempty"`
	// Command is the custom tool's command line, speaking the Agent
	// Client Protocol on its stdin and stdout ("kimi --acp").
	Command string `json:"command,omitempty"`
	// Model is the model new conversations use, "" for the tool's default.
	Model string `json:"model,omitempty"`
}

// On reports whether the assistant uses a command-line tool.
func (s *AICLISettings) On() bool { return s != nil && s.Agent != "" }
