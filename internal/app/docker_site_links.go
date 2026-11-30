package app

import (
	"net/url"
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/caddyfile"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// dockerSiteInventories shares the snapshots and the in-flight reads with
// the dedicated website pages. Card draws never start a read per card.
func (a *App) dockerSiteInventories(s *Session, refresh bool) {
	caddy := a.caddySitesState(s)
	if refresh || !caddy.loaded {
		a.refreshCaddySites(s)
	}
	nginx := &s.server.sites
	if nginx.client != s.client {
		if nginx.dialog != nil && nginx.dialog.cancel != nil {
			nginx.dialog.cancel()
		}
		a.stopPoll(&nginx.statusPoll)
		*nginx = serverSitesPage{client: s.client, tabs: nginx.tabs, read: nginx.read, localTLS: nginx.localTLS}
	}
	if refresh || !nginx.loaded {
		a.refreshServerSites(s)
	}
}

func dockerSiteUpstreamPort(upstream string) int {
	if !strings.Contains(upstream, "://") {
		upstream = "http://" + upstream
	}
	u, err := url.Parse(upstream)
	if err != nil || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return 0
	}
	host := u.Hostname()
	if host != "127.0.0.1" && !strings.EqualFold(host, "localhost") {
		return 0
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return 0
	}
	return port
}

// dockerCaddyUpstreams walks real directives, including raw sites and
// nested handles. A matcher is metadata for the directive, not an upstream.
func dockerCaddyUpstreams(nodes []*caddyfile.Node) []string {
	var upstreams []string
	for _, node := range nodes {
		if node.Name == "reverse_proxy" {
			args := node.Args
			if len(args) != 0 && strings.HasPrefix(args[0], "@") {
				args = args[1:]
			}
			upstreams = append(upstreams, args...)
			for _, child := range node.Children {
				if child.Name == "to" {
					upstreams = append(upstreams, child.Args...)
				}
			}
		}
		upstreams = append(upstreams, dockerCaddyUpstreams(node.Children)...)
	}
	return upstreams
}

// dockerSitesFor lists enabled websites on s that proxy to the given host
// TCP ports. A first call schedules the shared inventory reads.
func (a *App) dockerSitesFor(s *Session, ports []int) []dockerSiteLink {
	if len(ports) == 0 || a.dockerSiteEngine(s, nil) != "" {
		return nil
	}
	a.dockerSiteInventories(s, false)
	var result []dockerSiteLink
	add := func(server, id string, domains, upstreams []string, https bool) {
		var matched []int
		for _, upstream := range upstreams {
			port := dockerSiteUpstreamPort(upstream)
			if port != 0 && slices.Contains(ports, port) && !slices.Contains(matched, port) {
				matched = append(matched, port)
				result = append(result, dockerSiteLink{Server: server, Domains: slices.Clone(domains), Port: port, HTTPS: https, rowID: id})
			}
		}
	}
	caddy := &s.caddy.sites
	if caddy.inst.Method != monitor.CaddyDocker {
		for _, row := range caddy.rows {
			if !row.active() {
				continue
			}
			var httpDomains, httpsDomains []string
			for _, address := range caddySiteURLs(row.node.Args) {
				u, _ := url.Parse(address)
				if u.Scheme == "https" && u.Port() != "80" {
					httpsDomains = append(httpsDomains, u.Host)
				} else {
					httpDomains = append(httpDomains, u.Host)
				}
			}
			upstreams := dockerCaddyUpstreams(row.node.Children)
			if len(httpsDomains) > 0 {
				add("caddy", row.id, httpsDomains, upstreams, true)
			}
			if len(httpDomains) > 0 {
				add("caddy", row.id, httpDomains, upstreams, false)
			}
		}
	}
	for _, site := range s.server.sites.inventory.Sites {
		if len(site.Names) == 0 {
			continue
		}
		https := len(site.Certificates) > 0 || slices.ContainsFunc(site.Listen, func(listen monitor.NginxListen) bool { return listen.TLS })
		add("nginx", (siteRow{NginxSite: site}).location(), site.Names, site.Proxy, https)
	}
	return result
}

func (a *App) openDockerSiteLink(s *Session, link dockerSiteLink) {
	if reason := a.dockerSiteEngine(s, nil); reason != "" {
		a.notify(reason)
		return
	}
	a.ctrDlg = nil
	switch link.Server {
	case "caddy":
		table := &s.caddy.sites.table
		table.query = ""
		table.selected.Clear()
		table.selected.Add(link.rowID)
		a.openPanelTab(s, tabCaddy)
		a.openCaddyPage(s, caddySecSites)
	case "nginx":
		page := &s.server.sites
		page.tabs, page.sites.query = 0, ""
		page.sites.selected.Clear()
		page.sites.selected.Add(link.rowID)
		a.openPanelTab(s, tabSystem)
		a.openServerPage(s, serverSecSites)
	}
}

func dockerSiteTCPPorts(ct *monitor.Container, loopbackOnly bool) []int {
	var ports []int
	for _, bind := range ct.Ports {
		if bind.Proto == "tcp" && bind.HostPort > 0 && bind.HostPort <= 65535 &&
			(!loopbackOnly || dockerSiteIPv4Loopback(bind)) && !slices.Contains(ports, bind.HostPort) {
			ports = append(ports, bind.HostPort)
		}
	}
	return ports
}

func dockerSiteIPv4Loopback(binding monitor.PortBinding) bool {
	return binding.HostIP == "" || binding.HostIP == "0.0.0.0" || binding.HostIP == "127.0.0.1"
}

func (a *App) dockerContainerSites(c *ui.Context, d *containerDialog, ct *monitor.Container) {
	s := d.s
	ports := dockerSiteTCPPorts(ct, false)
	createReason := locales.DockerSiteNoPorts()
	var links []dockerSiteLink
	var loopback []int
	if len(ports) != 0 {
		createReason = a.dockerSiteEngine(s, nil)
		if createReason == "" {
			loopback = dockerSiteTCPPorts(ct, true)
			links = a.dockerSitesFor(s, loopback)
		}
	}
	ctrSection(c, locales.DockerSiteTitle(), func() {
		if iconTextButton(c, "plus", locales.DockerSiteNew()).Disabled(createReason != "").Tooltip(createReason).Clicked() {
			a.openDockerSiteWizard(s, dockerSiteTarget{Name: ct.Name, Container: ct.ID, Project: ct.Project, Ports: ports})
		}
	}, func() {
		switch {
		case createReason == locales.DockerSiteEngineChecking():
			ui.Spinner(c).Label(createReason).Padding(2, 4)
		case createReason != "":
			widgets.Muted(c, createReason).Padding(2, 4)
		case len(loopback) == 0:
			widgets.Muted(c, locales.DockerSiteBindNoLoopback()).Padding(2, 4)
		case len(links) == 0 && (s.caddy.sites.reading || s.server.sites.reading):
			ui.Spinner(c).Label(locales.DockerSiteReading()).Padding(2, 4)
		case len(links) == 0 && (s.caddy.sites.failure != "" || s.server.sites.readErr != ""):
			widgets.Muted(c, locales.DockerSiteReadFailed()).Padding(2, 4)
		case len(links) == 0:
			widgets.Muted(c, locales.DockerSiteNone()).Padding(2, 4)
		}
		for i, link := range links {
			label := strings.Join(link.Domains, ", ")
			run := func() { a.openDockerSiteLink(s, link) }
			ui.Row(c.Key(i)).FillWidth().Gap(6).AlignItems(ui.Center).ContextMenu(func(menu *ui.Menu) {
				if menu.Item(locales.DockerSiteManage()).Chosen() {
					run()
				}
			}).Children(func() {
				ui.Text(c, label).SingleLine().Ellipsis("…").Tooltip(label).Grow(1).MinWidth(0)
				widgets.Muted(c, dockerSiteServerLabel(link.Server)+" · "+strconv.Itoa(link.Port)).Shrink(0)
				if ui.Button(c, locales.DockerSiteManage()).Shrink(0).Clicked() {
					run()
				}
			})
		}
	})
}

func dockerSiteServerLabel(server string) string {
	if server == "caddy" {
		return "Caddy"
	}
	return "Nginx"
}
