package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func (p *dockerComposePage) registration(project monitor.ComposeProject) composeRegistration {
	for _, entry := range p.managed {
		if entry.Project == project.Project && entry.Dir == project.Dir {
			return entry
		}
	}
	return composeRegistration{}
}

func (p *dockerComposePage) filterProjects(projects []monitor.ComposeProject) []monitor.ComposeProject {
	query := strings.ToLower(strings.TrimSpace(p.projectFilter))
	if query == "" {
		return projects
	}
	var result []monitor.ComposeProject
	for _, project := range projects {
		if strings.Contains(strings.ToLower(project.Project+"\n"+p.registration(project).Remark), query) {
			result = append(result, project)
		}
	}
	return result
}

func composeCreated(rows []monitor.Container) time.Time {
	var created time.Time
	for _, row := range rows {
		if !row.Created.IsZero() && (created.IsZero() || row.Created.Before(created)) {
			created = row.Created
		}
	}
	return created
}

func (a *App) openComposeNote(s *Session, project monitor.ComposeProject) {
	p := &s.docker.compose
	p.dialog = &composeDialog{client: s.client, project: project, note: true,
		remark: p.registration(project).Remark, title: locales.DockerComposeXEditNote()}
}

func (a *App) composeNoteView(c *ui.Context, s *Session, d *composeDialog, open *bool) {
	ui.TextArea(c, &d.remark).Label(locales.DockerComposeXNote()).Height(85).FillWidth()
	if d.validation != "" {
		ui.Text(c, d.validation).TextColor(theme.Danger)
	}
	reason := ""
	if d.checking {
		reason = locales.DockerReading()
	}
	if !composeExtraButtons(c, open, locales.Save(), reason) {
		return
	}
	p := &s.docker.compose
	r := p.registration(d.project)
	if r.Project == "" {
		r.Project, r.Dir, r.Files, r.NoteOnly = d.project.Project, d.project.Dir, d.project.Files, true
	}
	r.Remark = strings.TrimSpace(d.remark)
	file := composeRegistryPath(s)
	d.checking = true
	go func() {
		err := updateComposeRegistry(file, r, r.NoteOnly && r.Remark == "")
		a.post(func() {
			if p.dialog != d {
				return
			}
			d.checking = false
			if err != nil {
				d.validation = err.Error()
				return
			}
			p.dialog = nil
			a.refreshDockerCompose(s)
		})
	}()
}

func (a *App) composeProjectBatchButton(c *ui.Context, s *Session, projects []monitor.ComposeProject, narrow bool) {
	p := &s.docker.compose
	var picked []monitor.ComposeProject
	for _, project := range projects {
		if p.projectSelected.Has(project.Project) {
			if project.Project == p.project {
				project.Services = composeServiceRows(p, project)
			}
			picked = append(picked, project)
		}
	}
	ui.MenuButton(c, locales.DockerComposeXBulk(), func(menu *ui.Menu) {
		if narrow {
			for _, project := range projects {
				if menu.Item(project.Project).Checked(p.projectSelected.Has(project.Project)).Chosen() {
					if p.projectSelected.Has(project.Project) {
						p.projectSelected.Remove(project.Project)
					} else {
						p.projectSelected.Add(project.Project)
					}
				}
			}
			menu.Separator()
		}
		for _, action := range []monitor.ComposeAction{monitor.ComposeStop, monitor.ComposeRestart, monitor.ComposeDown} {
			reason := locales.DockerComposeXPicked(0)
			for _, project := range picked {
				reason = composeActionReason(s, project, action, nil)
				if reason == "" {
					break
				}
			}
			if menu.Item(composeActionLabel(action)).Disabled(reason != "").Subtitle(reason).Chosen() {
				p.dialog = &composeDialog{client: s.client, batch: picked, action: action, title: composeActionLabel(action)}
			}
		}
	}).Label(locales.DockerComposeXBulk()).Shrink(0).Tooltip(locales.DockerComposeXPicked(len(picked)))
}

func (a *App) composeBatchView(c *ui.Context, s *Session, d *composeDialog, open *bool) {
	ui.Text(c, locales.DockerComposeXBulkConfirm(d.title))
	names := make([]string, 0, len(d.batch))
	for _, project := range d.batch {
		names = append(names, project.Project)
	}
	note := strings.Join(names, ", ")
	ui.Scroll(c).Height(min(90, float32(22+len(names)/3*18))).FillWidth().Children(func() { ui.Text(c, note).Selectable() })
	if d.action == monitor.ComposeDown {
		ui.Text(c, locales.DockerCmpDownWarning())
		ui.Checkbox(c, &d.options.Volumes, locales.DockerCmpVolumes())
		if d.options.Volumes {
			ui.Text(c, locales.DockerComposeXBulkVolumes()).TextColor(theme.Danger)
		}
		podman := s.docker.compose.cli.Flavor == monitor.ComposePodman
		composeCheckbox(c, &d.options.Orphans, locales.DockerCmpOrphans(), podman, locales.DockerCmpUnsupported())
		reason := ""
		if podman {
			reason = locales.DockerCmpUnsupported()
		}
		ui.MenuButton(c, locales.DockerCmpImages(composeImageOption(d.options.Images)), func(menu *ui.Menu) {
			for _, value := range []string{"", "local", "all"} {
				if menu.Item(composeImageOption(value)).Chosen() {
					d.options.Images = value
				}
			}
		}).Disabled(podman).Tooltip(reason)
	}
	if composeExtraButtons(c, open, d.title, composeUnavailable(s)) {
		a.runComposeBatch(s, d)
	}
}

func (a *App) runComposeBatch(s *Session, d *composeDialog) {
	type step struct{ project, script, reason string }
	var steps []step
	for _, project := range d.batch {
		reason := composeActionReason(s, project, d.action, nil)
		script, err := s.docker.compose.cli.Script(project.Compose, d.action, d.options)
		if err != nil && reason == "" {
			reason = err.Error()
		}
		steps = append(steps, step{project.Project, script, reason})
	}
	client, run := s.client, a.composeRunner(s)
	success, failure := locales.DockerComposeXBulkDone(), locales.DockerComposeXBulkFailed()
	a.startComposeWork(s, d, true, func(ctx context.Context, report func(string)) (string, error, bool, bool) {
		var ok, failed []string
		for _, step := range steps {
			if ctx.Err() != nil {
				return "", ctx.Err(), false, false
			}
			report("\n" + step.project + "\n")
			reason := step.reason
			if reason == "" {
				if out, err := run(ctx, client, step.script, report); err != nil {
					reason = strings.TrimSpace(out)
					if reason == "" {
						reason = err.Error()
					}
				}
			}
			if reason != "" {
				failed = append(failed, step.project)
				report(reason + "\n")
			} else {
				ok = append(ok, step.project)
			}
		}
		result := success + " · " + strings.Join(ok, ", ") + "\n" + failure + " · " + strings.Join(failed, ", ")
		if len(failed) > 0 {
			return "", errors.New(result), false, false
		}
		report(result)
		return "", nil, false, false
	})
}

func (a *App) composeContainerMenu(c *ui.Context, menu *ui.Menu, s *Session, ct *monitor.Container, known bool) {
	target := dockerRowTarget(s, ct)
	a.dockerActionItem(menu, target, dockerKill)
	reason := ""
	if !known {
		reason = locales.DockerUnavailable()
	}
	if menu.Item(locales.DockerDetails()).Disabled(reason != "").Subtitle(reason).Chosen() {
		a.openContainer(s, ct.ID)
	}
	external := dockerPortURLs(s.Host.Addr, s.ip, ct.Ports)
	internal := dockerInternalURLs(ct)
	composePortMenu(menu, locales.DockerOpenPort(), external, ct.Running || ct.Status == "running", c.OpenURL)
	composePortMenu(menu, locales.DockerOpenInternal(), internal, ct.Running, func(address string) {
		a.desktopOpen(s, appBrowser, desktopBrowserVisit{url: address})
	})
}

func composePortMenu(menu *ui.Menu, label string, ports []string, running bool, open func(string)) {
	reason := ""
	if !running {
		reason = locales.DockerCtrMustRun()
	} else if len(ports) == 0 {
		reason = locales.DockerComposeXNoPorts()
	}
	menu.Submenu(label, func(sub *ui.Menu) {
		for _, address := range ports {
			if sub.Item(address).Chosen() {
				open(address)
			}
		}
	}).Disabled(reason != "").Subtitle(reason)
}
