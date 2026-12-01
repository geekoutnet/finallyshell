package app

import (
	"path"
	"slices"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type siteReadonlyScanState uint8

const (
	siteReadonlyUnscanned siteReadonlyScanState = iota
	siteReadonlyScanning
	siteReadonlyComplete
	siteReadonlyIncomplete
)

type siteReadonlyPreview struct {
	Path, Text string
}

// siteReadonlyModel is a presentation snapshot. The caller owns the selection
// and handles all read requests. The manual path and preview are independent
// of the selected process.
type siteReadonlyModel struct {
	Scan      siteReadonlyScanState
	Processes []monitor.NginxProcess
	Selected  monitor.NginxProcess

	CandidateFor     monitor.NginxProcess // Identity to which the candidate state below belongs.
	CandidatePath    string
	CandidatePending bool
	CandidateChecked bool

	HistoricalFor     monitor.NginxProcess
	HistoricalPath    string
	HistoricalTime    string
	HistoricalSigner  string
	HistoricalPending bool
	HistoricalFailed  bool
	OnImportHistory   func()

	BaoTaFor                    monitor.NginxProcess
	BaoTaChecked, BaoTaPending  bool
	BaoTaConfirmed              bool
	BaoTaAddress                string
	OnCheckBaoTa                func()
	OnBaoTaAddress, OnOpenBaoTa func(string)

	ManualPath     string
	Preview        *siteReadonlyPreview
	PreviewPending bool
	PreviewFailed  bool

	OnBack             func()
	OnRefresh          func()
	OnSelect           func(monitor.NginxProcess)
	OnManualPathChange func(string)
	OnPreview          func(string)
}

func siteReadonlyView(c *ui.Context, model siteReadonlyModel) {
	selected := model.Selected.PID > 0 && slices.Contains(model.Processes, model.Selected)
	ui.Column(c.Key("site-readonly")).Fill().MinWidth(0).MinHeight(0).Background(theme.Background).Children(func() {
		ui.Row(c).FillWidth().Padding(10, 14).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(colors.line).Children(func() {
			if model.OnBack != nil {
				ui.Button(c.Key("back"), locales.SiteReadonlyBack()).Shrink(0).OnClick(model.OnBack)
			}
			ui.Text(c, locales.SiteReadonlyTitle()).Bold().SingleLine().MinWidth(0).Padding(5, 8).Radius(5).
				TextColor(theme.Accent).Background(theme.Accent.Alpha(0.09)).Border(1, theme.Accent.Alpha(0.35))
			ui.Text(c, locales.SiteReadonlyBadge()).SingleLine().Shrink(0).Padding(3, 6).Radius(4).
				TextColor(colors.warningText).Background(colors.warningBanner)
			ui.Spacer(c).Grow(1)
			ui.Button(c.Key("refresh"), locales.SiteReadonlyRefresh()).Shrink(0).
				Disabled(model.OnRefresh == nil || model.Scan == siteReadonlyScanning).OnClick(model.OnRefresh)
		})
		ui.Row(c).Grow(1).FillWidth().MinHeight(0).AlignItems(ui.Stretch).Children(func() {
			ui.Scroll(c.Key("processes")).WidthPercent(29).MinWidth(140).MaxWidth(340).Shrink(0).MinHeight(0).
				Background(colors.sidebar).BorderWidth(0, 1, 0, 0).BorderColor(colors.line).Children(func() {
				siteReadonlyProcesses(c, model, selected)
			})
			ui.Scroll(c.Key("details")).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
				ui.Column(c).Gap(10).FillWidth().Padding(14, 16).Children(func() {
					if selected {
						ui.Text(c, locales.SiteReadonlySelectedInstance(model.Selected.PID)).FontSize(15).Bold()
						widgets.Muted(c, locales.SiteReadonlyUnbound()).FillWidth()
						siteReadonlyHint(c, model)
						siteReadonlyHistory(c, model)
						siteReadonlyBaoTa(c, model)
					} else {
						ui.Text(c, locales.SiteReadonlyNoSelection()).FontSize(15).Bold()
					}
					ui.Divider(c).FillWidth()
					siteReadonlyManual(c, model)
				})
			})
		})
	})
}

func siteReadonlyProcesses(c *ui.Context, model siteReadonlyModel, selected bool) {
	ui.Column(c).FillWidth().Padding(14).Gap(8).Children(func() {
		ui.Text(c, locales.SiteReadonlyCandidates()).FontSize(15).Bold().FillWidth()
		widgets.Muted(c, locales.SiteReadonlyVisibility()).FillWidth()
		switch model.Scan {
		case siteReadonlyUnscanned:
			widgets.Muted(c, locales.SiteReadonlyUnscanned()).FillWidth()
		case siteReadonlyScanning:
			widgets.Muted(c, locales.SiteReadonlyScanning()).FillWidth()
		case siteReadonlyComplete:
			if len(model.Processes) == 0 {
				widgets.Muted(c, locales.SiteReadonlyEmpty()).FillWidth()
			}
		case siteReadonlyIncomplete:
			ui.Text(c, locales.SiteReadonlyIncomplete()).FillWidth().TextColor(colors.warningText)
		}
		for _, process := range model.Processes {
			pid := locales.SiteReadonlyPID(process.PID)
			checked := selected && process == model.Selected
			item := ui.ButtonBase(c.Key(process)).Column().AlignItems(ui.Start).FillWidth().Padding(8, 10).Gap(4).Radius(6).
				Role(ui.RoleToggleButton).Label(pid).Checked(checked).Disabled(model.OnSelect == nil)
			background, border := theme.Surface, theme.Border
			if checked {
				background, border = theme.Accent.Alpha(0.1), theme.Accent.Alpha(0.5)
			} else if item.Hovered() && model.OnSelect != nil {
				background = theme.Text.Alpha(0.06)
			}
			item.Background(background).Border(1, border).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).FillWidth().Children(func() {
					ui.Text(c, pid).Bold().SingleLine().Shrink(0)
					if checked {
						ui.Text(c, locales.SiteReadonlySelected()).TextColor(theme.Accent).SingleLine().MinWidth(0)
					}
				})
				ui.Text(c, process.Executable).Font("monospace").FontSize(12).SingleLine().FillWidth().Tooltip(process.Executable)
			}).OnClick(func() { model.OnSelect(process) })
		}
		if len(model.Processes) > 0 {
			widgets.Muted(c, locales.SiteReadonlySelectionNote()).FillWidth()
		}
	})
}

func siteReadonlyHint(c *ui.Context, model siteReadonlyModel) {
	ui.Column(c).FillWidth().Padding(9, 11).Gap(4).Radius(6).
		Background(colors.warningBanner).Border(1, theme.Warning.Alpha(0.3)).Children(func() {
		ui.Text(c, locales.SiteReadonlyCandidatePath()).Bold().TextColor(colors.warningText)
		matches := model.CandidateFor == model.Selected
		switch {
		case matches && model.CandidatePending:
			widgets.Muted(c, locales.SiteReadonlyCandidatePending()).FillWidth()
		case matches && model.CandidatePath != "":
			ui.Text(c, model.CandidatePath).Font("monospace").FillWidth().Selectable()
			ui.Text(c, locales.SiteReadonlyCandidateNote()).FillWidth().TextColor(colors.warningText)
		case matches && model.CandidateChecked:
			widgets.Muted(c, locales.SiteReadonlyCandidateUnavailable()).FillWidth()
		default:
			widgets.Muted(c, locales.SiteReadonlyCandidateUnchecked()).FillWidth()
		}
	})
}

func siteReadonlyHistory(c *ui.Context, model siteReadonlyModel) {
	ui.Column(c).FillWidth().Padding(9, 11).Gap(4).Radius(6).Border(1, theme.Border).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			ui.Text(c, locales.SiteReadonlyHistoryTitle()).Bold().Grow(1).MinWidth(0)
			ui.Button(c.Key("import-startup-history"), locales.SiteReadonlyHistoryImport()).Shrink(0).
				Disabled(model.OnImportHistory == nil || model.HistoricalPending).OnClick(model.OnImportHistory)
		})
		widgets.Muted(c, locales.SiteReadonlyHistoryNote()).FillWidth()
		switch {
		case model.HistoricalFor != model.Selected:
			widgets.Muted(c, locales.SiteReadonlyHistoryEmpty()).FillWidth()
		case model.HistoricalPending:
			widgets.Muted(c, locales.SiteReadonlyHistoryPending()).FillWidth()
		case model.HistoricalFailed:
			ui.Text(c, locales.SiteReadonlyHistoryFailed()).FillWidth().TextColor(colors.warningText)
		case model.HistoricalPath != "":
			ui.Text(c, model.HistoricalPath).Font("monospace").FillWidth().Selectable()
			widgets.Muted(c, model.HistoricalTime).FillWidth()
			if model.HistoricalSigner != "" {
				widgets.Muted(c, locales.SiteReadonlyHistorySigner(model.HistoricalSigner)).FillWidth()
			}
		default:
			widgets.Muted(c, locales.SiteReadonlyHistoryEmpty()).FillWidth()
		}
	})
}

func siteReadonlyManual(c *ui.Context, model siteReadonlyModel) {
	ui.Text(c, locales.SiteReadonlyManual()).FontSize(15).Bold().FillWidth()
	widgets.Muted(c, locales.SiteReadonlyManualNote()).FillWidth()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		manual := model.ManualPath
		label := locales.SiteReadonlyManualPath()
		ui.TextInput(c.Key("manual-path"), &manual).Grow(1).MinWidth(0).Label(label).Placeholder(label).
			Font("monospace").Disabled(model.OnManualPathChange == nil).
			OnChange(func() { model.OnManualPathChange(manual) })
		// This is a UI affordance, not authorization. The caller must validate
		// the literal path and current session again before opening anything.
		ui.Button(c.Key("preview"), locales.SiteReadonlyPreview()).Shrink(0).
			Disabled(model.OnPreview == nil || model.PreviewPending || !path.IsAbs(model.ManualPath)).
			OnClick(func() { model.OnPreview(model.ManualPath) })
	})
	label := locales.SiteReadonlyPreviewScope()
	widgets.Muted(c, label).FillWidth()
	switch {
	case model.PreviewPending:
		widgets.Muted(c, locales.SiteReadonlyPreviewPending()).FillWidth()
	case model.PreviewFailed:
		ui.Text(c, locales.SiteReadonlyPreviewFailed()).FillWidth().TextColor(colors.warningText)
	case model.Preview != nil:
		preview := *model.Preview
		ui.Text(c, preview.Path).Font("monospace").SingleLine().FillWidth().Tooltip(preview.Path).Selectable()
		// Keep only editor presentation state (selection and scroll), not an
		// instance or a file reader. A new snapshot replaces the whole buffer.
		box := ui.Column(c.Key("preview-text")).FillWidth().Clip().Radius(6).Border(1, theme.Border)
		type previewState struct {
			file siteReadonlyPreview
			code editor.State
		}
		state := ui.Local(box, "editor", func() previewState { return previewState{} })
		if state.code.Buffer == nil || state.file != preview {
			state.file = preview
			state.code = editor.State{Buffer: editor.NewBuffer(preview.Text), ReadOnly: true, SoftWrap: true,
				LineNumbers: editor.LineNumbersOff, NoFolding: true, NoActiveLine: true, NoScrollPastEnd: true}
		}
		state.code.Label = label
		box.Children(func() { editor.View(c, &state.code).Height(154).FillWidth() })
	}
}
