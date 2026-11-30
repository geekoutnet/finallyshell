package app

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"slices"

	"finallyshell/internal/appstore"
	"finallyshell/internal/appstore/baota"
	"finallyshell/internal/config"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

type dockerOnlineState struct {
	store                  *appstore.OnlineSources
	transport              http.RoundTripper // nil outside tests
	rows                   []appstore.OnlineSourceView
	failed                 map[string]error
	loaded, busy, managing bool
	problem                bool
	editor                 *dockerOnlineEditor
	remove, pending        string
}

type dockerOnlineEditor struct {
	previous string
	source   appstore.OnlineSource
}

func (a *App) loadDockerOnline() {
	p := &a.dockerOnline
	if p.loaded || p.busy {
		return
	}
	p.busy = true
	dir, transport := filepath.Join(config.Dir(), "appstore-online"), p.transport
	go func() {
		store, err := appstore.OpenOnlineSources(dir, transport)
		var rows []appstore.OnlineSourceView
		if err == nil {
			rows = store.List()
		}
		a.post(func() {
			p.store, p.rows, p.loaded, p.busy, p.problem = store, rows, true, false, err != nil
		})
	}()
}

// Only one user-requested source operation is presented at a time. Network
// work remains independent of the SSH session used to open the store.
func (a *App) runDockerOnline(address string, work func(*appstore.OnlineSources) error, complete func(error)) {
	p := &a.dockerOnline
	if p.store == nil || p.busy {
		return
	}
	store := p.store
	p.busy, p.problem, p.pending = true, false, address
	go func() {
		err := work(store)
		rows := store.List()
		a.post(func() {
			previous := p.rows
			p.rows, p.busy, p.pending = rows, false, ""
			for _, old := range previous {
				if old.URL == address && old.Catalog != nil && !a.dockerOnlineCatalogActive(old.Catalog) {
					for _, s := range a.sessions {
						for key := range s.docker.apps.baotaResults {
							if key.source == old.Catalog.Source {
								delete(s.docker.apps.baotaResults, key)
							}
						}
					}
				}
			}
			complete(err)
		})
	}()
}

func (a *App) syncDockerOnline(source appstore.OnlineSource) {
	requiresEnable := !source.Enabled
	var syncErr error
	a.runDockerOnline(source.URL, func(store *appstore.OnlineSources) error {
		if requiresEnable {
			source.Enabled = true
			if source.Name == "" {
				source.Name = "BaoTa App Store"
			}
			if err := store.Set(source.URL, source); err != nil {
				return err
			}
		}
		syncErr = store.Sync(context.Background(), source.URL)
		return nil
	}, func(err error) {
		p := &a.dockerOnline
		if p.failed == nil {
			p.failed = make(map[string]error)
		}
		p.failed[source.URL], p.problem = syncErr, err != nil
	})
}

func dockerOnlineName(source appstore.OnlineSource) string {
	if source.URL == appstore.DefaultOnlineStoreURL && (source.Name == "" || source.Name == "BaoTa App Store") {
		return locales.DockerAppOnlineBaota()
	}
	return source.Name
}

func dockerOnlineFailure(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return locales.DockerAppOnlineTimeout()
	case errors.Is(err, baota.ErrLimit):
		return locales.DockerAppOnlineLimit()
	case errors.Is(err, baota.ErrInvalid):
		return locales.DockerAppOnlineInvalid()
	case errors.Is(err, fs.ErrNotExist):
		return locales.DockerAppOnlineNotFound()
	default:
		return locales.DockerAppOnlineFailed()
	}
}

func (a *App) dockerStoreCatalogs(page *dockerAppsPage) []*appstore.Catalog {
	catalogs := page.imports
	for _, row := range a.dockerOnline.rows {
		if row.Enabled && row.Catalog != nil {
			if len(catalogs) == len(page.imports) {
				catalogs = slices.Clone(catalogs)
			}
			catalogs = append(catalogs, row.Catalog)
		}
	}
	return catalogs
}

func (a *App) hasDockerStoreCatalog(page *dockerAppsPage, catalog *appstore.Catalog) bool {
	if !catalog.Online() {
		return slices.Contains(page.imports, catalog)
	}
	return a.dockerOnlineCatalogActive(catalog)
}

func (a *App) dockerOnlineCatalogActive(catalog *appstore.Catalog) bool {
	return slices.ContainsFunc(a.dockerOnline.rows, func(row appstore.OnlineSourceView) bool {
		return row.Enabled && row.URL != a.dockerOnline.pending && row.Catalog == catalog
	})
}

func (a *App) dockerOnlineCatalogLabel(catalog *appstore.Catalog) string {
	for _, row := range a.dockerOnline.rows {
		if row.Catalog == catalog {
			return dockerOnlineName(row.OnlineSource) + " · " + row.URL
		}
	}
	return catalog.Source
}

func (a *App) dockerOnlineEmptyAction(c *ui.Context) {
	p := &a.dockerOnline
	if p.busy {
		ui.Spinner(c).Label(locales.DockerAppOnlineWorking())
		return
	}
	if p.problem && p.store != nil {
		ui.Text(c, locales.DockerAppOnlineSaveFailed()).TextColor(theme.Danger).Wrap()
	}
	for _, row := range p.rows {
		if row.URL != appstore.DefaultOnlineStoreURL {
			continue
		}
		if !row.Enabled {
			if ui.PrimaryButton(c, locales.DockerAppOnlineEnableBaota()).Disabled(p.busy).Clicked() {
				a.syncDockerOnline(row.OnlineSource)
			}
			return
		}
		if err := p.failed[row.URL]; err != nil {
			ui.Text(c, dockerOnlineFailure(err)).TextColor(theme.Danger).Wrap()
		}
		break
	}
	if ui.Button(c, locales.DockerAppOnlineManage()).Clicked() {
		p.managing, p.problem = true, false
	}
}

func (a *App) dockerOnlineManager(c *ui.Context) {
	p := &a.dockerOnline
	ui.Modal(c, &p.managing, func() {
		width, height := c.Size()
		ui.Column(c).Width(min(width-44, 720)).Gap(10).Children(func() {
			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				ui.Text(c, locales.DockerAppOnlineManage()).Bold().FontSize(17).Grow(1)
				if ui.Button(c, locales.DockerAppOnlineAdd()).Disabled(p.busy || p.store == nil).Clicked() {
					p.editor, p.remove, p.problem = &dockerOnlineEditor{}, "", false
				}
			})
			widgets.Muted(c, locales.DockerAppOnlineHelp()).Wrap()
			if p.store == nil && p.loaded {
				ui.Text(c, locales.DockerAppOnlineLoadFailed()).TextColor(theme.Danger).Wrap()
				if ui.Button(c, locales.Retry()).Disabled(p.busy).Clicked() {
					p.loaded = false
					a.loadDockerOnline()
				}
			}
			ui.Scroll(c.Key("online-source-list")).FillWidth().MaxHeight(max(100, height-330)).Children(func() {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					for _, row := range p.rows {
						a.dockerOnlineSourceRow(c.Key(row.URL), row)
					}
				})
			})
			if p.editor != nil {
				a.dockerOnlineEditView(c, p.editor)
			}
			if p.remove != "" {
				a.dockerOnlineRemoveView(c, p.remove)
			}
			if p.problem && p.store != nil {
				ui.Text(c, locales.DockerAppOnlineSaveFailed()).TextColor(theme.Danger).Wrap()
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Children(func() {
				if p.busy {
					ui.Spinner(c).Label(locales.DockerAppOnlineWorking())
				}
				if ui.Button(c, locales.Close()).Clicked() {
					p.managing = false
				}
			})
		})
	})
	if !p.managing {
		p.editor, p.remove = nil, ""
	}
}

func (a *App) dockerOnlineSourceRow(c *ui.Context, row appstore.OnlineSourceView) {
	p := &a.dockerOnline
	ui.Column(c).FillWidth().Gap(5).Padding(8).Radius(6).Background(colors.card).Children(func() {
		ui.Text(c, dockerOnlineName(row.OnlineSource)).Bold().Wrap()
		widgets.Muted(c, row.URL).Wrap().Selectable()
		status := locales.DockerAppOnlineDisabled()
		if row.Enabled {
			status = locales.DockerAppOnlineEnabled()
			if !row.Updated.IsZero() {
				status = locales.DockerAppOnlineLastSync(row.Updated.Local().Format("2006-01-02 15:04"))
			}
		}
		widgets.Muted(c, status).Wrap()
		if err := p.failed[row.URL]; row.Enabled && err != nil {
			ui.Text(c, dockerOnlineFailure(err)).TextColor(theme.Danger).Wrap()
		}
		ui.Row(c).FillWidth().Gap(6).Wrap().Children(func() {
			syncLabel := locales.DockerAppOnlineEnable()
			if row.Enabled {
				syncLabel = locales.DockerAppOnlineSync()
			}
			if ui.PrimaryButton(c, syncLabel).Disabled(p.busy).Clicked() {
				a.syncDockerOnline(row.OnlineSource)
			}
			if row.Enabled && ui.Button(c, locales.DockerAppOnlineDisable()).Disabled(p.busy).Clicked() {
				source := row.OnlineSource
				source.Enabled = false
				a.runDockerOnline(row.URL, func(store *appstore.OnlineSources) error { return store.Set(row.URL, source) },
					func(err error) { p.problem = err != nil })
			}
			if ui.Button(c, locales.Edit()).Disabled(p.busy).Clicked() {
				source := row.OnlineSource
				source.Name = dockerOnlineName(source)
				p.editor, p.remove, p.problem = &dockerOnlineEditor{row.URL, source}, "", false
			}
			if ui.Button(c, locales.Delete()).Disabled(p.busy).Clicked() {
				p.editor, p.remove, p.problem = nil, row.URL, false
			}
		})
	})
}

func (a *App) dockerOnlineEditView(c *ui.Context, form *dockerOnlineEditor) {
	p := &a.dockerOnline
	ui.Column(c.Key("online-source-edit")).FillWidth().Gap(6).Children(func() {
		ui.Text(c, locales.FieldName()).Bold()
		ui.TextInput(c, &form.source.Name).Label(locales.FieldName()).FillWidth().Disabled(p.busy)
		address := locales.DockerAppOnlineAddress()
		ui.Text(c, address).Bold()
		ui.TextInput(c, &form.source.URL).Label(address).Placeholder("https://example.org/apps/").FillWidth().Disabled(p.busy)
		open := true
		if composeExtraButtons(c, &open, locales.Save(), busyDockerOnlineReason(p.busy)) {
			source, previous := form.source, form.previous
			for _, row := range p.rows {
				if row.URL == previous {
					source.Enabled = row.Enabled
					break
				}
			}
			a.runDockerOnline(previous, func(store *appstore.OnlineSources) error { return store.Set(previous, source) }, func(err error) {
				p.problem = err != nil
				if err == nil {
					if !slices.ContainsFunc(p.rows, func(row appstore.OnlineSourceView) bool { return row.URL == previous }) {
						delete(p.failed, previous)
					}
					if p.editor == form {
						p.editor = nil
					}
				}
			})
		}
		if !open && !p.busy {
			p.editor, p.problem = nil, false
		}
	})
}

func (a *App) dockerOnlineRemoveView(c *ui.Context, address string) {
	p := &a.dockerOnline
	ui.Text(c, locales.DockerAppOnlineDeleteHint()).Wrap()
	ui.Row(c).Gap(8).Wrap().Children(func() {
		if ui.Button(c, locales.Cancel()).Disabled(p.busy).Clicked() {
			p.remove, p.problem = "", false
		}
		if ui.PrimaryButton(c, locales.DockerAppOnlineDelete()).Disabled(p.busy).Clicked() {
			a.runDockerOnline(address, func(store *appstore.OnlineSources) error { return store.Delete(address) }, func(err error) {
				p.problem = err != nil
				if err == nil {
					delete(p.failed, address)
					if p.remove == address {
						p.remove = ""
					}
				}
			})
		}
	})
}

func busyDockerOnlineReason(busy bool) string {
	if busy {
		return locales.DockerAppOnlineWorking()
	}
	return ""
}
