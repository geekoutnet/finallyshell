package app

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

type ctrLogInventory struct {
	busy, triedRoot bool
	rows            map[string]monitor.CtrLogSize
	err             string
	cancel          context.CancelFunc
}

func (a *App) readCtrLogSizes(target dockerTarget, data *ctrLogInventory, root bool, ids []string) {
	if !target.available() || len(ids) == 0 || data.busy {
		return
	}
	cmd := monitor.CmdOf(&target.session.overview.docker.d)
	script, err := cmd.CtrLogSizesScript(ids...)
	if err != nil {
		data.err = ctrErrorText(err)
		return
	}
	run := a.dockerExec(target.session, monitor.RunDockerProgress, nil, root).command
	timeout := 10 * time.Second
	if root {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(resourceContext(target.session), timeout)
	data.busy, data.triedRoot, data.cancel, data.err = true, root, cancel, ""
	go func() {
		defer cancel()
		out, err := run(ctx, target.client, script, nil)
		rows := monitor.ParseCtrLogSizes(out)
		a.post(func() {
			data.busy, data.cancel = false, nil
			if !target.available() || errors.Is(err, context.Canceled) {
				return
			}
			if err != nil {
				data.err = ctrReadError(err, out)
				return
			}
			data.rows = rows
		})
	}()
}

func ctrClearLogReason(target dockerTarget) string {
	if !target.available() || !monitor.ValidName(target.id) {
		return locales.DockerUnavailable()
	}
	state := &target.session.overview.docker
	if state.d.Tool == "podman" {
		return locales.DockerCtrLLogDockerOnly()
	}
	if state.work != nil {
		return locales.DockerUnavailable()
	}
	ct := dockerContainer(target.session, target.id)
	if ct == nil {
		return locales.DockerUnavailable()
	}
	if ct.LogDriver != "json-file" {
		return locales.DockerCtrLJSONOnly()
	}
	return ""
}

func (a *App) clearCtrLog(target dockerTarget, slot **dockerWork, done func()) {
	if ctrClearLogReason(target) != "" {
		return
	}
	state := &target.session.overview.docker
	script, err := monitor.CmdOf(&state.d).CtrClearLogScript(target.id)
	if err != nil {
		*slot = &dockerWork{target: target, done: true, err: err}
		return
	}
	ctx, cancel := context.WithTimeout(resourceContext(target.session), 5*time.Minute)
	work := &dockerWork{target: target, label: locales.DockerCtrLClear(), cancel: cancel}
	*slot, state.work = work, work
	run := a.dockerExec(target.session, monitor.RunDockerProgress, nil, true).command
	report := a.dockerProgress(work)
	go func() {
		defer cancel()
		out, err := run(ctx, target.client, script, report)
		a.post(func() {
			var exit *monitor.DockerExit
			if errors.As(err, &exit) {
				switch exit.Status {
				case 65:
					err = errors.New(locales.DockerCtrLClearChanged())
				case 66:
					err = errors.New(locales.DockerCtrLClearMissing())
				}
			}
			work.done, work.cancel, work.output, work.err = true, nil, out, err
			if state.work == work {
				state.work = nil
			}
			if err == nil && target.available() {
				done()
			}
		})
	}()
}

type ctrLogManager struct {
	target dockerTarget
	data   ctrLogInventory
	sort   int // name, largest first, smallest first
	clear  dockerTarget
	work   *dockerWork
}

func (a *App) openCtrLogManager(target dockerTarget) {
	d := &ctrLogManager{target: target, sort: 1}
	a.ctrDlg = &containerDialog{s: target.session, logManager: d}
	a.refreshCtrLogManager(d, false)
}

func (a *App) refreshCtrLogManager(d *ctrLogManager, root bool) {
	if d.target.session.overview.docker.d.Tool == "podman" {
		return
	}
	var ids []string
	for _, ct := range d.target.session.overview.docker.d.Containers {
		if monitor.ValidName(ct.ID) {
			ids = append(ids, ct.ID)
		}
	}
	a.readCtrLogSizes(d.target, &d.data, root, ids)
}

func (a *App) ctrLogManagerView(c *ui.Context, dialog *containerDialog) {
	d := dialog.logManager
	open := d.target.available() && slices.Contains(a.sessions, dialog.s)
	if open {
		ui.Modal(c, &open, func() {
			w, h := c.Size()
			ui.Column(c).Width(min(max(w-64, 300), 760)).Gap(10).Children(func() {
				ui.Text(c, locales.DockerCtrLLogManager()).Bold().FontSize(16)
				if d.work != nil {
					show := true
					dockerWorkView(c, d.work, h, &show)
					if !show {
						d.work = nil
					}
					return
				}
				if d.clear.id != "" {
					a.ctrLogManagerConfirm(c, d)
					return
				}
				a.ctrLogManagerTable(c, dialog, d, min(h-190, 460))
				ctrCloseButton(c, &open)
			})
		})
	}
	if !open && a.ctrDlg == dialog {
		if d.data.cancel != nil {
			d.data.cancel()
		}
		if d.work != nil && d.work.cancel != nil {
			d.work.cancel()
		}
		a.ctrDlg = nil
	}
}

func (a *App) ctrLogManagerConfirm(c *ui.Context, d *ctrLogManager) {
	ui.Text(c, locales.DockerCtrLClearWarning(d.clear.name)).FillWidth()
	reason := ctrClearLogReason(d.clear)
	ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
		if ui.Button(c, locales.Cancel()).Clicked() {
			d.clear = dockerTarget{}
		}
		if ui.PrimaryButton(c, locales.DockerCtrLClear()).Disabled(reason != "").Tooltip(reason).Clicked() {
			target := d.clear
			d.clear = dockerTarget{}
			a.clearCtrLog(target, &d.work, func() { a.refreshCtrLogManager(d, true) })
		}
	})
}

func (a *App) ctrLogManagerTable(c *ui.Context, dialog *containerDialog, d *ctrLogManager, height float32) {
	engine := &dialog.s.overview.docker.d
	podman := engine.Tool == "podman"
	ui.Row(c).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		if podman {
			widgets.Muted(c, locales.DockerCtrLLogDockerOnly()).FontSize(12)
			return
		}
		if ui.Button(c, locales.Refresh()).Disabled(d.data.busy).Clicked() {
			a.refreshCtrLogManager(d, d.data.triedRoot)
		}
		if ui.Button(c, locales.DockerCtrLReadSizes()).Disabled(d.data.busy).Clicked() {
			a.refreshCtrLogManager(d, true)
		}
		if d.data.busy {
			ui.Spinner(c).Label(locales.DockerReading())
		}
	})
	if d.data.err != "" {
		ui.Text(c, d.data.err).TextColor(theme.Danger).Selectable().MaxLines(3)
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).FillWidth().Padding(3, 4).BorderWidth(0, 0, 1, 0).BorderColor(colors.line).Children(func() {
		ctrLogSortHeading(c, locales.DockerColName(), d.sort == 0, false, 0, func() { d.sort = 0 })
		widgets.Muted(c, locales.DockerLogDriver()).Width(104).SingleLine().Shrink(0)
		ctrLogSortHeading(c, locales.DockerCtrLLogSize(), d.sort != 0, d.sort == 2, 120, func() {
			if d.sort == 1 {
				d.sort = 2
			} else {
				d.sort = 1
			}
		})
		ui.Box(c).Width(90 + ctrMenuW + 8).Shrink(0)
	})
	rows := make([]*monitor.Container, 0, len(engine.Containers))
	for i := range engine.Containers {
		rows = append(rows, &engine.Containers[i])
	}
	slices.SortFunc(rows, func(a, b *monitor.Container) int {
		one, two := d.data.rows[a.ID], d.data.rows[b.ID]
		if d.sort != 0 {
			if one.Known != two.Known {
				if one.Known {
					return -1
				}
				return 1
			}
			if order := cmp.Compare(two.Bytes, one.Bytes); order != 0 {
				if d.sort == 2 {
					return -order
				}
				return order
			}
		}
		return cmp.Compare(a.Name, b.Name)
	})
	ui.Scroll(c).MaxHeight(max(height, 120)).FillWidth().Children(func() {
		for _, ct := range rows {
			a.ctrLogManagerRow(c.Key(ct.ID), dialog, d, ct)
		}
	})
}

func ctrLogSortHeading(c *ui.Context, text string, sorted, ascending bool, width float32, sort func()) {
	label := text
	if sorted {
		if ascending || width == 0 {
			label += " ↑"
		} else {
			label += " ↓"
		}
	}
	heading := widgets.Muted(c, label).SingleLine().Cursor(ui.CursorPointer).Role(ui.RoleButton).Label(locales.DockerSortBy(text)).Tooltip(text)
	if width == 0 {
		heading.Grow(1).MinWidth(0)
	} else {
		heading.Width(width).Shrink(0)
	}
	if heading.Clicked() {
		sort()
	}
}

func (a *App) ctrLogManagerRow(c *ui.Context, dialog *containerDialog, d *ctrLogManager, ct *monitor.Container) {
	target := dockerRowTarget(dialog.s, ct)
	size := d.data.rows[ct.ID]
	shownSize := "-"
	if size.Known {
		shownSize = dockerSize(size.Bytes)
	}
	view := func() {
		a.openDockerLogs(target)
		a.ctrDlg.logs.returnTo = dialog
	}
	reason := ctrClearLogReason(target)
	viewReason := ""
	if !target.available() || !monitor.ValidName(target.id) {
		viewReason = locales.DockerUnavailable()
	}
	menu := func(m *ui.Menu) {
		if m.Item(locales.DockerLogs()).Disabled(viewReason != "").Subtitle(viewReason).Chosen() {
			view()
		}
		if m.Item(locales.DockerCtrLClear()).Disabled(reason != "").Subtitle(reason).Chosen() {
			d.clear = target
		}
	}
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Padding(3, 4).ContextMenu(menu).Role(ui.RoleGroup).Label(ct.Name).Children(func() {
		ui.Text(c, ct.Name).Grow(1).MinWidth(0).SingleLine().Tooltip(ct.Name)
		driver := cmp.Or(size.Driver, ct.LogDriver, "-")
		widgets.Muted(c, driver).Width(104).Shrink(0).SingleLine().Tooltip(driver)
		ui.Text(c, shownSize).Width(120).Shrink(0).SingleLine()
		if ui.Button(c, locales.DockerLogs()).Width(90).Shrink(0).Disabled(viewReason != "").Tooltip(viewReason).Clicked() {
			view()
		}
		dockerMoreButton(c, ct.Name, menu)
	})
}
