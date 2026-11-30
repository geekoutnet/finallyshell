package app

import (
	"cmp"
	"strings"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func (a *App) openDockerInstall(s *Session, p *dockerSettingsPage) {
	method, mirror := 0, 0
	var custom string
	p.dialogs.show(locales.DockerSetInstall(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, locales.DockerSetInstallConfirm(s.Host.Name))
		ui.Segmented(c, &method, locales.DockerSetInstaller(), locales.DockerSetDistro()).Label(locales.DockerSetInstall())
		source, kind := "", "official"
		if method == 0 {
			ui.Text(c, locales.DockerSetOfficialInstallHint())
			ui.Segmented(c, &mirror, locales.DockerSetOfficialSource(), locales.DockerSetAliyun(), locales.DockerSetAzureChina(), locales.DockerSetCustom()).Label(locales.DockerSetSource())
			source = []string{"", "Aliyun", "AzureChinaCloud", strings.TrimSpace(custom)}[mirror]
			if mirror == 3 {
				resourceText(c, locales.DockerSetCustom(), &custom)
			}
		} else {
			kind = "distribution"
			ui.Text(c, locales.DockerSetDistroInstallHint())
		}
		reason := p.reason(s, false)
		if p.tool.Tool != "" {
			reason = cmp.Or(reason, locales.DockerResStale())
		}
		if method != 0 && p.status.read && p.status.rows.Package == "" {
			reason = cmp.Or(reason, locales.DockerSetNoPackage())
		}
		script, err := monitor.DockerInstallScript(kind, source)
		if err != nil || mirror == 3 && method == 0 && source == "" {
			reason = cmp.Or(reason, locales.DockerSysBadConfig())
		}
		if reason != "" {
			widgets.Muted(c, reason)
		}
		if resourceButtons(c, open, locales.DockerSetInstall(), reason) {
			a.startDockerSettingsWork(s, p, dialog, script, true, true, nil)
		}
	})
}

func (a *App) openDockerComposeUpgrade(s *Session, p *dockerSettingsPage) {
	method := 0
	p.dialogs.show(locales.DockerSetUpgrade(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Segmented(c, &method, locales.DockerSetDistro(), locales.DockerSetGitHub()).Label(locales.DockerSetUpgrade())
		kind, detail := "distribution", locales.DockerSetPackageUpgradeHint()
		if method == 1 {
			kind, detail = "official", locales.DockerSetBinaryUpgradeHint()
		}
		ui.Text(c, detail)
		reason := p.reason(s, true)
		if method == 0 && !p.status.rows.ComposePackaged {
			reason = cmp.Or(reason, locales.DockerSetNoComposePackage())
		}
		script, err := p.tool.ComposeUpgradeScript(kind)
		if err != nil {
			reason = cmp.Or(reason, locales.DockerResPodman())
		}
		if reason != "" {
			widgets.Muted(c, reason)
		}
		if resourceButtons(c, open, locales.DockerSetUpgrade(), reason) {
			a.startDockerSettingsWork(s, p, dialog, script, true, true, nil)
		}
	})
}

func (p *dockerSettingsPage) uninstallReason(s *Session) string {
	if p.tool.Tool != "docker" {
		return locales.DockerResPodman()
	}
	if reason := p.reason(s, true); reason != "" {
		return reason
	}
	if p.status.rows.Package == "" || p.status.rows.Host == "" {
		return locales.DockerSetNoPackage()
	}
	if !p.status.rows.Uninstallable {
		return locales.DockerSetNoEnginePackage()
	}
	return ""
}

func (a *App) openDockerUninstall(s *Session, p *dockerSettingsPage) {
	host := p.status.rows.Host
	var typed string
	var remove bool
	p.dialogs.show(locales.DockerSetUninstall(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, locales.DockerSetUninstallConfirm(host)).TextColor(theme.Danger)
		ui.Text(c, locales.DockerSetKeepRuntime())
		d := s.overview.docker.d
		ui.Text(c, locales.DockerSetInventory(d.NumContainers, d.NumImages, len(d.Volumes)))
		ui.Checkbox(c, &remove, locales.DockerSetDeleteData())
		if remove {
			ui.Text(c, locales.DockerSetDeleteDataHint()).TextColor(theme.Danger)
		}
		resourceText(c, locales.DockerSetTypeHost(host), &typed)
		reason := p.uninstallReason(s)
		if typed != host || host != p.status.rows.Host {
			reason = cmp.Or(reason, locales.DockerSetTypeHost(host))
		}
		script, err := p.tool.UninstallScript(host, remove)
		if err != nil {
			reason = cmp.Or(reason, locales.DockerResStale())
		}
		if resourceButtons(c, open, locales.DockerSetUninstall(), reason) {
			a.startDockerSettingsWork(s, p, dialog, script, true, true, nil)
		}
	})
}
