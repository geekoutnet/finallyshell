package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/certs"
	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

func TestDockerSiteLive(t *testing.T) {
	spec := os.Getenv("FINALLYSHELL_TEST_SSH")
	clone := os.Getenv("TESTBOX_NAME")
	addr := spec[strings.LastIndexByte(spec, '@')+1:]
	host, port, _ := net.SplitHostPort(addr)
	number, _ := strconv.Atoi(port)
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" || !strings.HasPrefix(spec, "root:") || host != "127.0.0.1" || number < 1 || number > 65535 ||
		!regexp.MustCompile(`^fs-testbox-[1-9][0-9]*$`).MatchString(clone) {
		t.Skip("requires mutation opt-in, root loopback credentials and a named testbox clone")
	}
	a, p, s := connectTestServer(t)
	defer a.CloseAll()
	if actual, _, err := monitor.RunScript(t.Context(), s.client, monitor.SystemCommand("hostname")); err != nil || strings.TrimSpace(actual) != clone {
		t.Fatal("SSH endpoint is not the selected testbox clone")
	}
	check := func(command string) string {
		t.Helper()
		out, stderr, err := monitor.RunScript(t.Context(), s.client, command)
		if err != nil {
			t.Fatalf("testbox command failed: %v: %s %s", err, out, stderr)
		}
		return strings.TrimSpace(out)
	}
	curlCommand := func(args ...string) string {
		return monitor.SystemCommand(append([]string{"curl", "-q", "-fsS", "--max-time", "2"}, args...)...)
	}
	const fixture = "docker site fixture"
	waitForSite := func(server, domain string) {
		t.Helper()
		const readyTimeout = 10 * time.Second
		ctx, cancel := context.WithTimeout(t.Context(), readyTimeout)
		defer cancel()
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		// A reload can return before the new site serves requests.
		command := curlCommand("--write-out", "\n%{http_code}", "-H", "Host: "+domain, "http://127.0.0.1/")
		var out, stderr string
		var err error
		for ctx.Err() == nil {
			out, stderr, err = monitor.RunScript(ctx, s.client, command)
			if err == nil && out == fixture+"\n\n200" {
				return
			}
			select {
			case <-ctx.Done():
			case <-ticker.C:
			}
		}
		t.Fatalf("%s proxy for %s did not serve the fixture within %s: last response and HTTP status %.512q, error %v, stderr %.512q", server, domain, readyTimeout, out, err, stderr)
	}
	name := fmt.Sprintf("fssite%x", time.Now().UnixNano())
	caddyDomain, nginxDomain := name+".caddy.test", name+".nginx.test"
	const backend = `printf '%s\n' '` + fixture + `' >/usr/share/nginx/html/index.html
printf '%s\n' 'server { listen 80; root /usr/share/nginx/html; location /headers { return 200 "$http_host|$http_upgrade|$http_connection"; } }' >/etc/nginx/conf.d/default.conf
exec nginx -g 'daemon off;'`
	const published = 18089
	cmd := monitor.DockerCmd{Tool: "docker"}
	script, err := cmd.CtrRunScript(monitor.CtrConfig{Name: name, Image: "nginx:alpine", Pull: true, Ports: []monitor.CtrPort{{IP: "127.0.0.1", Host: strconv.Itoa(published), Container: "80", Protocol: "tcp"}}, Command: []string{"sh", "-ec", backend}})
	if err != nil {
		t.Fatal(err)
	}
	check(script)
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cleanup, _ := cmd.RemoveScript(true, false, name)
		cleanup += "\n" + strings.Join([]string{
			monitor.SystemCommand("systemctl", "stop", "nginx"),
			monitor.SystemCommand("rm", "-f", "--", "/etc/caddy/sites/"+caddyDomain+".caddy", monitor.NginxEnabled+nginxDomain, monitor.NginxAvailable+nginxDomain),
			monitor.SystemCommand("rm", "-rf", "--", certDeployRoot+"/"+nginxDomain),
			monitor.SystemCommand("systemctl", "restart", "caddy"),
		}, "\n")
		if _, stderr, err := monitor.RunScript(ctx, s.client, cleanup); err != nil {
			t.Errorf("testbox fixture cleanup: %v: %s", err, stderr)
		}
	}()
	if out := check(curlCommand("--retry", "4", "--retry-connrefused", "http://127.0.0.1:18089/")); out != fixture {
		t.Fatalf("container fixture response: %q", out)
	}
	tt := ui.NewTester(a.View, 1280, 820)
	p.tt = tt
	a.readDockerOf(s)
	p.until(t, "Docker container inventory", func() bool { return !s.overview.docker.loading })
	if !s.overview.docker.read || s.overview.docker.d.State != monitor.DockerOK {
		t.Fatal("Docker container inventory could not be read")
	}
	check(monitor.SystemCommand("systemctl", "stop", "nginx"))
	check(monitor.SystemCommand("systemctl", "start", "caddy"))
	a.openDockerSiteWizard(s, dockerSiteTarget{Name: name, Container: name, Ports: []int{published}, Domain: caddyDomain})
	dockerSiteWaitForPreview(t, p, tt)
	if a.dockerSite.server != "caddy" {
		t.Fatalf("Caddy was not preferred: %s %s", s.caddy.sites.failure, s.server.sites.readErr)
	}
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "Caddy form", func() bool { return s.caddy.sites.form != nil })
	// Use HTTP for the synthetic .test domain so no public CA is contacted.
	s.caddy.sites.form.addresses = "http://" + caddyDomain
	tt.Frame()
	composeClickButton(t, tt, locales.Save())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "Caddy transaction result", func() bool { return !s.caddy.sites.work })
	if dialog := s.caddy.sites.dialog; !dialog.done || dialog.failure != "" {
		t.Fatalf("Caddy apply failed: %s %s", dialog.failure, dialog.output)
	}
	waitForSite("Caddy", caddyDomain)
	if out := check(curlCommand("-H", "Host: "+caddyDomain, "http://127.0.0.1/headers")); !strings.HasPrefix(out, caddyDomain+"|") {
		t.Fatalf("Caddy did not preserve the Host header: %q", out)
	}
	linked := func(server, domain string, https bool) bool {
		return slices.ContainsFunc(a.dockerSitesFor(s, []int{published}), func(link dockerSiteLink) bool {
			return link.Server == server && slices.Contains(link.Domains, domain) && link.HTTPS == https
		})
	}
	p.until(t, "Caddy linked website", func() bool { return linked("caddy", caddyDomain, false) })
	composeClickButton(t, tt, locales.Close())
	check(monitor.SystemCommand("systemctl", "stop", "caddy"))
	check(monitor.SystemCommand("systemctl", "start", "nginx"))
	a.dockerSiteInventories(s, true)
	p.until(t, "refreshed web servers", func() bool { return !s.caddy.sites.reading && !s.server.sites.reading })
	cert := dockerSiteFixtureCertificate(t, nginxDomain)
	a.openDockerSiteWizard(s, dockerSiteTarget{Name: name, Container: name, Ports: []int{published}, Domain: nginxDomain, WebSocket: true, ClientMaxBody: "10M"})
	p.until(t, "DNS action", func() bool { return tt.HasText(locales.DockerSiteCheckDNS()) })
	w := a.dockerSite
	composeClickButton(t, tt, locales.DockerSiteCheckDNS())
	p.until(t, "DNS check on testbox", func() bool { return !w.dialog.busy && strings.Contains(w.dialog.output, nginxDomain) })
	composeClickButton(t, tt, locales.DockerSiteBack())
	w.server, w.source = "nginx", dockerSiteLocal
	p.until(t, "local certificate list", func() bool { return len(w.list) == 1 })
	tt.Frame()
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "certificate deployed", func() bool { return a.dockerSite == nil || w.dialog.failure != "" })
	if w.dialog.failure != "" {
		t.Fatal(w.dialog.failure)
	}
	composeClickButton(t, tt, locales.SiteCreate())
	composeClickButton(t, tt, locales.SvcConfirm())
	page := &s.server.sites
	p.until(t, "Nginx transaction result", func() bool { return page.dialog.done && !page.reading })
	if page.dialog.failure != "" {
		t.Fatalf("Nginx apply failed: %s %s", page.dialog.failure, page.dialog.output)
	}
	waitForSite("Nginx", nginxDomain)
	if out := check(curlCommand("-k", "--resolve", nginxDomain+":443:127.0.0.1", "https://"+nginxDomain+"/")); out != fixture {
		t.Fatalf("Nginx TLS proxy response: %q", out)
	}
	if !linked("nginx", nginxDomain, true) {
		t.Fatalf("missing Nginx linked website: %+v", a.dockerSitesFor(s, []int{published}))
	}
	if out := check(curlCommand("-H", "Host: "+nginxDomain, "-H", "Connection: upgrade", "-H", "Upgrade: websocket", "http://127.0.0.1/headers")); out != nginxDomain+"|websocket|upgrade" {
		t.Fatalf("Nginx did not forward the WebSocket upgrade headers: %q", out)
	}
	chain, key := certDeployPaths(nginxDomain)
	if mode := check(monitor.SystemCommand("stat", "-c", "%a", certDeployRoot, certDeployRoot+"/"+nginxDomain, key)); mode != "700\n700\n600" {
		t.Fatalf("unexpected certificate permissions: %q", mode)
	}
	first := check(monitor.SystemCommand("sha256sum", chain))
	composeClickButton(t, tt, locales.Close())
	cert = dockerSiteFixtureCertificate(t, nginxDomain)
	a.openCertDeploy(s, cert)
	tt.Frame()
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "renewed bundle deployed and reloaded", func() bool { return a.certDeploy.dialog.done || a.certDeploy.dialog.failure != "" })
	if dialog := a.certDeploy.dialog; dialog.failure != "" || !strings.Contains(dialog.output, "/backup-") {
		t.Fatalf("redeployment: %s %s", dialog.failure, dialog.output)
	}
	current := check(monitor.SystemCommand("sha256sum", chain))
	if current == first {
		t.Fatal("certificate never replaced")
	}
	failedScript, err := certDeployCommand(nginxDomain, monitor.SystemCommand("false"))
	if err != nil {
		t.Fatal(err)
	}
	cert = dockerSiteFixtureCertificate(t, nginxDomain)
	input, err := certDeployInput(certsStore(), cert.ID, []string{nginxDomain}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := certDeployRun(t.Context(), a.sitesRoot(s), failedScript, input, nil); err == nil || check(monitor.SystemCommand("sha256sum", chain)) != current {
		t.Fatal("failed deployment did not restore the prior certificate")
	}
}

func dockerSiteFixtureCertificate(t *testing.T, domain string) certs.Cert {
	t.Helper()
	now := time.Now()
	domains := []string{domain}
	bundle, err := certs.SelfSigned(domains, certs.KeyEC256, now, certs.SelfSignedValidity)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := certsStore().Save(certs.Cert{Domains: domains, Method: certs.MethodSelfSigned, KeyType: certs.KeyEC256}, bundle, now)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}
