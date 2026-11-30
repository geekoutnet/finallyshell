package app

import (
	"cmp"
	"maps"
	"slices"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

type dockerRegistryPage struct {
	owner dockerTarget
	tool  monitor.DockerCmd
	load  dockerResourceLoad[monitor.DockerRegistries]
	table dockerResourceTable
}

func (a *App) loadDockerRegistries(s *Session, page *dockerResourcesPage, force bool) {
	state := &s.docker.registry
	target := resourceTarget(s)
	if state.owner != target || state.tool != page.tool {
		if state.load.request != nil {
			state.load.request.cancel()
		}
		*state = dockerRegistryPage{owner: target, tool: page.tool}
	}
	if page.tool.Tool == "docker" {
		readDockerResource(a, s, &state.load, force, resourceOnce(page.tool.RegistryList(), monitor.ParseDockerRegistries))
	}
}

func (a *App) refreshDockerRegistry(s *Session) {
	a.loadDockerRegistries(s, a.dockerResources(s), true)
}

func (a *App) dockerRegistryHost(s *Session) *config.Host {
	if s.Host != nil {
		return a.hosts.Host(s.Host.ID)
	}
	return nil
}

func dockerRegistryChoices(host *config.Host, data monitor.DockerRegistries) []config.DockerRegistry {
	choices := map[string]config.DockerRegistry{"docker.io": {Address: "docker.io"}}
	add := func(address string) {
		if monitor.ValidDockerRegistry(address) {
			choices[address] = config.DockerRegistry{Address: address}
		}
	}
	for _, address := range data.Registries {
		add(address)
	}
	for address := range data.Helpers {
		add(address)
	}
	if host != nil {
		add(host.DockerDefaultRegistry)
		for _, row := range host.DockerRegistries {
			if monitor.ValidDockerRegistry(row.Address) {
				choices[row.Address] = row
			}
		}
	}
	return slices.SortedFunc(maps.Values(choices), func(a, b config.DockerRegistry) int {
		if a.Address != b.Address {
			if a.Address == "docker.io" {
				return -1
			}
			if b.Address == "docker.io" {
				return 1
			}
		}
		return cmp.Compare(a.Address, b.Address)
	})
}

func (a *App) dockerRegistrySection(c *ui.Context, s *Session) {
	page := a.dockerResources(s)
	a.stopPoll(&page.system.events.poll)
	a.loadDockerRegistries(s, page, false)
	if page.tool.Tool != "docker" {
		overviewMessage(c, "container", locales.DockerRegDockerOnly(), nil)
		return
	}
	state, host := &s.docker.registry, a.dockerRegistryHost(s)
	data := state.load.rows
	cols := []ui.TableColumn{
		resourceColumn("address", locales.DockerSysRegistry(), 153), resourceColumn("user", locales.FieldUser(), 88),
		resourceColumn("helper", locales.DockerRegHelper(), 135), resourceColumn("default", locales.DockerRegDefault(), 75),
		resourceColumn("namespace", locales.DockerRegNamespace(), 105), resourceColumn("name", locales.FieldName(), 95),
		{ID: "note", Title: locales.DockerRegNote(), MinWidth: 80, Sortable: true},
	}
	if a.dockerImgPanelWidth(c) < 750 {
		cols[0].Width, cols[1].Width, cols[2].Width = 135, 71, 123
		cols[3].Width, cols[4].Width, cols[5].Width = 66, 94, 65
		cols[6].MinWidth = 68
	}
	choices := dockerRegistryChoices(host, data)
	var rows []dockerResourceRow
	for _, row := range choices {
		helper, set := data.Helpers[row.Address]
		if !set {
			helper = data.Store
		}
		defaultLabel := ""
		if host != nil && host.DockerDefaultRegistry == row.Address {
			defaultLabel = locales.DockerRegDefault()
		}
		rows = append(rows, dockerResourceRow{row.Address, row.Address, []string{row.Address, data.Users[row.Address], helper, defaultLabel, row.Namespace, row.Name, row.Note}, nil})
	}
	rows = state.table.shown(rows, cols)
	find := func(address string) config.DockerRegistry {
		index := slices.IndexFunc(choices, func(row config.DockerRegistry) bool { return row.Address == address })
		return choices[index]
	}
	menu := func(m *ui.Menu, address string) {
		row := find(address)
		resourceCopy(c, m, labelValue{locales.DockerSysRegistry(), address})
		reason := page.blocked(s)
		if resourceMenuItem(m, locales.DockerSysLogin(), reason, false) {
			a.dockerRegistryAuth(s, page, address, data.Users[address], false)
		}
		if resourceMenuItem(m, locales.DockerRegTest(), reason, false) {
			a.dockerRegistryAuth(s, page, address, data.Users[address], true)
		}
		logoutReason := cmp.Or(reason, resourceListReason(&state.load), imgWhen(!slices.Contains(data.Registries, address), locales.DockerSysRegistryNotListed()))
		if resourceMenuItem(m, locales.DockerSysLogout(), logoutReason, true) {
			a.openDockerLogout(s, page, address)
		}
		localReason := cmp.Or(reason, imgWhen(host == nil, locales.DockerRegSaveHost()))
		if resourceMenuItem(m, locales.DockerRegEdit(), localReason, false) {
			a.dockerRegistryBookmark(s, page, row)
		}
		if resourceMenuItem(m, locales.DockerRegSetDefault(), localReason, false) {
			a.confirmDockerRegistryDefault(s, page, address)
		}
		if host != nil && host.DockerDefaultRegistry == address && resourceMenuItem(m, locales.DockerRegClearDefault(), reason, false) {
			a.confirmDockerRegistryDefault(s, page, "")
		}
		if host != nil && slices.ContainsFunc(host.DockerRegistries, func(item config.DockerRegistry) bool { return item.Address == address }) &&
			resourceMenuItem(m, locales.DockerRegRemove(), reason, true) {
			a.confirmDockerRegistryRemove(s, page, address)
		}
	}
	resourceToolbar(c, &state.table, len(rows), func() {
		if ui.PrimaryButton(c, locales.DockerSysLogin()).Disabled(page.blocked(s) != "").Tooltip(page.blocked(s)).Shrink(0).Clicked() {
			a.openDockerLogin(s, page)
		}
		reason := cmp.Or(page.blocked(s), imgWhen(host == nil, locales.DockerRegSaveHost()))
		if ui.Button(c, locales.DockerRegAdd()).Disabled(reason != "").Tooltip(reason).Shrink(0).Clicked() {
			a.dockerRegistryBookmark(s, page, config.DockerRegistry{})
		}
		selected := ""
		for _, row := range rows {
			if state.table.selected.Has(row.key) {
				selected = row.key
				break
			}
		}
		ui.Button(c, locales.DockerResManage()).Disabled(selected == "").Tooltip(imgWhen(selected == "", locales.DockerRegSelect())).Shrink(0).Menu(func(m *ui.Menu) {
			if selected != "" {
				menu(m, selected)
			}
		})
	})
	hint := locales.DockerRegHint()
	if page.tool.Root || page.tool.Sudo {
		hint = locales.DockerRegRootHint()
	}
	widgets.Muted(c, hint).FontSize(11).FillWidth().Padding(0, 8, 2)
	resourceStatus(c, &state.load, func() { a.refreshDockerRegistry(s) })
	state.table.draw(c, locales.DockerPageRegistry(), cols, rows, menu, nil)
	page.drawDialog(c)
}
