package app

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"

	"finallyshell/internal/appstore"
	"finallyshell/internal/appstore/baota"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

type dockerBaotaKey struct{ source, id string }

type dockerBaotaCheck struct {
	key     dockerBaotaKey
	view    *Session
	catalog *appstore.Catalog
	cancel  context.CancelFunc
}

func (check *dockerBaotaCheck) stop() {
	if check.cancel != nil {
		check.cancel()
	}
}

type dockerBaotaInstall struct {
	catalog      *appstore.Catalog
	row          baota.App
	archive      *baota.Archive
	source       string
	view         *Session
	externalPort bool
}

type dockerBaotaStatus uint8

const (
	dockerBaotaUnchecked dockerBaotaStatus = iota
	dockerBaotaVerified
	dockerBaotaMissing
	dockerBaotaInvalid
	dockerBaotaLimit
	dockerBaotaIncompatible
	dockerBaotaOnlineFetch
	dockerBaotaOnlineTimeout
)

func dockerBaotaSupportedCLI(cli monitor.ComposeCLI) bool {
	return cli.Engine.Tool == "docker" && cli.Flavor == monitor.ComposeV2
}

func dockerBaotaEngineReason(s *Session) string {
	if reason := dockerAppEngineReason(s); reason != "" {
		return reason
	}
	if !dockerBaotaSupportedCLI(s.docker.compose.cli) {
		return locales.DockerAppBaotaEngine()
	}
	return ""
}

func dockerBaotaResult(err error) dockerBaotaStatus {
	switch {
	case err == nil:
		return dockerBaotaVerified
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, appstore.ErrBaotaTemplateMissing):
		return dockerBaotaMissing
	case errors.Is(err, baota.ErrLimit):
		return dockerBaotaLimit
	case errors.Is(err, appstore.ErrBaotaIncompatible):
		return dockerBaotaIncompatible
	default:
		return dockerBaotaInvalid
	}
}

func (status dockerBaotaStatus) message() string {
	switch status {
	case dockerBaotaMissing:
		return locales.DockerAppBaotaMissing()
	case dockerBaotaInvalid:
		return locales.DockerAppBaotaInvalid()
	case dockerBaotaLimit:
		return locales.DockerAppBaotaLimit()
	case dockerBaotaIncompatible:
		return locales.DockerAppBaotaIncompatible()
	case dockerBaotaOnlineFetch:
		return locales.DockerAppOnlineFailed()
	case dockerBaotaOnlineTimeout:
		return locales.DockerAppOnlineTimeout()
	}
	return ""
}

func (a *App) dockerBaotaCard(c *ui.Context, s *Session, catalog *appstore.Catalog, row baota.App) {
	page := &s.docker.apps
	key := dockerBaotaKey{catalog.Source, row.ID}
	result := page.baotaResults[key]
	state, reason, detail := locales.DockerAppBaotaPending(), "", ""
	switch {
	case !dockerBaotaHasTemplate(catalog, row):
		state, reason = locales.DockerAppBaotaBrowseOnly(), locales.DockerAppBaotaMissing()
	case page.baotaCheck != nil && page.baotaCheck.key == key:
		state = locales.DockerAppBaotaChecking()
		if catalog.Online() {
			state = locales.DockerAppOnlineTemplateChecking()
		}
		reason = state
	case catalog.Online():
		state = locales.DockerAppOnlineTemplate()
		detail = result.message()
	case result == dockerBaotaVerified:
		state = locales.DockerAppBaotaVerified()
	case result != dockerBaotaUnchecked:
		state, reason = locales.DockerAppBaotaBrowseOnly(), result.message()
		detail = reason
	}
	if reason == "" && catalog.Online() && !a.dockerOnlineCatalogActive(catalog) {
		reason = locales.DockerAppOnlineWorking()
	}
	if reason == "" {
		reason = dockerBaotaEngineReason(s)
		if reason != "" && detail == "" {
			detail = reason
		}
	}
	if reason == "" && slices.ContainsFunc(page.rows, func(installed dockerInstalledApp) bool {
		return installed.info.Source == key.source && installed.info.ID == key.id
	}) {
		reason = locales.DockerAppSingleInstance()
	}
	if !catalog.Online() && reason == "" && result == dockerBaotaVerified {
		state = locales.DockerAppBaotaInstallable()
	}
	blocked := reason != "" || page.baotaCheck != nil
	install := func() { a.dockerBaotaOpenInstall(s, catalog, row.ID) }
	ui.Row(c.Key(key.source + "/" + key.id)).FillWidth().Padding(9).Gap(9).AlignItems(ui.Center).Radius(7).Background(colors.card).
		ContextMenu(func(menu *ui.Menu) {
			if menu.Item(locales.DockerAppInstall()).Disabled(blocked).Subtitle(reason).Chosen() {
				install()
			}
		}).Children(func() {
		dockerAppIcon(c, nil)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, cmp.Or(row.Title, row.Name)).Bold().SingleLine()
			if row.Title != "" && row.Title != row.Name {
				widgets.Muted(c, row.Name).FontSize(12).SingleLine()
			}
			if row.Description != "" {
				widgets.Muted(c, row.Description).FontSize(12)
			}
			ui.Text(c, locales.DockerAppSource(a.dockerOnlineCatalogLabel(catalog))).Bold().TextColor(colors.warningText).FontSize(12).SingleLine()
			widgets.Muted(c, state).FontSize(12)
			if detail != "" {
				widgets.Muted(c, detail).FontSize(12).Wrap()
			}
		})
		if ui.PrimaryButton(c, locales.DockerAppInstall()).Disabled(blocked).Tooltip(reason).Shrink(0).Clicked() {
			install()
		}
	})
}

func dockerBaotaHasTemplate(catalog *appstore.Catalog, row baota.App) bool {
	if catalog.Online() {
		return catalog.OnlineTemplate(row.Name)
	}
	return catalog.Baota.Templates[row.ID]
}

func (a *App) dockerBaotaOpenInstall(s *Session, catalog *appstore.Catalog, id string) {
	page := &s.docker.apps
	view := a.current()
	if page.baotaCheck != nil || page.install != nil || page.job != nil || page.dialog != nil ||
		!a.dockerBaotaVisible(s, view) || dockerBaotaEngineReason(s) != "" || !a.hasDockerStoreCatalog(page, catalog) ||
		catalog.Baota == nil {
		return
	}
	local := catalog.Baota
	index := slices.IndexFunc(local.Catalog.Apps, func(row baota.App) bool { return row.ID == id })
	if index < 0 || !dockerBaotaHasTemplate(catalog, local.Catalog.Apps[index]) {
		return
	}
	key := dockerBaotaKey{catalog.Source, id}
	if !catalog.Online() && page.baotaResults[key].message() != "" || slices.ContainsFunc(page.rows, func(row dockerInstalledApp) bool {
		return row.info.Source == key.source && row.info.ID == key.id
	}) {
		return
	}
	store := a.dockerOnline.store
	if catalog.Online() && store == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	check := &dockerBaotaCheck{key: key, view: view, catalog: catalog, cancel: cancel}
	page.baotaCheck = check
	row, client, connection, cli := local.Catalog.Apps[index], s.client, s.ctx, s.docker.compose.cli
	go func() {
		defer cancel()
		var app *appstore.App
		var archive *baota.Archive
		var err error
		if catalog.Online() {
			archive, err = store.OpenArchive(ctx, catalog, row.Name)
		} else {
			archive, err = catalog.OpenBaotaArchive(row.Name)
		}
		downloadFailed := catalog.Online() && err != nil
		if err == nil {
			app, err = appstore.BaotaDeployment(row, archive, key.source)
		}
		result := dockerBaotaResult(err)
		if downloadFailed && result == dockerBaotaInvalid && !errors.Is(err, baota.ErrInvalid) && !errors.Is(err, baota.ErrDuplicate) {
			result = dockerBaotaOnlineFetch
			if errors.Is(err, context.DeadlineExceeded) {
				result = dockerBaotaOnlineTimeout
			}
		}
		a.post(func() {
			if page.baotaCheck != check {
				return
			}
			page.baotaCheck = nil
			if !a.dockerBaotaVisible(s, view) || s.client != client || s.ctx != connection ||
				s.docker.compose.cli != cli || dockerBaotaEngineReason(s) != "" ||
				page.install != nil || page.job != nil || page.dialog != nil || !a.hasDockerStoreCatalog(page, catalog) {
				return
			}
			if page.baotaResults == nil {
				page.baotaResults = make(map[dockerBaotaKey]dockerBaotaStatus)
			}
			page.baotaResults[key] = result
			if result == dockerBaotaVerified {
				form := newDockerAppInstall(s, app, catalog.Version)
				form.baota = &dockerBaotaInstall{row: row, archive: archive, source: key.source, view: view,
					externalPort: strings.Contains(app.Compose, "${BIND_IP}")}
				if catalog.Online() {
					form.baota.catalog = catalog
				}
				page.install = form
			}
		})
	}()
}

func (a *App) dockerBaotaVisible(s, view *Session) bool {
	return view != nil && a.current() == view && a.connSession() == s && s.docker.section == dockerSecApps &&
		s.docker.apps.mode == 0 && !a.dockerOnline.managing && s.docker.apps.frame == a.frame && composeSessionReady(s)
}

// A form or pending check belongs to the view that initiated it.
func (a *App) stopUnseenBaotaInstalls() {
	for _, s := range a.sessions {
		page := &s.docker.apps
		if check := page.baotaCheck; check != nil && (!a.dockerBaotaVisible(s, check.view) ||
			check.catalog != nil && !a.hasDockerStoreCatalog(page, check.catalog)) {
			check.stop()
			page.baotaCheck = nil
		}
		if f := page.install; f != nil && f.baota != nil && (!a.dockerBaotaVisible(s, f.baota.view) ||
			f.baota.catalog != nil && !a.hasDockerStoreCatalog(page, f.baota.catalog)) {
			f.close(page)
		}
	}
}
