package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

func dockerSiteFakeEngine(s *Session, run dockerRunner) {
	state := &s.overview.docker
	state.d.Tool, state.d.State = "docker", monitor.DockerOK
	state.client, state.dataClient, state.connection, state.read = s.client, s.client, s.ctx, true
	state.at = time.Now()
	state.run = run
}

func dockerSiteLocalFixture(s *Session) {
	dockerSiteFakeEngine(s, func(context.Context, *ssh.Client, string, func(string)) (string, error) {
		return "local\n", nil
	})
}

func dockerSiteWaitForPreview(t *testing.T, p *fakePlatform, tt *ui.Tester) {
	t.Helper()
	p.until(t, "enabled website preview", func() bool {
		button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSitePreview())
		return ok && !button.Disabled
	})
}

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
	a, p, _, s, _ := caddySiteUI(t, nil, nil)
	dockerSiteLocalFixture(s)
	page := &s.caddy.sites
	page.files[0].Content += "\nhttp://paths.example.test {\n handle /app/* {\n reverse_proxy {\n to localhost:8080 http://127.0.0.1:8080\n }\n }\n}\n"
	page.inventory()
	s.server.sites.loaded = true
	s.server.sites.inventory.Sites = []monitor.NginxSite{
		{Names: []string{"nginx.example.test"}, Proxy: []string{"http://localhost:8080/app"}, Listen: []monitor.NginxListen{{Port: 443, TLS: true}}},
		{Names: []string{"other.example.test"}, Proxy: []string{"http://example.test:8080"}},
	}
	var links []dockerSiteLink
	p.until(t, "linked sites", func() bool {
		links = a.dockerSitesFor(s, []int{8080, 8080})
		return len(links) != 0
	})
	if len(links) != 3 || links[0].Server != "caddy" || links[0].Domains[0] != "proxy.example.test" || !links[0].HTTPS || links[1].Domains[0] != "paths.example.test" || links[1].HTTPS || links[2].Server != "nginx" || !links[2].HTTPS {
		t.Fatalf("unexpected Docker site links: %+v", links)
	}
	a.openDockerSiteLink(s, links[2])
	if !s.server.sites.sites.selected.Has(links[2].rowID) || s.server.section != serverSecSites {
		t.Fatal("linked website was not selected")
	}
}

func TestDockerSiteLinksRequireLocalEngine(t *testing.T) {
	a, _, _, s, _ := caddySiteUI(t, nil, nil)
	s.server.sites.loaded = true
	if links := a.dockerSitesFor(s, []int{8080}); len(links) != 0 {
		t.Fatalf("unverified engine produced site links: %+v", links)
	}
}

func TestDockerSiteDetailsIgnorePortsBoundOnlyElsewhere(t *testing.T) {
	a, p, tt, s, _ := caddySiteUI(t, nil, nil)
	s.server.sites.loaded = true
	dockerSiteLocalFixture(s)
	s.overview.docker.d.Containers = []monitor.Container{{ID: "app", Ports: []monitor.PortBinding{{HostIP: "192.0.2.50", HostPort: 8080, Port: 80, Proto: "tcp"}}}}
	a.openContainer(s, "app")
	p.until(t, "non-loopback binding reason", func() bool { return tt.HasText(locales.DockerSiteBindNoLoopback()) })
	if _, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSiteManage()); ok {
		t.Fatal("port bound only to an external address produced a loopback site link")
	}
}

func TestDockerSiteEngineBlocksLinksAndWizard(t *testing.T) {
	for _, test := range []struct {
		name, result string
		err          error
		reason       func() string
	}{
		{"remote", "remote\n", nil, locales.DockerSiteEngineRemote},
		{"unrecognized", "unexpected\n", nil, locales.DockerSiteEngineUnknown},
		{"failed read", "local\n", errors.New("fixture read failed"), locales.DockerSiteEngineUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			a, p, tt, s, _ := caddySiteUI(t, nil, nil)
			s.server.sites.loaded = true
			var calls atomic.Int32
			dockerSiteFakeEngine(s, func(_ context.Context, _ *ssh.Client, script string, _ func(string)) (string, error) {
				if script != (monitor.DockerCmd{Tool: "docker"}).LocalEngine() {
					t.Errorf("unexpected engine check: %q", script)
				}
				calls.Add(1)
				return test.result, test.err
			})
			for range 5 {
				if links := a.dockerSitesFor(s, []int{8080}); len(links) != 0 {
					t.Fatalf("unverified engine produced site links: %+v", links)
				}
			}
			a.openDockerSiteWizard(s, dockerSiteTarget{Ports: []int{8080}, Domain: "new.example.test"})
			p.until(t, "website engine reason", func() bool { return tt.HasText(test.reason()) })
			if _, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSitePreview()); ok {
				t.Fatal("unverified engine offered a preview")
			}
			if links := a.dockerSitesFor(s, []int{8080}); len(links) != 0 || calls.Load() != 1 {
				t.Fatalf("site links = %+v, shared engine checks = %d", links, calls.Load())
			}
		})
	}
}

func TestDockerSiteEngineDiscardsPreviousConnection(t *testing.T) {
	a, p := testApp(t)
	s := demoSession(a, "engine", "192.0.2.50")
	oldContext, cancelOld := context.WithCancel(t.Context())
	defer cancelOld()
	s.ctx = oldContext
	started, release := make(chan struct{}), make(chan struct{})
	dockerSiteFakeEngine(s, func(ctx context.Context, _ *ssh.Client, _ string, _ func(string)) (string, error) {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return "local", nil
	})
	if a.dockerSiteEngine(s, nil) != locales.DockerSiteEngineChecking() {
		t.Fatal("expected pending check for the old connection")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("old engine check did not start")
	}
	s.ctx, s.client = t.Context(), &ssh.Client{}
	dockerSiteFakeEngine(s, func(context.Context, *ssh.Client, string, func(string)) (string, error) { return "remote", nil })
	if a.dockerSiteEngine(s, nil) != locales.DockerSiteEngineChecking() {
		t.Fatal("new connection reused the previous check")
	}
	close(release)
	for range 2 {
		select {
		case post := <-p.posts:
			post()
		case <-time.After(time.Second):
			t.Fatal("engine check did not finish")
		}
	}
	if reason := a.dockerSiteEngine(s, nil); reason != locales.DockerSiteEngineRemote() {
		t.Fatalf("old connection overwrote the current engine check: %q", reason)
	}
	if links := a.dockerSitesFor(s, []int{8080}); len(links) != 0 {
		t.Fatalf("new connection displayed site links: %+v", links)
	}
}

func TestDockerSiteWizardBindingAddresses(t *testing.T) {
	s := &Session{}
	container := monitor.Container{ID: "demo", Project: "app"}
	w := &dockerSiteWizard{s: s, target: dockerSiteTarget{Container: "demo", Project: "app", Ports: []int{8080}}, port: "8080"}
	for _, test := range []struct {
		address, protocol string
		allowed           bool
	}{
		{"127.0.0.1", "tcp", true}, {"0.0.0.0", "tcp", true}, {"", "tcp", true},
		{"192.0.2.50", "tcp", false}, {"127.0.0.2", "tcp", false}, {"::1", "tcp", false}, {"::", "tcp", false},
		{"127.0.0.1", "udp", false},
	} {
		container.Ports = []monitor.PortBinding{{HostIP: test.address, HostPort: 8080, Proto: test.protocol}}
		s.overview.docker.d.Containers = []monitor.Container{container, {ID: "sibling", Project: "app", Ports: []monitor.PortBinding{{HostIP: "127.0.0.1", HostPort: 8080, Proto: "tcp"}}}}
		if _, _, reason := w.binding(); (reason == "") != test.allowed {
			t.Errorf("address %q with %s: %q", test.address, test.protocol, reason)
		}
	}
	w.target.Container = ""
	if _, _, reason := w.binding(); reason != "" {
		t.Fatalf("project could not use its sibling's published TCP loopback port: %s", reason)
	}
}

func TestDockerSiteWizardRechecksEngineAtConfirmation(t *testing.T) {
	a, p, tt, s, fake := sitesTestApp(t)
	s.caddy.sites.loaded = true
	var calls atomic.Int32
	dockerSiteFakeEngine(s, func(context.Context, *ssh.Client, string, func(string)) (string, error) {
		if calls.Add(1) == 1 {
			return "local", nil
		}
		return "remote", nil
	})
	a.openDockerSiteWizard(s, dockerSiteTarget{Domain: "dashboard.example.test", Ports: []int{5678}})
	dockerSiteWaitForPreview(t, p, tt)
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "remote engine at confirmation", func() bool { return tt.HasText(locales.DockerSiteEngineRemote()) })
	if s.server.sites.dialog != nil || len(fake.calls) != 0 || calls.Load() != 2 {
		t.Fatal("confirmation reached the Nginx form or did not recheck the engine")
	}
}

func TestDockerSiteRebindRechecksEngine(t *testing.T) {
	a, p, tt, s, _ := sitesTestApp(t)
	s.caddy.sites.loaded = true
	var calls atomic.Int32
	dockerSiteFakeEngine(s, func(context.Context, *ssh.Client, string, func(string)) (string, error) {
		if calls.Add(1) == 1 {
			return "local", nil
		}
		return "remote", nil
	})
	ct := demoContainer("app", "nginx:alpine", time.Minute, 0, 0)
	ct.Inspect = []byte(fmt.Sprintf(`{"Id":%q,"Name":"/app","Config":{"Image":"nginx:alpine"},"HostConfig":{"PortBindings":{"80/tcp":[{"HostIp":"192.0.2.50","HostPort":"8080"}]}}}`, ct.ID))
	ct.Ports = []monitor.PortBinding{{HostIP: "192.0.2.50", HostPort: 8080, Port: 80, Proto: "tcp"}}
	s.overview.docker.d.Containers = []monitor.Container{ct}
	a.openDockerSiteWizard(s, dockerSiteTarget{Container: ct.ID, Domain: "app.example.test", Ports: []int{8080}})
	p.until(t, "loopback binding action", func() bool {
		button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSiteRebind())
		return ok && !button.Disabled
	})
	composeClickButton(t, tt, locales.DockerSiteRebind())
	p.until(t, "remote engine at rebind", func() bool { return tt.HasText(locales.DockerSiteEngineRemote()) })
	if a.ctrDlg != nil || a.dockerSite == nil || calls.Load() != 2 {
		t.Fatal("rebind opened the container editor without confirming a local engine")
	}
}

func TestDockerSiteWizardRejectsBindingChangedAfterPreview(t *testing.T) {
	a, p, tt, s, _ := sitesTestApp(t)
	dockerSiteLocalFixture(s)
	s.caddy.sites.loaded = true
	container := monitor.Container{ID: "demo", Ports: []monitor.PortBinding{{HostIP: "127.0.0.1", HostPort: 5678, Proto: "tcp"}}}
	s.overview.docker.d.Containers = []monitor.Container{container}
	a.openDockerSiteWizard(s, dockerSiteTarget{Container: container.ID, Domain: "dashboard.example.test", Ports: []int{5678}})
	dockerSiteWaitForPreview(t, p, tt)
	composeClickButton(t, tt, locales.DockerSitePreview())
	s.overview.docker.d.Containers[0].Ports[0].HostIP = "192.0.2.50"
	composeClickButton(t, tt, locales.SvcConfirm())
	if a.dockerSite == nil || a.dockerSite.dialog.failure != locales.DockerSiteBindNoLoopback() || s.server.sites.dialog != nil {
		t.Fatal("confirmation opened the website form after the port lost its loopback binding")
	}
	button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSitePreview())
	if !ok || !button.Disabled || !tt.HasText(locales.DockerSiteBindNoLoopback()) {
		t.Fatal("preview remained available with a port bound only on a non-loopback address")
	}
}

func TestDockerSiteCaddyWizardConfirmation(t *testing.T) {
	a, p, tt, s, fake := caddySiteUI(t, errors.New("fixture rejected change"), nil)
	dockerSiteLocalFixture(s)
	s.server.sites.loaded = true
	target := dockerSiteTarget{Name: "demo", Ports: []int{8088}, Domain: "new.example.test"}
	a.openDockerSiteWizard(s, target)
	dockerSiteWaitForPreview(t, p, tt)
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.Cancel())
	if s.caddy.sites.dialog != nil || len(fake.changes) != 0 {
		t.Fatal("cancel ran the Caddy form or saved a site")
	}
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.SvcConfirm())
	page := &s.caddy.sites
	p.until(t, "Caddy form", func() bool { return page.form != nil })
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
	dockerSiteLocalFixture(s)
	s.caddy.sites.loaded = true
	a.openDockerSiteWizard(s, dockerSiteTarget{Name: "dashboard", Domain: "dashboard.example.test", Ports: []int{5678}, WebSocket: true, ClientMaxBody: "10G"})
	dockerSiteWaitForPreview(t, p, tt)
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "Nginx form", func() bool { return s.server.sites.dialog != nil })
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

func TestDockerSiteNginxWizardRechecksAfterCertificateDeployment(t *testing.T) {
	for _, result := range []string{"local", "remote"} {
		t.Run(result, func(t *testing.T) {
			a, p, tt, s, fake := sitesTestApp(t)
			s.caddy.sites.loaded = true
			const domain = "dashboard.example.test"
			dockerSiteFixtureCertificate(t, domain)
			var calls, deployed atomic.Int32
			dockerSiteFakeEngine(s, func(context.Context, *ssh.Client, string, func(string)) (string, error) {
				if calls.Add(1) <= 2 {
					return "local", nil
				}
				return result, nil
			})
			s.overview.memory.privilege = nil
			s.overview.memory.privilegeRunner = func(ctx context.Context, req monitor.PrivilegeRequest) (monitor.PrivilegeResult, error) {
				if strings.Contains(req.Action, "domain='"+domain+"'") && req.Stdin != nil {
					deployed.Add(1)
					return monitor.PrivilegeResult{Stdout: "finallyshell-deployed\n", Started: true}, nil
				}
				return fake.privilege(ctx, req)
			}
			a.openDockerSiteWizard(s, dockerSiteTarget{Domain: domain, Ports: []int{5678}})
			a.dockerSite.source = dockerSiteLocal
			dockerSiteWaitForPreview(t, p, tt)
			composeClickButton(t, tt, locales.DockerSitePreview())
			composeClickButton(t, tt, locales.SvcConfirm())
			if result == "local" {
				p.until(t, "Nginx form after certificate deployment", func() bool { return s.server.sites.dialog != nil })
			} else {
				p.until(t, "remote engine after certificate deployment", func() bool { return tt.HasText(locales.DockerSiteEngineRemote()) })
				if s.server.sites.dialog != nil {
					t.Fatal("Nginx form opened after a switch to a remote engine")
				}
			}
			if deployed.Load() != 1 || calls.Load() != 3 {
				t.Fatalf("deployment calls = %d, engine checks = %d", deployed.Load(), calls.Load())
			}
		})
	}
}

func TestDockerSiteCertbotFollowsConfirmedHTTPCreate(t *testing.T) {
	a, p, tt, s, fake := sitesTestApp(t)
	dockerSiteLocalFixture(s)
	s.caddy.sites.loaded = true
	page := &s.server.sites
	a.openDockerSiteWizard(s, dockerSiteTarget{Name: "dashboard", Domain: "certbot.example.test", Ports: []int{5678}})
	a.dockerSite.source = dockerSiteCertbot
	page.certbotNginx = false
	p.until(t, "Certbot disabled reason", func() bool { return tt.HasText(locales.DockerSiteCertbotMissing()) })
	button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSitePreview())
	if !ok || !button.Disabled || !tt.HasText(locales.DockerSiteCertbotMissing()) {
		t.Fatal("Certbot without the Nginx plugin should show a disabled reason")
	}
	page.certbotNginx = true
	tt.Frame()
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "Nginx form", func() bool { return page.dialog != nil })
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
	a, p, tt, s, _ := sitesTestApp(t)
	dockerSiteLocalFixture(s)
	s.server.sites.status = monitor.NginxStatus{}
	s.caddy.sites.loaded = true
	a.openDockerSiteWizard(s, dockerSiteTarget{Name: "service", Ports: []int{3000}, Domain: "app.example.test"})
	p.until(t, "Caddy installation option", func() bool { return tt.HasText(locales.DockerSiteInstall()) })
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
					dockerSiteLocalFixture(s)
					p.SetLocale(language)
					tt.SetDark(dark)
					tt.SetSize(size[0], size[1])
					s.caddy.sites.loaded = true
					a.openDockerSiteWizard(s, dockerSiteTarget{Name: "dashboard", Domain: "dashboard.example.test, dashboard-alt.example.test", Ports: []int{5678, 3000}, WebSocket: true, ClientMaxBody: "10G"})
					w := a.dockerSite
					w.source, w.cert, w.key = dockerSiteExisting, "/etc/ssl/dashboard/fullchain.pem", "/etc/ssl/dashboard/privkey.pem"
					dockerSiteWaitForPreview(t, p, tt)
					saveShot(t, tt, "docker-site-setup-"+suffix)
					composeClickButton(t, tt, locales.DockerSitePreview())
					saveShot(t, tt, "docker-site-preview-"+suffix)
					composeClickButton(t, tt, locales.SvcConfirm())
					p.until(t, "Nginx form", func() bool { return s.server.sites.dialog != nil })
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
					dockerSiteWaitForPreview(t, p, tt)
					composeClickButton(t, tt, locales.DockerSitePreview())
					composeClickButton(t, tt, locales.SvcConfirm())
					p.until(t, "Caddy form", func() bool { return caddy.form != nil })
					saveShot(t, tt, "docker-site-caddy-form-"+suffix)
				})
			}
		}
	}
}

func TestDockerSiteDetailsCreateButton(t *testing.T) {
	a, p, tt, s, _ := sitesTestApp(t)
	dockerSiteLocalFixture(s)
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
	p.until(t, "enabled website action", func() bool {
		button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSiteNew())
		return ok && !button.Disabled
	})
	composeClickButton(t, tt, locales.DockerSiteNew())
	if a.ctrDlg != nil || a.dockerSite == nil || a.dockerSite.port != "8080" {
		t.Fatal("details did not open the wizard for the selected TCP port")
	}
}

func TestDockerSiteContainerMenu(t *testing.T) {
	a, _, tt, _, _ := ctrTestApp(t, true)
	s := a.sessions[0]
	dockerSiteLocalFixture(s)
	s.caddy.sites.loaded, s.server.sites.loaded = true, true
	ct := &s.overview.docker.d.Containers[3]
	ct.Ports = []monitor.PortBinding{
		{HostIP: "127.0.0.1", HostPort: 18080, Port: 80, Proto: "tcp"},
		{HostIP: "127.0.0.1", HostPort: 18080, Port: 80, Proto: "tcp"},
		{HostIP: "127.0.0.1", HostPort: 15353, Port: 53, Proto: "udp"},
		{Port: 443, Proto: "tcp"},
	}
	tt.Frame()
	rowMenu(t, tt, ct.Name, locales.DockerSiteCreate())
	w := a.dockerSite
	if w == nil || w.target.Container != ct.ID || w.target.Project != ct.Project ||
		!reflect.DeepEqual(w.target.Ports, []int{18080}) || w.port != "18080" {
		t.Fatalf("container menu opened the wrong website wizard: %+v", w)
	}
	if bound, _, reason := w.binding(); bound != ct || reason != "" {
		t.Fatalf("wizard binding = %+v, %q", bound, reason)
	}
}

func TestDockerSiteDNSFromServerUI(t *testing.T) {
	a, p, tt, s, _ := sitesTestApp(t)
	dockerSiteLocalFixture(s)
	s.caddy.sites.loaded = true
	s.server.sites.read = func(_ context.Context, script string, _ io.Reader, _ func(string)) (string, string, error) {
		if script != "'getent' 'ahosts' 'dns.example.test'" {
			t.Errorf("bad DNS request: %q", script)
		}
		return "192.0.2.14 STREAM\n", "", nil
	}
	a.openDockerSiteWizard(s, dockerSiteTarget{Name: "DNS", Ports: []int{8088}, Domain: "dns.example.test"})
	p.until(t, "DNS action", func() bool { return tt.HasText(locales.DockerSiteCheckDNS()) })
	composeClickButton(t, tt, locales.DockerSiteCheckDNS())
	p.until(t, "two DNS results", func() bool { return strings.Contains(a.dockerSite.dialog.output, "192.0.2.14") })
	composeClickButton(t, tt, locales.DockerSiteBack())
	if !tt.HasText(locales.DockerSiteDomains()) {
		t.Fatal("did not return to the domain field")
	}
}
