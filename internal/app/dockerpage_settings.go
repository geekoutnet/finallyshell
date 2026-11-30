package app

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"finallyshell/internal/appstore"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

const dockerSetCatalogMode = 3

// The settings dialogs also work while the engine is stopped or missing.
type dockerSettingsPage struct {
	client   *ssh.Client
	life     context.Context
	tool     monitor.DockerCmd
	status   dockerResourceLoad[monitor.DockerSettingsStatus]
	dialogs  dockerResourcesPage
	mode     int
	security dockerSettingsSecurity
}

func (a *App) dockerSettings(s *Session) *dockerSettingsPage {
	p := &s.docker.settings
	if p.client != s.client || p.life != s.ctx {
		p.dialogs.closeDialog()
		if p.status.request != nil {
			p.status.request.cancel()
		}
		*p = dockerSettingsPage{client: s.client, life: s.ctx}
	}
	tool := monitor.CmdOf(&s.overview.docker.d)
	if tool != p.tool {
		if p.status.request != nil {
			p.status.request.cancel()
		}
		p.tool, p.status = tool, dockerResourceLoad[monitor.DockerSettingsStatus]{}
		p.security = dockerSettingsSecurity{}
	}
	return p
}

func settingsConnected(s *Session) bool {
	return s.status == statusConnected && execAllowed(s.Host) && (s.client != nil || s.overview.docker.run != nil)
}

func (a *App) refreshDockerSettings(s *Session) { a.loadDockerSettings(s, true) }

func (a *App) loadDockerSettings(s *Session, force bool) {
	p := a.dockerSettings(s)
	load := &p.status
	if !settingsConnected(s) || !force && (load.loading || load.read || load.err != nil) {
		return
	}
	if load.request != nil {
		load.request.cancel()
	}
	ctx, cancel := context.WithTimeout(resourceContext(s), dockerTimeout)
	request := &dockerResourceRequest{cancel}
	load.request, load.loading, load.err = request, true, nil
	client, life := p.client, p.life
	tool := p.tool
	run := a.dockerExec(s, monitor.RunDockerProgress, nil, false).command
	go func() {
		defer cancel()
		status, err := resourceOnce(tool.SettingsStatus(), monitor.ParseDockerSettingsStatus)(ctx, client, run)
		a.post(func() {
			if s.client != client || s.ctx != life || load.request != request || p.tool != tool || !settingsConnected(s) {
				return
			}
			load.request, load.loading, load.err = nil, false, err
			if err == nil {
				load.rows, load.read = status, true
			}
		})
	}()
}

func (a *App) dockerSettingsSection(c *ui.Context, s *Session) {
	p := a.dockerSettings(s)
	ui.ScrollHorizontal(c).FillWidth().Scrollbars(false).Padding(4, 8).Children(func() {
		ui.Segmented(c, &p.mode, locales.DockerSetService(), locales.DockerSetDaemon(), locales.DockerSetSecurity(), locales.DockerPageApps()).Label(locales.DockerPageSettings())
	})
	if p.mode != dockerSetCatalogMode {
		a.loadDockerSettings(s, false)
	}
	ui.Scroll(c.Key(p.mode)).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(10, 14).Gap(12).Children(func() {
			switch p.mode {
			case 1:
				a.dockerSettingsDaemon(c, s, p)
			case 2:
				a.dockerSettingsSecurity(c, s, p)
			case dockerSetCatalogMode:
				dockerSettingsCard(c, locales.DockerPageApps(), func() {
					version, count, err := appstore.BuiltinInventory()
					if err != nil {
						widgets.Muted(c, locales.DockerAppFailure(err.Error()))
						return
					}
					dockerAppCatalogInfo(c, version, count)
				})
			default:
				a.dockerSettingsService(c, s, p)
			}
		})
	})
	p.dialogs.drawDialog(c)
	// The daemon editor retains the resource runner and its existing test hooks.
	a.dockerResources(s).drawDialog(c)
}

type dockerSetAction struct {
	label, reason string
	run           func()
	danger        bool
}

func dockerSettingsActions(c *ui.Context, actions []dockerSetAction, dialogs *dockerResourcesPage) {
	menu := func(m *ui.Menu) {
		for _, action := range actions {
			if resourceMenuItem(m, action.label, action.reason, action.danger) {
				action.run()
			}
		}
		dialogs.outputMenu(m)
	}
	ui.Row(c).FillWidth().Wrap().Gap(6).ContextMenu(menu).Children(func() {
		for _, action := range actions {
			if ui.Button(c, action.label).Disabled(action.reason != "").Tooltip(action.reason).Clicked() && action.reason == "" {
				action.run()
			}
		}
		ui.Button(c, locales.DockerResManage()).Menu(menu)
	})
}

func dockerSettingsCard(c *ui.Context, title string, draw func()) {
	ui.Column(c.Key(title)).FillWidth().Gap(8).Padding(12).Radius(6).Border(1, colors.line).Children(func() {
		ui.Text(c, title).Bold().FontSize(14)
		draw()
	})
}

func (p *dockerSettingsPage) reason(s *Session, local bool) string {
	if s.overview.docker.work != nil || p.dialogs.work != nil {
		return locales.DockerResBusy()
	}
	if !settingsConnected(s) || s.overview.docker.err != nil || monitor.CmdOf(&s.overview.docker.d) != p.tool {
		return locales.DockerResStale()
	}
	if local {
		if reason := resourceListReason(&p.status); reason != "" {
			return reason
		}
		if !localDockerSettingsSocket(p.status.rows.Socket) {
			return locales.DockerSetLocalOnly()
		}
	}
	return ""
}

func (p *dockerSettingsPage) serviceReason(s *Session, action string) string {
	if reason := p.reason(s, false); reason != "" {
		return reason
	}
	if reason := resourceListReason(&p.status); reason != "" {
		return reason
	}
	r := p.status.rows
	if r.Manager == "" && p.tool.Tool == "docker" && !localDockerSettingsSocket(r.Socket) {
		return locales.DockerSetLocalOnly()
	}
	if r.Manager != "systemd" || r.Load != "loaded" {
		return locales.DockerSetNoService()
	}
	switch action {
	case "start":
		if r.Active == "active" && s.overview.docker.d.State != monitor.DockerDown {
			return locales.DockerSetAlreadyActive()
		}
	case "stop", "restart":
		if r.Active != "active" {
			return locales.DockerSetNotActive()
		}
	case "enable":
		if r.Boot == "enabled" && r.SocketBoot != "disabled" && r.SocketBoot != "enabled-runtime" {
			return locales.DockerSetAlreadyEnabled()
		}
	case "disable":
		if !bootEnabled(r.Boot) && !bootEnabled(r.SocketBoot) {
			return locales.DockerSetAlreadyDisabled()
		}
	}
	return ""
}

func bootEnabled(value string) bool { return value == "enabled" || value == "enabled-runtime" }

func localDockerSettingsSocket(value string) bool {
	return value == "unix:///run/docker.sock" || value == "unix:///var/run/docker.sock"
}

func dockerSetServiceLabel(action string) string {
	switch action {
	case "start":
		return locales.DockerSetStart()
	case "stop":
		return locales.DockerSetStop()
	case "restart":
		return locales.DockerSetRestart()
	case "enable":
		return locales.DockerSetEnable()
	default:
		return locales.DockerSetDisable()
	}
}

func (a *App) dockerSettingsService(c *ui.Context, s *Session, p *dockerSettingsPage) {
	r := p.status.rows
	resourceStatus(c, &p.status, func() { a.refreshDockerSettings(s) })
	dockerSettingsCard(c, locales.DockerSetService(), func() {
		label := r.DowntimeUnit
		if p.tool.Tool == "podman" {
			widgets.Muted(c, locales.DockerSetPodmanService())
		}
		state := locales.DockerSetNotActive()
		if r.Load != "loaded" {
			state = locales.DockerSetNoService()
		} else if r.Active == "active" {
			state = locales.DockerSetAlreadyActive()
		}
		boot := locales.DockerSetAlreadyDisabled()
		if bootEnabled(r.Boot) || bootEnabled(r.SocketBoot) {
			boot = locales.DockerSetAlreadyEnabled()
		}
		if p.status.read {
			ui.Text(c, label+"  ·  "+state+"  ·  "+boot).Selectable()
		}
		var actions []dockerSetAction
		for _, action := range []string{"start", "stop", "restart", "enable", "disable"} {
			actions = append(actions, dockerSetAction{dockerSetServiceLabel(action), p.serviceReason(s, action), func() { a.openDockerServiceChange(s, p, action) }, action == "stop"})
		}
		dockerSettingsActions(c, actions, &p.dialogs)
	})
	dockerSettingsCard(c, locales.DockerSetCompose(), func() {
		ui.Text(c, cmp.Or(r.Compose, locales.DockerSetComposeMissing())).Selectable()
		reason := p.reason(s, true)
		if p.tool.Tool != "docker" {
			reason = locales.DockerResPodman()
		}
		dockerSettingsActions(c, []dockerSetAction{{locales.DockerSetUpgrade(), reason, func() { a.openDockerComposeUpgrade(s, p) }, false}}, &p.dialogs)
	})
	dockerSettingsCard(c, locales.DockerSetEngine(), func() {
		d := s.overview.docker.d
		if d.Version != "" {
			ui.Text(c, dockerName(&d)+" "+d.Version).Selectable()
		}
		if r.Host != "" {
			ui.Text(c, r.Host+"  ·  "+d.OS).Selectable()
		}
		if r.Socket != "" {
			ui.Text(c, r.Socket).Selectable()
		}
		if d.RootDir != "" {
			ui.Text(c, d.RootDir).Selectable()
		}
		dockerSettingsActions(c, []dockerSetAction{{locales.DockerSetUninstall(), p.uninstallReason(s), func() { a.openDockerUninstall(s, p) }, true}}, &p.dialogs)
	})
}

func (a *App) openDockerServiceChange(s *Session, p *dockerSettingsPage, action string) {
	label, unit, tool := dockerSetServiceLabel(action), p.status.rows.DowntimeUnit, p.tool
	if tool.Tool == "docker" && (action == "stop" || action == "enable" || action == "disable") {
		unit += ", docker.socket"
	}
	if tool.Tool == "podman" && (action == "stop" || action == "restart") {
		unit += ", podman.service"
	}
	p.dialogs.show(label, func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, locales.DockerSetServiceConfirm(label, unit, p.status.rows.Host))
		if tool.Tool == "docker" && (action == "stop" || action == "restart") {
			ui.Text(c, locales.DockerSetServiceDowntime()).TextColor(theme.Danger)
		}
		script, err := tool.ServiceScript(action)
		reason := p.serviceReason(s, action)
		if err != nil || p.tool != tool {
			reason = cmp.Or(reason, locales.DockerResStale())
		}
		if resourceButtons(c, open, label, reason) {
			a.startDockerSettingsWork(s, p, dialog, script, tool.Tool == "docker", true, nil)
		}
	})
}

func (a *App) dockerInstallOffer(c *ui.Context, s *Session) {
	p := a.dockerSettings(s)
	a.loadDockerSettings(s, false)
	reason := p.reason(s, false)
	if ui.PrimaryButton(c, locales.DockerSetInstall()).Disabled(reason != "").Tooltip(reason).Clicked() && reason == "" {
		a.openDockerInstall(s, p)
	}
	p.dialogs.drawDialog(c)
}

func (a *App) dockerServiceOffer(c *ui.Context, s *Session) {
	p := a.dockerSettings(s)
	a.loadDockerSettings(s, false)
	reason := p.serviceReason(s, "start")
	if ui.PrimaryButton(c, locales.DockerSetStart()).Disabled(reason != "").Tooltip(reason).Clicked() && reason == "" {
		a.openDockerServiceChange(s, p, "start")
	}
	p.dialogs.drawDialog(c)
}

func (a *App) startDockerSettingsWork(s *Session, p *dockerSettingsPage, dialog *dockerResourceDialog, script string, root, mutates bool, parse func(string) (func(), error)) {
	if p.reason(s, false) != "" || p.dialogs.dialog != dialog || script == "" {
		return
	}
	client, life := s.client, s.ctx
	ctx, cancel := context.WithTimeout(resourceContext(s), 30*time.Minute)
	work := &dockerWork{target: resourceTarget(s)}
	p.dialogs.work, p.dialogs.lastWork = work, dialog
	dialog.work, dialog.cancel = work, cancel
	if mutates {
		s.overview.docker.work = work
	}
	run := a.dockerExec(s, monitor.RunDockerProgress, nil, root).command
	report := a.composeProgress(work)
	go func() {
		defer cancel()
		out, err := run(ctx, client, script, report)
		var apply func()
		if parse != nil && err == nil {
			apply, err = parse(out)
		}
		a.post(func() {
			if s.overview.docker.work == work {
				s.overview.docker.work = nil
			}
			if p.dialogs.work != work {
				return
			}
			p.dialogs.work = nil
			work.done, work.err = true, err
			if parse == nil || err != nil {
				work.output = composeTail(strings.TrimSpace(out))
			} else {
				work.output = ""
			}
			if s.client != client || s.ctx != life || !settingsConnected(s) || !slices.Contains(a.sessions, s) {
				return
			}
			if apply != nil && p.dialogs.dialog == dialog {
				apply()
			}
			if mutates {
				a.readDockerOf(s)
				a.refreshDockerSettings(s)
			}
		})
	}()
}
