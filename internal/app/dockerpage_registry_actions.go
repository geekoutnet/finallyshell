package app

import (
	"cmp"
	"slices"
	"strings"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func (a *App) openDockerLogin(s *Session, page *dockerResourcesPage) {
	a.dockerRegistryAuth(s, page, "", "", false)
}

func (a *App) dockerRegistryAuth(s *Session, page *dockerResourcesPage, address, username string, test bool) {
	label, password := locales.DockerSysLogin(), ""
	if test {
		label = locales.DockerRegTest()
	}
	registry := cmp.Or(address, "docker.io")
	page.show(label, func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		if address == "" {
			resourceText(c, locales.DockerSysRegistry(), &registry)
		} else {
			ui.Text(c, registry).Bold().Selectable()
		}
		resourceText(c, locales.FieldUser(), &username)
		ui.Text(c, locales.FieldPassword()).FontSize(12)
		ui.TextInput(c, &password).Password().Label(locales.FieldPassword()).FillWidth()
		build := page.tool.RegistryLogin
		target := strings.ToLower(strings.TrimSpace(registry))
		user := strings.TrimSpace(username)
		hint := locales.DockerRegLoginWarning(target)
		if test {
			build, hint = page.tool.RegistryTest, locales.DockerRegTestHint(target)
		}
		widgets.Muted(c, hint).FontSize(12).FillWidth()
		input, err := build(target, user, password)
		reason := page.blocked(s)
		if err != nil {
			reason = cmp.Or(reason, locales.DockerSysInvalidLogin())
		}
		if resourceButtons(c, open, label, reason) {
			a.runDockerResource(s, page, dialog, dockerResourceStep{input: &input, private: true})
		}
	})
	page.dialog.clear = func() { password = "" }
}

func (a *App) openDockerLogout(s *Session, page *dockerResourcesPage, registry string) {
	page.show(locales.DockerSysLogout(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, registry).Bold().Selectable()
		warning := locales.DockerSysLogoutWarning()
		if page.tool.Root || page.tool.Sudo {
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

func (a *App) dockerRegistryBookmark(s *Session, page *dockerResourcesPage, initial config.DockerRegistry) {
	row := initial
	label := locales.DockerRegAdd()
	if initial.Address != "" {
		label = locales.DockerRegEdit()
	}
	page.show(label, func(c *ui.Context, _ *dockerResourceDialog, open *bool) {
		if initial.Address == "" {
			resourceText(c, locales.DockerSysRegistry(), &row.Address)
		} else {
			ui.Text(c, initial.Address).Bold().Selectable()
		}
		resourceText(c, locales.FieldName(), &row.Name)
		resourceText(c, locales.DockerRegNamespace(), &row.Namespace)
		resourceText(c, locales.DockerRegNote(), &row.Note)
		address := strings.ToLower(strings.TrimSpace(row.Address))
		namespace := strings.TrimSpace(row.Namespace)
		reason := page.blocked(s)
		host := a.dockerRegistryHost(s)
		_, err := monitor.ImagePushReference(address, cmp.Or(namespace, "library"), "example", "latest")
		switch {
		case host == nil:
			reason = cmp.Or(reason, locales.DockerRegSaveHost())
		case err != nil:
			reason = cmp.Or(reason, locales.DockerRegInvalid())
		case initial.Address == "" && slices.ContainsFunc(host.DockerRegistries, func(item config.DockerRegistry) bool { return item.Address == address }):
			reason = cmp.Or(reason, locales.DockerRegDuplicate())
		}
		if reason != "" && row.Address != "" {
			widgets.Muted(c, reason).FontSize(12)
		}
		if resourceButtons(c, open, locales.Save(), reason) {
			row.Address, row.Namespace = address, namespace
			row.Name, row.Note = strings.TrimSpace(row.Name), strings.TrimSpace(row.Note)
			entries := slices.Clone(host.DockerRegistries)
			index := slices.IndexFunc(entries, func(item config.DockerRegistry) bool { return item.Address == address })
			if index >= 0 {
				entries[index] = row
			} else {
				entries = append(entries, row)
			}
			*open = !a.saveDockerRegistryHost(host, entries, host.DockerDefaultRegistry)
		}
	})
}

func (a *App) confirmDockerRegistryDefault(s *Session, page *dockerResourcesPage, address string) {
	title, text := locales.DockerRegSetDefault(), locales.DockerRegDefaultHint(address)
	if address == "" {
		title, text = locales.DockerRegClearDefault(), locales.DockerRegClearHint()
	}
	page.show(title, func(c *ui.Context, _ *dockerResourceDialog, open *bool) {
		ui.Text(c, text).FillWidth()
		host := a.dockerRegistryHost(s)
		if resourceButtons(c, open, locales.Save(), cmp.Or(page.blocked(s), imgWhen(host == nil, locales.DockerRegSaveHost()))) {
			*open = !a.saveDockerRegistryHost(host, host.DockerRegistries, address)
		}
	})
}

func (a *App) confirmDockerRegistryRemove(s *Session, page *dockerResourcesPage, address string) {
	page.show(locales.DockerRegRemove(), func(c *ui.Context, _ *dockerResourceDialog, open *bool) {
		host := a.dockerRegistryHost(s)
		defaultAddress := ""
		if host != nil {
			defaultAddress = host.DockerDefaultRegistry
		}
		ui.Text(c, locales.DockerRegRemoveHint(address)).FillWidth()
		if defaultAddress == address {
			ui.Text(c, locales.DockerRegClearHint()).FillWidth()
			defaultAddress = ""
		}
		if resourceButtons(c, open, locales.DockerRegRemove(), cmp.Or(page.blocked(s), imgWhen(host == nil, locales.DockerRegSaveHost()))) {
			entries := slices.DeleteFunc(slices.Clone(host.DockerRegistries), func(item config.DockerRegistry) bool { return item.Address == address })
			*open = !a.saveDockerRegistryHost(host, entries, defaultAddress)
		}
	})
}

func (a *App) saveDockerRegistryHost(host *config.Host, entries []config.DockerRegistry, address string) bool {
	previous, previousDefault := host.DockerRegistries, host.DockerDefaultRegistry
	host.DockerRegistries, host.DockerDefaultRegistry = entries, address
	if err := a.saveHosts(a.hosts); err != nil {
		host.DockerRegistries, host.DockerDefaultRegistry = previous, previousDefault
		a.notify(locales.ErrSaveFailed(err.Error()))
		return false
	}
	return true
}
