package app

import (
	"context"
	"slices"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

type dockerContainersPage struct {
	ctrList
	client   *ssh.Client
	selected map[string]bool
	visible  []string
	anchor   string
	poll     sessionPoll
	statsIDs []string
	statsCmd monitor.DockerCmd
}

func (a *App) refreshDockerContainers(s *Session) {
	s.docker.containers.poll.pollNow()
	if dialog := a.ctrDlg; dialog != nil && dialog.s == s && dialog.ctr != nil && dialog.ctr.stats != nil {
		dialog.ctr.stats.next = time.Time{}
	}
}

func (a *App) dockerContainersSection(c *ui.Context, s *Session) {
	state, page := &s.overview.docker, &s.docker.containers
	if page.selected == nil || page.client != s.client {
		page.client, page.selected, page.anchor = s.client, map[string]bool{}, ""
	}
	root := ui.Column(c).Grow(1).MinHeight(0).FillWidth().Padding(4, 8, 4, 8).Gap(4)
	width := root.Bounds().W
	if width == 0 {
		width = 460
	}
	now := c.Now()
	page.ctrList.hostAnnotations(s.Host)
	groups, shown := page.groups(state.d.Containers, now)
	page.setVisible(groups)
	if !c.WindowHidden() {
		a.keepCtrListStats(s, page)
	}
	root.Children(func() {
		a.ctrToolbar(c, s, page, shown)
		if len(state.d.Containers) == 0 {
			widgets.Muted(c, locales.DockerNoContainers()).Padding(8, 4)
			return
		}
		cols := page.columns(width-60, a.settings.DockerCtrHidden)
		a.ctrHeader(c, &page.ctrList, cols, func() { page.selectAll(c) })
		ui.Scroll(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			if shown == 0 {
				widgets.Muted(c, locales.DockerNoMatch()).Padding(8, 4)
			}
			a.ctrGroupRows(c, s, &page.ctrList, groups, cols, now, page)
		})
	})
}

func (a *App) ctrToolbar(c *ui.Context, s *Session, page *dockerContainersPage, shown int) {
	state := &s.overview.docker
	target := dockerTarget{session: s, client: s.client}
	ui.Row(c).FillWidth().Wrap().GapX(6).GapY(3).AlignItems(ui.Center).Children(func() {
		filter := locales.DockerFilter()
		ui.SearchField(c, &page.filter).Placeholder(filter).Label(filter).Grow(1).MinWidth(90).MaxWidth(260)
		labels := []string{locales.DockerCtrLAll(), locales.DockerCtrLRunning(), locales.DockerPaused(), locales.DockerCtrLStopped()}
		selected := labels[page.statusFilter]
		if ui.Select(c, &selected, labels).Label(locales.DockerCtrLState()).Width(122).Shrink(0).Changed() {
			page.statusFilter = max(0, slices.Index(labels, selected))
		}
		if widgets.ToggleIconButton(c, "layout-grid", locales.DockerGroupByProject(), !page.flat).Clicked() {
			page.flat = !page.flat
		}
		if ui.PrimaryButton(c, locales.DockerCtrNew()).Disabled(!target.available() || state.work != nil).Shrink(0).Clicked() {
			a.openCtrForm(target, nil, false, "")
		}
		if ui.Button(c, locales.DockerCtrLLogManager()).Disabled(!target.available() || len(state.d.Containers) == 0).Shrink(0).Clicked() {
			a.openCtrLogManager(target)
		}
		ui.MenuButton(c, locales.DockerCtrLColumns(), a.ctrColumnsMenu).Shrink(0)
		a.ctrGroupsMenu(c, s)
		if ids := page.selectedIDs(); len(ids) > 0 {
			ui.MenuButton(c, locales.DockerCtrSelection(len(ids)), func(menu *ui.Menu) {
				a.ctrSelectionMenu(menu, s, ids)
			}).Shrink(0)
		} else {
			label := locales.DockerCount(len(state.d.Containers), runningCount(state.d.Containers))
			if shown != len(state.d.Containers) {
				label = locales.DockerCountFiltered(shown, len(state.d.Containers))
			}
			widgets.Muted(c, label).FontSize(12).SingleLine().Shrink(0).Tooltip(label)
		}
	})
}

func ctrMatchesState(status string, filter int) bool {
	switch filter {
	case 1:
		return status == "running" || status == "restarting"
	case 2:
		return status == "paused"
	case 3:
		return status == "exited" || status == "created" || status == "dead" || status == "stopped" || status == "configured"
	}
	return true
}

type ctrColumnOption struct {
	key   string
	label func() string
}

var ctrColumnOptions = []ctrColumnOption{
	{"id", locales.DockerID}, {"image", locales.DockerColImage}, {"status", locales.DockerColStatus},
	{"ports", locales.DockerColPorts}, {"ip", locales.DockerColIP}, {"cpu", locales.Cpu},
	{"mem", locales.DockerColMemory}, {"created", locales.DockerCtrLCreated}, {"notes", locales.DockerCtrLNote},
}

func (a *App) ctrColumnsMenu(menu *ui.Menu) {
	for _, option := range ctrColumnOptions {
		hidden := a.settings.DockerCtrHidden
		if menu.Item(option.label()).Checked(!hidden.Has(option.key)).Chosen() {
			a.changeSettings(func() { a.settings.DockerCtrHidden = hidden.Toggle(option.key) })
		}
	}
}

func (page *dockerContainersPage) columns(width float32, hidden config.Names) ctrColumns {
	cols := page.ctrList.columns(width)
	// Leave room for the name, row actions, padding and gaps before adding
	// optional columns. Prefer status and usage even on compact windows.
	remaining := width - 165
	fit := func(key string, size float32) bool {
		size = cols.w.Width(key, size) + 10
		if hidden.Has(key) || size > remaining {
			return false
		}
		remaining -= size
		return true
	}
	cols.cpu = fit("cpu", ctrCPUW)
	cols.mem = fit("mem", ctrMemW)
	cols.status = fit("status", ctrStatusW)
	cols.created = fit("created", ctrCreatedW)
	cols.notes = fit("notes", ctrNotesW)
	cols.image = fit("image", 124)
	cols.ports = fit("ports", ctrPortsW)
	cols.ip = fit("ip", ctrIPW)
	cols.id = fit("id", ctrIDW)
	return cols
}

func (a *App) keepCtrListStats(s *Session, page *dockerContainersPage) {
	target := dockerTarget{session: s, client: s.client}
	var containers []monitor.Container
	var ids []string
	d := &s.overview.docker.d
	for _, ct := range d.Containers {
		if ct.Status == "running" && monitor.ValidName(ct.ID) {
			ids = append(ids, ct.ID)
			containers = append(containers, monitor.Container{ID: ct.ID, Name: ct.Name})
		}
	}
	if len(ids) == 0 || !target.available() {
		a.stopPoll(&page.poll)
		return
	}
	cmd := monitor.CmdOf(d)
	if !slices.Equal(page.statsIDs, ids) || page.statsCmd != cmd {
		a.stopPoll(&page.poll)
		page.statsIDs, page.statsCmd = ids, cmd
	}
	a.keepPolling(&page.poll, s, 3*time.Second, func() pollRead {
		script, err := cmd.CtrStatsScript(ids...)
		run := a.dockerExec(s, monitor.RunDockerProgress, nil, false).command
		return func(ctx context.Context, client *ssh.Client) func() {
			if err != nil {
				return nil
			}
			readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			output, err := run(readCtx, client, script, nil)
			if err != nil {
				return nil
			}
			samples := monitor.ParseCtrStats(containers, output)
			return func() {
				if !target.available() {
					return
				}
				for i := range d.Containers {
					ct := &d.Containers[i]
					if sample, ok := samples[ct.ID]; ok && ct.Status == "running" {
						ct.Stats = &sample
					}
				}
			}
		}
	})
}

func ctrListGauge(c *ui.Context, width float32, ct *monitor.Container, memory bool) {
	text, percent := "-", 0.0
	if ct.Status == "running" && ct.Stats != nil {
		text, percent = ctrCPUText(ct), ct.Stats.CPU
		if memory {
			text, percent = ctrMemText(ct), ct.Stats.MemPercent
		}
	}
	ui.Column(c).Width(width).Shrink(0).Gap(2).Children(func() {
		ui.Text(c, text).FontSize(12).FillWidth().TextAlign(ui.End).SingleLine().FontFeatures("tnum").Tooltip(text)
		if text != "-" {
			ui.Progress(c, min(max(percent/100, 0), 1)).Height(3).FillWidth().Label(text)
		}
	})
}

func (page *dockerContainersPage) setVisible(groups []ctrGroup) {
	page.visible = page.visible[:0]
	shown := make(map[string]bool)
	for _, group := range groups {
		if page.closed[group.project] {
			continue
		}
		for _, container := range group.list {
			page.visible = append(page.visible, container.ID)
			shown[container.ID] = true
		}
	}
	for id := range page.selected {
		if !shown[id] {
			delete(page.selected, id)
		}
	}
	if !shown[page.anchor] {
		page.anchor = ""
	}
}

func (page *dockerContainersPage) selectedIDs() []string {
	var ids []string
	for _, id := range page.visible {
		if page.selected[id] {
			ids = append(ids, id)
		}
	}
	return ids
}

func (page *dockerContainersPage) click(id string, mods ui.Modifiers) {
	if mods&ui.Shift != 0 {
		start, end := slices.Index(page.visible, page.anchor), slices.Index(page.visible, id)
		if start >= 0 && end >= 0 {
			if mods&(ui.Ctrl|ui.Cmd) == 0 {
				clear(page.selected)
			}
			for _, visible := range page.visible[min(start, end) : max(start, end)+1] {
				page.selected[visible] = true
			}
			return
		}
	}
	if mods&(ui.Ctrl|ui.Cmd) == 0 {
		clear(page.selected)
	}
	if page.selected[id] {
		delete(page.selected, id)
	} else {
		page.selected[id] = true
	}
	page.anchor = id
}

func (page *dockerContainersPage) selectAll(c *ui.Context) {
	state := ui.CheckOff
	if count := len(page.selected); count > 0 {
		state = ui.CheckMixed
		if count == len(page.visible) {
			state = ui.CheckOn
		}
	}
	label := locales.SelectAll()
	if ui.CheckboxState(c, &state, "").Label(label).Tooltip(label).Width(20).Shrink(0).Disabled(len(page.visible) == 0).Changed() {
		clear(page.selected)
		if state == ui.CheckOn {
			for _, id := range page.visible {
				page.selected[id] = true
			}
		}
		c.Invalidate()
	}
}

func (page *dockerContainersPage) checkbox(c *ui.Context, container *monitor.Container) {
	checked := page.selected[container.ID]
	if ui.Checkbox(c, &checked, "").Label(locales.ManagerSelectRow(container.Name)).Width(20).Shrink(0).Changed() {
		page.click(container.ID, ui.Ctrl|c.Modifiers())
		c.Invalidate()
	}
}

func (a *App) ctrSelectionMenu(menu *ui.Menu, s *Session, ids []string) {
	target := dockerTarget{session: s, client: s.client}
	for _, action := range []dockerAction{dockerStart, dockerStop, dockerRestart, dockerPause, dockerUnpause, dockerKill, dockerRemove} {
		modal := &ctrTask{target: target, action: action, ids: slices.Clone(ids), title: action.title(false)}
		reason := modal.unavailable(a)
		if menu.Item(modal.title).Disabled(reason != "").Subtitle(reason).Chosen() {
			modal.names = ctrTargetNames(s, ids)
			a.openCtrTask(modal)
		}
	}
	menu.Separator()
	reason := ctrStatsReason(target, ids)
	if menu.Item(locales.DockerCtrStats()).Disabled(reason != "").Subtitle(reason).Chosen() {
		a.openCtrStats(target, ids)
	}
}
