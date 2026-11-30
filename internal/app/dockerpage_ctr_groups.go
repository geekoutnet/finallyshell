package app

import (
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

type ctrGroupView struct {
	original, name, delay, add, action string
	order                              []string
}

type ctrGroupDrag struct {
	view  *ctrGroupView
	index int
}

func (a *App) ctrGroupsMenu(c *ui.Context, s *Session) {
	if s.Host == nil {
		return
	}
	target := dockerTarget{session: s, client: s.client}
	ui.MenuButton(c, locales.DockerCtrFGroups(), func(menu *ui.Menu) {
		if menu.Item(locales.DockerCtrFGroupNew()).Chosen() {
			a.setCtrModal(&ctrModal{target: target, group: &ctrGroupView{delay: "30"}})
		}
		if len(s.Host.DockerGroups) == 0 {
			menu.Item(locales.DockerCtrFGroupNone()).Disabled(true)
		}
		for _, group := range s.Host.DockerGroups {
			menu.Submenu(group.Name, func(sub *ui.Menu) {
				for _, item := range []struct{ action, title string }{
					{"start", locales.DockerCtrFGroupStart()}, {"stop", locales.DockerCtrFGroupStop()},
					{"", locales.DockerCtrFGroupEdit()}, {"delete", locales.DockerCtrFGroupDelete()},
				} {
					reason := ctrGroupReason(s, group.Order, item.action)
					if sub.Item(item.title).Disabled(reason != "").Subtitle(reason).Chosen() {
						a.setCtrModal(&ctrModal{target: target, group: &ctrGroupView{original: group.Name, name: group.Name,
							delay: strconv.Itoa(group.Interval), order: slices.Clone(group.Order), action: item.action}})
					}
				}
			})
		}
	}).Disabled(!target.available()).Tooltip(locales.DockerCtrFGroups()).Shrink(0)
}

func ctrGroupReason(s *Session, names []string, action string) string {
	if action != "start" && action != "stop" {
		return ""
	}
	if s.overview.docker.work != nil {
		return locales.DockerUnavailable()
	}
	for _, name := range names {
		if !slices.ContainsFunc(s.overview.docker.d.Containers, func(ct monitor.Container) bool {
			return ct.Name == name && !ct.Paused && ct.Status != "paused" && ct.Status != "removing" && ct.Status != "dead" &&
				(action != "stop" || !ct.AutoRemove)
		}) {
			return locales.DockerCtrFGroupMissing()
		}
	}
	if len(names) == 0 {
		return locales.DockerCtrFGroupMissing()
	}
	return ""
}

func (a *App) ctrGroupDialog(c *ui.Context, modal *ctrModal, height float32, open *bool) {
	view, s := modal.group, modal.target.session
	title := locales.DockerCtrFGroupNew()
	if view.original != "" {
		title = locales.DockerCtrFGroupEdit()
	}
	if view.action == "" {
		ui.Text(c, title).FontSize(16).Bold()
		a.ctrGroupEditor(c, s, view, height, open)
		return
	}
	order := slices.Clone(view.order)
	switch view.action {
	case "start":
		title = locales.DockerCtrFGroupStart()
	case "stop":
		title = locales.DockerCtrFGroupStop()
		slices.Reverse(order)
	case "delete":
		title = locales.DockerCtrFGroupDelete()
	}
	ui.Text(c, title).FontSize(16).Bold()
	ui.Text(c, view.name).Selectable()
	if view.action == "delete" {
		widgets.Muted(c, locales.DockerCtrFGroupDeleteHint())
		if resourceButtons(c, open, locales.Delete(), "") {
			a.ctrStoreGroups(s, slices.DeleteFunc(slices.Clone(s.Host.DockerGroups), func(group config.DockerStartGroup) bool { return group.Name == view.original }))
			*open = false
		}
		return
	}
	interval, _ := strconv.Atoi(view.delay)
	ui.Scroll(c).MaxHeight(min(170, height/3)).FillWidth().Children(func() { ui.Text(c, strings.Join(order, "\n")).Selectable() })
	widgets.Muted(c, locales.DockerCtrFGroupDelay()+" · "+view.delay)
	cmd := monitor.CmdOf(&s.overview.docker.d)
	script, err := cmd.CtrGroupScript(view.order, interval, view.action == "start")
	reason := ctrGroupReason(s, view.order, view.action)
	if reason == "" && err != nil {
		reason = ctrErrorText(err)
	}
	if resourceButtons(c, open, strings.TrimSuffix(title, "…"), reason) {
		task := &ctrTask{target: modal.target, title: title, kind: "group", customScript: script}
		modal.task = task
		a.runCtrTask(task, script)
	}
}

func (a *App) ctrGroupEditor(c *ui.Context, s *Session, view *ctrGroupView, height float32, open *bool) {
	ctrFieldRow(c, ctrFormField{locales.FieldName(), &view.name, ""}, ctrFormField{locales.DockerCtrFGroupDelay(), &view.delay, "30"})
	widgets.Muted(c, locales.DockerCtrFGroupMembers())
	change, offset := -1, 0
	from, to := -1, -1
	ui.Scroll(c).MaxHeight(min(245, max(height-315, 100))).FillWidth().Children(func() {
		for i, name := range view.order {
			row := ui.Row(c.Key(name)).AlignItems(ui.Center).Gap(6).FillWidth()
			if drag, ok := ui.DragOver[ctrGroupDrag](row); ok && drag.view == view && drag.index != i {
				row.Background(theme.Background)
			}
			if drag, ok := ui.Drop[ctrGroupDrag](row); ok && drag.view == view {
				from, to = drag.index, i
			}
			row.Children(func() {
				ui.Text(c, name).Grow(1).MinWidth(0).SingleLine().Tooltip(name).Drag(ctrGroupDrag{view, i})
				if widgets.IconButton(c, "arrow-up", locales.DockerCtrFGroupUp()).Disabled(i == 0).Clicked() {
					change, offset = i, -1
				}
				if widgets.IconButton(c, "arrow-down", locales.DockerCtrFGroupDown()).Disabled(i+1 == len(view.order)).Clicked() {
					change, offset = i, 1
				}
				if ctrRemoveRow(c) {
					change, offset = i, 0
				}
			})
		}
	})
	if from >= 0 && from < len(view.order) && from != to {
		value := view.order[from]
		view.order = slices.Insert(slices.Delete(view.order, from, from+1), to, value)
	}
	if change >= 0 {
		if offset == 0 {
			view.order = ctrRemoveAt(view.order, change)
		} else {
			view.order[change], view.order[change+offset] = view.order[change+offset], view.order[change]
		}
	}
	var choices []string
	for _, ct := range s.overview.docker.d.Containers {
		if monitor.ValidName(ct.Name) && !slices.Contains(view.order, ct.Name) && !ctrGroupHasMember(s.Host.DockerGroups, view.original, ct.Name) {
			choices = append(choices, ct.Name)
		}
	}
	choices = ctrChoices(choices)
	if !slices.Contains(choices, view.add) && len(choices) > 0 {
		view.add = choices[0]
	}
	ui.Row(c).Gap(8).Wrap().Children(func() {
		ui.Select(c, &view.add, choices).Label(locales.DockerCtrFGroupAvailable()).Disabled(len(choices) == 0).Grow(1).MinWidth(120)
		if ui.Button(c, locales.DockerCtrFGroupAdd()).Disabled(!slices.Contains(choices, view.add)).Clicked() {
			view.order = append(view.order, view.add)
		}
	})
	name := strings.TrimSpace(view.name)
	interval, err := strconv.Atoi(view.delay)
	var reason string
	if name == "" || len(name) > 80 || strings.ContainsAny(name, "\x00\r\n\t") || err != nil || interval < 0 || interval > 86400 || len(view.order) == 0 ||
		slices.ContainsFunc(s.Host.DockerGroups, func(g config.DockerStartGroup) bool { return g.Name == name && g.Name != view.original }) ||
		slices.ContainsFunc(view.order, func(member string) bool { return ctrGroupHasMember(s.Host.DockerGroups, view.original, member) }) {
		reason = locales.DockerCtrFGroupInvalid()
	}
	if resourceButtons(c, open, locales.Save(), reason) {
		groups := slices.Clone(s.Host.DockerGroups)
		group := config.DockerStartGroup{Name: name, Interval: interval, Order: slices.Clone(view.order)}
		if index := slices.IndexFunc(groups, func(g config.DockerStartGroup) bool { return g.Name == view.original }); index >= 0 {
			groups[index] = group
		} else {
			groups = append(groups, group)
		}
		a.ctrStoreGroups(s, groups)
		*open = false
	}
}

func ctrGroupHasMember(groups []config.DockerStartGroup, except, name string) bool {
	return slices.ContainsFunc(groups, func(group config.DockerStartGroup) bool {
		return group.Name != except && slices.Contains(group.Order, name)
	})
}

func (a *App) ctrStoreGroups(s *Session, groups []config.DockerStartGroup) {
	s.Host.DockerGroups = groups
	for _, session := range a.sessions {
		if session.Host != nil && session.Host.ID == s.Host.ID {
			session.Host.DockerGroups = groups
		}
	}
	if saved := a.hosts.Host(s.Host.ID); saved != nil {
		saved.DockerGroups = groups
		if err := a.saveHosts(a.hosts); err != nil {
			a.notify(err.Error())
		}
	}
}

func (a *App) ctrUpdateGroupMember(s *Session, oldName, newName string) {
	if s.Host == nil || oldName == newName || !ctrGroupHasMember(s.Host.DockerGroups, "", oldName) {
		return
	}
	groups := slices.Clone(s.Host.DockerGroups)
	for i := range groups {
		order := slices.Clone(groups[i].Order)
		if index := slices.Index(order, oldName); index >= 0 {
			if newName == "" || ctrGroupHasMember(groups, "", newName) {
				order = slices.Delete(order, index, index+1)
			} else {
				order[index] = newName
			}
		}
		groups[i].Order = order
	}
	a.ctrStoreGroups(s, groups)
}
