package app

import (
	"context"
	"errors"
	"net"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/appstore"
	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

type dockerAppJob struct {
	title   string
	work    *composeDialog
	finish  func()
	refresh bool
}

type dockerAppDialog struct {
	row                          dockerInstalledApp
	mode, value, typed, password string
	err                          error
	reading, reveal, remember    bool
	backup, pull, volumes, data  bool
	database, stop, logical      bool
	trustBackup                  bool
	file                         string
	profiles                     []string
	values                       map[string]string
	backups                      []appstore.Backup
	models                       []appstore.Model
	scroll                       ui.ScrollState
}

func (a *App) dockerAppStartJob(s *Session, project monitor.ComposeProject, title string, mutates, follow bool, task func(context.Context, func(string)) (string, error), finish func()) {
	page := &s.docker.apps
	if page.job != nil || dockerAppEngineReason(s) != "" {
		return
	}
	dialog := &composeDialog{client: s.client, project: project, options: monitor.ComposeOptions{Follow: follow}}
	page.job = &dockerAppJob{title: title, work: dialog, finish: finish, refresh: mutates}
	a.startComposeWork(s, dialog, mutates, func(ctx context.Context, report func(string)) (string, error, bool, bool) {
		out, err := task(ctx, report)
		return out, err, false, false
	})
}

func (a *App) dockerAppJobView(c *ui.Context, s *Session) {
	page, open := &s.docker.apps, true
	job := page.job
	work := job.work.work
	dockerAppModal(c, &open, job.title, func() {
		switch {
		case !work.view.done:
			ui.Spinner(c).Label(locales.DockerReading()).AlignSelf(ui.Start)
		case work.view.err != nil:
			message := locales.DockerAppFailure(composeDirectoryError(work.view.err))
			if errors.Is(work.view.err, errDockerAppExternalDeployment) {
				message = locales.DockerAppExternalInstallFailure()
			}
			ui.Text(c, message).TextColor(theme.Danger).Selectable()
		default:
			widgets.Muted(c, locales.DockerActionDone())
		}
		if work.view.output != "" {
			_, height := c.Size()
			dockerOutput(c, work.view.output, false, min(260, max(90, height-280)), &work.view.scroll)
		}
	}, func() {
		if work.view.output != "" && ui.Button(c, locales.CopyAll()).Clicked() {
			c.WriteClipboard(work.view.output)
		}
		if work.view.done {
			if ui.PrimaryButton(c, locales.Close()).Clicked() {
				open = false
			}
		} else if ui.Button(c, locales.Cancel()).Disabled(work.stopping).Clicked() {
			work.stopping = true
			work.cancel()
		}
	})
	if !open {
		if !work.view.done {
			work.cancel()
		}
		page.job = nil
		if job.refresh {
			a.refreshDockerApps(s)
		}
		if work.view.done && work.view.err == nil && job.finish != nil {
			job.finish()
		}
	}
}

func dockerAppStatus(row dockerInstalledApp) int {
	if slices.ContainsFunc(row.project.Services, func(ct monitor.Container) bool {
		return ct.Health == "unhealthy" || ct.Error != "" || ct.OOMKilled || ct.ExitCode != 0 && ct.Status == "exited"
	}) {
		return 4
	}
	if row.running() {
		if row.project.Running > 0 && row.project.Running < row.project.Total ||
			slices.ContainsFunc(row.project.Services, func(ct monitor.Container) bool { return ct.Status != "running" || ct.Paused }) {
			return 3
		}
		return 1
	}
	if row.project.Total != 0 || len(row.project.Services) != 0 {
		return 2
	}
	return 5
}

func dockerAppStates() []string {
	return []string{locales.DockerAppAll(), locales.DockerAppRunning(), locales.DockerAppStopped(), locales.DockerAppPartial(), locales.DockerAppUnhealthy(), locales.DockerAppUndeployed()}
}

func (a *App) dockerAppInstalled(c *ui.Context, s *Session) {
	page, states := &s.docker.apps, dockerAppStates()
	ui.Row(c).Padding(2, 8, 6, 8).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.MenuButton(c, states[page.stateFilter], func(menu *ui.Menu) {
			for i, state := range states {
				if menu.Item(state).Chosen() {
					page.stateFilter = i
				}
			}
		}).Label(locales.DockerAppStatus())
		if page.reading {
			ui.Spinner(c).Label(locales.DockerReading())
		}
	})
	ui.Scroll(c.Key("installed-apps")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).Padding(2, 8, 8, 8).Gap(7).FillWidth().Children(func() {
			shown := 0
			for _, row := range page.rows {
				name := row.info.ID
				if row.app != nil {
					name = row.app.Name
				}
				state := dockerAppStatus(row)
				if page.stateFilter != 0 && page.stateFilter != state || !dockerAppMatches(page.search, row.project.Project, name, row.info.Version) {
					continue
				}
				shown++
				a.dockerAppInstalledCard(c, s, row, name, states[state])
			}
			if shown == 0 && !page.reading {
				widgets.Muted(c, locales.DockerAppNoInstalled()).Padding(6)
			}
		})
	})
}

func (a *App) dockerAppInstalledCard(c *ui.Context, s *Session, row dockerInstalledApp, app, state string) {
	menu := func(menu *ui.Menu) { a.dockerAppMenu(menu, s, row) }
	ui.Column(c.Key(row.project.Project)).FillWidth().Gap(6).Radius(7).Padding(9).Background(colors.card).ContextMenu(menu).Children(func() {
		ui.Row(c).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
			dockerAppIcon(c, row.app)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, row.project.Project).Bold().SingleLine().Tooltip(row.project.Project)
				widgets.Muted(c, strings.Join(slices.DeleteFunc([]string{app, row.info.Version, state}, func(s string) bool { return s == "" }), " · ")).FontSize(12).SingleLine()
			})
			if ui.Button(c, locales.DockerAppDetails()).Shrink(0).Clicked() {
				a.dockerAppOpenDialog(s, row, "details")
			}
			ui.MenuButton(c, locales.DockerCmpActions(), menu).Shrink(0)
		})
		var details []string
		for _, port := range row.ports() {
			details = append(details, ":"+strconv.Itoa(port))
		}
		if !row.info.Created.IsZero() {
			details = append(details, row.info.Created.Local().Format("2006-01-02 15:04"))
		}
		if len(details) != 0 {
			widgets.Muted(c, strings.Join(details, " · ")).FontSize(12)
		}
		for _, site := range a.dockerSitesFor(s, row.siteTarget(s.overview.docker.d.Containers, true).Ports) {
			for _, domain := range site.Domains {
				if ui.Button(c, domain).AlignSelf(ui.Start).Tooltip(locales.DockerAppVisit()).Clicked() {
					a.dockerAppVisit(s, dockerAppSiteURL(domain, site.HTTPS))
				}
			}
		}
	})
}

func dockerAppSiteURL(domain string, tls bool) string {
	if strings.HasPrefix(domain, "http://") || strings.HasPrefix(domain, "https://") {
		return domain
	}
	if tls {
		return "https://" + domain
	}
	return "http://" + domain
}

func (a *App) dockerAppVisit(s *Session, target string) {
	if u, err := url.Parse(target); err == nil && u.Hostname() != "" && (u.Scheme == "https" || u.Scheme == "http") {
		a.desktopOpen(s, appBrowser, desktopBrowserVisit{url: target})
	}
}

func (a *App) dockerAppURL(s *Session, row dockerInstalledApp) string {
	ports := row.siteTarget(s.overview.docker.d.Containers, true).Ports
	for _, site := range a.dockerSitesFor(s, ports) {
		if len(site.Domains) != 0 {
			return dockerAppSiteURL(site.Domains[0], site.HTTPS)
		}
	}
	if row.app == nil || row.app.Web == nil {
		return ""
	}
	web := row.app.Web
	port, err := strconv.Atoi(row.info.Params[web.Param])
	if err != nil || !slices.Contains(ports, port) {
		return ""
	}
	scheme := "http"
	if web.HTTPS {
		scheme = "https"
	}
	u := url.URL{Scheme: scheme, Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), Path: web.Path}
	return u.String()
}

func (a *App) dockerAppMenu(menu *ui.Menu, s *Session, row dockerInstalledApp) {
	engine := dockerAppEngineReason(s)
	if engine == "" && monitor.CheckComposeProject(row.project.Compose) != nil {
		engine = locales.DockerCmpMetadata()
	}
	stateReason := engine
	if stateReason == "" && !row.running() {
		stateReason = locales.DockerAppNeedsRunning()
	}
	menuAction := func(label, reason string, run func()) {
		if menu.Item(label).Disabled(reason != "").Subtitle(reason).Chosen() {
			run()
		}
	}
	open := func(label, mode, reason string) {
		menuAction(label, reason, func() { a.dockerAppOpenDialog(s, row, mode) })
	}
	open(locales.DockerAppDetails(), "details", "")
	target := a.dockerAppURL(s, row)
	visitReason := stateReason
	if visitReason == "" && target == "" {
		visitReason = locales.DockerAppNoWeb()
	}
	menuAction(locales.DockerAppVisit(), visitReason, func() { a.dockerAppVisit(s, target) })
	siteReason := stateReason
	site := row.siteTarget(s.overview.docker.d.Containers, false)
	if siteReason == "" && len(site.Ports) == 0 {
		siteReason = locales.DockerSiteNoPorts()
	}
	menuAction(locales.DockerAppWebsite(), siteReason, func() { a.openDockerSiteWizard(s, site) })
	open(locales.DockerTerminal(), "terminal", stateReason)
	open(locales.DockerLogs(), "logs", engine)
	sftp := ""
	if s.sftp == nil {
		sftp = locales.DockerCmpSftpRequired()
	}
	menuAction(locales.DockerAppDirectory(), sftp, func() { a.desktopOpen(s, appFiles, row.project.Dir) })
	for _, file := range append(slices.Clone(row.project.Files), appstore.EnvFile) {
		menuAction(locales.DockerCmpEdit(path.Base(file)), sftp, func() { a.openRemoteFile(s, composeFilePath(row.project, file)) })
	}
	menu.Separator()
	for _, action := range []monitor.ComposeAction{monitor.ComposeUp, monitor.ComposeStop, monitor.ComposeRestart, monitor.ComposeRecreate} {
		why := engine
		if why == "" && (action == monitor.ComposeStop || action == monitor.ComposeRestart) {
			why = stateReason
		}
		if why == "" && action == monitor.ComposeUp && dockerAppStatus(row) == 1 {
			why = locales.DockerAppAlreadyRunning()
		}
		label := composeActionLabel(action)
		if action == monitor.ComposeUp {
			label = locales.DockerStart()
		}
		open(label, string(action), why)
	}
	update := engine
	if update == "" && len(dockerAppUpdates(row)) == 0 {
		update = locales.DockerAppUpdateUnavailable()
	}
	open(locales.DockerAppUpdate(), "update", update)
	open(locales.DockerAppBackups(), "backups", engine)
	if row.app != nil && row.app.Provides != "" {
		why := stateReason
		if _, _, ok := dockerAppProfile(row); !ok && why == "" {
			why = locales.DockerAppDatabaseUnavailable()
		}
		open(locales.DockerAppOpenDatabase(), "database", why)
		if row.app.Provides == "mysql" || row.app.Provides == "mariadb" || row.app.Provides == "postgres" {
			why := stateReason
			if why == "" && !row.builtinTemplate() {
				why = locales.DockerAppDatabaseUnavailable()
			}
			open(locales.DockerAppChangePassword(), "password", why)
		}
	}
	if row.app != nil && row.app.Ollama {
		why := stateReason
		if s.overview.docker.d.Tool == "podman" {
			why = locales.DockerAppDockerOnly()
		}
		open(locales.DockerAppModels(), "models", why)
	}
	open(locales.DockerAppUninstall(), "uninstall", engine)
}

func dockerAppUpdates(row dockerInstalledApp) []string {
	var versions []string
	if row.app != nil {
		for _, version := range row.app.Versions {
			if appstore.UpdateAllowed(row.app, row.info.Version, version.Tag) {
				versions = append(versions, version.Tag)
			}
		}
	}
	return versions
}

func (a *App) dockerAppOpenDialog(s *Session, row dockerInstalledApp, mode string) {
	d := &dockerAppDialog{row: row, mode: mode, stop: true, pull: true, backup: true}
	if versions := dockerAppUpdates(row); len(versions) != 0 {
		d.value = versions[0]
	}
	if mode != "update" {
		d.value = ""
	}
	s.docker.apps.dialog = d
	switch mode {
	case "backups", "models":
		a.dockerAppReadList(s, d)
	case "uninstall":
		d.profiles = a.dockerAppProfileNames(s, row)
	}
}

func dockerAppDialogTitle(mode string) string {
	switch mode {
	case "details":
		return locales.DockerAppDetails()
	case "terminal":
		return locales.DockerTerminal()
	case "logs":
		return locales.DockerLogs()
	case "update":
		return locales.DockerAppUpdate()
	case "uninstall":
		return locales.DockerAppUninstall()
	case "backups", "backup", "restore", "delete-backup", "upload-backup":
		return locales.DockerAppBackups()
	case "database":
		return locales.DockerAppDatabase()
	case "password":
		return locales.DockerAppChangePassword()
	case "models", "model-pull", "model-rm":
		return locales.DockerAppModels()
	case string(monitor.ComposeUp):
		return locales.DockerStart()
	}
	return composeActionLabel(monitor.ComposeAction(mode))
}

func (a *App) dockerAppDialogView(c *ui.Context, s *Session) {
	page, open := &s.docker.apps, true
	d := page.dialog
	title := dockerAppDialogTitle(d.mode)
	var confirm func()
	label := title
	dockerAppModal(c, &open, title+" · "+d.row.project.Project, func() {
		if d.err != nil {
			ui.Text(c, locales.DockerAppFailure(d.err.Error())).TextColor(theme.Danger).Selectable()
		}
		if d.reading {
			ui.Spinner(c).Label(locales.DockerReading()).AlignSelf(ui.Start)
		}
		switch d.mode {
		case "details":
			a.dockerAppDetails(c, s, d)
		case "terminal":
			for _, ct := range d.row.project.Services {
				why := ""
				if ct.Status != "running" || ct.Paused || !canSplit(s) {
					why = locales.DockerCmpTerminalReason()
				}
				if ui.Button(c.Key(ct.ID), ct.Name).AlignSelf(ui.Start).Disabled(why != "").Tooltip(why).Clicked() {
					a.openDockerTerminal(dockerRowTarget(s, &ct), monitor.CmdOf(&s.overview.docker.d))
					open = false
				}
			}
		case "logs":
			confirm = func() { a.dockerAppCompose(s, d, monitor.ComposeLogs, monitor.ComposeOptions{Tail: 500}) }
			if ui.Button(c, locales.DockerLogFollow()).AlignSelf(ui.Start).Clicked() {
				a.dockerAppCompose(s, d, monitor.ComposeLogs, monitor.ComposeOptions{Tail: 500, Follow: true})
			}
		case "update":
			ui.MenuButton(c, d.value, func(menu *ui.Menu) {
				for _, v := range d.row.app.Versions {
					if v.Tag == d.row.info.Version {
						continue
					}
					why := ""
					if !appstore.UpdateAllowed(d.row.app, d.row.info.Version, v.Tag) {
						why = locales.DockerAppManualUpgrade()
					}
					if menu.Item(v.Tag).Disabled(why != "").Subtitle(why).Chosen() {
						d.value = v.Tag
					}
				}
			}).Label(locales.DockerAppVersion()).AlignSelf(ui.Start)
			ui.Checkbox(c, &d.backup, locales.DockerAppBackupFirst())
			ui.Checkbox(c, &d.pull, locales.DockerAppPull())
			if appstore.UpdateAllowed(d.row.app, d.row.info.Version, d.value) {
				confirm = func() { a.dockerAppUpdate(s, d) }
			}
		case "uninstall":
			sites := a.dockerSitesFor(s, d.row.siteTarget(s.overview.docker.d.Containers, true).Ports)
			ui.Text(c, locales.DockerAppUninstallText(d.row.project.Project)).Selectable()
			for _, site := range sites {
				widgets.Muted(c, locales.DockerAppRelatedSite(strings.Join(site.Domains, ", ")))
			}
			composeCheckbox(c, &d.data, locales.DockerAppRemoveData(), d.row.info.Marker == "", locales.DockerAppDataNotManaged())
			ui.Checkbox(c, &d.volumes, locales.DockerAppRemoveVolumes())
			if len(d.profiles) > 0 || len(d.row.info.Dependencies) > 0 {
				var names []string
				names = append(names, d.profiles...)
				for _, dep := range d.row.info.Dependencies {
					names = append(names, dep.Project+"/"+dep.Database)
				}
				ui.Checkbox(c, &d.database, locales.DockerAppRemoveDatabase(strings.Join(names, ", ")))
			}
			if d.data {
				dockerAppField(c, locales.DockerCmpDeleteType(d.row.project.Project), &d.typed, false)
				ui.Text(c, locales.DockerCmpDirectoryLoss(d.row.project.Dir)).TextColor(colors.warningText)
			}
			if !d.data || d.typed == d.row.project.Project {
				confirm = func() { a.dockerAppUninstall(s, d) }
			}
		case "database", "password":
			label, confirm = a.dockerAppDatabaseDialog(c, s, d)
		case "backups", "backup", "restore", "delete-backup", "upload-backup":
			label, confirm = a.dockerAppBackupDialog(c, s, d)
		case "models", "model-pull", "model-rm":
			label, confirm = a.dockerAppModelDialog(c, s, d)
		default:
			ui.Text(c, locales.DockerAppConfirm(title, d.row.project.Project))
			confirm = func() { a.dockerAppCompose(s, d, monitor.ComposeAction(d.mode), monitor.ComposeOptions{}) }
		}
	}, func() {
		if ui.Button(c, locales.Close()).Clicked() {
			open = false
		}
		if confirm != nil && ui.PrimaryButton(c, label).Disabled(d.reading || dockerAppEngineReason(s) != "").Clicked() {
			confirm()
		}
	})
	if !open && page.dialog == d {
		page.dialog = nil
	}
}

func (a *App) dockerAppCompose(s *Session, d *dockerAppDialog, action monitor.ComposeAction, opts monitor.ComposeOptions) {
	remote, row := a.appRemote(s), d.row
	s.docker.apps.dialog = nil
	a.dockerAppStartJob(s, row.project, dockerAppDialogTitle(d.mode)+" · "+row.project.Project, action != monitor.ComposeLogs, opts.Follow,
		func(ctx context.Context, report func(string)) (string, error) {
			return remote.action(ctx, row.project.Compose, action, opts, report)
		}, nil)
}

func (a *App) dockerAppUpdate(s *Session, d *dockerAppDialog) {
	remote, row, target := a.appRemote(s), d.row, d.value
	backup, pull := d.backup, d.pull
	if !appstore.UpdateAllowed(row.app, row.info.Version, target) {
		return
	}
	s.docker.apps.dialog = nil
	a.dockerAppStartJob(s, row.project, locales.DockerAppUpdate()+" · "+row.project.Project+" → "+target, true, false,
		func(ctx context.Context, report func(string)) (string, error) {
			if backup {
				if _, err := remote.backup(ctx, row, true, false, report); err != nil {
					return "", err
				}
			}
			return remote.update(ctx, row, target, pull, report)
		}, nil)
}

func (r dockerAppRemote) update(ctx context.Context, row dockerInstalledApp, target string, pull bool, report func(string)) (output string, result error) {
	project := row.project.Compose
	file := path.Join(project.Dir, appstore.EnvFile)
	old, err := r.readFile(ctx, file)
	if err != nil {
		return "", err
	}
	env, err := appstore.ChangeVersion(old, target)
	if err != nil {
		return "", err
	}
	meta := row.info
	meta.Version = target
	manifest, err := meta.Encode()
	if err != nil {
		return "", err
	}
	if err := r.replace(ctx, file, []byte(env)); err != nil {
		return "", err
	}
	defer func() {
		if result != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), dockerTimeout)
			defer cancel()
			restored := r.replace(cleanup, file, []byte(old))
			if restored == nil {
				_, restored = r.action(cleanup, project, monitor.ComposeUp, monitor.ComposeOptions{}, nil)
			}
			result = errors.Join(result, restored)
		}
	}()
	if pull {
		if out, err := r.action(ctx, project, monitor.ComposePull, monitor.ComposeOptions{}, report); err != nil {
			return out, err
		}
	}
	out, err := r.action(ctx, project, monitor.ComposeUp, monitor.ComposeOptions{}, report)
	if err != nil {
		return out, err
	}
	return out, r.replace(ctx, path.Join(project.Dir, appstore.ManifestFile), manifest)
}

func (a *App) dockerAppUninstall(s *Session, d *dockerAppDialog) {
	row, remote, registry := d.row, a.appRemote(s), composeRegistryPath(s)
	data, volumes, database := d.data, d.volumes, d.database
	if data && (d.typed != row.project.Project || row.info.Marker == "") {
		return
	}
	catalog := s.docker.apps.catalog
	s.docker.apps.dialog = nil
	a.dockerAppStartJob(s, row.project, locales.DockerAppUninstall()+" · "+row.project.Project, true, false,
		func(ctx context.Context, report func(string)) (string, error) {
			out, err := remote.action(ctx, row.project.Compose, monitor.ComposeDown, monitor.ComposeOptions{Volumes: volumes}, report)
			if err != nil {
				return out, err
			}
			if database {
				if err := remote.dropDependencies(ctx, row.info.Dependencies, catalog); err != nil {
					return out, err
				}
			}
			if data {
				if err := remote.removeDir(ctx, row); err != nil {
					return out, err
				}
			} else if row.info.Marker != "" {
				file := path.Join(row.project.Dir, appstore.ManifestFile)
				if _, err := remote.command(ctx, "mv -T --no-clobber -- "+appstore.ShellArgs(file, file+".uninstalled-"+config.NewHostID()), nil); err != nil {
					return out, err
				}
			}
			return out, updateComposeRegistry(registry, composeRegistration{Project: row.project.Project}, true)
		}, func() {
			if database {
				a.dockerAppRemoveProfile(s, row)
			}
		})
}

func (r dockerAppRemote) removeDir(ctx context.Context, row dockerInstalledApp) error {
	if !monitor.ValidComposeDirectory(row.project.Dir) || !monitor.ValidName(row.info.Marker) {
		return errComposeDirectoryChanged
	}
	if r.ssh.client != nil && (r.cli.Engine.Root || r.cli.Engine.Sudo) {
		script := `set -e
[ "$(cd "$1" && pwd -P)" = "$1" ]
[ -f "$1/.finallyshell-app.json" ] && [ ! -L "$1/.finallyshell-app.json" ]
[ -f "$1/` + composeMarker(row.info.Marker) + `" ] && [ ! -L "$1/` + composeMarker(row.info.Marker) + `" ]
rm -rf --one-file-system -- "$1"`
		_, err := r.ssh.exec(ctx, true, script, row.project.Dir, nil)
		return err
	}
	return r.files.remove(ctx, row.project.Dir, row.info.Marker)
}

func (r dockerAppRemote) dropDependencies(ctx context.Context, deps []appstore.Dependency, catalog *appstore.Catalog) error {
	for _, dep := range deps {
		text, err := r.readFile(ctx, path.Join(dep.Directory, appstore.ManifestFile))
		if err != nil {
			return err
		}
		info, err := appstore.ParseInstalled([]byte(text))
		if err != nil || info.Name != dep.Project || info.Marker == "" || info.Source != "" {
			return errComposeDirectoryChanged
		}
		template := dockerAppFind(catalog, nil, info.ID, "")
		if template == nil || template.DatabaseKind() != dep.Kind {
			return errComposeDirectoryChanged
		}
		project := monitor.Compose{Project: dep.Project, Dir: dep.Directory, Files: []string{appstore.ComposeFile}}
		line, err := appstore.AdminLine(r.cli, project, template)
		if err != nil {
			return err
		}
		sql, err := appstore.DatabaseSQL(dep.Kind, dep.Database, dep.User, "", true)
		if err != nil {
			return err
		}
		if err := r.sql(ctx, line, sql); err != nil {
			return err
		}
	}
	return nil
}
