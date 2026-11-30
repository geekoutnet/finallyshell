package app

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

type composeTemplateScan struct {
	dir       string
	recursive bool
	register  bool
	done      bool
	files     []string
	selected  ui.Selection[string]
	table     ui.ListState
	row       int
}

func (a *App) composeTemplateScanView(c *ui.Context, s *Session, d *composeTemplateDialog, height float32, open *bool) {
	scan := d.scan
	ui.Text(c, locales.DockerTplScan()).Bold().FontSize(16)
	ui.Row(c).Gap(8).FillWidth().Children(func() {
		label := locales.DockerComposeXPath()
		ui.TextInput(c, &scan.dir).Label(label).Placeholder(label).Grow(1).MinWidth(0).Disabled(d.busy)
		if ui.Button(c, locales.DockerTplScanRun()).Disabled(d.busy || !composeSessionReady(s)).Clicked() {
			a.scanComposeTemplates(s, d)
		}
	})
	ui.Checkbox(c, &scan.recursive, locales.DockerTplRecursive()).Disabled(d.busy)
	if d.busy {
		ui.Spinner(c).Label(locales.DockerReading())
	}
	if scan.done && len(scan.files) == 0 && !d.busy {
		ui.Text(c, locales.DockerTplScanEmpty())
	}
	files := scan.files
	var picked []string
	for _, file := range files {
		if scan.selected.Has(file) {
			picked = append(picked, file)
		}
	}
	if len(files) > 0 {
		scan.table.Key = func(i int) any { return files[i] }
		scan.table.Label = func(i int) string { return composeScannedTemplateName(files[i]) }
		scan.table.Selection, scan.table.Selected = &scan.selected, &scan.row
		ui.Table(c, &scan.table, []ui.TableColumn{{ID: "name", Title: locales.FieldName(), Width: 150},
			{ID: "path", Title: locales.DockerComposeXPath(), MinWidth: 170}}, len(files), func(row, col int) {
			label := files[row]
			if col == 0 {
				label = composeScannedTemplateName(label)
			}
			ui.Text(c, label).SingleLine().Tooltip(label)
		}).FillWidth().Height(min(265, max(140, height-310)))
	}
	ui.Checkbox(c, &scan.register, locales.DockerTplRegister()).Disabled(d.busy)
	reason := ""
	if len(picked) == 0 {
		reason = locales.DockerTplPicked(0)
	} else if d.busy {
		reason = locales.DockerReading()
	}
	if composeExtraButtons(c, open, locales.Import(), reason) {
		a.importScannedTemplates(s, d, picked)
	}
}

func (a *App) scanComposeTemplates(s *Session, d *composeTemplateDialog) {
	dir := strings.TrimSpace(d.scan.dir)
	script, err := monitor.ComposeScanScript(dir, d.scan.recursive)
	if err != nil {
		d.err = locales.DockerComposeXInvalidPath()
		return
	}
	d.busy, d.err = true, ""
	client, run := s.client, a.composeRunner(s)
	ctx, cancel := context.WithTimeout(composeContext(s), dockerTimeout)
	go func() {
		defer cancel()
		output, err := run(ctx, client, script, nil)
		files := monitor.ParseComposeScan(dir, output)
		a.post(func() {
			if s.client != client || s.docker.compose.templates.dialog != d {
				return
			}
			d.busy = false
			d.scan.done = err == nil
			d.scan.selected.Clear()
			d.scan.files = nil
			if err != nil {
				d.err = composeOutputError(err)
				return
			}
			d.scan.files = files
		})
	}()
}

func composeScannedTemplateName(file string) string {
	name := strings.TrimSuffix(path.Base(file), path.Ext(file))
	if name == "compose" || name == "docker-compose" {
		return path.Base(path.Dir(file))
	}
	return name
}

func (a *App) importScannedTemplates(s *Session, d *composeTemplateDialog, paths []string) {
	if !composeSessionReady(s) || s.docker.compose.templates.dialog != d {
		return
	}
	d.busy, d.err = true, ""
	client, remote := s.client, a.composeReadFiles(s)
	registry, register := composeRegistryPath(s), d.scan.register
	projects := s.docker.compose.projects(&s.overview.docker.d)
	ctx, cancel := context.WithCancel(composeContext(s))
	d.cancel = cancel
	go func() {
		defer cancel()
		var imported []config.ComposeTemplate
		var successful []string
		var errs []error
		for _, file := range paths {
			if ctx.Err() != nil {
				return
			}
			yaml, err := remote.readText(ctx, file, false)
			var env string
			if err == nil {
				env, err = remote.readText(ctx, path.Join(path.Dir(file), ".env"), true)
			}
			if err == nil {
				entry := config.ComposeTemplate{ID: config.NewHostID(), Name: uniqueComposeTemplateName(composeScannedTemplateName(file), nil), Compose: yaml, Env: env}
				entry.CreatedAt = time.Now().UTC()
				entry.UpdatedAt = entry.CreatedAt
				err = entry.Validate()
				if err == nil {
					imported = append(imported, entry)
					successful = append(successful, file)
				}
			}
			if err != nil {
				errs = append(errs, errors.New(file))
			}
		}
		if ctx.Err() != nil {
			return
		}
		err := config.UpdateComposeTemplates(func(entries []config.ComposeTemplate) ([]config.ComposeTemplate, error) {
			for i, entry := range imported {
				if slices.ContainsFunc(entries, func(other config.ComposeTemplate) bool { return strings.EqualFold(other.Name, entry.Name) }) {
					entry.Name += "_" + path.Base(path.Dir(successful[i]))
				}
				entry.Name = uniqueComposeTemplateName(entry.Name, entries)
				entries = append(entries, entry)
			}
			return entries, nil
		})
		if err == nil && register && len(imported) > 0 {
			err = changeComposeRegistry(registry, func(entries []composeRegistration) []composeRegistration {
				for i, file := range successful {
					if entry, ok := scannedComposeRegistration(file, imported[i].ID, projects, entries); ok {
						entries = append(entries, entry)
					}
				}
				return entries
			})
		}
		err = errors.Join(append(errs, err)...)
		a.post(func() {
			p := &s.docker.compose.templates
			if s.client != client || p.dialog != d {
				return
			}
			d.busy, d.cancel = false, nil
			if err != nil {
				d.err = locales.DockerFailed(err.Error())
				for _, file := range successful {
					d.scan.selected.Remove(file)
				}
			} else {
				p.dialog = nil
			}
			a.loadComposeTemplates(s)
			if register {
				a.refreshDockerCompose(s)
			}
		})
	}()
}

func scannedComposeRegistration(file, template string, projects []monitor.ComposeProject, entries []composeRegistration) (composeRegistration, bool) {
	dir, base := path.Dir(file), path.Base(file)
	if !monitor.ValidComposeSourcePath(dir) || slices.ContainsFunc(projects, func(p monitor.ComposeProject) bool { return p.Dir == dir }) ||
		slices.ContainsFunc(entries, func(e composeRegistration) bool { return e.Dir == dir }) {
		return composeRegistration{}, false
	}
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			return r
		}
		return '-'
	}, strings.ToLower(composeScannedTemplateName(file)))
	name = strings.Trim(name, "_-")
	if !monitor.ValidComposeProject(name) || slices.ContainsFunc(projects, func(p monitor.ComposeProject) bool { return p.Project == name }) ||
		slices.ContainsFunc(entries, func(e composeRegistration) bool { return e.Project == name }) {
		name = "compose-" + template
	}
	return composeRegistration{Project: name, Dir: dir, Files: []string{base}, Template: template}, true
}

func (a *App) exportComposeTemplate(s *Session, entry config.ComposeTemplate, env bool) {
	title, kind, filename, text, exts := locales.DockerTplExport(), locales.DockerTplFileType(), "compose.yaml", entry.Compose, []string{"yaml", "yml"}
	if env {
		title, kind, filename, text, exts = locales.DockerTplExportEnv(), ".env", ".env", entry.Env, nil
	}
	go func() {
		file, err := a.plat.SaveFile(WindowMain, title, filepath.Join(a.plat.DownloadsDir(), filename), kind, exts)
		if err == nil && file != "" {
			tmp, createErr := os.CreateTemp(filepath.Dir(file), ".compose-export-")
			if createErr != nil {
				err = createErr
			} else {
				defer os.Remove(tmp.Name())
				_, writeErr := tmp.WriteString(text)
				err = errors.Join(writeErr, tmp.Close())
				if err == nil {
					err = os.Rename(tmp.Name(), file)
				}
			}
		}
		if err != nil {
			a.post(func() { s.docker.compose.templates.err = err })
		}
	}()
}

func (a *App) composeTemplateDeleteView(c *ui.Context, s *Session, d *composeTemplateDialog, open *bool) {
	ui.Text(c, locales.DockerTplDelete()).Bold().FontSize(16)
	ui.Text(c, locales.DockerTplDeleteConfirm())
	var names, projects []string
	ids := map[string]bool{}
	for _, entry := range d.remove {
		names = append(names, entry.Name)
		ids[entry.ID] = true
	}
	for _, entry := range s.docker.compose.managed {
		if ids[entry.Template] {
			projects = append(projects, entry.Project)
		}
	}
	ui.Scroll(c).FillWidth().MaxHeight(140).Children(func() {
		ui.Column(c).Gap(6).FillWidth().Children(func() {
			ui.Text(c, strings.Join(names, ", ")).Selectable()
			if len(projects) > 0 {
				ui.Text(c, locales.DockerTplUsedBy()+" · "+strings.Join(projects, ", ")).Selectable()
			}
		})
	})
	reason := ""
	if d.busy {
		reason = locales.DockerReading()
	}
	if !composeExtraButtons(c, open, locales.DockerTplDelete(), reason) {
		return
	}
	d.busy = true
	go func() {
		err := config.UpdateComposeTemplates(func(entries []config.ComposeTemplate) ([]config.ComposeTemplate, error) {
			return slices.DeleteFunc(entries, func(entry config.ComposeTemplate) bool { return ids[entry.ID] }), nil
		})
		a.post(func() {
			d.busy = false
			if err != nil {
				d.err = err.Error()
				return
			}
			p := &s.docker.compose.templates
			if p.dialog == d {
				p.dialog = nil
			}
			p.selected.Clear()
			a.loadComposeTemplates(s)
		})
	}()
}
