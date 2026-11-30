package app

import (
	"cmp"
	"slices"
	"strings"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func (a *App) loadDockerRegistries(s *Session, page *dockerResourcesPage, force bool) {
	if page.tool.Tool != "docker" {
		return
	}
	readDockerResource(a, s, &page.system.registries, force, resourceOnce(page.tool.RegistryList(), monitor.ParseDockerRegistries))
}

func (a *App) dockerRegistryView(c *ui.Context, s *Session, page *dockerResourcesPage) {
	if page.tool.Tool != "docker" {
		overviewMessage(c, "container", locales.DockerResPodman(), nil)
		return
	}
	a.loadDockerRegistries(s, page, false)
	state := &page.system
	data := state.registries.rows
	cols := []ui.TableColumn{resourceColumn("name", locales.DockerSysRegistry(), 185), resourceColumn("helper", locales.DockerSysHelper(), 170)}
	var rows []dockerResourceRow
	for _, registry := range data.Registries {
		rows = append(rows, dockerResourceRow{registry, registry, []string{registry, data.Helpers[registry]}, nil})
	}
	for registry, helper := range data.Helpers {
		if !slices.Contains(data.Registries, registry) {
			rows = append(rows, dockerResourceRow{registry, registry, []string{registry, helper + " · " + locales.DockerSysHelperConfigured()}, nil})
		}
	}
	rows = state.registryTable.shown(rows, cols)
	menu := func(m *ui.Menu, registry string) {
		resourceCopy(c, m, labelValue{locales.DockerSysRegistry(), registry})
		reason := page.blocked(s)
		if !slices.Contains(data.Registries, registry) {
			reason = cmp.Or(reason, locales.DockerSysRegistryNotListed())
		}
		if !monitor.ValidDockerRegistry(registry) {
			reason = cmp.Or(reason, locales.DockerSysInvalidLogin())
		}
		if resourceMenuItem(m, locales.DockerSysLogout(), reason, true) {
			a.openDockerLogout(s, page, registry)
		}
	}
	resourceToolbar(c, &state.registryTable, len(rows), func() {
		if ui.PrimaryButton(c, locales.DockerSysLogin()).Disabled(page.blocked(s) != "").Shrink(0).Clicked() {
			a.openDockerLogin(s, page)
		}
		ui.Button(c, locales.DockerResManage()).Disabled(state.registryTable.selected.Len() == 0).Shrink(0).Menu(func(m *ui.Menu) {
			for _, row := range rows {
				if state.registryTable.selected.Has(row.key) {
					menu(m, row.key)
					break
				}
			}
		})
	})
	hint := locales.DockerSysRegistryHint()
	if page.tool.Root {
		hint = locales.DockerPrivRegistryHint()
	}
	widgets.Muted(c, hint).FontSize(11).SingleLine().FillWidth().Padding(0, 8, 2).Tooltip(hint)
	if data.Store != "" {
		widgets.Muted(c, locales.DockerSysStore()+": "+data.Store).FontSize(11).SingleLine().Padding(0, 8, 2)
	}
	resourceStatus(c, &state.registries, func() { a.loadDockerRegistries(s, page, true) })
	state.registryTable.draw(c, locales.DockerSysRegistries(), cols, rows, menu, nil)
}

func (a *App) openDockerLogin(s *Session, page *dockerResourcesPage) {
	registry, username, password := "docker.io", "", ""
	page.show(locales.DockerSysLogin(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, locales.DockerSysLoginHint()).TextColor(theme.TextMuted)
		resourceText(c, locales.DockerSysRegistry(), &registry)
		resourceText(c, locales.FieldUser(), &username)
		ui.Text(c, locales.FieldPassword()).FontSize(12)
		ui.TextInput(c, &password).Password().Label(locales.FieldPassword()).FillWidth()
		input, err := page.tool.RegistryLogin(cmp.Or(strings.TrimSpace(registry), "docker.io"), strings.TrimSpace(username), password)
		reason := page.blocked(s)
		key := cmp.Or(strings.TrimSpace(registry), "docker.io")
		data := page.system.registries.rows
		helper, specific := data.Helpers[key]
		if !specific {
			helper = data.Store
		}
		if helper == "" {
			reason = cmp.Or(reason, locales.DockerSysLoginHelper())
			ui.Text(c, reason).TextColor(theme.Danger)
		}
		if err != nil {
			reason = cmp.Or(reason, locales.DockerSysInvalidLogin())
		}
		if resourceButtons(c, open, locales.DockerSysLogin(), reason) {
			a.runDockerResource(s, page, dialog, dockerResourceStep{input: &input, private: true})
		}
	})
	page.dialog.clear = func() { password = "" }
}

func (a *App) openDockerLogout(s *Session, page *dockerResourcesPage, registry string) {
	page.show(locales.DockerSysLogout(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, registry).Bold().Selectable()
		warning := locales.DockerSysLogoutWarning()
		if page.tool.Root {
			warning = locales.DockerPrivRegistryLogout()
		}
		ui.Text(c, warning)
		script, err := page.tool.RegistryLogout(registry)
		reason := page.blocked(s)
		if err != nil {
			reason = cmp.Or(reason, locales.DockerSysInvalidLogin())
		}
		if resourceButtons(c, open, locales.DockerSysLogout(), reason) {
			a.runDockerResource(s, page, dialog, dockerResourceStep{script: script})
		}
	})
}
