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
	// draft holds the shared settings the page edits; base is what they
	// were when it opened, or last saved.
	draft, base config.AISettings
	// providers are the providers the page edits, editing the one shown:
	// its address, models (draft.Model the default, others the rest, one
	// per line) and the rest of it below.
	providers []config.AIProvider
	editing   int
	// id, name, preset and protocol are the shown provider's.
	id, name, preset, protocol string
	endpoint, key              string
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

// aiSettings are the assistant's settings, the one API of before (tests
// and the settings of an older copy may give it) made a provider.
func (a *App) aiSettings() config.AISettings {
	if a.settings.AI == nil {
		return config.AISettings{}
	}
	settings := *a.settings.AI
	settings.Normalize()
	return settings
}

// desktopAISecret is the credential store's key of the API key of the one
// API of before, by its endpoint; the provider it became still reads it.
func desktopAISecret(endpoint string) string {
	if parsed, err := ai.BaseURL(endpoint); err == nil {
		endpoint = parsed.String()
	}
	return fmt.Sprintf("ai/endpoint/%x", sha256.Sum256([]byte(endpoint)))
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

// aiCredential gives then a client of provider p, with model, and its
// key: draftKey when there is one, else the key saved for it, else none,
// as the key is the user's to give.
func (a *App) aiCredential(ctx context.Context, p config.AIProvider, model, draftKey string, then func(ai.Client, error)) {
	client := ai.Client{Endpoint: p.Endpoint, Model: strings.TrimSpace(model), Protocol: p.Protocol}
	if draftKey != "" {
		client.Key = draftKey
		then(client, ctx.Err())
		return
	}
	secrets := aiProviderSecrets(p)
	a.secrets.queue.do(func() {
		var key string
		var err error
		for _, id := range secrets {
			var found bool
			key, found, err = a.plat.SecretGet(id)
			if errors.Is(err, errors.ErrUnsupported) {
				key, err = "", nil // no credential store, so no key saved
				break
			}
			if err != nil || found && key != "" {
				break
			}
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
			client.Key = key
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

// aiClearKey deletes the key saved for the shown provider: its requests
// go without a key from then on.
func (a *App) aiClearKey(state *aiOptionsState) {
	if state.id == "" {
		return
	}
	secrets := aiProviderSecrets(state.providerDraft())
	state.key, state.writing, state.failed, state.status = "", true, false, locales.AiBusy()
	generation := state.generation
	a.secrets.queue.do(func() {
		var err error
		for _, id := range secrets {
			if err = a.plat.SecretDelete(id); err != nil {
				break
			}
		}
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

// newAIOptions is the page for the settings, showing this device's
// provider.
func (a *App) newAIOptions() *aiOptionsState {
	settings := a.aiSettings()
	state := &aiOptionsState{base: settings, draft: settings, providers: slices.Clone(settings.Providers),
		deny: strings.Join(settings.DenyCommands, "\n"), cli: newAICLIOptions(a.settings.AICLI)}
	state.editing = slices.IndexFunc(state.providers, func(p config.AIProvider) bool { return p.ID == a.settings.AICurrent })
	if state.editing < 0 {
		state.editing = 0
	}
	state.show(state.editing)
	return state
}

// providerDraft is the shown provider as the page has it.
func (state *aiOptionsState) providerDraft() config.AIProvider {
	model := strings.TrimSpace(state.draft.Model)
	return config.AIProvider{ID: state.id, Name: strings.TrimSpace(state.name), Preset: state.preset, Protocol: state.protocol,
		Endpoint: strings.TrimSpace(state.endpoint), Model: model, Models: aiModelList(state.others, model)}
}

// keep writes the shown provider back to the page's list.
func (state *aiOptionsState) keep() {
	if state.editing >= 0 && state.editing < len(state.providers) && state.id != "" {
		state.providers[state.editing] = state.providerDraft()
	}
}

// show shows the provider at index, none when there is none.
func (state *aiOptionsState) show(index int) {
	state.key, state.models, state.modelQuery, state.newModel = "", nil, "", ""
	if index < 0 || index >= len(state.providers) {
		state.editing, state.id, state.name, state.preset, state.protocol, state.endpoint, state.others = -1, "", "", "", "", "", ""
		state.draft.Model = ""
		return
	}
	p := state.providers[index]
	state.editing, state.id, state.name, state.preset, state.protocol, state.endpoint = index, p.ID, p.Name, p.Preset, p.Protocol, p.Endpoint
	state.draft.Model, state.others = p.Model, strings.Join(p.Models, "\n")
}

// addProvider adds a provider made from preset, and shows it.
func (state *aiOptionsState) addProvider(preset ai.Preset) {
	state.keep()
	p := config.AIProvider{ID: newAIProviderID(), Preset: preset.ID, Protocol: preset.Protocol, Endpoint: preset.Endpoint}
	state.providers = append(state.providers, p)
	state.show(len(state.providers) - 1)
	state.status, state.failed = "", false
}

// removeProvider takes the shown provider out of the page's list; saving
// takes it out of the settings.
func (state *aiOptionsState) removeProvider() {
	if state.editing < 0 || state.editing >= len(state.providers) {
		return
	}
	name := aiProviderName(state.providerDraft())
	state.providers = slices.Delete(state.providers, state.editing, state.editing+1)
	state.show(min(state.editing, len(state.providers)-1))
	state.status, state.failed = locales.AiProviderRemoved(name), false
}

// aiProtocols are the protocols the page offers, as stored.
var aiProtocols = []string{ai.ProtocolOpenAI, ai.ProtocolResponses, ai.ProtocolAnthropic}

func (a *App) aiOptionsPage(c *ui.Context) {
	state := a.ai.options
	if state == nil {
		state = a.newAIOptions()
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
			a.aiProviderFields(c, state, busy)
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
			if state.cli.mode == aiCLIModeAPI && ui.Button(c, locales.AiTest()).Disabled(busy || state.id == "").Clicked() {
				a.aiOptionsRequest(state, false)
			}
			if busy && state.cancel != nil && ui.Button(c, locales.Cancel()).Clicked() {
				state.cancel()
				state.cancel = nil
				state.generation++
				state.status = locales.DesktopAIStopped()
			}
			if ui.Button(c, locales.AiTurnOff()).Disabled(busy || len(state.base.Providers) == 0 && !a.settings.AICLI.On()).Clicked() {
				a.changeSettings(func() { a.settings.AI, a.settings.AICLI, a.settings.AICurrent = nil, nil, "" })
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

// aiProviderFields are the page's providers: the one shown, which a menu
// switches, adds to or removes, and its name, protocol, address, key and
// models.
func (a *App) aiProviderFields(c *ui.Context, state *aiOptionsState, busy bool) {
	aiField(c, locales.AiProvider(), func() {
		ui.Row(c).Gap(6).FillWidth().AlignItems(ui.Center).Children(func() {
			if len(state.providers) > 0 {
				labels := make([]string, len(state.providers))
				for i, p := range state.providers {
					if i == state.editing {
						p = state.providerDraft()
					}
					labels[i] = fmt.Sprintf("%d. %s · %s", i+1, aiProviderName(p), aiProtocolName(p.Protocol))
				}
				current := labels[max(state.editing, 0)]
				if ui.Select(c, &current, labels).Grow(1).MinWidth(0).Label(locales.AiProvider()).Disabled(busy).Changed() {
					if i := slices.Index(labels, current); i >= 0 && i != state.editing {
						state.keep()
						state.show(i)
						state.status, state.failed = "", false
					}
				}
			} else {
				widgets.Muted(c, locales.AiProvidersEmpty()).FontSize(12).Grow(1).MinWidth(0)
			}
			iconTextButton(c, "plus", locales.AiProviderAdd()).Shrink(0).Disabled(busy).PopoverMenuButton(func(menu *ui.Menu) {
				for _, preset := range ai.Presets() {
					label := preset.Label
					if label == "" {
						label = locales.AiCustom()
					}
					if menu.Item(label + " · " + aiProtocolName(preset.Protocol)).Chosen() {
						state.addProvider(preset)
					}
				}
			})
			if len(state.providers) > 0 && widgets.IconButton(c, "trash-2", locales.AiProviderRemove()).Disabled(busy).Clicked() {
				state.removeProvider()
			}
		})
	})
	if state.id == "" {
		return
	}
	ui.Row(c).Gap(8).FillWidth().Children(func() {
		ui.Column(c).Gap(4).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, locales.AiProviderName()).Bold()
			placeholder := aiProviderName(config.AIProvider{Preset: state.preset, Endpoint: state.endpoint})
			ui.TextInput(c, &state.name).FillWidth().MinWidth(0).Label(locales.AiProviderName()).Placeholder(placeholder).Disabled(busy)
		})
		ui.Column(c).Gap(4).Width(220).Shrink(0).Children(func() {
			ui.Text(c, locales.AiProtocol()).Bold()
			labels := make([]string, len(aiProtocols))
			for i, p := range aiProtocols {
				labels[i] = aiProtocolName(p)
			}
			current := aiProtocolName(state.protocol)
			if ui.Select(c, &current, labels).FillWidth().Label(locales.AiProtocol()).Disabled(busy).Changed() {
				if i := slices.Index(labels, current); i >= 0 {
					state.protocol, state.models, state.status = aiProtocols[i], nil, ""
				}
			}
		})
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

func aiField(c *ui.Context, label string, field func()) {
	ui.Column(c).Gap(4).FillWidth().MinWidth(0).Children(func() {
		ui.Text(c, label).Bold()
		field()
	})
}

// aiSaveOptions saves the page's providers and the shared settings, the
// shown provider's key, and makes the shown provider this device's.
func (a *App) aiSaveOptions(state *aiOptionsState) {
	state.keep()
	settings, key := state.draft, strings.TrimSpace(state.key)
	settings.Provider, settings.Endpoint, settings.Model, settings.Models = "", "", "", nil
	settings.DenyCommands = aiDenyLines(state.deny)
	settings.Providers = slices.Clone(state.providers)
	if len(settings.Providers) == 0 {
		state.status, state.failed = locales.AiProvidersEmpty(), true
		return
	}
	for i := range settings.Providers {
		p := &settings.Providers[i]
		if err := aiValidateProvider(*p, true); err != nil {
			state.status, state.failed = aiProviderName(*p)+": "+err.Error(), true
			return
		}
		base, _ := ai.BaseURL(p.Endpoint)
		p.Endpoint = base.String()
	}
	current := state.providerDraft()
	current.Endpoint = settings.Providers[state.editing].Endpoint
	// The key goes in its field alone, never in another.
	visible := settings.SystemPrompt
	for _, p := range settings.Providers {
		visible += "\n" + p.Name + "\n" + p.Endpoint + "\n" + p.Model + "\n" + strings.Join(p.Models, "\n")
	}
	if key != "" && strings.Contains(visible, key) {
		state.status, state.failed = locales.AiKeyFieldOnly(), true
		return
	}
	secrets := aiProviderSecrets(current)
	state.writing, state.failed, state.status = true, false, locales.AiBusy()
	state.key = ""
	generation := state.generation
	a.secrets.queue.do(func() {
		var err error
		stored := key
		if key == "" {
			for _, id := range secrets {
				var found bool
				stored, found, err = a.plat.SecretGet(id)
				if errors.Is(err, errors.ErrUnsupported) {
					stored, err = "", nil // no credential store, so no key saved
					break
				}
				if err != nil || found && stored != "" {
					break
				}
			}
		}
		if err == nil && stored != "" && strings.Contains(visible, stored) {
			err = errAIKeyFieldOnly
		}
		if err == nil && key != "" {
			err = a.plat.SecretSet(aiProviderSecret(current.ID), key)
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
				state.base, state.draft, state.providers = settings, settings, slices.Clone(settings.Providers)
				state.show(state.editing)
				state.deny = strings.Join(settings.DenyCommands, "\n")
				state.status, state.failed = locales.AiSaved(), false
				a.changeSettings(func() { a.settings.AI, a.settings.AICurrent = &settings, current.ID })
				a.aiCLICloseAll()
				a.ai.readyFor = config.AISettings{}
				a.aiCheckReady()
			}
		})
	})
}

var errAIKeyFieldOnly = errors.New("key outside credential field")

// aiOptionsRequest lists the shown provider's models, or asks its default
// model for a reply, with the key typed or saved.
func (a *App) aiOptionsRequest(state *aiOptionsState, models bool) {
	p := state.providerDraft()
	if err := aiValidateProvider(p, !models); err != nil {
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
	a.aiCredential(ctx, p, p.Model, strings.TrimSpace(state.key), func(client ai.Client, err error) {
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
