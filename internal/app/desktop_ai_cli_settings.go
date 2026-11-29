package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"finallyshell/internal/aicli"
	"finallyshell/internal/config"
	"finallyshell/internal/icons"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// The AI options' command-line tools (desktop_ai_cli.go): which, found
// where, with which model.

// aiCLIOptions is the AI page's part of the tools, for state's draft.
type aiCLIOptions struct {
	// mode is "api", or the chosen tool's ID ("custom" for a command).
	mode          string
	path, command string
	model         string
	found         []aicli.Found
	detecting     bool
	detected      bool
	models        []aicli.Model
	modelsFor     string
}

// aiCLIModeAPI is the API's mode, in aiCLIOptions.mode.
const aiCLIModeAPI = "api"

func newAICLIOptions(s *config.AICLISettings) aiCLIOptions {
	if !s.On() {
		return aiCLIOptions{mode: aiCLIModeAPI}
	}
	return aiCLIOptions{mode: s.Agent, path: s.Path, command: s.Command, model: s.Model}
}

// aiConnectMode is the page's choice of the API or a tool.
func (a *App) aiConnectMode(c *ui.Context, state *aiOptionsState, busy bool) {
	labels := []string{locales.AiConnectAPI(), locales.AiConnectCLI()}
	current := labels[0]
	if state.cli.mode != aiCLIModeAPI {
		current = labels[1]
	}
	aiField(c, locales.AiConnectVia(), func() {
		if ui.Select(c, &current, labels).FillWidth().Label(locales.AiConnectVia()).Disabled(busy).Changed() {
			state.status = ""
			if current == labels[0] {
				state.cli.mode = aiCLIModeAPI
			} else if state.cli.mode == aiCLIModeAPI {
				state.cli.mode = "claude"
			}
		}
	})
}

// aicliDetect looks for tools: tests give fake ones.
var aicliDetect = aicli.Detect

// aiCLIDetect looks for the tools, once a page.
func (a *App) aiCLIDetect(state *aiOptionsState) {
	if state.cli.detecting {
		return
	}
	state.cli.detecting = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		found := aicliDetect(ctx, aicli.Known())
		a.post(func() {
			state.cli.found, state.cli.detecting, state.cli.detected = found, false, true
		})
	}()
}

// aiCLIFoundOf is what detection found of the tool id.
func (opt *aiCLIOptions) foundOf(id string) (aicli.Found, bool) {
	for _, found := range opt.found {
		if found.ID == id {
			return found, true
		}
	}
	return aicli.Found{}, false
}

// aiCLIFields are the page's fields of a tool.
func (a *App) aiCLIFields(c *ui.Context, state *aiOptionsState, busy bool) {
	opt := &state.cli
	if !opt.detected {
		a.aiCLIDetect(state)
	}
	ui.Column(c).Gap(4).Padding(12).Radius(10).Background(desktopAISoft()).Children(func() {
		widgets.Muted(c, locales.AiCLIIntro()).FontSize(12).MaxWidthPercent(100)
	})
	aiField(c, locales.AiCLITool(), func() {
		ids, labels := []string{}, []string{}
		for _, agent := range aicli.Known() {
			label := agent.Name
			if found, ok := opt.foundOf(agent.ID); ok && found.Path != "" {
				if found.Version != "" {
					label += " · " + found.Version
				}
			} else if opt.detected {
				label += " · " + locales.AiCLINotFound()
			}
			ids, labels = append(ids, agent.ID), append(labels, label)
		}
		ids, labels = append(ids, "custom"), append(labels, locales.AiCLICustom())
		current := labels[0]
		for index, id := range ids {
			if id == opt.mode {
				current = labels[index]
			}
		}
		ui.Row(c).Gap(6).FillWidth().Children(func() {
			if ui.Select(c, &current, labels).Grow(1).MinWidth(0).Label(locales.AiCLITool()).Disabled(busy).Changed() {
				for index, label := range labels {
					if label == current && opt.mode != ids[index] {
						opt.mode, opt.model, opt.models, opt.modelsFor, state.status = ids[index], "", nil, "", ""
					}
				}
			}
			if ui.Button(c, locales.AiCLIRedetect()).Disabled(busy || opt.detecting).Clicked() {
				opt.detected = false
				a.aiCLIDetect(state)
			}
		})
		if opt.detecting {
			widgets.Muted(c, locales.AiCLIDetecting()).FontSize(12)
		}
	})
	if opt.mode == "custom" {
		aiField(c, locales.AiCLICommand(), func() {
			ui.TextInput(c, &opt.command).FillWidth().MinWidth(0).Font("monospace").Label(locales.AiCLICommand()).Placeholder(locales.AiCLICommandHint()).Disabled(busy)
		})
	} else {
		aiField(c, locales.AiCLIPath(), func() {
			placeholder := locales.AiCLIPathHint()
			if found, ok := opt.foundOf(opt.mode); ok && found.Path != "" {
				placeholder = found.Path
			}
			ui.TextInput(c, &opt.path).FillWidth().MinWidth(0).Label(locales.AiCLIPath()).Placeholder(placeholder).Disabled(busy)
		})
		if opt.mode == "gemini" || opt.mode == "qwen" {
			widgets.Muted(c, locales.AiCLIUnverified()).FontSize(12)
		}
	}
	aiField(c, locales.AiModel(), func() {
		ui.Row(c).Gap(6).FillWidth().Children(func() {
			ui.TextInput(c, &opt.model).Grow(1).MinWidth(0).Label(locales.AiModel()).Placeholder(locales.AiCLIModelHint()).Disabled(busy)
			if len(opt.models) > 0 && opt.modelsFor == opt.mode {
				widgets.IconButton(c, "chevron-down", locales.AiChooseModel()).Disabled(busy).PopoverMenuButton(func(menu *ui.Menu) {
					if menu.Item(locales.AiCLIModelHint()).Checked(opt.model == "").Chosen() {
						opt.model = ""
					}
					for _, model := range opt.models {
						label := model.ID
						if model.Name != "" && model.Name != model.ID {
							label = model.Name + "  (" + model.ID + ")"
						}
						if menu.Item(label).Checked(opt.model == model.ID).Chosen() {
							opt.model = model.ID
						}
					}
				})
			}
			if ui.Button(c, locales.AiFetchModels()).Disabled(busy).Clicked() {
				a.aiCLIFetchModels(state)
			}
		})
	})
	widgets.Muted(c, locales.AiCLILoginHint()).FontSize(12).MaxWidthPercent(100)
}

// aiCLIDraft is the tool the page has, as settings.
func (opt *aiCLIOptions) draft() *config.AICLISettings {
	if opt.mode == aiCLIModeAPI || opt.mode == "" {
		return nil
	}
	return &config.AICLISettings{Agent: opt.mode, Path: strings.TrimSpace(opt.path), Command: strings.TrimSpace(opt.command), Model: strings.TrimSpace(opt.model)}
}

// aiCLIFetchModels lists the models of the page's tool.
func (a *App) aiCLIFetchModels(state *aiOptionsState) {
	s := state.cli.draft()
	if s == nil {
		return
	}
	agent, err := aiCLIAgent(s)
	if err != nil {
		state.status, state.failed = err.Error(), true
		return
	}
	found, _ := state.cli.foundOf(agent.ID)
	found.Agent = agent
	if s.Path != "" {
		found.Path = s.Path
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	state.generation++
	generation := state.generation
	state.cancel, state.failed, state.status = cancel, false, locales.AiCLIStarting(agent.Name)
	mode := state.cli.mode
	go func() {
		defer cancel()
		models, err := aicliListModels(ctx, found)
		a.post(func() {
			if state.generation != generation {
				return
			}
			state.cancel = nil
			if err != nil {
				state.status, state.failed = aiCLIError(err), true
				return
			}
			state.cli.models, state.cli.modelsFor = models, mode
			state.status, state.failed = locales.AiCLIModelsFetched(len(models)), false
		})
	}()
}

// aiSaveCLI keeps the page's tool, on this device, and the settings the
// API shares with it (the system prompt, what goes with questions, the
// rules), which sync; the conversations' tools start again with them.
func (a *App) aiSaveCLI(state *aiOptionsState) {
	s := state.cli.draft()
	if _, err := aiCLIAgent(s); err != nil {
		state.status, state.failed = err.Error(), true
		return
	}
	settings := a.aiSettings()
	settings.SystemPrompt = state.draft.SystemPrompt
	settings.SendContext = state.draft.SendContext
	settings.NoServerProfile = state.draft.NoServerProfile
	settings.ContextTokens = state.draft.ContextTokens
	settings.DenyCommands = aiDenyLines(state.deny)
	a.changeSettings(func() {
		a.settings.AICLI = s
		if !settings.Equal(config.AISettings{}) {
			a.settings.AI = &settings
		}
	})
	state.base, state.draft = settings, settings
	a.aiCLICloseAll()
	a.aiCheckReady()
	state.status, state.failed = fmt.Sprintf("%s · %s", locales.AiSaved(), aiCLIName(s)), false
}

// aiCLIName is the tool's name as it shows.
func aiCLIName(s *config.AICLISettings) string {
	if agent, err := aiCLIAgent(s); err == nil {
		return agent.Name
	}
	return s.Agent
}

// desktopAICLIModelPicker is the model a conversation of the tool uses,
// a click choosing another of those the tool offers (listed once a run).
func (a *App) desktopAICLIModelPicker(c *ui.Context, state *desktopAIState, cli *config.AICLISettings, busy bool) {
	agent, err := aiCLIAgent(cli)
	if err != nil {
		return
	}
	models := a.aiCLIModels(agent, cli.Path)
	current := aiCLIModel(cli, state)
	label := current
	if label == "" {
		label = locales.AiCLIModelHint()
	}
	for _, model := range models {
		if model.ID == current && model.Name != "" {
			label = model.Name
		}
	}
	label = agent.Name + " · " + label
	picker := ui.Row(c.Key("model")).Gap(4).AlignItems(ui.Center).Padding(3, 8).Radius(6).Border(1, theme.Border).Background(colors.card).
		Shrink(1).MinWidth(0).Cursor(ui.CursorPointer).Role(ui.RoleButton).Label(locales.DesktopAIModel() + ": " + label).Tooltip(locales.DesktopAIModel()).Disabled(busy)
	picker.Children(func() {
		ui.Icon(c, icons.Get("square-terminal")).FontSize(13).TextColor(desktopAIAccent()).Shrink(0)
		ui.Text(c, label).FontSize(12).FontWeight(600).SingleLine().MinWidth(0).Shrink(1).TextColor(desktopAIAccent())
		ui.Icon(c, icons.Get("chevron-down")).FontSize(11).TextColor(theme.TextMuted).Shrink(0)
	})
	picker.PopoverMenuButton(func(menu *ui.Menu) {
		if menu.Item(locales.DesktopAIDefaultModel(cmpOr(cli.Model, locales.AiCLIModelHint()))).Checked(state.model == "").Chosen() {
			state.model = ""
		}
		for _, model := range models {
			name := model.ID
			if model.Name != "" && model.Name != model.ID {
				name = model.Name
			}
			if menu.Item(name).Checked(state.model == model.ID).Chosen() {
				state.model = model.ID
			}
		}
		menu.Separator()
		if menu.Item(locales.DesktopAISettings()).Chosen() {
			a.openAIOptions()
		}
	})
}

// aicliListModels lists a tool's models: tests give fake ones.
var aicliListModels = aicli.ListModels

// aiCLIModels are the models the tool offers, listed in the background
// the first time they are asked for in a run of the app.
func (a *App) aiCLIModels(agent aicli.Agent, path string) []aicli.Model {
	key := agent.ID + "\x00" + agent.Command + "\x00" + path
	if models, ok := a.ai.cliModels[key]; ok {
		return models
	}
	if a.ai.cliModels == nil {
		a.ai.cliModels = map[string][]aicli.Model{}
	}
	a.ai.cliModels[key] = nil // asked once
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		models, err := aicliListModels(ctx, aicli.Found{Agent: agent, Path: strings.TrimSpace(path)})
		if err == nil {
			a.post(func() { a.ai.cliModels[key] = models })
		}
	}()
	return nil
}

func cmpOr(value, or string) string {
	if value != "" {
		return value
	}
	return or
}
