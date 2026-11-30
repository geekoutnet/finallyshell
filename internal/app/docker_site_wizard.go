package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/caddyfile"
	"finallyshell/internal/certs"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const (
	dockerSiteHTTP = iota
	dockerSiteLocal
	dockerSiteCertbot
	dockerSiteExisting
)

type dockerSiteWizard struct {
	s                  *Session
	connection         context.Context
	dialog             *systemDialog
	target             dockerSiteTarget
	domains, port      string
	server             string
	cert, key, maxBody string
	list               []certs.Cert
	listRead           bool
	listReady          bool
	listError          string
	certID             string
	source             int
	websocket          bool
}

func (a *App) openDockerSiteWizard(s *Session, target dockerSiteTarget) {
	if s == nil || !systemReady(s, s.client) {
		a.notify(locales.DockerUnavailable())
		return
	}
	if a.dockerSite != nil && a.dockerSite.dialog != nil && a.dockerSite.dialog.busy {
		return
	}
	var ports []int
	for _, port := range target.Ports {
		if port > 0 && port <= 65535 && !slices.Contains(ports, port) {
			ports = append(ports, port)
		}
	}
	if len(ports) == 0 {
		a.notify(locales.DockerSiteNoPorts())
		return
	}
	if a.ctrDlg != nil && a.ctrDlg.s == s && a.ctrDlg.action == nil && a.ctrDlg.ctr == nil && a.ctrDlg.logs == nil {
		a.ctrDlg = nil
	}
	target.Ports = ports
	w := &dockerSiteWizard{s: s, connection: s.ctx, target: target, domains: target.Domain, port: strconv.Itoa(ports[0]), websocket: target.WebSocket, maxBody: target.ClientMaxBody}
	w.dialog = &systemDialog{client: s.client, title: locales.DockerSiteNew(), target: target.Name}
	w.dialog.body = func(c *ui.Context, height float32) { a.dockerSiteSetup(c, height, w) }
	a.dockerSite = w
	a.keepDockerRead(s)
	a.dockerSiteEngine(s, nil)
}

func (a *App) dockerSiteDialogView(c *ui.Context) {
	w := a.dockerSite
	if w == nil {
		return
	}
	if w.connection != w.s.ctx || resourceContext(w.s).Err() != nil {
		if w.dialog != nil && w.dialog.cancel != nil {
			w.dialog.cancel()
		}
		a.dockerSite = nil
		return
	}
	a.systemDialogView(c.Key("docker-site-wizard"), w.s, &w.dialog)
	if a.dockerSite == w && w.dialog == nil {
		a.dockerSite = nil
	}
}

func dockerSiteDomains(value string) []string {
	if strings.ContainsAny(value, ":/?#\\@*{}$") {
		return nil
	}
	domains, err := certs.NormalizeDomains([]string{value}, false)
	if err != nil || len(domains) > 30 || slices.ContainsFunc(domains, func(name string) bool { return !monitor.ValidSiteHost(name) }) {
		return nil
	}
	return domains
}

func dockerSiteServers(s *Session) []string {
	caddy, nginx := &s.caddy.sites, &s.server.sites
	var result []string
	if caddy.inst.Method != monitor.CaddyDocker && (caddy.inst.Method != monitor.CaddyNotInstalled || caddy.inst.Binary != "") {
		result = append(result, "caddy")
	}
	if nginx.status.Installed {
		result = append(result, "nginx")
	}
	return result
}

func dockerSiteReason(s *Session, server string, domains []string) string {
	if len(domains) == 0 {
		return locales.DockerSiteBadDomains()
	}
	if !slices.Contains(dockerSiteServers(s), server) {
		return locales.DockerSiteReadFailed()
	}
	if server == "caddy" {
		page := &s.caddy.sites
		if reason := page.newSiteReason(); reason != "" {
			return reason
		}
		if page.mainDoc == nil {
			return locales.CsiteRefreshFirst()
		}
		for _, row := range page.rows {
			if row.active() && slices.ContainsFunc(caddySiteURLs(row.node.Args), func(address string) bool {
				return slices.Contains(domains, dockerSiteAddressHost(address))
			}) {
				return locales.DockerSiteDomainUsed()
			}
		}
	} else {
		page := &s.server.sites
		// The preview stays available; creating the site is refused there
		// and again before the website form would open.
		if reason := siteGeneralReason(page); reason != "" {
			return reason
		}
		for _, site := range page.inventory.Sites {
			if slices.ContainsFunc(site.Names, func(name string) bool { return slices.Contains(domains, strings.ToLower(name)) }) {
				return locales.DockerSiteDomainUsed()
			}
		}
	}
	return ""
}

func (a *App) dockerSiteSetup(c *ui.Context, height float32, w *dockerSiteWizard) {
	s := w.s
	if reason := a.dockerSiteEngine(s, nil); reason != "" {
		if reason == locales.DockerSiteEngineChecking() {
			ui.Spinner(c).Label(reason)
		} else {
			widgets.Muted(c, reason).FillWidth()
			if ui.Button(c, locales.DockerSiteRetry()).Clicked() {
				if !resourceTarget(s).available() || s.overview.docker.err != nil {
					a.readDockerOf(s)
				}
				s.dockerSiteEngine = nil
				a.dockerSiteEngine(s, nil)
			}
		}
		return
	}
	a.dockerSiteInventories(s, false)
	choices := dockerSiteServers(s)
	reading := s.caddy.sites.reading || len(choices) == 0 && s.server.sites.reading
	if !reading && !slices.Contains(choices, w.server) && len(choices) != 0 {
		w.server = choices[0]
	}
	var domains []string
	var reason string
	var bindingReason string
	ui.Scroll(c).FillWidth().MaxHeight(max(175, height-235)).Children(func() {
		ui.Column(c).FillWidth().Gap(8).Padding(0, 10, 0, 0).Children(func() {
			ctrField(c, locales.DockerSiteDomains(), &w.domains, "app.example.com", nil)
			widgets.Muted(c, locales.DockerSiteDomainHint()).FontSize(12).FillWidth()
			domains = dockerSiteDomains(w.domains)
			a.dockerSiteConnectionFields(c, w, choices, domains)
			bindingReason = a.dockerSiteBinding(c, w)
			if reading || w.server == "nginx" && s.server.sites.reading {
				ui.Spinner(c).Label(locales.DockerSiteReading())
				return
			}
			if len(choices) == 0 {
				a.dockerSiteFallback(c, w, bindingReason)
				return
			}
			reason = dockerSiteReason(s, w.server, domains)
			if w.server == "nginx" {
				if message := a.dockerSiteNginxFields(c, w, domains); reason == "" {
					reason = message
				}
			}
			if bindingReason != "" {
				reason = bindingReason
			}
		})
	})
	if !reading && len(choices) != 0 && !(w.server == "nginx" && s.server.sites.reading) && w.dialog != nil {
		text, err := w.preview(domains)
		if err != nil && reason == "" {
			reason = locales.DockerSiteUploadInvalid()
		}
		if reason != "" && (bindingReason != "" || strings.TrimSpace(w.domains) != "") {
			widgets.Muted(c, reason).FontSize(12).TextColor(theme.Warning).FillWidth()
		}
		if ui.PrimaryButton(c, locales.DockerSitePreview()).AlignSelf(ui.End).Disabled(reason != "").Tooltip(reason).Clicked() {
			a.dockerSitePreview(w, domains, text)
		}
	}
}

func (a *App) dockerSiteConnectionFields(c *ui.Context, w *dockerSiteWizard, servers, domains []string) {
	ports := make([]string, 0, len(w.target.Ports))
	for _, port := range w.target.Ports {
		ports = append(ports, strconv.Itoa(port))
	}
	ui.Row(c).FillWidth().AlignItems(ui.End).Wrap().Gap(8).Children(func() {
		ui.Column(c).Grow(1).MinWidth(138).Gap(3).Children(func() {
			widgets.Muted(c, locales.DockerSitePort()).FontSize(12)
			ui.Select(c, &w.port, ports).Label(locales.DockerSitePort()).FillWidth()
		})
		if len(servers) > 0 {
			index := slices.Index(servers, w.server)
			labels := make([]string, 0, len(servers))
			for _, server := range servers {
				labels = append(labels, dockerSiteServerLabel(server))
			}
			ui.Column(c).Grow(1).MinWidth(140).Gap(3).Children(func() {
				widgets.Muted(c, locales.DockerSiteServer()).FontSize(12)
				if systemSelect(c, &index, locales.DockerSiteServer(), labels) || w.server == "" && !w.s.caddy.sites.reading {
					w.server = servers[index]
				}
			})
		}
		if ui.Button(c, locales.DockerSiteCheckDNS()).Disabled(len(domains) == 0).Tooltip(dockerSiteDomainReason(domains)).Clicked() {
			a.dockerSiteCheckDNS(w, domains)
		}
	})
}

func dockerSiteDomainReason(domains []string) string {
	if len(domains) == 0 {
		return locales.DockerSiteBadDomains()
	}
	return ""
}

func (a *App) dockerSiteFallback(c *ui.Context, w *dockerSiteWizard, bindingReason string) {
	s := w.s
	if s.caddy.sites.inst.Method == monitor.CaddyDocker {
		widgets.Muted(c, locales.DockerSiteDockerCaddy()).FillWidth()
	} else if s.caddy.sites.failure != "" || s.server.sites.readErr != "" {
		widgets.Muted(c, locales.DockerSiteReadFailed()).FillWidth()
		if ui.Button(c, locales.DockerSiteRetry()).Clicked() {
			a.dockerSiteInventories(s, true)
		}
		return
	}
	host := s.ip
	if host == "" {
		host = s.Host.Addr
	}
	if bindingReason != "" {
		widgets.Muted(c, bindingReason).FillWidth()
	} else {
		widgets.Muted(c, locales.DockerSiteDirectOnly(net.JoinHostPort(strings.Trim(host, "[]"), w.port))).FillWidth()
	}
	if ui.Button(c, locales.DockerSiteInstall()).Clicked() {
		a.dockerSite = nil
		a.openPanelTab(s, tabCaddy)
		a.openCaddyPage(s, caddySecInstall)
	}
}

func (a *App) dockerSiteNginxFields(c *ui.Context, w *dockerSiteWizard, domains []string) string {
	choices := []string{locales.DockerSiteHTTP(), locales.DockerSiteLocalCert(), "Certbot", locales.DockerSiteExisting()}
	ui.Column(c).FillWidth().Gap(3).Children(func() {
		widgets.Muted(c, locales.DockerSiteSource()).FontSize(12)
		systemSelect(c, &w.source, locales.DockerSiteSource(), choices)
	})
	ui.Checkbox(c, &w.websocket, locales.DockerSiteWebSocket())
	ctrField(c, locales.DockerSiteMaxBody(), &w.maxBody, "", nil)
	switch w.source {
	case dockerSiteLocal:
		return a.dockerSiteCertificateField(c, w, domains)
	case dockerSiteCertbot:
		widgets.Muted(c, locales.DockerSiteCertbotHint()).FontSize(12).FillWidth()
		page := &w.s.server.sites
		if !page.status.Certbot || !page.certbotNginx {
			return locales.DockerSiteCertbotMissing()
		}
		if !page.inventory.CertbotBackupAvailable(time.Now()) {
			return locales.CertUnsafeBackup()
		}
		if page.status.State != "active" {
			return locales.DockerSiteNginxInactive()
		}
	case dockerSiteExisting:
		ctrFieldRow(c, ctrFormField{label: locales.SiteCertPath(), value: &w.cert, hint: "/etc/ssl/fullchain.pem"},
			ctrFormField{label: locales.SiteKeyPath(), value: &w.key, hint: "/etc/ssl/privkey.pem"})
		if !monitor.ValidNginxPath(strings.TrimSpace(w.cert)) || !monitor.ValidNginxPath(strings.TrimSpace(w.key)) {
			return locales.DockerSiteUploadInvalid()
		}
	}
	return ""
}

func (w *dockerSiteWizard) caddySpec(domains []string) caddyfile.SiteSpec {
	return caddyfile.SiteSpec{Type: caddyfile.Proxy, Addresses: domains, Upstreams: []string{"127.0.0.1:" + w.port}}
}

func (w *dockerSiteWizard) nginxSpec(domains []string) monitor.NginxTemplate {
	port, _ := strconv.Atoi(w.port)
	form := monitor.NginxTemplate{Names: domains, Port: port, WebSocket: w.websocket, ClientMaxBody: w.maxBody}
	switch w.source {
	case dockerSiteExisting:
		form.Certificate, form.Key = strings.TrimSpace(w.cert), strings.TrimSpace(w.key)
	case dockerSiteLocal:
		if len(domains) != 0 {
			form.Certificate, form.Key = certDeployPaths(domains[0])
		}
	}
	return form
}

func (w *dockerSiteWizard) preview(domains []string) (string, error) {
	if w.server == "caddy" {
		return caddyfile.GenerateSite(w.caddySpec(domains))
	}
	return w.nginxSpec(domains).Render()
}

func dockerSiteNginxName(domain string) string {
	if len(domain) <= 110 {
		return domain
	}
	digest := sha256.Sum256([]byte(domain))
	return fmt.Sprintf("%.100s-%x", domain, digest[:6])
}

func (a *App) dockerSitePreview(w *dockerSiteWizard, domains []string, text string) {
	dialog := w.dialog
	if reason := a.dockerSiteUpstreamReason(w); reason != "" {
		dialog.failure = reason
		return
	}
	previous := dialog.body
	dialog.failure, dialog.output = "", ""
	dialog.target = strings.Join(domains, ", ") + " → 127.0.0.1:" + w.port + " · " + dockerSiteServerLabel(w.server)
	dialog.consequence = locales.DockerSiteOpenForm()
	if w.server == "nginx" && w.source == dockerSiteLocal {
		chain, _ := certDeployPaths(domains[0])
		page := &w.s.server.sites
		dialog.consequence = locales.DockerSiteDeployAndOpen() + "\n" + locales.DockerSiteDeployWarning() +
			certDeployReloadNote(page, chain, certDeployNginxReload(page, chain))
	}
	// Legacy Nginx creation, Certbot and reloads are refused until a
	// verified targeted write backend exists; only the preview remains.
	nginxRefused := ""
	if w.server == "nginx" {
		nginxRefused = siteLegacyIntentReason(siteCreateIntent)
	}
	if nginxRefused != "" {
		dialog.consequence = locales.DockerSiteNginxReadonly()
	}
	preview := editor.State{Buffer: editor.NewBuffer(text), ReadOnly: true, SoftWrap: true, NoFolding: true,
		NoActiveLine: true, NoScrollPastEnd: true, KeepScrollbars: true, Label: locales.DockerSitePreview()}
	if w.server == "caddy" {
		preview.Buffer.SetLanguage(editor.LanguageNamed("Caddyfile"))
	}
	dialog.body = func(c *ui.Context, height float32) {
		editor.View(c, &preview).FillWidth().Height(min(290, height/3)).Border(1, colors.line).Radius(6).Clip()
		if ui.Button(c, locales.DockerSiteEdit()).AlignSelf(ui.Start).Clicked() {
			dialog.back()
		}
	}
	dialog.back = func() {
		dialog.body, dialog.target, dialog.consequence, dialog.confirm = previous, w.target.Name, "", nil
	}
	if nginxRefused != "" {
		return
	}
	dialog.confirm = func() {
		if _, _, reason := w.binding(); reason != "" {
			dockerSiteRejectPreview(dialog, reason)
			return
		}
		a.dockerSiteVerifyEngine(w, func(reason string) {
			if reason != "" {
				dockerSiteRejectPreview(dialog, reason)
				return
			}
			a.dockerSiteOpenForm(w, domains)
		})
	}
}

func dockerSiteRejectPreview(dialog *systemDialog, reason string) {
	dialog.done = false
	dialog.back()
	dialog.failure = reason
}

func (a *App) dockerSiteVerifyEngine(w *dockerSiteWizard, done func(string)) {
	dialog := w.dialog
	if w.connection != w.s.ctx || !systemReady(w.s, dialog.client) {
		done(locales.DockerUnavailable())
		return
	}
	setup := dialog.body
	dialog.busy = true
	dialog.body = func(c *ui.Context, _ float32) { widgets.Muted(c, locales.DockerSiteEngineChecking()).FillWidth() }
	finish := func(reason string) {
		if a.dockerSite == w && w.dialog == dialog {
			dialog.busy, dialog.body = false, setup
			done(reason)
		}
	}
	if reason := a.dockerSiteEngine(w.s, finish); reason != locales.DockerSiteEngineChecking() {
		finish(reason)
	}
}

func (a *App) dockerSiteOpenForm(w *dockerSiteWizard, domains []string) {
	s := w.s
	recheck := func() bool {
		if a.dockerSite != w || w.dialog == nil || w.connection != s.ctx || !systemReady(s, w.dialog.client) {
			return false
		}
		reason := a.dockerSiteUpstreamReason(w)
		if reason == "" {
			reason = dockerSiteReason(s, w.server, domains)
		}
		if reason == "" {
			return true
		}
		dockerSiteRejectPreview(w.dialog, reason)
		return false
	}
	if !recheck() {
		return
	}
	if w.server == "caddy" {
		a.dockerSite = nil
		a.openPanelTab(s, tabCaddy)
		a.openCaddyPage(s, caddySecSites)
		a.caddySiteOpenFormWith(s, w.caddySpec(domains))
		return
	}
	if siteLegacyIntentReason(siteCreateIntent) != "" {
		dockerSiteRejectPreview(w.dialog, locales.DockerSiteNginxReadonly())
		return
	}
	form := w.nginxSpec(domains)
	open := func() {
		a.dockerSite = nil
		a.openPanelTab(s, tabSystem)
		a.openServerPage(s, serverSecSites)
		s.server.sites.tabs = 0
		if w.source == dockerSiteCertbot {
			a.siteNewWithFollowup(s, form, dockerSiteNginxName(domains[0]), true)
		} else {
			a.siteNewWith(s, form, dockerSiteNginxName(domains[0]))
		}
	}
	if w.source != dockerSiteLocal {
		open()
		return
	}
	reload := certDeployNginxReload(&s.server.sites, form.Certificate)
	a.certDeployWork(s, w.dialog, w.certID, domains, reload, func() {
		if a.dockerSite != w || w.connection != s.ctx {
			return
		}
		a.dockerSiteVerifyEngine(w, func(reason string) {
			if reason != "" {
				dockerSiteRejectPreview(w.dialog, reason)
				return
			}
			if recheck() {
				open()
			}
		})
	})
}

func (w *dockerSiteWizard) binding() (ct *monitor.Container, external bool, reason string) {
	port, _ := strconv.Atoi(w.port)
	if !slices.Contains(w.target.Ports, port) {
		return nil, false, locales.DockerSiteBindNoLoopback()
	}
	containers := w.s.overview.docker.d.Containers
	loopback := false
	for index := range containers {
		item := &containers[index]
		if w.target.Container != "" {
			if item.ID != w.target.Container && item.Name != w.target.Container {
				continue
			}
		} else if w.target.Project == "" || item.Project != w.target.Project {
			continue
		}
		if w.target.Directory != "" && !w.target.matchesAppContainer(item) {
			continue
		}
		if ct == nil {
			ct = item
		}
		for _, binding := range item.Ports {
			if binding.HostPort == port && binding.Proto == "tcp" {
				loopback = loopback || dockerSiteIPv4Loopback(binding)
				external = external || binding.HostIP != "127.0.0.1" && binding.HostIP != "::1"
			}
		}
	}
	if (w.target.Container != "" || w.target.Project != "") && !loopback {
		reason = locales.DockerSiteBindNoLoopback()
	}
	return ct, external, reason
}

func (a *App) dockerSiteUpstreamReason(w *dockerSiteWizard) string {
	if w.connection != w.s.ctx || !systemReady(w.s, w.dialog.client) {
		return locales.DockerUnavailable()
	}
	if reason := a.dockerSiteEngine(w.s, nil); reason != "" {
		return reason
	}
	_, _, reason := w.binding()
	return reason
}

func (a *App) dockerSiteBinding(c *ui.Context, w *dockerSiteWizard) string {
	s := w.s
	ct, external, reason := w.binding()
	if ct == nil {
		return reason
	}
	if !external {
		if reason == "" {
			widgets.Muted(c, locales.DockerSiteLoopback()).FontSize(12).FillWidth()
		}
		return reason
	}
	target := dockerRowTarget(s, ct)
	if ct.Project != "" {
		widgets.Muted(c, locales.DockerSiteComposeBind()).FontSize(12).FillWidth()
	} else if reason := ctrEditReason(target, ct); reason != "" || !target.available() {
		if reason == "" {
			reason = locales.DockerUnavailable()
		}
		ui.Button(c, locales.DockerSiteRebind()).Disabled(true).Tooltip(reason)
	} else if config, err := monitor.CtrConfigOf(ct); err == nil && slices.ContainsFunc(config.Ports, func(binding monitor.CtrPort) bool {
		return binding.Host == w.port && binding.Protocol == "tcp" && binding.IP != "127.0.0.1"
	}) {
		if ui.Button(c, locales.DockerSiteRebind()).Clicked() {
			a.dockerSiteVerifyEngine(w, func(reason string) { a.dockerSiteRebind(w, target, reason) })
		}
	} else {
		widgets.Muted(c, locales.DockerSiteBindUnavailable()).FontSize(12).FillWidth()
	}
	return reason
}

func (a *App) dockerSiteRebind(w *dockerSiteWizard, target dockerTarget, reason string) {
	if reason != "" {
		w.dialog.failure = reason
		return
	}
	ct := dockerContainer(w.s, target.id)
	if w.connection != w.s.ctx || ct == nil || !target.available() || ctrEditReason(target, ct) != "" {
		w.dialog.failure = locales.DockerUnavailable()
		return
	}
	a.openCtrForm(target, ct, false, "")
	if a.ctrDlg == nil || a.ctrDlg.ctr == nil || a.ctrDlg.ctr.form == nil {
		return
	}
	form := a.ctrDlg.ctr.form
	for i := range form.config.Ports {
		binding := &form.config.Ports[i]
		if binding.Host == w.port && binding.Protocol == "tcp" {
			binding.IP = "127.0.0.1"
		}
	}
	seen := make(map[monitor.CtrPort]bool)
	form.config.Ports = slices.DeleteFunc(form.config.Ports, func(binding monitor.CtrPort) bool {
		duplicate := seen[binding]
		seen[binding] = true
		return duplicate && binding.Host == w.port && binding.Protocol == "tcp"
	})
	form.section = 1
	a.dockerSite = nil
}

func (a *App) dockerSiteCertificateField(c *ui.Context, w *dockerSiteWizard, domains []string) string {
	if !w.listRead {
		w.listRead = true
		go func() {
			list, err := certsStore().List()
			a.post(func() {
				if a.dockerSite == w {
					w.list, w.listError, w.listReady = list, systemError("", err), true
				}
			})
		}()
	}
	if !w.listReady {
		ui.Spinner(c).Label(locales.DockerSiteReading())
		return locales.DockerSiteReading()
	}
	if w.listError != "" {
		return w.listError
	}
	var choices []string
	var ids []string
	for _, cert := range w.list {
		if len(domains) != 0 && certDeployCovers(cert, domains, time.Now()) {
			label := certsDomainsText(cert.Domains) + " · " + certsMethodLabel(cert)
			if cert.Staging {
				label += " · " + locales.CertsStagingBadge()
			}
			choices = append(choices, label)
			ids = append(ids, cert.ID)
		}
	}
	index := slices.Index(ids, w.certID)
	if len(choices) == 0 {
		w.certID = ""
		if ui.Button(c, locales.DockerSiteOpenCerts()).Clicked() {
			a.dockerSite = nil
			a.openDesktop(w.s)
			a.desktopOpen(w.s, appCerts, nil)
		}
		return locales.DockerSiteNoCert()
	}
	systemSelect(c, &index, locales.DockerSitePickCert(), choices)
	w.certID = ids[index]
	return ""
}
