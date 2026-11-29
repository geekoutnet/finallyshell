package app

import (
	"slices"
	"strings"

	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// The API's models on the AI page: the provider's models, fetched, each
// with a check box; those ticked, with the default, are the models a
// conversation switches among. state.others holds the ticked ones but the
// default, one per line, as AISettings.Models saves them.

// aiModelsMax is how many models the page keeps, the default included.
const aiModelsMax = 200

// aiChosenModels are the models ticked, the default first.
func aiChosenModels(state *aiOptionsState) []string {
	def := strings.TrimSpace(state.draft.Model)
	chosen := aiModelList(state.others, def)
	if def != "" {
		chosen = append([]string{def}, chosen...)
	}
	return chosen
}

// aiSetChosen keeps chosen, the default's place aside, as the others.
func aiSetChosen(state *aiOptionsState, chosen []string) {
	state.others = strings.Join(aiModelList(strings.Join(chosen, "\n"), strings.TrimSpace(state.draft.Model)), "\n")
}

// aiModelRows are the models the list shows: the chosen ones, then the
// fetched ones not chosen, as fetched; filtered by query.
func aiModelRows(state *aiOptionsState) []string {
	rows := aiChosenModels(state)
	for _, model := range state.models {
		if !slices.Contains(rows, model) {
			rows = append(rows, model)
		}
	}
	query := strings.ToLower(strings.TrimSpace(state.modelQuery))
	if query == "" {
		return rows
	}
	return slices.DeleteFunc(rows, func(model string) bool { return !strings.Contains(strings.ToLower(model), query) })
}

// aiModelsField is the page's default model and list of models.
func (a *App) aiModelsField(c *ui.Context, state *aiOptionsState, busy bool) {
	aiField(c, locales.AiModel(), func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.TextInput(c, &state.draft.Model).Grow(1).MinWidth(0).Label(locales.AiModel()).Placeholder(locales.AiModelHint()).Disabled(busy)
			if chosen := aiChosenModels(state); len(chosen) > 1 {
				widgets.IconButton(c, "chevron-down", locales.AiChooseModel()).Disabled(busy).PopoverMenuButton(func(menu *ui.Menu) {
					for _, model := range chosen {
						if menu.Item(model).Checked(model == state.draft.Model).Chosen() {
							aiMakeDefault(state, model)
						}
					}
				})
			}
		})
	})
	aiField(c, locales.AiModels(), func() {
		chosen := aiChosenModels(state)
		total := len(chosen)
		for _, model := range state.models {
			if !slices.Contains(chosen, model) {
				total++
			}
		}
		ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
			ui.SearchField(c, &state.modelQuery).Grow(1).MinWidth(0).Placeholder(locales.AiModelsSearch()).Label(locales.AiModelsSearch()).Disabled(busy)
			if ui.Button(c, locales.AiFetchModels()).Disabled(busy).Clicked() {
				a.aiOptionsRequest(state, true)
			}
		})
		rows := aiModelRows(state)
		ui.Row(c).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
			widgets.Muted(c, locales.AiModelsCount(len(chosen), total)).FontSize(12).Grow(1).MinWidth(0)
			if len(rows) > 0 {
				if ui.Button(c, locales.AiModelsAll()).Height(24).Disabled(busy).Clicked() {
					aiSetChosen(state, append(chosen, rows...))
				}
				if ui.Button(c, locales.AiModelsNone()).Height(24).Disabled(busy || len(chosen) <= 1).Clicked() {
					aiSetChosen(state, nil)
				}
			}
		})
		list := ui.Column(c.Key("ai-models")).FillWidth().Radius(8).Border(1, theme.Border).Background(theme.Background)
		list.Children(func() {
			if len(rows) == 0 {
				text := locales.AiModelsEmpty()
				if total > 0 {
					text = locales.AiModelsNoMatch()
				}
				widgets.Muted(c, text).FontSize(12).Padding(10, 12)
				return
			}
			ui.Scroll(c).FillWidth().MaxHeight(260).Children(func() {
				ui.Column(c).FillWidth().Padding(4).Children(func() {
					for _, model := range rows {
						a.aiModelRow(c.Key(model), state, model, slices.Contains(chosen, model), busy)
					}
				})
			})
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).FillWidth().Children(func() {
			field := ui.TextInput(c, &state.newModel).Grow(1).MinWidth(0).Placeholder(locales.AiModelAddID()).Label(locales.AiModelAddID()).Disabled(busy)
			add := ui.Button(c, locales.AiModelAdd()).Disabled(busy || strings.TrimSpace(state.newModel) == "").Clicked()
			if (add || field.Submitted()) && strings.TrimSpace(state.newModel) != "" {
				model := strings.TrimSpace(state.newModel)
				if state.draft.Model == "" {
					state.draft.Model = model
				} else {
					aiSetChosen(state, append(chosen, model))
				}
				state.newModel = ""
			}
		})
		widgets.Muted(c, locales.AiModelsHint()).FontSize(12).MaxWidthPercent(100)
	})
}

// aiModelRow is a model of the list: its check box, and the default's mark
// or the button making it the default.
func (a *App) aiModelRow(c *ui.Context, state *aiOptionsState, model string, chosen, busy bool) {
	isDefault := model == strings.TrimSpace(state.draft.Model)
	row := ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(3, 8).Radius(6)
	if row.Hovered() {
		row.Background(theme.SurfaceHover)
	}
	row.Children(func() {
		checked := chosen
		box := ui.Checkbox(c, &checked, model).Grow(1).MinWidth(0).Disabled(busy || isDefault)
		if box.Changed() && !isDefault {
			current := aiChosenModels(state)
			if checked {
				aiSetChosen(state, append(current, model))
			} else {
				aiSetChosen(state, slices.DeleteFunc(current, func(m string) bool { return m == model }))
			}
		}
		switch {
		case isDefault:
			ui.Text(c, locales.AiModelDefault()).FontSize(11).Bold().Padding(1, 7).Radius(8).Background(desktopAISoft()).TextColor(desktopAIAccent())
		case row.Hovered() || chosen:
			if ui.Button(c, locales.AiModelMakeDefault()).Height(22).FontSize(11).Disabled(busy).Clicked() {
				aiMakeDefault(state, model)
			}
		}
	})
}

// aiMakeDefault makes model the default, the old default staying ticked.
func aiMakeDefault(state *aiOptionsState, model string) {
	chosen := aiChosenModels(state)
	state.draft.Model = model
	aiSetChosen(state, append(chosen, model))
}
