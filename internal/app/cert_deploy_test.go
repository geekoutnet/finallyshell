package app

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/certs"
	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

func TestDockerSiteCertificateInputAndCommand(t *testing.T) {
	a, _ := testApp(t)
	defer a.CloseAll()
	const domain = "app.example.test"
	cert := dockerSiteFixtureCertificate(t, domain)
	if _, err := certDeployInput(certsStore(), cert.ID, []string{"different.example.test"}, time.Now()); err == nil {
		t.Fatal("certificate was selected for a name outside its SANs")
	}
	if _, err := certDeployCommand("../../etc", ""); err == nil {
		t.Fatal("unsafe path accepted")
	}
	input, err := certDeployInput(certsStore(), cert.ID, []string{domain}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(input)
	parts := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(parts) != 2 {
		t.Fatal("unexpected certificate input format")
	}
	for i, want := range []string{"-----BEGIN CERTIFICATE-----", "-----BEGIN PRIVATE KEY-----"} {
		decoded, err := base64.StdEncoding.DecodeString(parts[i])
		if err != nil || !strings.HasPrefix(string(decoded), want) {
			t.Fatalf("unexpected certificate input part %d", i)
		}
	}
	command, err := certDeployCommand(domain, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"domain='app.example.test'", "'flock' '-x'", "'mkdir' '-m' '0700'", "'chmod' '0600'", "trap cleanup EXIT", "backup-XXXXXXXX"} {
		if !strings.Contains(command, want) {
			t.Errorf("command missing %q", want)
		}
	}
	if strings.Contains(command, parts[1]) {
		t.Fatal("private key is in the command")
	}
}

func TestDockerSiteCertificateConfirmation(t *testing.T) {
	a, p, tt, s, _ := sitesTestApp(t)
	fixture := dockerSiteFixtureCertificate(t, "app.example.test")
	s.caddy.sites.loaded = true
	const keyMarker = "test secret must be discarded"
	var calls int
	s.overview.memory.privilege = nil
	s.overview.memory.privilegeRunner = func(_ context.Context, req monitor.PrivilegeRequest) (monitor.PrivilegeResult, error) {
		if req.Probe {
			return monitor.PrivilegeResult{Stdout: "root"}, nil
		}
		calls++
		if !strings.Contains(req.Action, "domain='app.example.test'") || req.Stdin == nil || !strings.Contains(req.Action, "'base64' '-d'") {
			t.Error("unexpected certificate deployment command")
		}
		req.ReportProgress(keyMarker)
		return monitor.PrivilegeResult{Started: true, Stderr: keyMarker}, errors.New(keyMarker)
	}
	a.openCertDeploy(s, fixture)
	tt.Frame()
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.Cancel())
	if calls != 0 {
		t.Fatal("cancel ran the deployment")
	}
	composeClickButton(t, tt, locales.DockerSitePreview())
	composeClickButton(t, tt, locales.SvcConfirm())
	p.until(t, "certificate error", func() bool { return a.certDeploy.dialog.failure != "" })
	dialog := a.certDeploy.dialog
	if calls != 1 || dialog.failure != locales.DockerSiteDeployFailed() || strings.Contains(dialog.output+dialog.failure, keyMarker) {
		t.Fatal("deployment error was missing or leaked raw runner output")
	}
	view := ui.NewTester(func(c *ui.Context) { useTheme(c); a.certDeployButton(c, nil, fixture) }, 600, 300)
	view.Frame()
	button, ok := view.AccessByRole(ui.RoleButton, locales.DockerSiteDeploy())
	if !ok || !button.Disabled || certDeployReason(nil, fixture) != locales.DockerSiteDeployUnavailable() {
		t.Fatal("deployment should explain why it requires a server")
	}
}

func TestDockerSiteCertificateWildcardCoverage(t *testing.T) {
	now := time.Now()
	cert := certs.Cert{Domains: []string{"*.example.test"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour)}
	if !certDeployCovers(cert, []string{"foo.example.test"}, now) || certDeployCovers(cert, []string{"deep.foo.example.test"}, now) || certDeployCovers(cert, []string{"example.test"}, now) {
		t.Fatal("wildcard coverage is not limited to one label")
	}
}

// Certificate deployment is not bound to a verified Nginx instance, so it
// never reloads the default service; it says when a site needs a reload.
func TestCertDeployDoesNotReloadNginx(t *testing.T) {
	const domain = "app.example.test"
	chain, _ := certDeployPaths(domain)
	page := &serverSitesPage{loaded: true}
	page.status = monitor.NginxStatus{Installed: true, State: "active", Systemd: true, Unit: true}
	page.inventory.Main = monitor.NginxMain
	page.inventory.Sites = []monitor.NginxSite{{Names: []string{domain}, Certificates: []string{chain}}}
	if reload := certDeployNginxReload(page, chain); reload != "" {
		t.Fatalf("deployment would reload Nginx: %q", reload)
	}
	if got := certDeployReloadNote(page, chain, ""); got != " "+locales.DockerSiteDeployNoReload() {
		t.Fatalf("note for a site using the bundle = %q", got)
	}
	if got := certDeployReloadNote(page, "/etc/ssl/other/fullchain.pem", ""); got != "" {
		t.Fatalf("note for an unused bundle = %q", got)
	}
}
