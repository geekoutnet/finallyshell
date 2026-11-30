package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

func TestDockerSiteUpstreamPort(t *testing.T) {
	for upstream, want := range map[string]int{
		"127.0.0.1:3000": 3000, "https://localhost:443": 443, "http://127.0.0.1:80/path/": 80,
		"[::1]:8080": 0, "http://somewhere:8080": 0, "http://user@localhost:8080": 0,
		"localhost:65536": 0, "http://localhost:$port": 0, "tcp://localhost:3000": 0,
	} {
		if got := dockerSiteUpstreamPort(upstream); got != want {
			t.Errorf("%q: got %d, want %d", upstream, got, want)
		}
	}
}

func TestDockerSiteDomainsAndDNS(t *testing.T) {
	if got := dockerSiteDomains("BÜCHER.example, app.example\napp.example."); !reflect.DeepEqual(got, []string{"xn--bcher-kva.example", "app.example"}) {
		t.Fatalf("unexpected names: %v", got)
	}
	for _, invalid := range []string{"https://example.com", "*.example.com", "example.com:443", "example.com;", "127.0.0.1", "example.com\x00"} {
		if dockerSiteDomains(invalid) != nil || dockerSiteDNSCommand(invalid) != "" {
			t.Errorf("accepted %q", invalid)
		}
	}
	if got := dockerSiteDNSCommand("app.example"); got != "'getent' 'ahosts' 'app.example'" {
		t.Fatalf("unexpected DNS command: %s", got)
	}
	if got := dockerSiteDNSAddresses("::ffff:192.0.2.1 STREAM test\n192.0.2.1 DGRAM test\n2001:db8::1 RAW\ninvalid\n"); !reflect.DeepEqual(got, []string{"192.0.2.1", "2001:db8::1"}) {
		t.Fatalf("unexpected addresses: %v", got)
	}
}

func TestDockerSiteLinksFromInventories(t *testing.T) {
	a, _, _, s, _ := caddySiteUI(t, nil, nil)
	page := &s.caddy.sites
	page.files[0].Content += "\nhttp://paths.example.test {\n handle /app/* {\n reverse_proxy {\n to localhost:8080 http://127.0.0.1:8080\n }\n }\n}\n"
	page.inventory()
	s.server.sites.loaded = true
	s.server.sites.inventory.Sites = []monitor.NginxSite{
		{Names: []string{"nginx.example.test"}, Proxy: []string{"http://localhost:8080/app"}, Listen: []monitor.NginxListen{{Port: 443, TLS: true}}},
		{Names: []string{"other.example.test"}, Proxy: []string{"http://example.test:8080"}},
	}
	links := a.dockerSitesFor(s, []int{8080, 8080})
	if len(links) != 3 || links[0].Server != "caddy" || links[0].Domains[0] != "proxy.example.test" || !links[0].HTTPS || links[1].Domains[0] != "paths.example.test" || links[1].HTTPS || links[2].Server != "nginx" || !links[2].HTTPS {
		t.Fatalf("unexpected Docker site links: %+v", links)
	}
	a.openDockerSiteLink(s, links[2])
	if !s.server.sites.sites.selected.Has(links[2].rowID) || s.server.section != serverSecSites {
		t.Fatal("linked website was not selected")
	}
}

func TestDockerSiteCaddyWizardConfirmation(t *testing.T) {
	a, p, tt, s, fake := caddySiteUI(t, errors.New("fixture rejected change"), nil)
	s.server.sites.loaded = true
	target := dockerSiteTarget{Name: "demo", Ports: []int{8088}, Domain: "new.example.test"}
	a.openDockerSiteWizard(s, target)
	tt.Frame()
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.Cancel())
	if s.caddy.sites.dialog != nil || len(fake.changes) != 0 {
		t.Fatal("cancel ran the Caddy form or saved a site")
	}
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.SvcConfirm())
	page := &s.caddy.sites
	if a.dockerSite != nil || page.form == nil || !strings.Contains(page.form.value(page.inst, false).Text, "reverse_proxy 127.0.0.1:8088") {
		t.Fatal("Caddy form did not receive the published port")
	}
	composeClickButton(t, tt, locales.Save())
	composeClickButton(t, tt, locales.Cancel())
	if len(fake.changes) != 0 {
		t.Fatal("cancel sent a Caddy change")
	}
	composeClickButton(t, tt, locales.Save())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "failed Caddy site transaction", func() bool { return page.dialog != nil && page.dialog.failure != "" })
	change := <-fake.changes
	if len(change.Writes) != 1 || !change.Reload || !strings.Contains(change.Writes[0].Content, "new.example.test") || strings.Contains(change.Writes[0].Content, "header_up Host") {
		t.Fatalf("unexpected Caddy change: %+v", change)
	}
}

func TestDockerSiteNginxWizardConfirmation(t *testing.T) {
	a, p, tt, s, fake := sitesTestApp(t)
	s.caddy.sites.loaded = true
	a.openDockerSiteWizard(s, dockerSiteTarget{Name: "dashboard", Domain: "dashboard.example.test", Ports: []int{5678}, WebSocket: true, ClientMaxBody: "10G"})
	tt.Frame()
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.SvcConfirm())
	composeClickButton(t, tt, locales.SiteCreate())
	composeClickButton(t, tt, locales.Cancel())
	if len(fake.calls) != 0 {
		t.Fatal("cancel ran Nginx create")
	}
	composeClickButton(t, tt, locales.SiteCreate())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "Nginx site form writes", func() bool { return len(fake.calls) > 0 })
	call := <-fake.calls
	if !strings.Contains(call.command, monitor.NginxAvailable+"dashboard.example.test") || !strings.Contains(call.command, "'nginx' '-t'") || !strings.Contains(call.command, "'systemctl' 'reload' 'nginx.service'") {
		t.Fatalf("unexpected Nginx create script: %s", call.command)
	}
	for _, want := range []string{"server_name dashboard.example.test;", "127.0.0.1:5678;", "client_max_body_size 10g;", "proxy_set_header Upgrade $http_upgrade;"} {
		if !strings.Contains(call.input, want) {
			t.Errorf("configuration missing %q: %s", want, call.input)
		}
	}
	p.until(t, "Nginx create finished", func() bool { return s.server.sites.dialog.done && !s.server.sites.reading })
}

func TestDockerSiteCertbotFollowsConfirmedHTTPCreate(t *testing.T) {
	a, p, tt, s, fake := sitesTestApp(t)
	s.caddy.sites.loaded = true
	page := &s.server.sites
	a.openDockerSiteWizard(s, dockerSiteTarget{Name: "dashboard", Domain: "certbot.example.test", Ports: []int{5678}})
	a.dockerSite.source = dockerSiteCertbot
	page.certbotNginx = false
	tt.Frame()
	button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSitePreview())
	if !ok || !button.Disabled || !tt.HasText(locales.DockerSiteCertbotMissing()) {
		t.Fatal("Certbot without the Nginx plugin should show a disabled reason")
	}
	page.certbotNginx = true
	tt.Frame()
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.SvcConfirm())
	composeClickButton(t, tt, locales.SiteCreate())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "Certbot follow-up", func() bool { return !page.reading && tt.HasText(locales.DockerSiteNginxNext()) })
	call := <-fake.calls
	if strings.Contains(call.command, "'certbot'") || strings.Contains(call.input, "ssl_certificate") {
		t.Fatal("the HTTP create action tried to issue a certificate")
	}
	composeClickButton(t, tt, locales.DockerSiteNginxNext())
	if page.dialog.title != locales.CertIssue() {
		t.Fatal("the Certbot issuance form did not open")
	}
	typeInto(t, tt, locales.CertEmail(), "site@example.test")
	composeClickButton(t, tt, locales.CertIssueNext())
	if !strings.Contains(page.dialog.target, "certbot.example.test") {
		t.Fatal("Certbot did not receive the site domains")
	}
	composeClickButton(t, tt, locales.Cancel())
	if len(fake.calls) != 0 {
		t.Fatal("cancel ran Certbot")
	}
	composeClickButton(t, tt, locales.CertIssueNext())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "confirmed Certbot command", func() bool { return len(fake.calls) != 0 })
	if call := <-fake.calls; !strings.Contains(call.command, "'certbot' '--nginx'") || !strings.Contains(call.command, "'-d' 'certbot.example.test'") {
		t.Fatalf("unexpected Certbot command: %s", call.command)
	}
}

func TestDockerSiteWizardUnavailable(t *testing.T) {
	a, _, tt, s, _ := sitesTestApp(t)
	s.server.sites.status = monitor.NginxStatus{}
	s.caddy.sites.loaded = true
	a.openDockerSiteWizard(s, dockerSiteTarget{Name: "service", Ports: []int{3000}, Domain: "app.example.test"})
	tt.Frame()
	wantTexts(t, tt, "no web server", locales.DockerSiteDirectOnly("192.0.2.50:3000"), locales.DockerSiteInstall())
	if _, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSitePreview()); ok {
		t.Fatal("without a web server, the preview action is visible")
	}
	composeClickButton(t, tt, locales.DockerSiteInstall())
	if a.dockerSite != nil || s.caddy.section != caddySecInstall {
		t.Fatal("Caddy installation section was not opened")
	}
}

func TestDockerSiteScreenshots(t *testing.T) {
	if os.Getenv("SHOT_DIR") == "" {
		t.Skip("SHOT_DIR is not set")
	}
	for _, language := range []string{"en", "zh-Hans"} {
		for _, dark := range []bool{false, true} {
			for _, size := range [][2]int{{1280, 820}, {900, 600}} {
				mode := "light"
				if dark {
					mode = "dark"
				}
				suffix := fmt.Sprintf("%s-%s-%dx%d.png", language, mode, size[0], size[1])
				t.Run(strings.TrimSuffix(suffix, ".png"), func(t *testing.T) {
					a, p, tt, s, _ := sitesTestApp(t)
					p.SetLocale(language)
					tt.SetDark(dark)
					tt.SetSize(size[0], size[1])
					s.caddy.sites.loaded = true
					a.openDockerSiteWizard(s, dockerSiteTarget{Name: "dashboard", Domain: "dashboard.example.test, dashboard-alt.example.test", Ports: []int{5678, 3000}, WebSocket: true, ClientMaxBody: "10G"})
					w := a.dockerSite
					w.source, w.cert, w.key = dockerSiteExisting, "/etc/ssl/dashboard/fullchain.pem", "/etc/ssl/dashboard/privkey.pem"
					tt.Frame()
					tt.Frame()
					saveShot(t, tt, "docker-site-setup-"+suffix)
					composeClickButton(t, tt, locales.DockerSitePreview())
					saveShot(t, tt, "docker-site-preview-"+suffix)
					composeClickButton(t, tt, locales.SvcConfirm())
					tt.Frame()
					saveShot(t, tt, "docker-site-nginx-form-"+suffix)
					s.server.sites.dialog = nil
					s.overview.docker.d.Containers = []monitor.Container{{ID: "dashboard", Name: "dashboard", Image: "nginx:alpine", Running: true,
						Ports: []monitor.PortBinding{{HostIP: "127.0.0.1", HostPort: 8080, Port: 80, Proto: "tcp"}}}}
					a.openContainer(s, "dashboard")
					tt.Frame()
					saveShot(t, tt, "docker-site-details-"+suffix)
					a.ctrDlg = nil
					caddy := &s.caddy.sites
					caddy.inst = monitor.CaddyInstall{Method: monitor.CaddyAPT, Config: caddySiteMainPath, Active: "active", Managed: true, SitesDir: "/etc/caddy/sites"}
					caddy.files = []monitor.CaddyFile{{Path: caddySiteMainPath, Content: caddySiteMain}}
					caddy.inventory()
					a.openDockerSiteWizard(s, dockerSiteTarget{Name: "dashboard", Domain: "dashboard.example.test", Ports: []int{5678}})
					tt.Frame()
					composeClickButton(t, tt, locales.DockerSitePreview())
					composeClickButton(t, tt, locales.SvcConfirm())
					tt.Frame()
					saveShot(t, tt, "docker-site-caddy-form-"+suffix)
				})
			}
		}
	}
}

func TestDockerSiteDetailsCreateButton(t *testing.T) {
	a, _, tt, s, _ := sitesTestApp(t)
	s.caddy.sites.loaded = true
	ct := monitor.Container{ID: "dashboard", Name: "dashboard", Image: "nginx:alpine", Running: true}
	s.overview.docker.d.Containers = []monitor.Container{ct}
	a.openContainer(s, ct.ID)
	tt.Frame()
	button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSiteNew())
	if !ok || !button.Disabled || !tt.HasText(locales.DockerSiteNoPorts()) {
		t.Fatal("container details did not explain why site creation is disabled")
	}
	s.overview.docker.d.Containers[0].Ports = []monitor.PortBinding{{HostIP: "127.0.0.1", HostPort: 8080, Port: 80, Proto: "tcp"}}
	tt.Frame()
	composeClickButton(t, tt, locales.DockerSiteNew())
	if a.ctrDlg != nil || a.dockerSite == nil || a.dockerSite.port != "8080" {
		t.Fatal("details did not open the wizard for the selected TCP port")
	}
}

func TestDockerSiteDNSFromServerUI(t *testing.T) {
	a, p, tt, s, _ := sitesTestApp(t)
	s.caddy.sites.loaded = true
	s.server.sites.read = func(_ context.Context, script string, _ io.Reader, _ func(string)) (string, string, error) {
		if script != "'getent' 'ahosts' 'dns.example.test'" {
			t.Errorf("bad DNS request: %q", script)
		}
		return "192.0.2.14 STREAM\n", "", nil
	}
	a.openDockerSiteWizard(s, dockerSiteTarget{Name: "DNS", Ports: []int{8088}, Domain: "dns.example.test"})
	tt.Frame()
	composeClickButton(t, tt, locales.DockerSiteCheckDNS())
	p.until(t, "two DNS results", func() bool { return strings.Contains(a.dockerSite.dialog.output, "192.0.2.14") })
	composeClickButton(t, tt, locales.DockerSiteBack())
	if !tt.HasText(locales.DockerSiteDomains()) {
		t.Fatal("did not return to the domain field")
	}
}
