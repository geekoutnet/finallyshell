package app

import (
	"context"
	"errors"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/appstore"
	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type dockerAppInstall struct {
	app                     *appstore.App
	catalog, dir, cpu, mem  string
	in                      appstore.Install
	advanced, gpu, checking bool
	code                    *editor.State
	reason                  string
	selected                map[int]dockerInstalledApp
	review                  *dockerAppInstallReview
}

type dockerAppInstallReview struct {
	project monitor.ComposeProject
	compose []string
	files   map[string][]byte
	reveal  bool
	deploy  func()
}

func (f *dockerAppInstall) needsReview() bool { return f.app.Source != "" || f.code != nil }

func (a *App) dockerAppOpenInstall(s *Session, app *appstore.App, catalog string) {
	if dockerAppEngineReason(s) != "" {
		return
	}
	f := &dockerAppInstall{app: app, catalog: catalog, selected: make(map[int]dockerInstalledApp)}
	name := app.ID[:min(len(app.ID), 50)] + "-" + strings.ToLower(appstore.RandomPassword(4))
	f.in = appstore.Install{Name: name, Version: app.DefaultVersion(), Server: s.Host.Addr, Values: make(map[string]string)}
	for _, p := range app.Params {
		value := appstore.DefaultValue(p)
		if value == "" && p.Type == appstore.ParamPassword && (p.Required || p.Default == nil) {
			value = appstore.RandomPassword(20)
		}
		f.in.Values[p.Key] = value
	}
	if gpu := a.dockerGPU(s); app.GPU && gpu != nil && len(gpu.GPUs) > 0 {
		f.gpu = gpu.Toolkit && s.overview.docker.d.Tool == "docker"
		var memory uint64
		for _, card := range gpu.GPUs {
			memory += card.MemTotal
		}
		f.in.GPU = f.gpu && memory > 3072
	}
	page := &s.docker.apps
	page.install = f
	remote := a.appRemote(s)
	ctx, cancel := context.WithTimeout(composeContext(s), dockerTimeout)
	go func() {
		defer cancel()
		out, _ := remote.command(ctx, `timedatectl show -p Timezone --value 2>/dev/null || cat /etc/timezone 2>/dev/null`, nil)
		a.post(func() {
			if s.client == remote.client && page.install == f && f.in.Timezone == "" {
				f.in.Timezone = strings.TrimSpace(out)
			}
		})
	}()
}

func (f *dockerAppInstall) render() (appstore.Install, appstore.Rendered, string) {
	in := f.in
	var err error
	if f.cpu != "" {
		in.CPU, err = strconv.ParseFloat(f.cpu, 64)
		if err != nil {
			return in, appstore.Rendered{}, locales.DockerAppInvalid(locales.DockerAppCPU())
		}
	}
	if f.mem != "" {
		in.MemoryMB, err = strconv.Atoi(f.mem)
		if err != nil {
			return in, appstore.Rendered{}, locales.DockerAppInvalid(locales.DockerAppMemory())
		}
	}
	if f.code != nil {
		in.CustomCompose = f.code.Buffer.String()
		if strings.TrimSpace(in.CustomCompose) == "" {
			return in, appstore.Rendered{}, locales.DockerCmpInvalidFiles()
		}
	}
	in.Databases = make(map[int]appstore.DatabaseTarget)
	for i, selected := range f.selected {
		if !selected.builtinTemplate() {
			return in, appstore.Rendered{}, locales.DockerAppDatabaseUnavailable()
		}
		db := selected.app.DatabaseInfo()
		if db == nil {
			return in, appstore.Rendered{}, locales.DockerAppInvalid(locales.DockerAppDatabase())
		}
		host := ""
		for _, ct := range selected.project.Services {
			if ct.Service == db.Service && ct.Status == "running" && !ct.Paused &&
				slices.ContainsFunc(ct.Networks, func(n monitor.ContainerNetwork) bool { return n.Name == appstore.AppNetwork }) {
				host = ct.Name
				break
			}
		}
		if host == "" {
			return in, appstore.Rendered{}, locales.DockerAppDatabaseUnavailable()
		}
		in.Databases[i] = appstore.DatabaseTarget{Kind: selected.app.DatabaseKind(), Host: host, Project: selected.project.Project, Port: db.Internal}
	}
	result, err := appstore.Render(f.app, in)
	if err != nil {
		return in, result, dockerAppRenderError(f.app, err)
	}
	return in, result, ""
}

func dockerAppRenderError(app *appstore.App, err error) string {
	field, ok := err.(appstore.FieldError)
	if !ok {
		return locales.DockerAppFailure(err.Error())
	}
	label := field.Key
	for _, p := range app.Params {
		if p.Key == label {
			return locales.DockerAppInvalid(p.Label.In(dockerAppLang()))
		}
	}
	return locales.DockerAppInvalid(label)
}

func dockerAppModal(c *ui.Context, open *bool, title string, body func(), footer func()) {
	ui.Modal(c, open, func() {
		width, height := c.Size()
		ui.Column(c).Width(min(620, max(250, width-56))).Gap(9).Children(func() {
			ui.Text(c, title).FontSize(16).Bold()
			ui.Scroll(c).MaxHeight(min(570, max(145, height-180))).MinHeight(0).FillWidth().Children(func() {
				ui.Column(c).Gap(8).FillWidth().Padding(0, 4, 3, 0).Children(body)
			})
			ui.Row(c).Gap(8).Wrap().Justify(ui.End).Children(footer)
		})
	})
}

func (a *App) dockerAppInstallView(c *ui.Context, s *Session) {
	page := &s.docker.apps
	f := page.install
	if f.needsReview() && (f.checking || f.review != nil) {
		a.dockerAppInstallReviewView(c, s, f)
		return
	}
	open := true
	var reason string
	dockerAppModal(c, &open, locales.DockerAppInstallTitle(f.app.Name), func() {
		if f.app.Source != "" {
			dockerAppExternalSource(c, f.app.Source)
		}
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			dockerAppField(c, locales.FieldName(), &f.in.Name, false)
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, locales.DockerAppVersion()).FontSize(12)
				ui.MenuButton(c, f.in.Version, func(menu *ui.Menu) {
					for _, v := range f.app.Versions {
						if menu.Item(v.Tag).Chosen() {
							f.in.Version = v.Tag
						}
					}
				}).Label(locales.DockerAppVersion()).FillWidth()
			})
		})
		ui.Column(c).Gap(3).FillWidth().Children(func() {
			ui.Text(c, locales.DockerCmpDirectory()).FontSize(12)
			ui.TextInput(c, &f.dir).Label(locales.DockerCmpDirectory()).Placeholder(composeDefaultDir(f.in.Name)).FillWidth()
		})
		for _, p := range f.app.Params {
			if !p.Advanced {
				dockerAppParameter(c.Key(p.Key), f, p)
			}
		}
		for i, use := range f.app.Uses {
			a.dockerAppDatabaseChoice(c.Key(strconv.Itoa(i)), page, f, i, use)
		}
		if f.app.Web != nil {
			dockerAppField(c, locales.DockerAppDomain(), &f.in.Domain, false)
			if f.in.Domain != "" {
				f.in.External = false
				widgets.Muted(c, locales.DockerAppDomainHelp()).FontSize(12)
			}
		}
		ui.Checkbox(c, &f.in.External, locales.DockerAppExternalAccess()).Disabled(f.in.Domain != "").Tooltip(locales.DockerAppDomainHelp())
		if f.in.External {
			ui.Text(c, locales.DockerAppPublicWarning()).TextColor(colors.warningText).FontSize(12)
		} else if f.app.Source == "" {
			widgets.Muted(c, locales.DockerAppLoopback()).FontSize(12)
		}
		engine := s.overview.docker.d
		if engine.MemTotal != 0 && engine.MemTotal>>20 < uint64(max(0, f.app.MinMemoryMB)) {
			ui.Text(c, locales.DockerAppLowMemory(f.app.MinMemoryMB)).TextColor(colors.warningText)
		}
		if f.app.GPU && a.dockerGPU(s) != nil && len(a.dockerGPU(s).GPUs) > 0 {
			why := locales.DockerAppToolkit()
			if engine.Tool == "podman" {
				why = locales.DockerAppDockerOnly()
			}
			composeCheckbox(c, &f.in.GPU, locales.DockerAppGPU(), !f.gpu, why)
		}
		ui.Checkbox(c, &f.advanced, locales.DockerAppAdvanced())
		if f.advanced {
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				dockerAppField(c, locales.DockerAppCPU(), &f.cpu, false)
				dockerAppField(c, locales.DockerAppMemory(), &f.mem, false)
			})
			widgets.Muted(c, locales.DockerAppLimits(engine.CPUs, int(engine.MemTotal>>20))).FontSize(12)
			dockerAppField(c, locales.DockerAppTimezone(), &f.in.Timezone, false)
			for _, p := range f.app.Params {
				if p.Advanced {
					dockerAppParameter(c.Key(p.Key), f, p)
				}
			}
			if f.app.Source != "" {
				widgets.Muted(c, locales.DockerAppComposeSecrets()).FontSize(12)
			}
			if f.code == nil && ui.Button(c, locales.DockerAppEditCompose()).AlignSelf(ui.Start).Clicked() {
				buffer := editor.NewBuffer(f.app.Compose)
				buffer.SetLanguage(editor.LanguageFor(appstore.ComposeFile))
				f.code = &editor.State{Buffer: buffer, Font: codeFont, Label: appstore.ComposeFile}
			}
			if f.code != nil {
				f.code.Theme = codeTheme()
				editor.View(c.Key("app-compose-editor"), f.code).Height(150).FillWidth()
				if ui.Button(c, locales.DockerAppDefaultCompose()).AlignSelf(ui.Start).Clicked() {
					f.code = nil
				}
			}
		}
		_, _, reason = f.render()
		if reason == "" {
			_, reason = dockerAppProject(s, f)
		}
		if f.reason != "" {
			ui.Text(c, f.reason).TextColor(theme.Danger)
		} else if reason != "" {
			ui.Text(c, reason).TextColor(theme.Danger)
		}
	}, func() {
		if ui.Button(c, locales.Cancel()).Clicked() {
			open = false
		}
		if f.checking {
			ui.Spinner(c).Label(locales.DockerReading())
		}
		label := locales.DockerAppInstall()
		if f.needsReview() {
			label = locales.DockerAppReviewDeployment()
		}
		if ui.PrimaryButton(c, label).Disabled(reason != "" || f.checking || dockerAppEngineReason(s) != "").Tooltip(reason).Clicked() {
			a.dockerAppCheckInstall(s, f)
		}
	})
	if !open && page.install == f {
		page.install = nil
	}
}

func dockerAppExternalSource(c *ui.Context, source string) {
	ui.Text(c, locales.DockerAppSource(source)).Bold().TextColor(colors.warningText).Selectable()
	ui.Text(c, locales.DockerAppExternalTrust()).TextColor(colors.warningText)
}

func (a *App) dockerAppInstallReviewView(c *ui.Context, s *Session, f *dockerAppInstall) {
	open := true
	review := f.review
	dockerAppModal(c, &open, locales.DockerAppInstallTitle(f.app.Name), func() {
		if f.app.Source != "" {
			dockerAppExternalSource(c, f.app.Source)
		} else {
			ui.Text(c, locales.DockerAppEditedComposeTrust()).TextColor(colors.warningText)
		}
		if review == nil {
			ui.Spinner(c).Label(locales.DockerReading())
			return
		}
		ui.Text(c, review.project.Project+" · "+review.project.Dir).Selectable()
		ui.Checkbox(c, &review.reveal, locales.DockerAppShowCompose())
		if review.reveal {
			for _, name := range review.compose {
				ui.Text(c.Key(name), name).Bold()
				ui.Text(c.Key(name+"-content"), string(review.files[name])).Font("monospace").FontSize(12).PreserveSpaces().Selectable()
			}
		}
	}, func() {
		if ui.Button(c, locales.Cancel()).Clicked() {
			open = false
		}
		if review != nil {
			if ui.Button(c, locales.Edit()).Clicked() {
				f.review = nil
			}
			if ui.PrimaryButton(c, locales.DockerAppTrustInstall()).Disabled(dockerAppEngineReason(s) != "").Clicked() {
				review.deploy()
			}
		}
	})
	if !open && s.docker.apps.install == f {
		s.docker.apps.install = nil
	}
}

func dockerAppField(c *ui.Context, label string, value *string, private bool) {
	ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
		ui.Text(c, label).FontSize(12)
		input := ui.TextInput(c, value).Label(label).FillWidth()
		if private {
			input.Password()
		}
	})
}

func dockerAppParameter(c *ui.Context, f *dockerAppInstall, p appstore.Param) {
	label, value := p.Label.In(dockerAppLang()), f.in.Values[p.Key]
	for i := range f.selected {
		use := f.app.Uses[i]
		if slices.Contains([]string{use.Host, use.Port, use.Database, use.User, use.Password}, p.Key) {
			return
		}
	}
	switch p.Type {
	case appstore.ParamBool:
		checked := value == "true"
		ui.Checkbox(c, &checked, label)
		value = strconv.FormatBool(checked)
	case appstore.ParamSelect:
		ui.Text(c, label).FontSize(12)
		ui.MenuButton(c, value, func(menu *ui.Menu) {
			for _, option := range p.Options {
				if menu.Item(option).Chosen() {
					f.in.Values[p.Key] = option
				}
			}
		}).Label(label).AlignSelf(ui.Start)
		return
	case appstore.ParamPassword:
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.End).Children(func() {
			dockerAppField(c, label, &value, true)
			if ui.Button(c, locales.DockerAppGenerate()).Shrink(0).Clicked() {
				value = appstore.RandomPassword(20)
			}
		})
	default:
		dockerAppField(c, label, &value, false)
	}
	f.in.Values[p.Key] = value
	if help := p.Help.In(dockerAppLang()); help != "" {
		widgets.Muted(c, help).FontSize(12)
	}
	if warning := p.Warning.In(dockerAppLang()); warning != "" && (p.Type != appstore.ParamBool || value == "true") {
		ui.Text(c, warning).TextColor(colors.warningText).FontSize(12)
	}
}

func (a *App) dockerAppDatabaseChoice(c *ui.Context, page *dockerAppsPage, f *dockerAppInstall, i int, use appstore.Uses) {
	label := locales.DockerAppOwnDatabase(use.Kind)
	if row, ok := f.selected[i]; ok {
		label = row.project.Project
	}
	ui.Text(c, locales.DockerAppDatabase()).FontSize(12)
	ui.MenuButton(c, label, func(menu *ui.Menu) {
		if menu.Item(locales.DockerAppOwnDatabase(use.Kind)).Chosen() {
			delete(f.selected, i)
		}
		for _, row := range page.rows {
			if row.builtinTemplate() && appstore.CompatibleDatabase(use.Kind, row.app.DatabaseKind()) && row.app.DatabaseInfo() != nil {
				reason := ""
				if use.Kind == "mongo" {
					reason = locales.DockerAppDatabaseUnavailable()
				} else if !row.running() {
					reason = locales.DockerAppDatabaseUnavailable()
				}
				if menu.Item(row.project.Project).Disabled(reason != "").Subtitle(reason).Chosen() {
					f.selected[i] = row
				}
			}
		}
	}).Label(locales.DockerAppDatabase()).AlignSelf(ui.Start)
}

func dockerAppProject(s *Session, f *dockerAppInstall) (monitor.ComposeProject, string) {
	project, reason := composeNewProject(f.in.Name, f.dir)
	if reason != "" {
		return project, reason
	}
	return project, dockerAppProjectConflict(s, project)
}

func dockerAppProjectConflict(s *Session, project monitor.ComposeProject) string {
	projects := s.docker.compose.projects(&s.overview.docker.d)
	if slices.ContainsFunc(slices.Concat(projects, s.docker.apps.projects), func(p monitor.ComposeProject) bool {
		return p.Project == project.Project || p.Dir == project.Dir
	}) {
		return locales.DockerCmpDuplicate()
	}
	return ""
}

func dockerAppPortConflict(ports []int, sockets []monitor.Socket, containers []monitor.Container) int {
	for _, port := range ports {
		if slices.ContainsFunc(sockets, func(s monitor.Socket) bool { return s.Listening() && int(s.Local.Port()) == port }) {
			return port
		}
		for _, ct := range containers {
			if slices.ContainsFunc(ct.Ports, func(b monitor.PortBinding) bool { return b.HostPort == port }) {
				return port
			}
		}
	}
	return 0
}

func (a *App) dockerAppCheckInstall(s *Session, f *dockerAppInstall) {
	page := &s.docker.apps
	in, rendered, reason := f.render()
	project, projectReason := dockerAppProject(s, f)
	if reason != "" || projectReason != "" || dockerAppEngineReason(s) != "" || f.checking || f.review != nil {
		return
	}
	if dockerAppSingleInstanceExists(page, f.app) {
		f.reason = locales.DockerAppSingleInstance()
		return
	}
	f.checking, f.reason = true, ""
	project.Files = rendered.Compose
	containers := slices.Clone(s.overview.docker.d.Containers)
	remote := a.appRemote(s)
	needsReview := f.needsReview()
	network := a.netAPI()
	registry := composeRegistryPath(s)
	selected := make(map[int]dockerInstalledApp)
	for key, row := range f.selected {
		selected[key] = row
	}
	ctx, cancel := context.WithTimeout(composeContext(s), dockerTimeout)
	go func() {
		defer cancel()
		var lister monitor.NetLister
		snapshot, err := network.list(ctx, remote.client, &lister)
		var sockets []monitor.Socket
		for _, group := range snapshot.Groups {
			if group.Listen {
				sockets = append(sockets, monitor.Socket{State: "LISTEN", Proto: group.Proto, Local: group.Local})
			}
		}
		port := dockerAppPortConflict(rendered.Ports, sockets, containers)
		if err == nil && port == 0 {
			for index, target := range in.Databases {
				if target.Kind != "redis" {
					continue
				}
				row := selected[index]
				content, readErr := remote.readFile(ctx, path.Join(row.project.Dir, appstore.EnvFile))
				if readErr != nil {
					err = readErr
					break
				}
				values, parseErr := appstore.ParseEnv(content)
				if parseErr != nil {
					err = parseErr
					break
				}
				target.AdminPassword = values[row.app.DatabaseInfo().Password]
				in.Databases[index] = target
			}
			if err == nil && len(in.Databases) > 0 {
				rendered, err = appstore.Render(f.app, in)
			}
		}
		a.post(func() {
			if page.install != f || s.client != remote.client {
				return
			}
			f.checking = false
			if err != nil {
				if needsReview {
					f.reason = locales.DockerAppExternalReviewFailure()
				} else {
					f.reason = locales.DockerAppFailure(err.Error())
				}
				return
			}
			if port != 0 {
				f.reason = locales.DockerAppPortBusy(port)
				return
			}
			deploy := func() {
				if page.install != f || s.client != remote.client || s.docker.compose.cli != remote.cli || page.job != nil || dockerAppEngineReason(s) != "" {
					return
				}
				if reason := dockerAppProjectConflict(s, project); reason != "" {
					f.review, f.reason = nil, reason
					return
				}
				if port := dockerAppPortConflict(rendered.Ports, nil, s.overview.docker.d.Containers); port != 0 {
					f.review, f.reason = nil, locales.DockerAppPortBusy(port)
					return
				}
				if dockerAppSingleInstanceExists(page, f.app) {
					f.review, f.reason = nil, locales.DockerAppSingleInstance()
					return
				}
				page.install = nil
				manifest := appstore.NewInstalled(f.app, rendered, f.catalog, in.Domain, config.NewHostID(), time.Now())
				a.dockerAppStartJob(s, project, locales.DockerAppInstallTitle(project.Project), true, false, func(ctx context.Context, report func(string)) (string, error) {
					if needsReview && f.app.Source == "" {
						return remote.installReviewed(ctx, project.Compose, f.app, rendered, manifest, selected, registry)
					}
					return remote.install(ctx, project.Compose, f.app, rendered, manifest, selected, registry, report)
				}, func() {
					row := dockerInstalledApp{f.app, manifest, project}
					if in.Domain != "" {
						page.siteAfterInstall = &row
					} else if f.app.Provides != "" {
						a.dockerAppOpenDialog(s, row, "database")
					}
				})
			}
			if !needsReview {
				deploy()
			} else {
				f.review = &dockerAppInstallReview{project: project, compose: rendered.Compose, files: rendered.Files, deploy: deploy}
			}
		})
	}()
}

func dockerAppSingleInstanceExists(page *dockerAppsPage, app *appstore.App) bool {
	return !app.MultiInstance && slices.ContainsFunc(page.rows, func(row dockerInstalledApp) bool {
		return row.info.ID == app.ID && row.info.Source == app.Source
	})
}

var errDockerAppExternalDeployment = errors.New("external deployment failed")

func (r dockerAppRemote) install(ctx context.Context, project monitor.Compose, app *appstore.App, rendered appstore.Rendered, manifest appstore.Installed, selected map[int]dockerInstalledApp, registry string, report func(string)) (string, error) {
	if app.Source != "" {
		return r.installReviewed(ctx, project, app, rendered, manifest, selected, registry)
	}
	return r.deploy(ctx, project, app, rendered, manifest, selected, registry, report)
}

func (r dockerAppRemote) installReviewed(ctx context.Context, project monitor.Compose, app *appstore.App, rendered appstore.Rendered, manifest appstore.Installed, selected map[int]dockerInstalledApp, registry string) (string, error) {
	// Reviewed Compose files can contain literal secrets outside the schema.
	_, err := r.deploy(ctx, project, app, rendered, manifest, selected, registry, nil)
	if err != nil && ctx.Err() == nil {
		return "", errDockerAppExternalDeployment
	}
	return "", ctx.Err()
}

func (r dockerAppRemote) deploy(ctx context.Context, project monitor.Compose, app *appstore.App, rendered appstore.Rendered, manifest appstore.Installed, selected map[int]dockerInstalledApp, registry string, report func(string)) (string, error) {
	manifest.Directory = project.Dir
	type connection struct{ line, provision, drop string }
	var connections []connection
	for i, row := range selected {
		use := app.Uses[i]
		if use.Kind == "redis" {
			continue
		}
		line, err := appstore.AdminLine(r.cli, row.project.Compose, row.app)
		if err != nil {
			return "", err
		}
		name, user := rendered.Values[use.Database], rendered.Values[use.User]
		kind := row.app.DatabaseKind()
		provision, err := appstore.DatabaseSQL(kind, name, user, rendered.Values[use.Password], false)
		if err != nil {
			return "", err
		}
		drop, err := appstore.DatabaseSQL(kind, name, user, "", true)
		if err != nil {
			return "", err
		}
		connections = append(connections, connection{line, provision, drop})
		manifest.Dependencies = append(manifest.Dependencies, appstore.Dependency{
			Project: row.project.Project, Directory: row.project.Dir, Kind: kind,
			Database: name, User: user,
		})
	}
	if err := r.network(ctx); err != nil {
		return "", err
	}
	initial := manifest
	initial.Dependencies = nil
	if _, err := r.write(ctx, project, app, rendered, initial); err != nil {
		return "", err
	}
	if err := registerDockerApp(registry, project, manifest.Marker); err != nil {
		return "", err
	}
	var secrets []string
	for _, key := range rendered.Secrets {
		if value := rendered.Values[key]; value != "" {
			secrets = append(secrets, value, strings.ReplaceAll(value, "$", "$$"))
		}
	}
	redact := func(text string) string {
		for _, value := range secrets {
			text = strings.ReplaceAll(text, value, "••••••••")
		}
		return text
	}
	if output, err := r.action(ctx, project, monitor.ComposeValidate, monitor.ComposeOptions{}, nil); err != nil {
		// Older podman-compose versions do not implement config. The rendered
		// YAML was parsed locally and up performs the engine-side validation.
		if r.cli.Flavor != monitor.ComposePodman || !strings.Contains(output, "invalid choice: 'config'") {
			return redact(output), err
		}
	}
	if len(connections) > 0 {
		completed := 0
		var failure error
		for _, connection := range connections {
			if failure = r.sql(ctx, connection.line, connection.provision); failure != nil {
				break
			}
			completed++
		}
		if failure == nil {
			var data []byte
			data, failure = manifest.Encode()
			if failure == nil {
				failure = r.replace(ctx, path.Join(project.Dir, appstore.ManifestFile), data)
			}
		}
		if failure != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), dockerTimeout)
			defer cancel()
			for _, connection := range connections[:completed] {
				_ = r.sql(cleanup, connection.line, connection.drop)
			}
			return "", failure
		}
	}
	if report != nil && len(secrets) != 0 {
		original := report
		report = func(text string) { original(redact(text)) }
	}
	if r.cli.Flavor == monitor.ComposeV2 {
		line, err := appstore.ComposeLine(r.cli, project, "up", "-d", "--pull", "missing", "--remove-orphans")
		if err != nil {
			return "", err
		}
		out, err := r.command(ctx, line, report)
		return redact(out), err
	}
	out, err := r.action(ctx, project, monitor.ComposeUp, monitor.ComposeOptions{}, report)
	return redact(out), err
}

func (row dockerInstalledApp) siteTarget(containers []monitor.Container, loopbackOnly bool) dockerSiteTarget {
	target := dockerSiteTarget{Name: row.project.Project, Project: row.project.Project, Directory: row.project.Dir, Domain: row.info.Domain,
		WebSocket: row.app != nil && row.app.Web != nil && row.app.Web.WebSocket}
	if !monitor.ValidComposeProject(target.Project) {
		return target
	}
	for _, ct := range containers {
		if !target.matchesAppContainer(&ct) {
			continue
		}
		for _, port := range dockerSiteTCPPorts(&ct, loopbackOnly) {
			if !slices.Contains(target.Ports, port) {
				target.Ports = append(target.Ports, port)
			}
		}
	}
	// The web parameter can select the default among observed bindings.
	if row.app != nil && row.app.Web != nil {
		port, _ := strconv.Atoi(row.info.Params[row.app.Web.Param])
		if i := slices.Index(target.Ports, port); i > 0 {
			target.Ports[0], target.Ports[i] = target.Ports[i], target.Ports[0]
		}
	}
	return target
}
