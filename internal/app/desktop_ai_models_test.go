package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"finallyshell/internal/config"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func TestAIMagpiePreset(t *testing.T) {
	a, platform, _, _ := desktopTestApp(t)
	a.openAIOptions()
	options := platform.show(t, WindowOptions)
	options.SetSize(820, 1300)
	options.Frame()
	aiTestClick(t, options, locales.AiProviderAdd())
	if err := options.ChooseMenuItem("Magpie API · " + locales.AiProtocolOpenAI()); err != nil {
		t.Fatalf("%v; menu %q", err, options.Menu())
	}
	options.Frame()
	state := a.ai.options
	const endpoint = "http://127.0.0.1:3425/v1"
	if state.preset != "magpie" || state.endpoint != endpoint {
		t.Fatalf("preset: %q %q", state.preset, state.endpoint)
	}
	magpie := state.id
	platform.SecretSet(aiProviderSecret(magpie), "fixture-local-key")
	var auth atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		if r.URL.Path != "/gateway/v1/models" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `{"data":[{"id":"override-model"}]}`)
	}))
	defer server.Close()
	// Another provider: Magpie's key stays with Magpie.
	state.draft.Model = "gpt-local"
	state.addProvider(aiTestPreset(t, "custom"))
	state.endpoint = server.URL + "/gateway/v1"
	options.Frame()
	aiTestClick(t, options, locales.AiFetchModels())
	platform.until(t, "models from the other provider", func() bool { return state.cancel == nil })
	if state.failed || auth.Load() != "" {
		t.Fatalf("Magpie's key went with another provider: %q; %q", auth.Load(), state.status)
	}
	state.key = "fixture-override-key"
	options.Frame()
	aiTestClick(t, options, locales.AiFetchModels())
	platform.until(t, "models with the key typed", func() bool { return state.cancel == nil })
	if state.failed || !slices.Equal(state.models, []string{"override-model"}) || auth.Load() != "Bearer fixture-override-key" {
		t.Fatalf("typed key: %v; %q; Authorization %q", state.models, state.status, auth.Load())
	}
	aiMakeDefault(state, "override-model")
	options.Frame()
	aiTestClick(t, options, locales.AiSave())
	platform.until(t, "saved", func() bool { return !state.writing })
	got := a.aiSettings()
	if len(got.Providers) != 2 || got.Providers[0].Endpoint != endpoint || got.Providers[1].Endpoint != state.endpoint || got.Providers[1].Model != "override-model" {
		t.Fatalf("saved %+v; status %q", got.Providers, state.status)
	}
	if key, _, _ := platform.SecretGet(aiProviderSecret(magpie)); key != "fixture-local-key" {
		t.Fatalf("Magpie's key became %q", key)
	}
}

// TestAIModelsList fetches the provider's models, ticks those to switch
// among, makes one the default and saves: the conversation's model picker
// lists exactly them.
func TestAIModelsList(t *testing.T) {
	a, platform, tester, session := desktopTestApp(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			io.WriteString(w, `{"data":[{"id":"gpt-6.2-sol"},{"id":"gpt-6.2-astra"},{"id":"gemini-4-hydrogen-xhigh"},{"id":"claude-fable-5-2"},{"id":"glm-5.3"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	a.openAIOptions()
	options := platform.show(t, WindowOptions)
	options.SetSize(820, 1300)
	platform.SetLocale("zh-Hans")
	state := a.ai.options
	state.addProvider(aiTestPreset(t, "custom"))
	state.endpoint, state.key, state.draft.Model = server.URL+"/v1", "fake-fixture-key", "gpt-6.2-sol"
	options.Frame()
	if !options.HasText(locales.AiModelsEmpty()) && !options.HasText("gpt-6.2-sol") {
		t.Fatal("no list")
	}
	aiTestClick(t, options, locales.AiFetchModels())
	platform.until(t, "the models", func() bool { return state.cancel == nil })
	options.Frame()
	for _, model := range []string{"gpt-6.2-astra", "gemini-4-hydrogen-xhigh", "glm-5.3"} {
		if !options.HasText(model) {
			t.Fatalf("%s is not listed; status %q", model, state.status)
		}
	}
	if !options.HasText(locales.AiModelsCount(1, 5)) {
		t.Fatalf("count: %q", options.Texts())
	}
	// Tick two.
	for _, model := range []string{"gemini-4-hydrogen-xhigh", "claude-fable-5-2"} {
		box, ok := options.AccessByRole(ui.RoleCheckBox, model)
		if !ok {
			t.Fatalf("no box for %s", model)
		}
		options.ClickAt(box.Bounds.X+8, box.Bounds.Y+box.Bounds.H/2)
		options.Frame()
	}
	if got := aiChosenModels(state); !slices.Equal(got, []string{"gpt-6.2-sol", "gemini-4-hydrogen-xhigh", "claude-fable-5-2"}) {
		t.Fatalf("chosen %q", got)
	}
	// The default's box cannot be unticked; another becomes the default.
	if box, ok := options.AccessByRole(ui.RoleCheckBox, "gpt-6.2-sol"); !ok || !box.Disabled {
		t.Fatal("the default's box can be unticked")
	}
	aiMakeDefault(state, "claude-fable-5-2")
	options.Frame()
	// Filter.
	state.modelQuery = "glm"
	options.Frame()
	if options.HasText("gpt-6.2-astra") || !options.HasText("glm-5.3") {
		t.Fatal("the filter does not filter")
	}
	state.modelQuery = ""
	// One added by its ID.
	state.newModel = "my-local-model"
	options.Frame()
	aiTestClick(t, options, locales.AiModelAdd())
	options.Frame()
	saveShot(t, options, "ai-models-list.png")
	aiTestClick(t, options, locales.AiSave())
	platform.until(t, "saved", func() bool { return !state.writing })
	s := a.aiSettings()
	if len(s.Providers) != 1 {
		t.Fatalf("saved %+v; status %q", s.Providers, state.status)
	}
	p := s.Providers[0]
	if p.Model != "claude-fable-5-2" || !slices.Equal(p.Models, []string{"gpt-6.2-sol", "gemini-4-hydrogen-xhigh", "my-local-model"}) {
		t.Fatalf("saved %q %q; status %q", p.Model, p.Models, state.status)
	}
	// The conversation switches among exactly them.
	window := a.desktopOpen(session, appAI, nil)
	tester.Frame()
	ai := window.state.(*desktopAIState)
	var picked []string
	for _, m := range append([]string{p.Model}, p.Models...) {
		if p.HasModel(m) {
			picked = append(picked, m)
		}
	}
	if len(picked) != 4 || p.HasModel("gpt-6.2-astra") || a.aiRouteOf(ai).model != "claude-fable-5-2" {
		t.Fatalf("picker %q", picked)
	}
	_ = config.AISettings{}
	_ = strings.TrimSpace
}
