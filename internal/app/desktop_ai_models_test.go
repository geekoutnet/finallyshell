package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"finallyshell/internal/config"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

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
	if s.Model != "claude-fable-5-2" || !slices.Equal(s.Models, []string{"gpt-6.2-sol", "gemini-4-hydrogen-xhigh", "my-local-model"}) {
		t.Fatalf("saved %q %q; status %q", s.Model, s.Models, state.status)
	}
	// The conversation switches among exactly them.
	window := a.desktopOpen(session, appAI, nil)
	tester.Frame()
	ai := window.state.(*desktopAIState)
	var picked []string
	for _, m := range append([]string{s.Model}, s.Models...) {
		if s.HasModel(m) {
			picked = append(picked, m)
		}
	}
	if len(picked) != 4 || s.HasModel("gpt-6.2-astra") || aiModelOf(s, ai) != "claude-fable-5-2" {
		t.Fatalf("picker %q", picked)
	}
	_ = config.AISettings{}
	_ = strings.TrimSpace
}
