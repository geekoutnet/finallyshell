package app

import (
	"context"
	"errors"
	"maps"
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
	review                  *dockerAppInstallReview
	baota                   *dockerBaotaInstall
	cancelCheck             context.CancelFunc
}

type dockerAppInstallReview struct {
	project monitor.ComposeProject
	compose []string
	files   map[string][]byte
	baota   *appstore.BaotaReview
	reveal  bool
	// Templates that ask for access beyond their directory need a confirmation.
	confirmed bool
	deploy    func()
}

func (review *dockerAppInstallReview) blocked() bool {
	return review.baota != nil && len(review.baota.Risks) != 0 && !review.confirmed
}

func dockerBaotaRiskLabel(code string) string {
	switch code {
	case appstore.BaotaRiskPrivileged:
		return locales.DockerAppBaotaRiskPrivileged()
	case appstore.BaotaRiskHostNetwork:
		return locales.DockerAppBaotaRiskHostNetwork()
	case appstore.BaotaRiskHostNamespace:
		return locales.DockerAppBaotaRiskHostNamespace()
	case appstore.BaotaRiskDockerSocket:
		return locales.DockerAppBaotaRiskDockerSocket()
	case appstore.BaotaRiskHostPath:
		return locales.DockerAppBaotaRiskHostPath()
	case appstore.BaotaRiskCapabilities:
		return locales.DockerAppBaotaRiskCapabilities()
	case appstore.BaotaRiskDevices:
		return locales.DockerAppBaotaRiskDevices()
	case appstore.BaotaRiskSecurity:
		return locales.DockerAppBaotaRiskSecurity()
	case appstore.BaotaRiskGPU:
		return locales.DockerAppBaotaRiskGPU()
	case appstore.BaotaRiskAllInterfaces:
		return locales.DockerAppBaotaRiskAllInterfaces()
	}
	return code
}

func (a *App) dockerAppOpenInstall(s *Session, app *appstore.App, catalog string) {
	if app == nil || app.BaotaAppName != "" || dockerAppEngineReason(s) != "" {
		return
	}
	f := newDockerAppInstall(s, app, catalog)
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

func newDockerAppInstall(s *Session, app *appstore.App, catalog string) *dockerAppInstall {
	f := &dockerAppInstall{app: app, catalog: catalog}
	name := app.ID[:min(len(app.ID), 50)] + "-" + strings.ToLower(appstore.RandomPassword(4))
	f.in = appstore.Install{Name: name, Version: app.DefaultVersion(), Server: s.Host.Addr, Values: make(map[string]string)}
	for _, p := range app.Params {
		value := appstore.DefaultValue(p)
		if value == "" && p.Type == appstore.ParamPassword && (p.Required || p.Default == nil) {
			value = appstore.RandomPassword(20)
		}
		f.in.Values[p.Key] = value
	}
	return f
}

func (f *dockerAppInstall) engineReason(s *Session) string {
	if f.baota != nil || f.app.BaotaAppName != "" {
		return dockerBaotaEngineReason(s)
	}
	return dockerAppEngineReason(s)
}

func (f *dockerAppInstall) close(page *dockerAppsPage) {
	if f.cancelCheck != nil {
		f.cancelCheck()
		f.cancelCheck = nil
	}
	page.install = nil
}

func (f *dockerAppInstall) options() (appstore.Install, string) {
	in := f.in
	if f.baota != nil && (f.code != nil || f.cpu != "" || f.mem != "") {
		return in, locales.DockerAppBaotaIncompatible()
	}
	var err error
	if f.cpu != "" {
		in.CPU, err = strconv.ParseFloat(f.cpu, 64)
		if err != nil {
			return in, locales.DockerAppInvalid(locales.DockerAppCPU())
		}
	}
	if f.mem != "" {
		in.MemoryMB, err = strconv.Atoi(f.mem)
		if err != nil {
			return in, locales.DockerAppInvalid(locales.DockerAppMemory())
		}
	}
	if f.code != nil {
		in.CustomCompose = f.code.Buffer.String()
		if strings.TrimSpace(in.CustomCompose) == "" {
			return in, locales.DockerCmpInvalidFiles()
		}
	}
	return in, ""
}

func (f *dockerAppInstall) render() (appstore.Install, appstore.Rendered, string) {
	in, reason := f.options()
	if reason != "" {
		return in, appstore.Rendered{}, reason
	}
	render := appstore.Render
	if f.baota != nil {
		render = appstore.RenderBaotaDeployment
	}
	result, err := render(f.app, in)
	if err != nil {
		return in, result, dockerAppRenderError(f.app, err)
	}
	return in, result, ""
}

func dockerAppRenderError(app *appstore.App, err error) string {
	if errors.Is(err, appstore.ErrBaotaIncompatible) {
		return locales.DockerAppBaotaIncompatible()
	}
	field, ok := err.(appstore.FieldError)
	if !ok {
		if app.BaotaAppName != "" {
			return dockerBaotaResult(err).message()
		}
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
	if f.checking || f.review != nil {
		a.dockerAppInstallReviewView(c, s, f)
		return
	}
	open := true
	var reason string
	engineReason := f.engineReason(s)
	dockerAppModal(c, &open, locales.DockerAppInstallTitle(f.app.Name), func() {
		if f.app.Source != "" {
			dockerAppExternalSource(c, f.app.Source)
		}
		ui.Row(c).Gap(8).FillWidth().Children(func() {
			dockerAppField(c, locales.FieldName(), &f.in.Name)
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
		if len(f.app.Uses) != 0 {
			widgets.Muted(c, locales.DockerAppBundledDatabase()).Wrap()
		}
		if f.baota != nil && f.app.Baota != nil && f.app.Baota.Database {
			ui.Text(c, locales.DockerAppBaotaDatabase()).TextColor(colors.warningText).FontSize(12)
		}
		if f.app.Web != nil {
			dockerAppField(c, locales.DockerAppDomain(), &f.in.Domain)
			if f.in.Domain != "" {
				f.in.External = false
				widgets.Muted(c, locales.DockerAppDomainHelp()).FontSize(12)
			}
		}
		if f.baota == nil || f.baota.externalPort {
			ui.Checkbox(c, &f.in.External, locales.DockerAppExternalAccess()).Disabled(f.in.Domain != "").Tooltip(locales.DockerAppDomainHelp())
			if f.in.External {
				ui.Text(c, locales.DockerAppPublicWarning()).TextColor(colors.warningText).FontSize(12)
			} else if f.app.Source == "" || f.baota != nil {
				widgets.Muted(c, locales.DockerAppLoopback()).FontSize(12)
			}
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
		if f.baota == nil {
			ui.Checkbox(c, &f.advanced, locales.DockerAppAdvanced())
		}
		if f.baota == nil && f.advanced {
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				dockerAppField(c, locales.DockerAppCPU(), &f.cpu)
				dockerAppField(c, locales.DockerAppMemory(), &f.mem)
			})
			widgets.Muted(c, locales.DockerAppLimits(engine.CPUs, int(engine.MemTotal>>20))).FontSize(12)
			dockerAppField(c, locales.DockerAppTimezone(), &f.in.Timezone)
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
		if f.baota != nil && engineReason != "" {
			widgets.Muted(c, engineReason).Wrap()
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
		if ui.PrimaryButton(c, locales.DockerAppReviewDeployment()).Disabled(reason != "" || f.checking || engineReason != "").Tooltip(reason).Clicked() {
			a.dockerAppCheckInstall(s, f)
		}
	})
	if !open && page.install == f {
		f.close(page)
	}
}

func dockerAppExternalSource(c *ui.Context, source string) {
	ui.Text(c, locales.DockerAppSource(source)).Bold().TextColor(colors.warningText).Selectable()
	ui.Text(c, locales.DockerAppExternalTrust()).TextColor(colors.warningText)
}

func (a *App) dockerAppInstallReviewView(c *ui.Context, s *Session, f *dockerAppInstall) {
	open := true
	review := f.review
	engineReason := f.engineReason(s)
	dockerAppModal(c, &open, locales.DockerAppInstallTitle(f.app.Name), func() {
		if f.app.Source != "" {
			dockerAppExternalSource(c, f.app.Source)
		}
		if f.code != nil {
			ui.Text(c, locales.DockerAppEditedComposeTrust()).TextColor(colors.warningText)
		}
		if f.baota != nil && engineReason != "" {
			widgets.Muted(c, engineReason).Wrap()
		}
		if review == nil {
			ui.Spinner(c).Label(locales.DockerReading())
			return
		}
		ui.Text(c, review.project.Project+" · "+review.project.Dir).Selectable()
		showCompose := locales.DockerAppShowCompose()
		if review.baota != nil {
			ui.Text(c, locales.DockerAppBaotaReviewImage()).Bold()
			for _, image := range review.baota.Images {
				ui.Text(c.Key("image-"+image), image).Selectable()
			}
			ui.Text(c, locales.DockerAppBaotaReviewPorts()).Bold()
			if len(review.baota.Bindings) == 0 {
				widgets.Muted(c, locales.DockerAppBaotaReviewNoPorts())
			}
			for i, binding := range review.baota.Bindings {
				ui.Text(c.Key("binding-"+strconv.Itoa(i)), binding).Selectable()
			}
			if len(review.baota.Networks) != 0 {
				ui.Text(c, locales.DockerAppBaotaReviewNetworks()).Bold()
				ui.Text(c, strings.Join(review.baota.Networks, ", ")).Selectable()
			}
			if len(review.baota.Risks) != 0 {
				ui.Text(c, locales.DockerAppBaotaRisks()).TextColor(theme.Danger).Bold().Wrap()
				for _, code := range review.baota.Risks {
					ui.Text(c.Key("risk-"+code), "• "+dockerBaotaRiskLabel(code)).TextColor(theme.Danger).Wrap()
				}
				ui.Checkbox(c, &review.confirmed, locales.DockerAppBaotaRiskConfirm())
			}
			showCompose = locales.DockerAppBaotaShowCompose()
		}
		ui.Checkbox(c, &review.reveal, showCompose)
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
			if ui.PrimaryButton(c, locales.DockerAppTrustInstall()).Disabled(engineReason != "" || review.blocked()).Clicked() {
				review.deploy()
			}
		}
	})
	if !open && s.docker.apps.install == f {
		f.close(&s.docker.apps)
	}
}

// Passwords are shown in plain text so they can be checked and copied.
func dockerAppField(c *ui.Context, label string, value *string) {
	ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
		ui.Text(c, label).FontSize(12)
		ui.TextInput(c, value).Label(label).FillWidth()
	})
}

func dockerAppParameter(c *ui.Context, f *dockerAppInstall, p appstore.Param) {
	label, value := p.Label.In(dockerAppLang()), f.in.Values[p.Key]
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
			dockerAppField(c, label, &value)
			if ui.Button(c, locales.DockerAppGenerate()).Shrink(0).Clicked() {
				value = appstore.RandomPassword(20)
			}
		})
	default:
		dockerAppField(c, label, &value)
	}
	f.in.Values[p.Key] = value
	if help := p.Help.In(dockerAppLang()); help != "" {
		widgets.Muted(c, help).FontSize(12)
	}
	if warning := p.Warning.In(dockerAppLang()); warning != "" && (p.Type != appstore.ParamBool || value == "true") {
		ui.Text(c, warning).TextColor(colors.warningText).FontSize(12)
	}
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
	if page.install != f || f.engineReason(s) != "" || f.checking || f.review != nil {
		return
	}
	app := f.app
	local := f.baota
	if local != nil {
		if !a.dockerBaotaVisible(s, local.view) {
			return
		}
		validated := *app
		// Copy the form's deployment value before dispatching validation.
		validated.Versions = slices.Clone(app.Versions)
		validated.Params = slices.Clone(app.Params)
		validated.Secrets = slices.Clone(app.Secrets)
		app = &validated
	}
	project, projectReason := dockerAppProject(s, f)
	if projectReason != "" {
		return
	}
	var in appstore.Install
	var rendered appstore.Rendered
	if local == nil {
		options, deployment, reason := f.render()
		if reason != "" {
			return
		}
		in, rendered = options, deployment
	} else {
		options, reason := f.options()
		if reason != "" {
			f.reason = reason
			return
		}
		in = options
		in.Values = maps.Clone(in.Values)
		in.Databases = maps.Clone(in.Databases)
	}
	if dockerAppSingleInstanceExists(page, f.app) {
		f.reason = locales.DockerAppSingleInstance()
		return
	}
	f.checking, f.reason = true, ""
	containers := slices.Clone(s.overview.docker.d.Containers)
	remote := a.appRemote(s)
	network := a.netAPI()
	registry := composeRegistryPath(s)
	connection := s.ctx
	ctx, cancel := context.WithTimeout(composeContext(s), dockerTimeout)
	f.cancelCheck = cancel
	current := func() bool {
		return page.install == f && s.client == remote.client &&
			(f.baota == nil || s.ctx == connection && a.dockerBaotaVisible(s, f.baota.view) &&
				(f.baota.catalog == nil || a.hasDockerStoreCatalog(page, f.baota.catalog)))
	}
	go func() {
		defer cancel()
		if local != nil {
			err := appstore.ValidateBaotaDeployment(app, local.row, local.archive, local.source)
			if err == nil {
				rendered, err = appstore.RenderBaotaDeployment(app, in)
			}
			if err != nil {
				a.post(func() {
					if current() {
						f.checking, f.cancelCheck = false, nil
						f.reason = dockerAppRenderError(app, err)
					}
				})
				return
			}
		}
		project.Files = rendered.Compose
		var err error
		var port int
		if local == nil || len(rendered.Ports) != 0 {
			var lister monitor.NetLister
			var snapshot monitor.NetSnapshot
			snapshot, err = network.list(ctx, remote.client, &lister)
			var sockets []monitor.Socket
			for _, group := range snapshot.Groups {
				if group.Listen {
					sockets = append(sockets, monitor.Socket{State: "LISTEN", Proto: group.Proto, Local: group.Local})
				}
			}
			port = dockerAppPortConflict(rendered.Ports, sockets, containers)
		}
		a.post(func() {
			if !current() {
				return
			}
			f.checking, f.cancelCheck = false, nil
			if err != nil || local != nil && s.docker.compose.cli != remote.cli {
				f.reason = locales.DockerAppExternalReviewFailure()
				return
			}
			if port != 0 {
				f.reason = locales.DockerAppPortBusy(port)
				return
			}
			review := &dockerAppInstallReview{project: project, compose: rendered.Compose, files: rendered.Files, baota: rendered.Baota}
			review.deploy = func() {
				if !current() || f.review != review || review.blocked() || s.docker.compose.cli != remote.cli || page.job != nil || f.engineReason(s) != "" {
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
				if dockerAppSingleInstanceExists(page, app) {
					f.review, f.reason = nil, locales.DockerAppSingleInstance()
					return
				}
				page.install = nil
				manifest := appstore.NewInstalled(app, rendered, f.catalog, in.Domain, config.NewHostID(), time.Now())
				var finish func()
				if in.Domain != "" {
					finish = func() { page.siteAfterInstall = &dockerInstalledApp{app, manifest, project} }
				} else if app.Provides != "" {
					finish = func() { a.dockerAppOpenDialog(s, dockerInstalledApp{app, manifest, project}, "database") }
				}
				a.dockerAppStartJob(s, project, locales.DockerAppInstallTitle(project.Project), true, false, func(ctx context.Context, report func(string)) (string, error) {
					return remote.installReviewed(ctx, project.Compose, app, rendered, manifest, registry, report)
				}, finish)
			}
			f.review = review
		})
	}()
}

func dockerAppSingleInstanceExists(page *dockerAppsPage, app *appstore.App) bool {
	return !app.MultiInstance && slices.ContainsFunc(page.rows, func(row dockerInstalledApp) bool {
		return row.info.ID == app.ID && row.info.Source == app.Source
	})
}

var errDockerAppExternalDeployment = errors.New("external deployment failed")

func (r dockerAppRemote) installReviewed(ctx context.Context, project monitor.Compose, app *appstore.App, rendered appstore.Rendered, manifest appstore.Installed, registry string, report func(string)) (string, error) {
	// The log masks the reviewed secret values; the error stays generic.
	log := newDockerAppLog(report, rendered)
	err := r.deploy(ctx, project, app, rendered, manifest, registry, log)
	log.flush()
	if err != nil && ctx.Err() == nil {
		return "", errDockerAppExternalDeployment
	}
	return "", ctx.Err()
}

func (r dockerAppRemote) deploy(ctx context.Context, project monitor.Compose, app *appstore.App, rendered appstore.Rendered, manifest appstore.Installed, registry string, log *dockerAppLog) error {
	manifest.Directory = project.Dir
	if app.BaotaAppName != "" || manifest.BaotaAppName != "" || rendered.Baota != nil {
		if !dockerBaotaSupportedCLI(r.cli) || rendered.Baota == nil || app.BaotaAppName == "" ||
			manifest.BaotaAppName != app.BaotaAppName {
			return appstore.ErrBaotaIncompatible
		}
		for _, name := range rendered.Baota.Networks {
			log.step(locales.DockerAppLogNetwork(name))
			if err := r.ensureNetwork(ctx, name); err != nil {
				return err
			}
		}
	} else {
		log.step(locales.DockerAppLogNetwork(appstore.AppNetwork))
		if err := r.network(ctx); err != nil {
			return err
		}
	}
	log.step(locales.DockerAppLogFiles(project.Dir))
	if _, err := r.write(ctx, project, app, rendered, manifest); err != nil {
		return err
	}
	if err := registerDockerApp(registry, project, manifest.Marker); err != nil {
		return err
	}
	log.step(locales.DockerAppLogValidate())
	if output, err := r.action(ctx, project, monitor.ComposeValidate, monitor.ComposeOptions{}, log.writer()); err != nil {
		// Older podman-compose versions do not implement config. The rendered
		// YAML was parsed locally and up performs the engine-side validation.
		if r.cli.Flavor != monitor.ComposePodman || !strings.Contains(output, "invalid choice: 'config'") {
			return err
		}
	}
	log.step(locales.DockerAppLogStart())
	if r.cli.Flavor == monitor.ComposeV2 {
		line, err := appstore.ComposeLine(r.cli, project, "up", "-d", "--pull", "missing", "--remove-orphans")
		if err != nil {
			return err
		}
		_, err = r.command(ctx, line, log.writer())
		return err
	}
	_, err := r.action(ctx, project, monitor.ComposeUp, monitor.ComposeOptions{}, log.writer())
	return err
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
