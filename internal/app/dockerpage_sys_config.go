package app

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func daemonUnavailable(s *Session, page *dockerResourcesPage) string {
	if page.tool.Tool != "docker" {
		return locales.DockerResPodman()
	}
	if page.system.info.rows.Rootless || s.overview.docker.d.CgroupDriver == "none" && strings.Contains(s.overview.docker.d.RootDir, "/.local/") {
		return locales.DockerSysConfigUnavailable()
	}
	return page.blocked(s)
}

type daemonEditor struct {
	load                dockerResourceLoad[string]
	before, raw         string
	mirrors             []string
	ready, dirtyMirrors bool
	showRaw             bool
}

func (a *App) openDaemonConfig(s *Session, page *dockerResourcesPage) {
	edit := &daemonEditor{}
	load := func(force bool) {
		readDockerResourceAccess(a, s, &edit.load, force, true, resourceOnce(page.tool.DaemonRead(), func(out string) (string, error) { return out, nil }))
	}
	page.show(locales.DockerSysConfig(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, "/etc/docker/daemon.json").Bold().Selectable()
		ui.Text(c, locales.DockerSysConfigWarning()).TextColor(theme.TextMuted)
		resourceStatus(c, &edit.load, func() { load(true) })
		if !edit.load.read || edit.load.loading || edit.load.err != nil {
			if dockerPrivilegeFailed(edit.load.err) {
				dockerPrivilegeHelp(c, s)
			} else if edit.load.err != nil && !errors.Is(edit.load.err, monitor.ErrPrivilegeCancelled) {
				widgets.Muted(c, locales.DockerSysConfigUnavailable())
			}
			if ui.Button(c, locales.Cancel()).Clicked() {
				*open = false
			}
			return
		}
		if !edit.ready {
			edit.before, edit.raw, edit.ready = edit.load.rows, edit.load.rows, true
			if strings.TrimSpace(edit.raw) == "" {
				edit.raw = "{}\n"
			}
			edit.mirrors, _ = monitor.DaemonMirrors(edit.raw)
		}
		ui.Text(c, locales.DockerSysMirrors()).Bold()
		remove := -1
		for index := range edit.mirrors {
			ui.Row(c.Key(index)).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				if ui.TextInput(c, &edit.mirrors[index]).Label(locales.DockerSysMirrors()).Grow(1).MinWidth(0).Changed() {
					edit.dirtyMirrors = true
				}
				if widgets.IconButton(c, "trash-2", locales.Delete()).Shrink(0).Clicked() {
					remove = index
				}
			})
		}
		if remove >= 0 {
			edit.mirrors, edit.dirtyMirrors = slices.Delete(edit.mirrors, remove, remove+1), true
		}
		update, mirrorErr := monitor.WithDaemonMirrors(edit.raw, edit.mirrors)
		ui.Row(c).Gap(6).Wrap().Children(func() {
			if ui.Button(c, locales.DockerSysAddMirror()).Disabled(len(edit.mirrors) >= 100).Clicked() {
				edit.mirrors = append(edit.mirrors, "")
				edit.dirtyMirrors = true
			}
			if ui.Button(c, locales.DockerSysUseMirrors()).Disabled(!edit.dirtyMirrors || mirrorErr != nil).Clicked() {
				edit.raw, edit.dirtyMirrors = update, false
			}
		})
		ui.Checkbox(c, &edit.showRaw, locales.DockerSysRaw())
		if edit.showRaw && ui.TextArea(c, &edit.raw).Label(locales.DockerSysRaw()).Height(160).FillWidth().Changed() && !edit.dirtyMirrors {
			if mirrors, err := monitor.DaemonMirrors(edit.raw); err == nil {
				edit.mirrors = mirrors
			}
		}
		toSave := edit.raw
		if edit.dirtyMirrors && mirrorErr == nil {
			toSave = update
		}
		input, err := page.tool.DaemonSave(edit.before, toSave, time.Now())
		reason := daemonUnavailable(s, page)
		if err != nil || edit.dirtyMirrors && mirrorErr != nil {
			reason = cmp.Or(reason, locales.DockerSysBadConfig())
			ui.Text(c, reason).TextColor(theme.Danger)
		}
		if strings.TrimSpace(toSave) == strings.TrimSpace(edit.before) {
			reason = cmp.Or(reason, locales.DockerSysConfigWarning())
		}
		if resourceButtons(c, open, locales.Save(), reason) {
			dialog.after = func() {
				a.refreshResourceAfterAction(s, page, dockerSecSystem)
				a.offerDockerRestart(s, page, toSave, dialog.work.output)
			}
			a.runDockerResource(s, page, dialog, dockerResourceStep{input: &input, root: true})
		}
	})
	page.dialog.clear = func() {
		if edit.load.request != nil {
			edit.load.request.cancel()
		}
	}
	load(false)
}

func (a *App) offerDockerRestart(s *Session, page *dockerResourcesPage, config, output string) {
	page.show(locales.DockerSysConfig(), func(c *ui.Context, _ *dockerResourceDialog, open *bool) {
		ui.Text(c, locales.DockerSysRestartLater())
		if output != "" {
			ui.Text(c, strings.TrimSpace(output)).Selectable()
		}
		if resourceButtons(c, open, locales.DockerSysRestart(), daemonUnavailable(s, page)) {
			a.confirmDockerRestart(s, page, config)
		}
	})
}

func (a *App) confirmDockerRestart(s *Session, page *dockerResourcesPage, config string) {
	ack := false
	page.show(locales.DockerSysRestart(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, locales.DockerSysRestartWarning()).Bold().TextColor(theme.Danger)
		ui.Checkbox(c, &ack, locales.DockerSysRestartAck())
		script, err := page.tool.DaemonRestart(config)
		reason := daemonUnavailable(s, page)
		if err != nil || !ack {
			reason = cmp.Or(reason, locales.DockerSysRestartAck())
		}
		if resourceButtons(c, open, locales.DockerSysRestart(), reason) {
			a.runDockerResource(s, page, dialog, dockerResourceStep{script: script, root: true})
		}
	})
}
