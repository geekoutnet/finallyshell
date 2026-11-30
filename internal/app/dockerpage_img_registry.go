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

func (a *App) initDockerImgRegistry(s *Session, dialog *dockerImgDialog) {
	page := a.dockerResources(s)
	a.loadDockerRegistries(s, page, false)
	if dialog.tool.Tool != "docker" {
		return
	}
	if host := a.dockerRegistryHost(s); host != nil && host.DockerDefaultRegistry != "" {
		rows := dockerRegistryChoices(host, s.docker.registry.load.rows)
		if index := slices.IndexFunc(rows, func(row config.DockerRegistry) bool { return row.Address == host.DockerDefaultRegistry }); index >= 0 {
			dialog.setRegistry(rows[index])
		}
	}
}

func (dialog *dockerImgDialog) setRegistry(registry config.DockerRegistry) {
	dialog.registry, dialog.registrySelected = registry, registry.Address != ""
	if dialog.op != imgPush || !dialog.registrySelected || len(dialog.rows) == 0 {
		return
	}
	dialog.cleanTag = true
	from, path := monitor.ImageRegistryPath(dialog.rows[0].Ref)
	path, _, _ = strings.Cut(path, "@")
	prefix, last, found := strings.Cut(path, "/")
	if !found {
		last = prefix
	}
	parts := strings.Split(last, "/")
	repo, tag, _ := strings.Cut(parts[len(parts)-1], ":")
	dialog.pushRepository, dialog.pushTag = repo, cmp.Or(tag, "latest")
	dialog.pushNamespace = registry.Namespace
	if found && dialog.pushNamespace == "" && prefix != "library" && (from == registry.Address || from == "" && registry.Address == "docker.io") {
		dialog.pushNamespace = prefix
	}
}

func (dialog *dockerImgDialog) pullReference() (string, error) {
	return monitor.ImagePullReference(dialog.registry.Address, dialog.registry.Namespace, strings.TrimSpace(dialog.value))
}

func (dialog *dockerImgDialog) pushReference() (string, error) {
	return monitor.ImagePushReference(dialog.registry.Address, strings.TrimSpace(dialog.pushNamespace), strings.TrimSpace(dialog.pushRepository), strings.TrimSpace(dialog.pushTag))
}

func (a *App) dockerImgRegistryFields(c *ui.Context, dialog *dockerImgDialog) {
	if dialog.tool.Tool != "docker" {
		widgets.Muted(c, locales.DockerRegDockerOnly()).FontSize(12)
		return
	}
	s := dialog.target.session
	state := &s.docker.registry.load
	rows := dockerRegistryChoices(a.dockerRegistryHost(s), state.rows)
	if dialog.registrySelected && !slices.ContainsFunc(rows, func(row config.DockerRegistry) bool { return row.Address == dialog.registry.Address }) {
		rows = append(rows, dialog.registry)
	}
	initial := locales.DockerImgXUseRefRegistry()
	if dialog.op == imgPush {
		initial = locales.DockerImgXPushExisting()
	}
	labels, selected := []string{initial}, initial
	for _, row := range rows {
		label := row.Address
		if row.Name != "" {
			label = row.Name + " · " + label
		}
		labels = append(labels, label)
		if dialog.registry.Address == row.Address {
			selected = label
		}
	}
	ui.Text(c, locales.DockerPageRegistry()).FontSize(13).Bold()
	if ui.Select(c, &selected, labels).Label(locales.DockerPageRegistry()).FillWidth().Changed() {
		index := slices.Index(labels, selected)
		if index > 0 {
			dialog.setRegistry(rows[index-1])
		} else {
			dialog.setRegistry(config.DockerRegistry{})
		}
	}
	resourceStatus(c, state, func() { a.refreshDockerRegistry(s) })
}
