package app

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type composeTemplatePage struct {
	open, loading bool
	err           error
	rows          []composeTemplateRow
	filter        string
	selected      ui.Selection[string]
	table         ui.ListState
	row           int
	dialog        *composeTemplateDialog
}

type composeTemplateRow struct {
	config.ComposeTemplate
	images string
	count  int
}

type composeTemplateDialog struct {
	entry  config.ComposeTemplate
	code   *editor.State
	remove []composeTemplateRow
	pull   bool
	busy   bool
	err    string
	scan   *composeTemplateScan
	cancel context.CancelFunc
}

// The library is available while the engine or connection is unavailable.
func (a *App) dockerTemplatesOffline(c *ui.Context, s *Session) bool {
	if s != nil && !s.isNewTab() && !s.isLocal() && s.status == statusConnected && execAllowed(s.Host) && s.overview.docker.read && s.overview.docker.d.Tool != "" && s.overview.docker.d.State == monitor.DockerOK {
		return false
	}
	if s == nil {
		s = a.current()
	}
	if s == nil {
		return false
	}
	p := &s.docker.compose.templates
	if p.open {
		a.composeTemplateSection(c, s)
		return true
	}
	ui.Row(c).FillWidth().Padding(5, 8).Justify(ui.End).Children(func() {
		if ui.Button(c, locales.DockerTplTitle()).Clicked() {
			p.open, p.row = true, -1
			a.loadComposeTemplates(s)
		}
	})
	return false
}

func (a *App) composeTemplateSection(c *ui.Context, s *Session) {
	page := &s.docker.compose
	a.composeTemplatesView(c, s)
	if page.templates.dialog != nil && page.dialog == nil {
		a.composeTemplateDialogView(c, s, page.templates.dialog)
	}
	if page.dialog != nil {
		a.composeDialogView(c, s, page.dialog)
	}
}

func (a *App) loadComposeTemplates(s *Session) {
	p := &s.docker.compose.templates
	if p.loading {
		return
	}
	p.loading = true
	go func() {
		entries, err := config.LoadComposeTemplates()
		rows := make([]composeTemplateRow, 0, len(entries))
		for _, entry := range entries {
			services, _ := config.ComposeTemplateServices(entry.Compose)
			var images []string
			for _, service := range services {
				if service.Image != "" {
					images = append(images, service.Image)
				}
			}
			slices.Sort(images)
			rows = append(rows, composeTemplateRow{entry, strings.Join(slices.Compact(images), ", "), len(services)})
		}
		slices.SortFunc(rows, func(l, r composeTemplateRow) int {
			return cmp.Or(r.UpdatedAt.Compare(l.UpdatedAt), strings.Compare(l.Name, r.Name))
		})
		a.post(func() {
			p.rows, p.err, p.loading = rows, err, false
			for id := range p.selected.All() {
				if !slices.ContainsFunc(rows, func(row composeTemplateRow) bool { return row.ID == id }) {
					p.selected.Remove(id)
				}
			}
		})
	}()
}

func (a *App) composeTemplatesView(c *ui.Context, s *Session) {
	p := &s.docker.compose.templates
	ui.Row(c).FillWidth().Gap(8).Padding(5, 8).AlignItems(ui.Center).Children(func() {
		if ui.Button(c, locales.DockerPageCompose()).Shrink(0).Clicked() {
			p.open = false
		}
		ui.SearchField(c, &p.filter).Label(locales.DockerTplSearch()).Placeholder(locales.DockerTplSearch()).Grow(1).MinWidth(55)
		if p.loading {
			ui.Spinner(c).Label(locales.DockerReading()).Shrink(0)
		} else if widgets.IconButton(c, "refresh-cw", locales.DockerRefresh()).Shrink(0).Clicked() {
			a.loadComposeTemplates(s)
		}
		ui.MenuButton(c, locales.DockerTplTitle(), func(menu *ui.Menu) {
			if menu.Item(locales.DockerTplNew()).Chosen() {
				p.dialog = newComposeTemplateDialog(config.ComposeTemplate{Compose: composeStarter})
			}
			if menu.Item(locales.DockerTplImport()).Chosen() {
				d := newComposeTemplateDialog(config.ComposeTemplate{})
				p.dialog = d
				a.pickTemplateLocal(s, d, false)
			}
			reason := ""
			if !composeSessionReady(s) {
				reason = locales.DockerUnavailable()
			}
			if menu.Item(locales.DockerTplScan()).Disabled(reason != "").Subtitle(reason).Chosen() {
				p.dialog = &composeTemplateDialog{scan: &composeTemplateScan{dir: s.files.cwd, row: -1}}
			}
		}).Shrink(0)
	})
	if p.err != nil {
		ui.Text(c, p.err.Error()).TextColor(theme.Danger).Padding(5, 8)
	}
	filter := strings.ToLower(strings.TrimSpace(p.filter))
	var rows, picked []composeTemplateRow
	for _, entry := range p.rows {
		if strings.Contains(strings.ToLower(entry.Name+"\n"+entry.Remark+"\n"+entry.images), filter) {
			rows = append(rows, entry)
			if p.selected.Has(entry.ID) {
				picked = append(picked, entry)
			}
		}
	}
	if len(picked) != 0 {
		ui.Row(c).FillWidth().Padding(5, 8).AlignItems(ui.Center).Gap(8).Children(func() {
			widgets.Muted(c, locales.DockerTplPicked(len(picked))).Grow(1).SingleLine().MinWidth(0)
			if len(picked) == 1 {
				ui.MenuButton(c, locales.DockerCmpActions(), func(menu *ui.Menu) { a.composeTemplateMenu(menu, s, picked[0]) })
			} else if ui.Button(c, locales.DockerTplDelete()).Clicked() {
				p.dialog = &composeTemplateDialog{remove: picked}
			}
		})
	}
	if len(rows) == 0 && !p.loading {
		overviewMessage(c, "container", locales.DockerTplEmpty(), nil)
		return
	}
	p.table.Key = func(i int) any { return rows[i].ID }
	p.table.Label = func(i int) string { return rows[i].Name }
	p.table.Selected, p.table.Selection = &p.row, &p.selected
	p.table.MenuKeepsSelection = true
	p.table.CellMenu = func(menu *ui.Menu, row, _ int) {
		if row >= 0 && row < len(rows) {
			a.composeTemplateMenu(menu, s, rows[row])
		}
	}
	columns := []ui.TableColumn{
		{ID: "name", Title: locales.FieldName(), Width: 144},
		{ID: "note", Title: locales.DockerComposeXNote(), Width: 160},
		{ID: "images", Title: locales.DockerColImage(), MinWidth: 102},
		{ID: "services", Title: locales.DockerTplServiceColumn(), Width: 77},
		{ID: "updated", Title: locales.DockerTplUpdated(), Width: 147},
	}
	table := ui.Table(c, &p.table, columns, len(rows), func(row, col int) {
		entry := rows[row]
		value := [...]string{entry.Name, entry.Remark, entry.images, locales.DockerTplServices(entry.count), entry.UpdatedAt.Local().Format(time.DateTime)}[col]
		ui.Text(c, orDash(value)).SingleLine().Tooltip(value)
	}).Grow(1).MinHeight(0).MinWidth(0)
	if table.Submitted() && p.row >= 0 && p.row < len(rows) {
		p.dialog = newComposeTemplateDialog(rows[p.row].ComposeTemplate)
	}
}

func newComposeTemplateDialog(entry config.ComposeTemplate) *composeTemplateDialog {
	return &composeTemplateDialog{entry: entry, code: composeYAMLEditor(entry.Compose)}
}

func composeYAMLEditor(text string) *editor.State {
	buffer := editor.NewBuffer(text)
	buffer.SetLanguage(editor.LanguageFor("compose.yaml"))
	return &editor.State{Buffer: buffer, Font: codeFont, Label: "compose.yaml"}
}

func (a *App) composeTemplateMenu(menu *ui.Menu, s *Session, entry composeTemplateRow) {
	p := &s.docker.compose.templates
	if menu.Item(locales.DockerTplEdit()).Chosen() {
		p.dialog = newComposeTemplateDialog(entry.ComposeTemplate)
	}
	if menu.Item(locales.DockerTplDuplicate()).Chosen() {
		copy := entry.ComposeTemplate
		copy.ID = ""
		entries := make([]config.ComposeTemplate, 0, len(p.rows))
		for _, row := range p.rows {
			entries = append(entries, row.ComposeTemplate)
		}
		copy.Name = uniqueComposeTemplateName(copy.Name, entries)
		p.dialog = newComposeTemplateDialog(copy)
	}
	reason := composeUnavailable(s)
	if reason == "" && s.docker.compose.managedErr != nil {
		reason = locales.DockerCmpRegistryFailed()
	}
	if menu.Item(locales.DockerTplUse()).Disabled(reason != "").Subtitle(reason).Chosen() {
		p.open = false
		a.openComposeNew(s)
		d := s.docker.compose.dialog
		applyComposeTemplate(d, entry.ComposeTemplate)
		d.conflicts = composeConflicts(entry.Compose, s.overview.docker.d.Containers)
	}
	if menu.Item(locales.DockerTplPull()).Disabled(reason != "").Subtitle(reason).Chosen() {
		p.dialog = &composeTemplateDialog{entry: entry.ComposeTemplate, pull: true}
	}
	if menu.Item(locales.DockerTplExport()).Chosen() {
		a.exportComposeTemplate(s, entry.ComposeTemplate, false)
	}
	envReason := ""
	if entry.Env == "" {
		envReason = locales.DockerTplNoEnv()
	}
	if menu.Item(locales.DockerTplExportEnv()).Disabled(envReason != "").Subtitle(envReason).Chosen() {
		a.exportComposeTemplate(s, entry.ComposeTemplate, true)
	}
	if menu.Item(locales.DockerTplDelete()).Chosen() {
		p.dialog = &composeTemplateDialog{remove: []composeTemplateRow{entry}}
	}
}

func (a *App) composeTemplateDialogView(c *ui.Context, s *Session, d *composeTemplateDialog) {
	p := &s.docker.compose.templates
	open := true
	ui.Modal(c, &open, func() {
		width, height := c.Size()
		ui.Column(c).Width(min(width-50, 650)).Gap(9).Children(func() {
			switch {
			case d.scan != nil:
				a.composeTemplateScanView(c, s, d, height, &open)
			case d.remove != nil:
				a.composeTemplateDeleteView(c, s, d, &open)
			case d.pull:
				ui.Text(c, locales.DockerTplPull()).Bold().FontSize(16)
				ui.Text(c, locales.DockerTplPullConfirm(d.entry.Name))
				reason := composeUnavailable(s)
				if composeExtraButtons(c, &open, locales.DockerTplPull(), reason) {
					a.runComposeTemplate(s, d.entry, monitor.ComposePull)
					open = false
				}
			default:
				a.composeTemplateEditor(c, s, d, height, &open)
			}
			if d.err != "" {
				ui.Text(c, d.err).TextColor(theme.Danger).SingleLine().Tooltip(d.err).Selectable()
			}
		})
	})
	if !open && p.dialog == d {
		if d.cancel != nil {
			d.cancel()
		}
		p.dialog = nil
	}
}

func composeExtraButtons(c *ui.Context, open *bool, label, reason string) bool {
	var clicked bool
	ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Wrap().Children(func() {
		if ui.Button(c, locales.Cancel()).Clicked() {
			*open = false
		}
		clicked = ui.PrimaryButton(c, label).Disabled(reason != "").Tooltip(reason).Clicked()
	})
	return clicked
}

func (a *App) composeTemplateEditor(c *ui.Context, s *Session, d *composeTemplateDialog, height float32, open *bool) {
	title := locales.DockerTplNew()
	if d.entry.ID != "" {
		title = locales.DockerTplEdit()
	}
	ui.Text(c, title).Bold().FontSize(16)
	ui.Row(c).FillWidth().Gap(8).Children(func() {
		ui.TextInput(c, &d.entry.Name).Label(locales.FieldName()).Placeholder(locales.FieldName()).Grow(1).MinWidth(0).Disabled(d.busy)
		note := locales.DockerComposeXNote()
		ui.TextInput(c, &d.entry.Remark).Label(note).Placeholder(note).Grow(2).MinWidth(0).Disabled(d.busy)
	})
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, "compose.yaml").Bold().Grow(1)
		if ui.Button(c, locales.DockerTplImport()).Disabled(d.busy).Clicked() {
			a.pickTemplateLocal(s, d, false)
		}
	})
	d.code.Theme = codeTheme()
	editor.View(c.Key("template-yaml"), d.code).FillWidth().Height(min(250, max(115, height-350)))
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, ".env").Bold().Grow(1)
		if ui.Button(c, locales.DockerComposeXLoadEnv()).Disabled(d.busy).Clicked() {
			a.pickTemplateLocal(s, d, true)
		}
	})
	ui.TextArea(c, &d.entry.Env).Label(locales.DockerCmpEnv()).Height(56).FillWidth()
	ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Wrap().Children(func() {
		reason := composeUnavailable(s)
		if ui.Button(c, locales.DockerTplValidate()).Disabled(d.busy || reason != "").Tooltip(reason).Clicked() {
			entry := d.entry
			entry.Compose = d.code.Buffer.String()
			a.runComposeTemplate(s, entry, monitor.ComposeValidate)
		}
		if ui.Button(c, locales.Cancel()).Clicked() {
			*open = false
		}
		if ui.PrimaryButton(c, locales.Save()).Disabled(d.busy).Clicked() {
			entry := d.entry
			entry.Compose = d.code.Buffer.String()
			a.saveComposeTemplate(s, d, entry)
		}
	})
}

func (a *App) saveComposeTemplate(s *Session, d *composeTemplateDialog, entry config.ComposeTemplate) {
	p := &s.docker.compose.templates
	d.busy = true
	go func() {
		entry.Name = strings.TrimSpace(entry.Name)
		validation := entry.Validate()
		var err error
		if validation == nil {
			_, err = config.PutComposeTemplate(entry)
		}
		a.post(func() {
			d.busy = false
			switch {
			case validation != nil:
				d.err = locales.DockerTplInvalid()
			case errors.Is(err, config.ErrComposeTemplateExists):
				d.err = locales.DockerTplExists()
			case err != nil:
				d.err = err.Error()
			default:
				if p.dialog == d {
					p.dialog = nil
				}
				a.loadComposeTemplates(s)
			}
		})
	}()
}

func (a *App) runComposeTemplate(s *Session, entry config.ComposeTemplate, action monitor.ComposeAction) {
	if composeUnavailable(s) != "" {
		return
	}
	d := &composeDialog{client: s.client, title: locales.DockerTplValidate(), subject: entry.Name}
	if action == monitor.ComposePull {
		d.title = locales.DockerTplPull()
	}
	input, err := s.docker.compose.cli.TemplateCommand(entry.Compose, entry.Env, action)
	if err != nil {
		if tpl := s.docker.compose.templates.dialog; tpl != nil {
			tpl.err = locales.DockerTplInvalid()
		}
		return
	}
	s.docker.compose.dialog = d
	client := s.client
	run := a.dockerExec(s, monitor.RunDockerProgress, s.docker.compose.templateInput, false).input
	a.startComposeWork(s, d, action == monitor.ComposePull, func(ctx context.Context, report func(string)) (string, error, bool, bool) {
		out, err := run(ctx, client, input, report)
		return out, err, false, false
	})
}

func (a *App) pickTemplateLocal(s *Session, d *composeTemplateDialog, env bool) {
	p := &s.docker.compose.templates
	d.busy = true
	title, kind, exts := locales.DockerTplImport(), locales.DockerTplFileType(), []string{"yaml", "yml"}
	if env {
		title, kind, exts = locales.DockerComposeXLoadEnv(), ".env", nil
	}
	go func() {
		file, err := a.plat.OpenFileOfType(WindowMain, title, kind, exts)
		var text string
		if err == nil && file != "" {
			text, err = readLocalComposeText(file)
		}
		a.post(func() {
			if p.dialog != d {
				return
			}
			d.busy = false
			if err != nil {
				d.err = err.Error()
			} else if file != "" {
				d.err = ""
				if env {
					d.entry.Env = text
				} else {
					d.code.Buffer.Set(text)
					if d.entry.Name == "" {
						d.entry.Name = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
					}
				}
			}
		})
	}()
}
