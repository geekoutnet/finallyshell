package app

import (
	"slices"
	"strings"
	"time"

	"finallyshell/internal/certs"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

func certDeployReason(s *Session, cert certs.Cert) string {
	if s == nil || s.client == nil && s.overview.memory.privilegeRunner == nil || !systemReady(s, s.client) {
		return locales.DockerSiteDeployUnavailable()
	}
	for _, domain := range cert.Domains {
		if monitor.ValidSiteHost(domain) && certDeployCovers(cert, []string{domain}, time.Now()) {
			return ""
		}
		if strings.HasPrefix(domain, "*.") && certDeployCovers(cert, []string{"app." + domain[2:]}, time.Now()) {
			return ""
		}
	}
	return locales.DockerSiteNoCert()
}

func (a *App) certDeployButton(c *ui.Context, s *Session, cert certs.Cert) {
	reason := certDeployReason(s, cert)
	if ui.Button(c, locales.DockerSiteDeploy()).Disabled(reason != "").Tooltip(reason).Clicked() {
		a.openCertDeploy(s, cert)
	}
}

func (a *App) openCertDeploy(s *Session, cert certs.Cert) {
	if certDeployReason(s, cert) != "" || a.certDeploy != nil && a.certDeploy.dialog != nil && a.certDeploy.dialog.busy {
		return
	}
	var domain string
	if index := slices.IndexFunc(cert.Domains, monitor.ValidSiteHost); index >= 0 {
		domain = cert.Domains[index]
	}
	w := &certDeployDialog{s: s}
	a.certDeploy = w
	a.dockerSiteInventories(s, false)
	dialog := &systemDialog{client: s.client, title: locales.DockerSiteDeploy(), target: s.label()}
	w.dialog = dialog
	var form func(*ui.Context, float32)
	form = func(c *ui.Context, _ float32) {
		ctrField(c, locales.DockerSiteDeployDomain(), &domain, "app.example.com", nil)
		widgets.Muted(c, locales.DockerSiteDeployRenew()).FillWidth().FontSize(12)
		domains := dockerSiteDomains(domain)
		valid := len(domains) == 1 && certDeployCovers(cert, domains, time.Now())
		if !valid && domain != "" {
			widgets.Muted(c, locales.DockerSiteNoCert()).TextColor(theme.Warning).FillWidth()
		}
		if s.server.sites.reading {
			ui.Spinner(c).Label(locales.DockerSiteReading())
		}
		if ui.PrimaryButton(c, locales.DockerSitePreview()).AlignSelf(ui.End).Disabled(!valid || s.server.sites.reading).Clicked() {
			chain, key := certDeployPaths(domains[0])
			reload := certDeployNginxReload(&s.server.sites, chain)
			dialog.target = s.label() + "\n" + chain + "\n" + key
			dialog.body, dialog.failure, dialog.output = nil, "", ""
			dialog.consequence = locales.DockerSiteDeployWarning() + certDeployReloadNote(&s.server.sites, chain, reload)
			dialog.back = func() {
				dialog.body, dialog.consequence, dialog.confirm, dialog.target = form, "", nil, s.label()
			}
			dialog.confirm = func() {
				dialog.body = form
				a.certDeployWork(s, dialog, cert.ID, domains, reload, func() { a.refreshServerSites(s) })
			}
		}
	}
	dialog.body = form
}

type certDeployDialog struct {
	s      *Session
	dialog *systemDialog
}

func (a *App) certDeployDialogView(c *ui.Context) {
	w := a.certDeploy
	if w == nil {
		return
	}
	a.systemDialogView(c.Key("cert-deploy"), w.s, &w.dialog)
	if a.certDeploy == w && w.dialog == nil {
		a.certDeploy = nil
	}
}

// certDeployNginxUses reports whether a site in the legacy inventory names chain.
func certDeployNginxUses(page *serverSitesPage, chain string) bool {
	return slices.ContainsFunc(page.inventory.Sites, func(site monitor.NginxSite) bool {
		return slices.ContainsFunc(site.Certificates, func(file string) bool { return page.inventory.CertificatePath(file) == chain })
	})
}

// certDeployNginxReload is empty while legacy reloads are refused: the
// default service is not bound to a verified instance.
func certDeployNginxReload(page *serverSitesPage, chain string) string {
	if siteLegacyIntentReason(siteLifecycleIntent) != "" || page.status.State != "active" || !certDeployNginxUses(page, chain) {
		return ""
	}
	reload, _ := monitor.NginxActionCommand("reload", page.status.Unit, page.inventory.Main)
	return reload
}

// certDeployReloadNote tells what happens to Nginx after the files are written.
func certDeployReloadNote(page *serverSitesPage, chain, reload string) string {
	switch {
	case reload != "":
		return " " + locales.DockerSiteDeployReload()
	case certDeployNginxUses(page, chain):
		return " " + locales.DockerSiteDeployNoReload()
	}
	return ""
}
