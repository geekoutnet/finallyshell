package app

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/appstore"
	"finallyshell/internal/config"
	"finallyshell/internal/icons"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

// dockerAppsPage is the state of the section, kept in Session.docker.
type dockerAppsPage struct {
	client                   *ssh.Client
	mode, stateFilter        int
	category, search         string
	imports                  []*appstore.Catalog
	rows                     []dockerInstalledApp
	projects                 []monitor.ComposeProject
	read, reading, importing bool
	err                      error
	frame, readID            uint64
	at, engineAt             time.Time
	install                  *dockerAppInstall
	baotaCheck               *dockerBaotaCheck
	baotaResults             map[dockerBaotaKey]dockerBaotaStatus
	siteAfterInstall         *dockerInstalledApp
	dialog                   *dockerAppDialog
	job                      *dockerAppJob
}

type dockerInstalledApp struct {
	app     *appstore.App
	info    appstore.Installed
	project monitor.ComposeProject
}

func (row dockerInstalledApp) ports() []int {
	var ports []int
	if row.app != nil && row.app.Web != nil {
		if port, _ := strconv.Atoi(row.info.Params[row.app.Web.Param]); port > 0 && port <= 65535 {
			ports = append(ports, port)
		}
	}
	for _, ct := range row.project.Services {
		for _, binding := range ct.Ports {
			if binding.HostPort > 0 && binding.Proto == "tcp" && !slices.Contains(ports, binding.HostPort) {
				ports = append(ports, binding.HostPort)
			}
		}
	}
	for _, port := range row.info.Ports(row.app) {
		if !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	return ports
}

func (row dockerInstalledApp) running() bool {
	return row.project.Running > 0 || slices.ContainsFunc(row.project.Services, func(ct monitor.Container) bool { return ct.Status == "running" && !ct.Paused })
}

func dockerAppEngineReason(s *Session) string {
	if s.docker.compose.cli.Engine != monitor.CmdOf(&s.overview.docker.d) {
		return locales.DockerReading()
	}
	return composeUnavailable(s)
}

func dockerAppLang() string { return i18n.Locale() }

func dockerAppFind(imports []*appstore.Catalog, id, source string) *appstore.App {
	if source == "" {
		return nil
	}
	for _, imported := range imports {
		if app := imported.App(id); app != nil && app.Source == source {
			return app
		}
	}
	return nil
}

// refreshDockerApps reads again what the section shows, on the refresh button.
func (a *App) refreshDockerApps(s *Session) {
	if !composeSessionReady(s) {
		return
	}
	page := &s.docker.apps
	if page.client != s.client {
		if page.install != nil {
			page.install.close(page)
		}
		if page.baotaCheck != nil {
			page.baotaCheck.stop()
		}
		*page = dockerAppsPage{client: s.client}
	}
	if s.docker.compose.client != s.client || s.docker.compose.cli.Engine != monitor.CmdOf(&s.overview.docker.d) ||
		!s.docker.compose.read && !s.docker.compose.reading {
		a.refreshDockerCompose(s)
	}
	page.readID++
	page.reading, page.at = true, time.Now()
	readID, remote, engineAt := page.readID, a.appRemote(s), s.overview.docker.at
	projects := s.docker.compose.projects(&s.overview.docker.d)
	registry := composeRegistryPath(s)
	ctx, cancel := context.WithTimeout(composeContext(s), dockerTimeout)
	go func() {
		defer cancel()
		imports, err := appstore.Imports(config.AppCatalogsDir())
		projects = dockerAppDiscover(ctx, remote, projects)
		var rows []dockerInstalledApp
		for _, project := range projects {
			if ctx.Err() != nil || !monitor.ValidComposeDirectory(project.Dir) || !monitor.ValidComposeProject(project.Project) {
				continue
			}
			var info appstore.Installed
			if content, readErr := remote.readFile(ctx, path.Join(project.Dir, appstore.ManifestFile)); readErr == nil {
				if manifest, parseErr := appstore.ParseInstalled([]byte(content)); parseErr == nil {
					info = manifest
				}
			}
			if info.Name != project.Project || info.Directory != "" && info.Directory != project.Dir {
				info = appstore.Identify(project.Services, appstore.Installed{})
			}
			if info.ID == "" {
				continue
			}
			if info.GPU && len(project.Files) == 1 && path.Base(project.Files[0]) == appstore.ComposeFile {
				project.Files = append(slices.Clone(project.Files), appstore.GPUFile)
			}
			if info.Marker != "" {
				_ = registerDockerApp(registry, project.Compose, info.Marker)
			}
			var app *appstore.App
			if info.BaotaAppName == "" {
				app = dockerAppFind(imports, info.ID, info.Source)
			}
			rows = append(rows, dockerInstalledApp{app, info, project})
		}
		slices.SortStableFunc(rows, func(a, b dockerInstalledApp) int { return b.info.Created.Compare(a.info.Created) })
		a.post(func() {
			if page.readID != readID || s.client != remote.client || !slices.Contains(a.sessions, s) {
				return
			}
			page.imports, page.rows, page.projects = imports, rows, projects
			page.baotaResults = nil
			page.engineAt = engineAt
			page.err, page.read, page.reading = err, true, false
		})
	}()
}

func registerDockerApp(registry string, project monitor.Compose, marker string) error {
	return changeComposeRegistry(registry, func(entries []composeRegistration) []composeRegistration {
		entry := composeRegistration{Project: project.Project, Dir: project.Dir, Marker: marker, Files: project.Files}
		if i := slices.IndexFunc(entries, func(old composeRegistration) bool { return old.Project == project.Project }); i >= 0 {
			entry.Remark = entries[i].Remark
			entry.Template = entries[i].Template
			entries[i] = entry
			return entries
		}
		return append(entries, entry)
	})
}

func dockerAppDiscover(ctx context.Context, remote dockerAppRemote, projects []monitor.ComposeProject) []monitor.ComposeProject {
	// The remote Compose labels and local registrations provide custom paths.
	// Scan the conventional root as well, including stopped/un-deployed apps.
	out, err := remote.command(ctx, `if [ -d /opt/compose ] && [ "$(cd /opt/compose && pwd -P)" = /opt/compose ]; then
find /opt/compose -mindepth 2 -maxdepth 2 -type f -name '.finallyshell-app.json' -print; fi`, nil)
	if err != nil {
		return projects
	}
	for line := range strings.Lines(out) {
		file := strings.TrimSpace(line)
		dir := path.Dir(file)
		if path.Dir(dir) != "/opt/compose" || path.Base(file) != appstore.ManifestFile ||
			strings.Contains(path.Base(dir), ".restore-") || strings.Contains(path.Base(dir), ".failed-") ||
			slices.ContainsFunc(projects, func(p monitor.ComposeProject) bool { return p.Dir == dir }) {
			continue
		}
		text, err := remote.readFile(ctx, file)
		if err != nil {
			continue
		}
		info, err := appstore.ParseInstalled([]byte(text))
		if err == nil && (info.Directory == "" || info.Directory == dir) && !slices.ContainsFunc(projects, func(p monitor.ComposeProject) bool { return p.Project == info.Name }) {
			projects = append(projects, monitor.ComposeProject{Compose: monitor.Compose{Project: info.Name, Dir: dir, Files: []string{appstore.ComposeFile}}})
		}
	}
	return projects
}

// dockerAppsSection draws the store and the installed projects.
func (a *App) dockerAppsSection(c *ui.Context, s *Session) {
	page := &s.docker.apps
	if page.mode == 0 {
		a.loadDockerOnline()
	}
	if composeSessionReady(s) && (page.client != s.client || !page.reading && (!page.read ||
		page.frame+1 < a.frame && time.Since(page.at) > dockerStale || !s.docker.compose.reading && s.docker.compose.at.After(page.at) ||
		s.docker.compose.cli.Engine != monitor.CmdOf(&s.overview.docker.d) ||
		!s.overview.docker.loading && s.overview.docker.at.After(page.engineAt))) {
		a.refreshDockerApps(s)
	}
	ds := &s.overview.docker
	if row := page.siteAfterInstall; row != nil && !ds.loading {
		page.siteAfterInstall = nil
		if ds.err == nil && composeSessionReady(s) {
			a.openDockerSiteWizard(s, row.siteTarget(ds.d.Containers, false))
		} else {
			a.notify(locales.DockerUnavailable())
		}
	}
	page.frame = a.frame
	ui.Column(c.Key("docker-app-store")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Row(c).FillWidth().Wrap().Gap(8).Padding(6, 8).AlignItems(ui.Center).Children(func() {
			ui.Segmented(c, &page.mode, locales.DockerAppStore(), locales.DockerAppInstalled()).Label(locales.DockerPageApps()).Shrink(0)
			ui.SearchField(c, &page.search).Label(locales.DockerAppSearch()).Placeholder(locales.DockerAppSearch()).MinWidth(110).MaxWidth(250).Grow(1)
			if page.mode == 0 {
				ui.MenuButton(c, locales.DockerAppImport(), func(menu *ui.Menu) {
					if menu.Item(locales.DockerAppImportFolder()).Chosen() {
						a.dockerAppImport(s, false)
					}
					if menu.Item(locales.DockerAppImportZip()).Chosen() {
						a.dockerAppImport(s, true)
					}
				}).Disabled(page.importing).Shrink(0)
				if ui.Button(c, locales.DockerAppOnlineManage()).Shrink(0).Clicked() {
					a.dockerOnline.managing, a.dockerOnline.problem = true, false
				}
			}
		})
		if page.err != nil {
			ui.Text(c, locales.DockerAppFailure(page.err.Error())).TextColor(theme.Danger)
		}
		if page.mode == 0 {
			a.dockerAppStore(c, s)
		} else {
			a.dockerAppInstalled(c, s)
		}
	})
	switch {
	case page.job != nil:
		a.dockerAppJobView(c, s)
	case page.install != nil:
		a.dockerAppInstallView(c, s)
	case page.dialog != nil:
		a.dockerAppDialogView(c, s)
	case page.mode == 0 && a.dockerOnline.managing:
		a.dockerOnlineManager(c)
	}
}

func (a *App) dockerAppStore(c *ui.Context, s *Session) {
	page := &s.docker.apps
	catalogs := a.dockerStoreCatalogs(page)
	if page.reading && !page.read && len(catalogs) == 0 {
		overviewMessage(c, "package", locales.DockerReading(), func() { ui.Spinner(c).Label(locales.DockerReading()) })
		return
	}
	if len(catalogs) == 0 {
		overviewMessage(c, "package", locales.DockerAppNoCatalogs(), func() { a.dockerOnlineEmptyAction(c) })
		return
	}
	lang := dockerAppLang()
	ui.Row(c).Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Children(func() {
		ui.Scroll(c.Key("app-categories")).Width(222).Shrink(0).MinHeight(0).Children(func() {
			ui.Column(c).Padding(6).Gap(3).FillWidth().Children(func() {
				category := func(key, name string) {
					button := ui.Button(c.Key(key), name).FillWidth().Tooltip(name)
					if page.category == key {
						button.Background(colors.note)
					}
					if button.Clicked() {
						page.category = key
					}
				}
				category("", locales.DockerAppAll())
				var categories []appstore.Category
				seen := make(map[string]bool)
				add := func(item appstore.Category) {
					if !seen[item.Key] {
						seen[item.Key] = true
						categories = append(categories, item)
					}
				}
				baotaCategory := func(key, label string, order int) {
					add(appstore.Category{Key: key, Name: appstore.Text{"en": cmp.Or(label, key)}, Order: order})
				}
				for _, catalog := range catalogs {
					for _, item := range catalog.Categories {
						add(item)
					}
					if local := catalog.Baota; local != nil {
						for _, item := range local.Catalog.Categories {
							baotaCategory(item.Name, item.Title, int(item.Sort))
						}
						for _, row := range local.Catalog.Apps {
							if row.Category != "" {
								baotaCategory(row.Category, row.CategoryTitle, 0)
							}
						}
					}
				}
				slices.SortStableFunc(categories, func(a, b appstore.Category) int { return cmp.Compare(a.Order, b.Order) })
				if !seen[page.category] {
					page.category = ""
				}
				for _, item := range categories {
					category(item.Key, item.Name.In(lang))
				}
			})
		})
		ui.Scroll(c.Key("app-store-list")).Grow(1).MinWidth(0).MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(6, 8).Gap(7).Children(func() {
				shown := 0
				for _, catalog := range catalogs {
					if local := catalog.Baota; local != nil {
						if count := len(local.Catalog.Diagnostics); count != 0 {
							widgets.Muted(c.Key(catalog.Source), locales.DockerAppBaotaDiagnostics(catalog.Source, count)).Wrap()
						}
						for _, row := range local.Catalog.Apps {
							if page.category != "" && page.category != row.Category ||
								!dockerAppMatches(page.search, row.Title, row.Name, row.ID, row.Description) {
								continue
							}
							shown++
							a.dockerBaotaCard(c, s, catalog, row)
						}
					}
					for _, app := range catalog.Apps {
						if page.category != "" && page.category != app.Category ||
							!dockerAppMatches(page.search, app.Name, app.ID, app.Description.In(lang)) {
							continue
						}
						shown++
						a.dockerAppCard(c, s, catalog, app)
					}
				}
				if shown == 0 {
					widgets.Muted(c, locales.DockerAppNoResults())
				}
			})
		})
	})
}

func dockerAppMatches(search string, fields ...string) bool {
	needle := strings.ToLower(strings.TrimSpace(search))
	return needle == "" || slices.ContainsFunc(fields, func(field string) bool { return strings.Contains(strings.ToLower(field), needle) })
}

func dockerAppIcon(c *ui.Context, app *appstore.App) {
	name, background := "package", "#476F9E"
	if app != nil {
		name, background = app.Icon.Lucide, app.Icon.Color
	}
	icon := icons.Get(name)
	if icon == nil {
		icon = icons.Get("package")
	}
	ui.Row(c).Width(36).Height(36).Shrink(0).AlignItems(ui.Center).Justify(ui.Center).Radius(8).
		Background(ui.Hex(background)).Children(func() { ui.Icon(c, icon).Size(19, 19).TextColor(ui.Hex("#ffffff")) })
}

func (a *App) dockerAppCard(c *ui.Context, s *Session, catalog *appstore.Catalog, app *appstore.App) {
	page, count := &s.docker.apps, 0
	for _, row := range page.rows {
		if row.info.ID == app.ID && row.info.Source == app.Source {
			count++
		}
	}
	reason := dockerAppEngineReason(s)
	if reason == "" && !app.MultiInstance && count > 0 {
		reason = locales.DockerAppSingleInstance()
	}
	install := func() { a.dockerAppOpenInstall(s, app, catalog.Version) }
	ui.Row(c.Key(app.Source + "/" + app.ID)).FillWidth().Padding(9).Gap(9).AlignItems(ui.Center).Radius(7).Background(colors.card).
		ContextMenu(func(menu *ui.Menu) {
			if menu.Item(locales.DockerAppInstall()).Disabled(reason != "").Subtitle(reason).Chosen() {
				install()
			}
		}).Children(func() {
		dockerAppIcon(c, app)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, app.Name).Bold().SingleLine()
			widgets.Muted(c, app.Description.In(dockerAppLang())).FontSize(12)
			if count != 0 {
				widgets.Muted(c, locales.DockerAppInstalledCount(count)).FontSize(12)
			}
			if app.Source != "" {
				ui.Text(c, locales.DockerAppSource(app.Source)).Bold().TextColor(colors.warningText).FontSize(12).SingleLine().Tooltip(locales.DockerAppExternalTrust())
			}
		})
		if ui.PrimaryButton(c, locales.DockerAppInstall()).Disabled(reason != "").Tooltip(reason).Shrink(0).Clicked() {
			install()
		}
	})
}

func (a *App) dockerAppImport(s *Session, zipped bool) {
	page, client := &s.docker.apps, s.client
	page.importing = true
	go func() {
		var file string
		var err error
		if zipped {
			file, err = a.plat.OpenFileOfType(WindowMain, locales.DockerAppImportZip(), "ZIP", []string{"zip"})
		} else {
			file, err = a.plat.OpenFolder(WindowMain, locales.DockerAppImportFolder())
		}
		if err == nil && file != "" {
			_, err = appstore.Import(config.AppCatalogsDir(), file, zipped)
		}
		a.post(func() {
			if s.client != client || !slices.Contains(a.sessions, s) {
				return
			}
			page.importing = false
			if err != nil && !errors.Is(err, os.ErrClosed) {
				page.err = err
			} else if file != "" {
				page.category, page.search = "", ""
				a.refreshDockerApps(s)
			}
		})
	}()
}
