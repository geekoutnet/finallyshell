package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"finallyshell/internal/ai"
	"finallyshell/internal/config"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

const pageAI = "ai"

type aiOptionsState struct {
	draft, base   config.AISettings
	endpoint, key string
	// others are the other models, one per line; deny the rules that
	// forbid commands.
	others, deny    string
	models          []string
	status          string
	failed, writing bool
	cancel          context.CancelFunc
	generation      int
	// cli is the page's choice of a command-line tool in place of the
	// API (desktop_ai_cli_settings.go).
	cli aiCLIOptions
	// modelQuery filters the list of models, newModel is one typed to add
	// (desktop_ai_models.go).
	modelQuery, newModel string
}

func (a *App) aiSettings() config.AISettings {
	if a.settings.AI != nil {
		return *a.settings.AI
	}
	return config.AISettings{}
}

func desktopAISecret(endpoint string) string {
	if parsed, err := ai.BaseURL(endpoint); err == nil {
		endpoint = parsed.String()
	}
	return fmt.Sprintf("ai/endpoint/%x", sha256.Sum256([]byte(endpoint)))
}

func aiValidate(settings config.AISettings, model bool) error {
	if _, err := ai.BaseURL(settings.Endpoint); err != nil {
		return errors.New(locales.AiEndpointInvalid())
	}
	if model && strings.TrimSpace(settings.Model) == "" {
		return errors.New(locales.AiModelMissing())
	}
	if model && len(settings.Model) > 256 {
		return errors.New(locales.AiModelRequired())
	}
	if len(settings.Models) >= aiModelsMax || slices.ContainsFunc(settings.Models, func(m string) bool { return len(m) > 256 }) {
		return errors.New(locales.AiTooManyModels())
	}
	return nil
}

// aiModelList reads the other models, one per line: trimmed, without
// blank lines, repeats or the default model.
func aiModelList(text, def string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && line != def && !slices.Contains(out, line) {
			out = append(out, line)
		}
	}
	return out
}

// aiCredential gives then a client of settings with its key: draftKey
// when there is one, else the key saved for the endpoint, else none, as
// the key is the user's to give.
func (a *App) aiCredential(ctx context.Context, settings config.AISettings, draftKey string, then func(ai.Client, error)) {
	client := ai.Client{Endpoint: settings.Endpoint, Model: strings.TrimSpace(settings.Model)}
	if draftKey != "" {
		client.Key = draftKey
		then(client, ctx.Err())
		return
	}
	secretID := desktopAISecret(settings.Endpoint)
	a.secrets.queue.do(func() {
		key, found, err := a.plat.SecretGet(secretID)
		if errors.Is(err, errors.ErrUnsupported) {
			err = nil // no credential store, so no key saved
		}
		a.post(func() {
			if ctx.Err() != nil {
				then(client, ctx.Err())
				return
			}
			if err != nil {
				then(client, errors.New(locales.AiKeyStoreError()))
				return
			}
			if found {
				client.Key = key
			}
			then(client, nil)
		})
	})
}

// aiRequestError says why a request failed, and that a key may be what
// an endpoint refusing one without a key wants.
func aiRequestError(err error) string {
	text := locales.AiRequestError() + "\n" + err.Error()
	var refused *ai.HTTPError
	if errors.As(err, &refused) && refused.Keyless && (refused.Code == http.StatusUnauthorized || refused.Code == http.StatusForbidden) {
		text += "\n" + locales.AiKeyMaybeNeeded()
	}
	return text
}

// aiClearKey deletes the key saved for the page's endpoint: its requests
// go without a key from then on.
func (a *App) aiClearKey(state *aiOptionsState) {
	base, err := ai.BaseURL(state.endpoint)
	if err != nil {
		state.status, state.failed = locales.AiEndpointInvalid(), true
		return
	}
	secretID := desktopAISecret(base.String())
	state.key, state.writing, state.failed, state.status = "", true, false, locales.AiBusy()
	generation := state.generation
	a.secrets.queue.do(func() {
		err := a.plat.SecretDelete(secretID)
		a.post(func() {
			state.writing = false
			if state.generation != generation || a.Locked() {
				return
			}
			if err != nil {
				state.status, state.failed = locales.AiKeyStoreError(), true
				return
			}
			state.status, state.failed = locales.AiKeyCleared(), false
			a.ai.readyFor = config.AISettings{}
			a.aiCheckReady()
		})
	})
}

func (a *App) openAIOptions() {
	if a.optionsNav.Page != pageAI || !a.windowOpen(WindowOptions) {
		a.aiCloseOptions()
	}
	a.optionsNav.Page = pageAI
	a.openOptions()
	a.redraw()
}

func (a *App) aiCloseOptions() {
	if state := a.ai.options; state != nil {
		state.key = ""
		state.generation++
		if state.cancel != nil {
			state.cancel()
		}
	}
	a.ai.options = nil
}

func (a *App) aiOptionsPage(c *ui.Context) {
	state := a.ai.options
	if state == nil {
		settings := a.aiSettings()
		state = &aiOptionsState{base: settings, draft: settings, endpoint: settings.Endpoint, others: strings.Join(settings.Models, "\n"),
			deny: strings.Join(settings.DenyCommands, "\n"), cli: newAICLIOptions(a.settings.AICLI)}
		a.ai.options = state
	}
	busy := state.cancel != nil || state.writing
	ui.Column(c).Gap(9).FillWidth().MaxWidth(640).Children(func() {
		a.aiConnectMode(c, state, busy)
		if state.cli.mode == aiCLIModeAPI {
			ui.Column(c).Gap(4).Padding(12).Radius(10).Background(desktopAISoft()).Children(func() {
				ui.Text(c, locales.AiConnection()).Bold()
				widgets.Muted(c, locales.AiPrivacyNote()).FontSize(12).MaxWidthPercent(100)
			})
		}
		if state.cli.mode != aiCLIModeAPI {
			a.aiCLIFields(c, state, busy)
		} else {
			aiField(c, locales.AiProvider(), func() {
				presets := ai.Presets()
				labels := make([]string, len(presets))
				current := locales.AiCustom()
				for index, preset := range presets {
					labels[index] = preset.Label
					if labels[index] == "" {
						labels[index] = locales.AiCustom()
					}
					if state.draft.Provider == preset.ID {
						current = labels[index]
					}
				}
				if ui.Select(c, &current, labels).FillWidth().Label(locales.AiProvider()).Disabled(busy).Changed() {
					for index, preset := range presets {
						if labels[index] == current {
							state.draft.Provider, state.endpoint = preset.ID, preset.Endpoint
							state.draft.Model, state.key, state.status, state.models, state.others = "", "", "", nil, ""
							break
						}
					}
				}
			})
			aiField(c, locales.AiEndpoint(), func() {
				if ui.TextInput(c, &state.endpoint).FillWidth().MinWidth(0).Label(locales.AiEndpoint()).Placeholder("https://api.openai.com/v1").Disabled(busy).Changed() {
					state.key, state.models, state.status = "", nil, ""
				}
			})
			aiField(c, locales.AiKey(), func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.TextInput(c, &state.key).Password().Grow(1).MinWidth(0).Label(locales.AiKey()).Placeholder(locales.AiKeyHint()).Disabled(busy)
					if ui.Button(c, locales.AiKeyClear()).Shrink(0).Disabled(busy).Clicked() {
						a.aiClearKey(state)
					}
				})
			})
			a.aiModelsField(c, state, busy)
		}
		aiField(c, locales.AiSystemPrompt(), func() {
			ui.TextArea(c, &state.draft.SystemPrompt).FillWidth().Height(70).Label(locales.AiSystemPrompt()).Placeholder(locales.AiSystemHint()).Disabled(busy)
		})
		ui.Checkbox(c, &state.draft.SendContext, locales.AiSendContext()).Disabled(busy)
		sendProfile := !state.draft.NoServerProfile
		if ui.Checkbox(c, &sendProfile, locales.AiProfileSetting()).Disabled(busy).Changed() {
			state.draft.NoServerProfile = !sendProfile
		}
		aiField(c, locales.AiGuardRules(), func() {
			ui.TextArea(c, &state.deny).FillWidth().Height(64).Font("monospace").Label(locales.AiGuardRules()).Placeholder(locales.AiGuardRulesHint()).Disabled(busy)
			if _, bad := aiDenyRules(aiDenyLines(state.deny)); len(bad) > 0 {
				ui.Text(c, locales.AiGuardRulesInvalid(strings.Join(bad, ", "))).TextColor(theme.Danger).FontSize(12).MaxWidthPercent(100)
			} else {
				widgets.Muted(c, locales.AiGuardRulesNote()).FontSize(12).MaxWidthPercent(100)
			}
		})
		aiField(c, locales.AiContextTokens(), func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				choice := aiContextChoice(state.draft.ContextTokens)
				if ui.Select(c, &choice, aiContextChoices).Disabled(busy).Label(locales.AiContextTokens()).Changed() {
					state.draft.ContextTokens = aiContextTokensOf(choice)
				}
				widgets.Muted(c, locales.AiContextTokensNote()).FontSize(12).Shrink(1).MinWidth(0)
			})
		})
		ui.Row(c).Gap(6).Wrap().Children(func() {
			if ui.PrimaryButton(c, locales.AiSave()).Disabled(busy).Clicked() {
				if state.cli.mode != aiCLIModeAPI {
					a.aiSaveCLI(state)
				} else {
					a.aiSaveOptions(state)
				}
			}
			if state.cli.mode == aiCLIModeAPI && ui.Button(c, locales.AiTest()).Disabled(busy).Clicked() {
				a.aiOptionsRequest(state, false)
			}
			if busy && state.cancel != nil && ui.Button(c, locales.Cancel()).Clicked() {
				state.cancel()
				state.cancel = nil
				state.generation++
				state.status = locales.DesktopAIStopped()
			}
			if ui.Button(c, locales.AiTurnOff()).Disabled(busy || state.base.Endpoint == "" && !a.settings.AICLI.On()).Clicked() {
				a.changeSettings(func() { a.settings.AI, a.settings.AICLI = nil, nil })
				a.aiCLICloseAll()
				a.aiCheckReady()
				a.ai.options = nil
			}
		})
		if state.status != "" {
			aiStatus(c, state.status, state.failed)
		}
	})
}

func aiField(c *ui.Context, label string, field func()) {
	ui.Column(c).Gap(4).FillWidth().MinWidth(0).Children(func() {
		ui.Text(c, label).Bold()
		field()
	})
}

func (a *App) aiSaveOptions(state *aiOptionsState) {
	settings, key := state.draft, strings.TrimSpace(state.key)
	settings.Endpoint = strings.TrimSpace(state.endpoint)
	settings.Model = strings.TrimSpace(settings.Model)
	settings.Models = aiModelList(state.others, settings.Model)
	settings.DenyCommands = aiDenyLines(state.deny)
	if err := aiValidate(settings, true); err != nil {
		state.status, state.failed = err.Error(), true
		return
	}
	base, _ := ai.BaseURL(settings.Endpoint)
	settings.Endpoint = base.String()
	models := strings.Join(settings.Models, "\n")
	if key != "" && (strings.Contains(settings.Endpoint, key) || strings.Contains(settings.Model, key) || strings.Contains(models, key) || strings.Contains(settings.SystemPrompt, key)) {
		state.status, state.failed = locales.AiKeyFieldOnly(), true
		return
	}
	secretID := desktopAISecret(settings.Endpoint)
	state.writing, state.failed, state.status = true, false, locales.AiBusy()
	state.key = ""
	generation := state.generation
	a.secrets.queue.do(func() {
		var err error
		stored := key
		if key == "" {
			stored, _, err = a.plat.SecretGet(secretID)
			if errors.Is(err, errors.ErrUnsupported) {
				err = nil // no credential store, so no key saved
			}
		}
		if err == nil && stored != "" && (strings.Contains(settings.Endpoint, stored) || strings.Contains(settings.Model, stored) || strings.Contains(models, stored) || strings.Contains(settings.SystemPrompt, stored)) {
			err = errAIKeyFieldOnly
		}
		if err == nil && key != "" {
			err = a.plat.SecretSet(secretID, key)
		}
		a.post(func() {
			state.writing = false
			if state.generation != generation || a.Locked() {
				return
			}
			switch {
			case err == errAIKeyFieldOnly:
				state.status, state.failed = locales.AiKeyFieldOnly(), true
			case err != nil:
				state.status, state.failed = locales.AiKeyStoreError(), true
			default:
				state.base, state.draft, state.endpoint, state.others = settings, settings, settings.Endpoint, strings.Join(settings.Models, "\n")
				state.deny = strings.Join(settings.DenyCommands, "\n")
				state.status, state.failed = locales.AiSaved(), false
				a.changeSettings(func() { a.settings.AI, a.settings.AICLI = &settings, nil })
				a.aiCLICloseAll()
				a.ai.readyFor, a.ai.ready, a.ai.checking, a.ai.keyError = settings, true, false, ""
			}
		})
	})
}

var errAIKeyFieldOnly = errors.New("key outside credential field")

func (a *App) aiOptionsRequest(state *aiOptionsState, models bool) {
	settings := state.draft
	settings.Endpoint = state.endpoint
	if err := aiValidate(settings, !models); err != nil {
		state.status, state.failed = err.Error(), true
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	state.generation++
	generation := state.generation
	state.cancel, state.failed, state.status = cancel, false, locales.AiBusy()
	finish := func(list []string, result string, err error) {
		if generation != state.generation {
			return
		}
		cancel()
		state.cancel, state.failed = nil, err != nil
		if err != nil {
			state.status = aiRequestError(err)
			return
		}
		if models {
			state.models = list
			state.status = locales.AiModelsFound(len(list))
		} else {
			state.status = result
		}
	}
	a.aiCredential(ctx, settings, strings.TrimSpace(state.key), func(client ai.Client, err error) {
		if err != nil {
			finish(nil, "", err)
			return
		}
		go func() {
			if models {
				list, err := client.Models(ctx)
				a.post(func() { finish(list, "", err) })
				return
			}
			start := time.Now()
			var reply string
			err := client.Stream(ctx, []ai.Message{{Role: "user", Content: "Reply with only OK."}}, func(delta string) {
				reply = ai.Limit(reply+delta, 1024)
			})
			millis, safe := int(time.Since(start).Milliseconds()), client.SafeText(reply)
			a.post(func() {
				if err == nil && strings.TrimSpace(safe) == "" {
					err = errors.New(locales.AiEmptyReply())
				}
				finish(nil, fmt.Sprintf("%s · %d ms\n%s", locales.AiTestOK(), millis, safe), err)
			})
		}()
	})
}
