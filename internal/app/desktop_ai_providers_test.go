package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"finallyshell/internal/ai"
	"finallyshell/internal/aicli"
	"finallyshell/internal/config"
	"finallyshell/locales"
)

// aiTestPreset is the preset of id.
func aiTestPreset(t *testing.T, id string) ai.Preset {
	t.Helper()
	for _, p := range ai.Presets() {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("no preset %q", id)
	return ai.Preset{}
}

// TestAIProvidersPage adds providers from presets, names one, gives it the
// Claude protocol and a key, saves, switches between them on the page and
// removes one: the settings keep them, each key under its own provider,
// and the one shown on saving is this device's.
func TestAIProvidersPage(t *testing.T) {
	a, platform, _, _ := desktopTestApp(t)
	a.openAIOptions()
	options := platform.show(t, WindowOptions)
	options.SetSize(820, 1300)
	options.Frame()
	state := a.ai.options
	if !options.HasText(locales.AiProvidersEmpty()) {
		t.Fatalf("no providers yet: %q", options.Texts())
	}
	// Magpie, from the menu.
	aiTestClick(t, options, locales.AiProviderAdd())
	magpie := aiTestPreset(t, "magpie")
	if err := options.ChooseMenuItem(magpie.Label + " · " + locales.AiProtocolOpenAI()); err != nil {
		t.Fatalf("%v; menu %q", err, options.Menu())
	}
	options.Frame()
	if state.endpoint != magpie.Endpoint || state.preset != "magpie" || state.protocol != ai.ProtocolOpenAI {
		t.Fatalf("magpie: %q %q %q", state.endpoint, state.preset, state.protocol)
	}
	state.draft.Model = "gpt-local"
	// A Claude relay, named, with a key.
	state.addProvider(aiTestPreset(t, "custom"))
	options.Frame()
	state.name, state.protocol, state.endpoint, state.key = "Relay", ai.ProtocolAnthropic, "https://relay.example.com/v1", "relay-fixture-key"
	state.draft.Model, state.others = "claude-opus", "claude-sonnet"
	options.Frame()
	saveShot(t, options, "ai-providers.png")
	aiTestClick(t, options, locales.AiSave())
	platform.until(t, "saved", func() bool { return !state.writing })
	s := a.aiSettings()
	if state.failed || len(s.Providers) != 2 {
		t.Fatalf("saved %+v; status %q", s.Providers, state.status)
	}
	relay := s.Providers[1]
	if relay.Name != "Relay" || relay.Protocol != ai.ProtocolAnthropic || relay.Model != "claude-opus" || !slices.Equal(relay.Models, []string{"claude-sonnet"}) ||
		s.Providers[0].Preset != "magpie" || s.Providers[0].Model != "gpt-local" || s.Providers[0].ID == relay.ID {
		t.Fatalf("providers %+v", s.Providers)
	}
	if a.settings.AICurrent != relay.ID {
		t.Fatalf("this device's provider %q, want %q", a.settings.AICurrent, relay.ID)
	}
	if key, ok, _ := platform.SecretGet(aiProviderSecret(relay.ID)); !ok || key != "relay-fixture-key" {
		t.Fatalf("the relay's key: %q %v", key, ok)
	}
	if _, ok, _ := platform.SecretGet(aiProviderSecret(s.Providers[0].ID)); ok {
		t.Fatal("the relay's key went to Magpie too")
	}
	// The page shows each provider by its name and protocol.
	options.Frame()
	if !options.HasText("Relay · " + locales.AiProtocolAnthropic()) {
		t.Fatalf("the providers' menu: %q", options.Texts())
	}
	// Removed and saved, it is gone, with Magpie this device's.
	state.removeProvider()
	options.Frame()
	if !strings.Contains(state.status, "Relay") || state.id != s.Providers[0].ID {
		t.Fatalf("removed: %q, showing %q", state.status, state.id)
	}
	aiTestClick(t, options, locales.AiSave())
	platform.until(t, "saved again", func() bool { return !state.writing })
	if s := a.aiSettings(); len(s.Providers) != 1 || s.Providers[0].Preset != "magpie" || a.settings.AICurrent != s.Providers[0].ID {
		t.Fatalf("after removing: %+v, current %q", s.Providers, a.settings.AICurrent)
	}
}

// TestDesktopAISwitchProvider has a conversation of a device on its
// command-line tool switch, in the window's top bar, to a Claude provider
// and one of its models, then back to the tool: each question goes where
// the conversation is, and a conversation reopened goes on with its own.
func TestDesktopAISwitchProvider(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	var keys []string
	claude := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies, keys = append(bodies, r.URL.Path+" "+string(body)), append(keys, r.Header.Get("x-api-key"))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{}}\n\n"+
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n"+
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello from Claude.\"}}\n\n"+
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n"+
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	}))
	defer claude.Close()
	ct := newAICLITest(t, func(_ *fakeCLI, _ context.Context, _ string, event func(aicli.Event)) error {
		event(aicli.Event{Kind: aicli.EventText, Text: "From the tool."})
		return nil
	}, nil)
	relay := config.AIProvider{ID: "relay", Name: "Relay", Protocol: ai.ProtocolAnthropic, Endpoint: claude.URL + "/v1", Model: "claude-opus", Models: []string{"claude-sonnet"}}
	ct.a.settings.AI.Providers = append(ct.a.settings.AI.Providers, relay)
	ct.platform.SecretSet(aiProviderSecret("relay"), "relay-fixture-key")
	tt := ct.platform.tt
	tt.Frame()
	// The device's default is its tool.
	if route := ct.a.aiRouteOf(ct.state); route.cli == nil {
		t.Fatalf("the device's default: %+v", route)
	}
	// Claude, from the top bar, then its other model.
	aiTestClick(t, tt, locales.AiProvider()+": Claude Code")
	if menu := tt.Menu(); !slices.Contains(menu, "Relay · "+locales.AiProtocolAnthropic()) || !slices.Contains(menu, locales.AiLocalCLI("Claude Code")) {
		t.Fatalf("the providers' menu %q", menu)
	}
	if err := tt.ChooseMenuItem("Relay · " + locales.AiProtocolAnthropic()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	aiTestClick(t, tt, locales.DesktopAIModel()+": claude-opus")
	if err := tt.ChooseMenuItem("claude-sonnet"); err != nil {
		t.Fatalf("%v; menu %q", err, tt.Menu())
	}
	tt.Frame()
	saveShot(t, tt, "ai-switch-provider.png")
	ct.ask("which model are you?")
	ct.platform.until(t, "Claude's reply", func() bool { return ct.state.cancel == nil })
	mu.Lock()
	got, key := slices.Clone(bodies), slices.Clone(keys)
	mu.Unlock()
	if len(got) != 1 || !strings.HasPrefix(got[0], "/v1/messages ") || !strings.Contains(got[0], `"model":"claude-sonnet"`) || key[0] != "relay-fixture-key" {
		t.Fatalf("Claude got %q with keys %q; status %q", got, key, ct.state.status)
	}
	messages := ct.state.chat.Messages
	if last := messages[len(messages)-1]; last.Text != "Hello from Claude." || last.Model != "claude-sonnet" {
		t.Fatalf("the reply %+v", last)
	}
	if ct.fake(0) != nil {
		t.Fatal("the tool was asked")
	}
	chat := ct.state.chat
	if chat.Provider != "relay" || chat.Model != "claude-sonnet" {
		t.Fatalf("the conversation keeps %q %q", chat.Provider, chat.Model)
	}
	// A new conversation is on the device's default again; the earlier one,
	// reopened, on Claude.
	ct.a.desktopAIOpenChat(ct.window, nil)
	fresh := ct.window.state.(*desktopAIState)
	if route := ct.a.aiRouteOf(fresh); route.cli == nil {
		t.Fatalf("a new conversation: %+v", route)
	}
	ct.a.desktopAIOpenChat(ct.window, chat)
	back := ct.window.state.(*desktopAIState)
	if route := ct.a.aiRouteOf(back); route.provider.ID != "relay" || route.model != "claude-sonnet" {
		t.Fatalf("reopened: %+v", route)
	}
	// Back to the tool, in that conversation: the question goes to it.
	ct.a.desktopAIUse(back, config.AICurrentCLI)
	ct.state = back
	ct.ask("and now?")
	ct.platform.until(t, "the tool's reply", func() bool { return back.cancel == nil })
	if f := ct.fake(0); f == nil || f.promptCount() != 1 {
		t.Fatalf("the tool was not asked; status %q", back.status)
	}
	mu.Lock()
	n := len(bodies)
	mu.Unlock()
	if n != 1 {
		t.Fatalf("Claude was asked %d times", n)
	}
}
