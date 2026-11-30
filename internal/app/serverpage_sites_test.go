package app

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

func TestSitesTableAndExpiry(t *testing.T) {
	now := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	cert := monitor.Certificate{File: "/etc/ssl/certs/front.pem", NotAfter: now.Add(5 * 24 * time.Hour)}
	page := &serverSitesPage{
		inventory: monitor.NginxInventory{NginxTree: monitor.NginxTree{Sites: []monitor.NginxSite{
			{File: monitor.NginxEnabled + "front", Line: 7, Names: []string{"front.example.org"}, Listen: []monitor.NginxListen{{Port: 443, TLS: true}}, Certificates: []string{cert.File}},
			{File: monitor.NginxConfD + "test.conf", Line: 1, Names: []string{"test.example.org"}, Listen: []monitor.NginxListen{{Port: 80}}},
		}}, Links: map[string]string{"front": "enabled"}},
		certificates: []monitor.Certificate{cert},
	}
	rows := page.siteRows(now)
	if len(rows) != 2 || rows[0].state != "enabled" || rows[0].file != monitor.NginxAvailable+"front" || rows[0].expiry != 5 || rows[1].state != "included" {
		t.Fatalf("unexpected rows: %+v", rows)
	}
	for _, entry := range []struct{ days, level int }{{-1, 2}, {6, 2}, {7, 1}, {29, 1}, {30, 0}} {
		if got := siteExpiryLevel(entry.days); got != entry.level {
			t.Errorf("%d days: %d", entry.days, got)
		}
	}
}

const siteExampleFile = "/etc/nginx/sites-available/front.conf"
const siteExampleOriginal = "server {\n    listen 80;\n    server_name front.example.org;\n    root /srv/front;\n}\n"

// siteExampleMain is the nginx.conf of siteExampleDump.
const siteExampleMain = "events {}\nhttp {\n    error_log /var/log/nginx/error.log;\n    access_log /var/log/nginx/access.log;\n    include /etc/nginx/sites-enabled/*;\n    include /etc/nginx/conf.d/*.conf;\n}\n"

const siteExampleDump = `# configuration file /etc/nginx/nginx.conf:
events {}
http {
    error_log /var/log/nginx/error.log;
    access_log /var/log/nginx/access.log;
    include /etc/nginx/sites-enabled/*;
    include /etc/nginx/conf.d/*.conf;
}
# configuration file /etc/nginx/sites-enabled/front.conf:
` + siteExampleOriginal + `
# configuration file /etc/nginx/conf.d/api.conf:
server {
    listen [::]:443 ssl http2;
    server_name api.example.org;
    ssl_certificate /etc/letsencrypt/live/api/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/api/privkey.pem;
    location / { proxy_pass http://127.0.0.1:8080; }
}
server { listen 80; server_name docs.example.org; root /srv/docs; }
`

type sitesFixture struct {
	calls    chan systemFakeCall
	refresh  atomic.Int32
	probes   atomic.Int32
	failTest atomic.Bool
	failUndo atomic.Bool // the automatic restore after a refused change fails
	enabled  atomic.Bool
	cert     monitor.Certificate
}

func (fake *sitesFixture) read(_ context.Context, script string, _ io.Reader, _ func(string)) (string, string, error) {
	switch {
	case script == monitor.NginxStatusCommand:
		return "nginx\tnginx version: nginx/1.26.2\nsystemd\nLoadState=loaded\nActiveState=active\nMainPID=421\ncertbot\nacme\nopenssl\n", "", nil
	case script == monitor.NginxProcessesCommand:
		return "", "", nil
	case strings.Contains(script, "/proc/$pid/cmdline"):
		return "421\n", "", nil
	case script == monitor.CertificateRemoteCommand("api.example.org"):
		return "subject=CN = api.example.org\nissuer=CN = Test CA\nnotBefore=Nov  1 00:00:00 2026 GMT\nnotAfter=Dec 31 00:00:00 2026 GMT\n", "", nil
	default:
		return "", "unexpected command", errors.New("unexpected unprivileged execution")
	}
}

func (fake *sitesFixture) privilege(_ context.Context, request monitor.PrivilegeRequest) (monitor.PrivilegeResult, error) {
	if request.Probe {
		fake.probes.Add(1)
		return monitor.PrivilegeResult{Stdout: "root"}, nil
	}
	script, hasPath := strings.CutPrefix(request.Action, monitor.NginxToolPath)
	if !hasPath {
		return monitor.PrivilegeResult{Started: true}, errors.New("missing safe tool path")
	}
	result := monitor.PrivilegeResult{Started: true}
	switch {
	case strings.HasSuffix(script, monitor.NginxDumpCommand):
		fake.refresh.Add(1)
		result.Stdout = siteExampleDump
	case strings.Contains(script, "for file in '/etc/nginx/sites-available/'*"):
		result.Stdout = "debian\nenabled\tfront.conf\ndisabled\tpreview.conf\nconfd\n"
		if fake.enabled.Load() {
			result.Stdout = strings.Replace(result.Stdout, "disabled\tpreview.conf", "enabled\tpreview.conf", 1)
		}
	case strings.Contains(script, "'printf' '# configuration file %s:"):
		result.Stdout = "# configuration file /etc/nginx/sites-available/preview.conf:\nserver { listen 8081; server_name preview.example.org; root /srv/preview; }\n"
	case script == monitor.CertificateDiscoveryCommand:
		result.Stdout = fake.cert.File + "\n"
	case script == monitor.CertbotListCommand:
		result.Stdout = "Certificate Name: api.example.org\n  Key Type: ECDSA\n  Domains: api.example.org\n  Expiry Date: 2026-12-12 00:00:00+00:00 (VALID: 17 days)\n  Certificate Path: " + fake.cert.File + "\n"
	case script == monitor.CertbotPluginsCommand:
		result.Stdout = "* nginx\n"
	case script == monitor.CertbotScheduleCommand:
		result.Stdout = "certbot.timer: active\nacme.sh\n"
	case strings.Contains(script, "BEGIN CERTIFICATE-----"):
		result.Stdout = "== " + fake.cert.File + "\n"
	case strings.Contains(script, "'head' '-c' '262145' '"+siteExampleFile+"'"):
		result.Stdout = siteExampleOriginal
	case strings.Contains(script, "'head' '-c' '262145' '"+monitor.NginxMain+"'"):
		result.Stdout = siteExampleMain
	default:
		var input []byte
		if request.Stdin != nil {
			input, _ = io.ReadAll(request.Stdin)
		}
		fake.calls <- systemFakeCall{script, string(input)}
		if strings.Contains(script, "Backup changed; refusing restore") && fake.failUndo.Load() {
			result.Stderr = "Backup changed; refusing restore\n"
			return result, systemFakeExit(1)
		} else if strings.Contains(script, "finallyshell-written") {
			result.Stdout = "finallyshell-written\n"
		} else if strings.Contains(script, "'set' '--' 'preview.conf'") && strings.Contains(script, "; 'add_link';") {
			fake.enabled.Store(true)
		} else if strings.Contains(script, "'set' '--' 'front.conf'") && strings.Contains(script, "; 'remove_link';") {
			result.Stdout = "disabled front.conf\n"
		} else if strings.Contains(script, "'nginx' '-t'") && fake.failTest.Load() {
			result.Stderr = "nginx: [emerg] invalid listen port in " + siteExampleFile + ":2\nnginx: configuration file /etc/nginx/nginx.conf test failed\n"
			return result, systemFakeExit(1)
		} else if strings.Contains(script, "'certbot'") {
			request.ReportProgress("Certbot: simulated operation complete\n")
		}
	}
	return result, nil
}

func sitesSetup(t *testing.T) (*App, *fakePlatform, *Session, *sitesFixture) {
	t.Helper()
	a, platform := testApp(t)
	s := demoSession(a, "web-example", "192.0.2.50")
	s.Host.User = "operator"
	fake := &sitesFixture{calls: make(chan systemFakeCall, 40), cert: monitor.Certificate{
		File: "/etc/letsencrypt/live/api/fullchain.pem", Subject: "CN=api.example.org", Issuer: "CN=Example CA", SANs: []string{"api.example.org"}, KeyType: "ECDSA",
		NotBefore: time.Now().Add(-20 * 24 * time.Hour), NotAfter: time.Now().Add(5*24*time.Hour + time.Hour),
	}}
	s.server.sites.read = fake.read
	s.server.sites.localTLS = func(_ context.Context, _ string) (monitor.Certificate, error) { return fake.cert, nil }
	s.overview.memory.privilegeRunner = fake.privilege
	a.active = 0
	a.openPanelTab(s, tabSystem)
	a.openServerPage(s, serverSecSites)
	return a, platform, s, fake
}

func sitesTestApp(t *testing.T) (*App, *fakePlatform, *ui.Tester, *Session, *sitesFixture) {
	t.Helper()
	a, platform, s, fake := sitesSetup(t)
	tester := ui.NewTester(a.View, 1280, 820)
	platform.tt = tester
	tester.Frame()
	platform.until(t, "websites loaded", func() bool { return s.server.sites.loaded && !s.server.sites.reading })
	tester.Frame()
	return a, platform, tester, s, fake
}

const siteProcessRow = "nginx-master\t421\t23\t/usr/sbin/nginx\tmnt:[1]\n"
const otherSiteProcessRow = "nginx-master\t808\t24\t/www/server/nginx/sbin/nginx\tmnt:[2]\n"

func (fake *sitesFixture) readWithProcessScan(scan func(context.Context) (string, string, error)) systemRunner {
	return func(ctx context.Context, script string, input io.Reader, progress func(string)) (string, string, error) {
		if script == monitor.NginxProcessesCommand {
			return scan(ctx)
		}
		return fake.read(ctx, script, input, progress)
	}
}

func TestSitesNginxProcessScanDoesNotBlockLegacyRefresh(t *testing.T) {
	a, platform, s, fake := sitesSetup(t)
	started, release := make(chan time.Time, 1), make(chan struct{}, 1)
	defer close(release)
	s.server.sites.read = fake.readWithProcessScan(func(ctx context.Context) (string, string, error) {
		deadline, _ := ctx.Deadline()
		started <- deadline
		<-release
		return "", "", context.DeadlineExceeded
	})
	a.refreshServerSites(s)
	page := &s.server.sites
	platform.until(t, "legacy websites loaded", func() bool { return page.loaded })
	select {
	case deadline := <-started:
		if deadline.IsZero() || time.Until(deadline) > 10*time.Second {
			t.Fatal("process scan did not have its own short deadline")
		}
	case <-time.After(time.Second):
		t.Fatal("site refresh did not start the ordinary SSH process scan")
	}
	release <- struct{}{}
	platform.until(t, "process scan timeout", func() bool { return page.processScan.Incomplete })
	if page.status.PID != 421 || page.inventory.Main != monitor.NginxMain || page.readErr != "" || page.certError != "" {
		t.Fatal("process scan affected the legacy refresh")
	}
	sitesNoCall(t, fake)
}

func TestSitesNginxProcessScanSelection(t *testing.T) {
	first := monitor.NginxProcess{PID: 421, StartTicks: 23, Executable: "/usr/sbin/nginx", MountNamespace: "mnt:[1]"}
	other := monitor.NginxProcess{PID: 808, StartTicks: 24, Executable: "/www/server/nginx/sbin/nginx", MountNamespace: "mnt:[2]"}
	for _, tt := range []struct {
		name, stdout, stderr string
		err                  error
		selected, want       monitor.NginxProcess
		processes            []monitor.NginxProcess
		incomplete           bool
	}{
		{name: "two candidates", stdout: otherSiteProcessRow + siteProcessRow, processes: []monitor.NginxProcess{first, other}},
		{name: "one candidate", stdout: siteProcessRow, processes: []monitor.NginxProcess{first}},
		{name: "matching choice", stdout: siteProcessRow + otherSiteProcessRow, selected: other, want: other, processes: []monitor.NginxProcess{first, other}},
		{name: "same PID new start", stdout: strings.Replace(siteProcessRow, "\t23\t", "\t25\t", 1), selected: first,
			processes: []monitor.NginxProcess{{PID: 421, StartTicks: 25, Executable: first.Executable, MountNamespace: first.MountNamespace}}},
		{name: "same PID new executable", stdout: strings.Replace(siteProcessRow, "/usr/sbin/nginx", "/opt/nginx", 1), selected: first,
			processes: []monitor.NginxProcess{{PID: 421, StartTicks: first.StartTicks, Executable: "/opt/nginx", MountNamespace: first.MountNamespace}}},
		{name: "same PID new mount namespace", stdout: strings.Replace(siteProcessRow, "mnt:[1]", "mnt:[3]", 1), selected: first,
			processes: []monitor.NginxProcess{{PID: 421, StartTicks: first.StartTicks, Executable: first.Executable, MountNamespace: "mnt:[3]"}}},
		{name: "duplicate excludes choice", stdout: siteProcessRow + "nginx-master\t421\n" + otherSiteProcessRow, selected: first,
			processes: []monitor.NginxProcess{other}, incomplete: true},
		{name: "execution error with candidate", stdout: siteProcessRow, err: errors.New("synthetic execution error"), selected: first, want: first,
			processes: []monitor.NginxProcess{first}, incomplete: true},
		{name: "execution error without candidate", err: errors.New("synthetic execution error"), selected: first, incomplete: true},
		{name: "diagnostic with candidate", stdout: siteProcessRow, stderr: "synthetic diagnostic", processes: []monitor.NginxProcess{first}, incomplete: true},
		{name: "normal empty", selected: first},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, platform, s, fake := sitesSetup(t)
			page := &s.server.sites
			page.processScan = monitor.NginxProcessScan{Processes: []monitor.NginxProcess{{PID: 1000}}}
			page.selectedProcess = tt.selected
			page.read = fake.readWithProcessScan(func(context.Context) (string, string, error) { return tt.stdout, tt.stderr, tt.err })
			a.refreshServerSites(s)
			platform.until(t, "site process scan and legacy refresh", func() bool {
				return page.loaded && !slices.Contains(page.processScan.Processes, monitor.NginxProcess{PID: 1000})
			})
			if got := page.processScan; !slices.Equal(got.Processes, tt.processes) || got.Incomplete != tt.incomplete {
				t.Fatalf("process scan = %+v, want %v, incomplete %v", got, tt.processes, tt.incomplete)
			}
			if page.selectedProcess != tt.want {
				t.Fatalf("selected = %+v, want %+v", page.selectedProcess, tt.want)
			}
			if page.readErr != "" || page.certError != "" {
				t.Fatal("candidate diagnostics leaked into the legacy refresh")
			}
			sitesNoCall(t, fake)
		})
	}
}

func TestSitesNginxProcessScanDiscardsStaleResults(t *testing.T) {
	for _, cause := range []string{"page client changed", "session client changed", "session canceled"} {
		t.Run(cause, func(t *testing.T) {
			a, platform, s, fake := sitesSetup(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s.ctx = ctx
			page := &s.server.sites
			release := make(chan struct{}, 1)
			defer close(release)
			page.read = fake.readWithProcessScan(func(context.Context) (string, string, error) {
				<-release
				return siteProcessRow, "", nil
			})
			a.refreshServerSites(s)
			platform.until(t, "legacy websites loaded", func() bool { return page.loaded })
			switch cause {
			case "page client changed":
				page.client = &ssh.Client{}
			case "session client changed":
				s.client = &ssh.Client{}
			case "session canceled":
				cancel()
			}
			before := page.processScan
			release <- struct{}{}
			select {
			case apply := <-platform.posts:
				apply()
			case <-time.After(time.Second):
				t.Fatal("process scan did not post its result")
			}
			if !slices.Equal(page.processScan.Processes, before.Processes) || page.processScan.Incomplete != before.Incomplete {
				t.Fatal("obsolete results replaced the current process scan")
			}
		})
	}
}

func TestSitesNginxProcessScanOnlyOneInFlightPerClient(t *testing.T) {
	a, platform, s, fake := sitesSetup(t)
	page := &s.server.sites
	first, second := make(chan struct{}, 1), make(chan struct{}, 1)
	defer close(first)
	defer close(second)
	scans := make(chan struct{}, 4)
	page.read = fake.readWithProcessScan(func(context.Context) (string, string, error) {
		scans <- struct{}{}
		<-first
		return siteProcessRow, "", nil
	})
	a.refreshServerSites(s)
	platform.until(t, "first legacy refresh", func() bool { return !page.reading && fake.refresh.Load() == 1 })
	select {
	case <-scans:
	case <-time.After(time.Second):
		t.Fatal("first process scan did not start")
	}
	a.refreshServerSites(s)
	platform.until(t, "second legacy refresh", func() bool { return !page.reading && fake.refresh.Load() == 2 })
	select {
	case <-scans:
		t.Fatal("another scan started on the same client before the first returned")
	case <-time.After(150 * time.Millisecond):
	}

	// A new client gets its own scan even while the old client's command is blocked.
	priv := a.sessionPrivilege(s)
	s.client = &ssh.Client{}
	priv.client, page.client = s.client, s.client
	page.read = fake.readWithProcessScan(func(context.Context) (string, string, error) {
		scans <- struct{}{}
		<-second
		return otherSiteProcessRow, "", nil
	})
	a.refreshServerSites(s)
	platform.until(t, "first legacy refresh for new client", func() bool { return !page.reading && fake.refresh.Load() == 3 })
	select {
	case <-scans:
	case <-time.After(time.Second):
		t.Fatal("old client blocked the new client's scan")
	}
	first <- struct{}{}
	select {
	case apply := <-platform.posts:
		apply()
	case <-time.After(time.Second):
		t.Fatal("first scan did not post its result")
	}
	a.refreshServerSites(s)
	platform.until(t, "second legacy refresh for new client", func() bool { return !page.reading && fake.refresh.Load() == 4 })
	select {
	case <-scans:
		t.Fatal("old client result cleared the new client's scan lock")
	case <-time.After(150 * time.Millisecond):
	}
	second <- struct{}{}
	platform.until(t, "new client's queued scan starts", func() bool { return len(scans) != 0 })
	<-scans
	if len(page.processScan.Processes) != 0 {
		t.Fatal("a replaced scan published before the queued scan returned")
	}
	second <- struct{}{}
	platform.until(t, "new client's result", func() bool {
		return len(page.processScan.Processes) == 1 && page.processScan.Processes[0].PID == 808
	})
}

func TestSitesNginxProcessScanDiscardsResultAfterNavigation(t *testing.T) {
	for _, destination := range []string{"logs", "services", "other session", "bottom tab", "leave and return", "desktop leave and return"} {
		t.Run(destination, func(t *testing.T) {
			a, platform, s, fake := sitesSetup(t)
			other := demoSession(a, "second-web", "192.0.2.51")
			page := &s.server.sites
			before := monitor.ParseNginxProcessScan(otherSiteProcessRow, "")
			page.processScan, page.selectedProcess = before, before.Processes[0]
			release := make(chan struct{}, 1)
			defer close(release)
			page.read = fake.readWithProcessScan(func(context.Context) (string, string, error) {
				<-release
				return siteProcessRow, "", nil
			})
			tester := ui.NewTester(a.View, 1280, 820)
			platform.tt = tester
			var desktop *desktopWindow
			if destination == "desktop leave and return" {
				a.openDesktop(s)
				desktop = a.desktopOpen(s, "srv-sites", nil)
			}
			tester.Frame()
			platform.until(t, "legacy websites loaded", func() bool { return page.loaded })
			switch destination {
			case "logs", "leave and return":
				a.openServerPage(s, serverSecLogs)
			case "services":
				a.openServerPage(s, serverSecServices)
			case "other session":
				a.openPanelTab(other, tabSystem)
			case "bottom tab":
				a.openBottomTab(tabFiles)
			case "desktop leave and return":
				a.desktopOpen(s, "srv-logs", nil)
			}
			tester.Frame()
			if destination == "leave and return" {
				a.openServerPage(s, serverSecSites)
				tester.Frame()
			} else if desktop != nil {
				a.desktopFocus(desktop)
				tester.Frame()
			}
			release <- struct{}{}
			select {
			case apply := <-platform.posts:
				apply()
			case <-time.After(time.Second):
				t.Fatal("process scan did not post its result")
			}
			if !slices.Equal(page.processScan.Processes, before.Processes) || page.selectedProcess != before.Processes[0] {
				t.Fatal("obsolete scan modified candidates or selection after navigation")
			}
			if destination == "leave and return" || desktop != nil {
				page.read = fake.readWithProcessScan(func(context.Context) (string, string, error) { return siteProcessRow, "", nil })
				a.refreshServerSites(s)
				platform.until(t, "explicit scan after return", func() bool {
					return !page.reading && len(page.processScan.Processes) == 1 && page.processScan.Processes[0].PID == 421
				})
			}
		})
	}
}

func TestSitesNginxProcessScanCoalescesExplicitRefresh(t *testing.T) {
	for _, transition := range []string{"same page", "leave and return", "leave after refresh", "lose exec permission"} {
		t.Run(transition, func(t *testing.T) {
			a, platform, s, fake := sitesSetup(t)
			page := &s.server.sites
			before := monitor.ParseNginxProcessScan(otherSiteProcessRow, "")
			page.processScan, page.selectedProcess = before, before.Processes[0]
			first, next := make(chan struct{}, 1), make(chan struct{}, 1)
			defer close(first)
			defer close(next)
			calls := make(chan string, 3)
			page.read = fake.readWithProcessScan(func(context.Context) (string, string, error) {
				<-first
				return siteProcessRow, "", nil
			})
			tester := ui.NewTester(a.View, 1280, 820)
			platform.tt = tester
			tester.Frame()
			platform.until(t, "initial legacy refresh", func() bool { return page.loaded })
			if transition == "leave and return" {
				a.openServerPage(s, serverSecLogs)
				tester.Frame()
				a.openServerPage(s, serverSecSites)
				tester.Frame()
			}
			if transition == "same page" {
				page.read = fake.readWithProcessScan(func(context.Context) (string, string, error) {
					calls <- "superseded"
					return "", "", nil
				})
				a.refreshServerSection(s)
			}
			page.read = fake.readWithProcessScan(func(context.Context) (string, string, error) {
				calls <- "latest"
				<-next
				return strings.Replace(siteProcessRow, "\t421\t", "\t616\t", 1), "", nil
			})
			a.refreshServerSection(s)
			platform.until(t, "explicit legacy refresh", func() bool { return !page.reading && fake.refresh.Load() == 2 })
			switch transition {
			case "leave after refresh":
				a.openServerPage(s, serverSecServices)
				tester.Frame()
				a.openServerPage(s, serverSecSites)
				tester.Frame()
			case "lose exec permission":
				s.Host.NoMonitor = true
			}
			first <- struct{}{}
			select {
			case apply := <-platform.posts:
				apply()
			case <-time.After(time.Second):
				t.Fatal("old process scan did not post its result")
			}
			if !slices.Equal(page.processScan.Processes, before.Processes) || page.selectedProcess != before.Processes[0] {
				t.Fatal("old process scan published after a newer refresh request")
			}
			if transition == "leave after refresh" || transition == "lose exec permission" {
				select {
				case <-calls:
					t.Fatal("invalid pending request started a process scan")
				case <-time.After(150 * time.Millisecond):
				}
				return
			}
			select {
			case name := <-calls:
				if name != "latest" {
					t.Fatalf("unexpected scan %q, want latest one", name)
				}
			case <-time.After(time.Second):
				t.Fatal("the one queued process scan did not start")
			}
			next <- struct{}{}
			platform.until(t, "latest process scan published", func() bool {
				return len(page.processScan.Processes) == 1 && page.processScan.Processes[0].PID == 616
			})
			select {
			case <-calls:
				t.Fatal("coalesced requests started more than one follow-up scan")
			default:
			}
		})
	}
}

func TestSitesNginxProcessScanSkipsStatusPollRefresh(t *testing.T) {
	a, platform, s, fake := sitesSetup(t)
	page := &s.server.sites
	var changed atomic.Bool
	inventoryStarted, releaseInventory := make(chan struct{}, 2), make(chan struct{}, 1)
	defer close(releaseInventory)
	s.overview.memory.privilegeRunner = func(ctx context.Context, request monitor.PrivilegeRequest) (monitor.PrivilegeResult, error) {
		if changed.Load() && strings.HasSuffix(request.Action, monitor.NginxDumpCommand) {
			inventoryStarted <- struct{}{}
			<-releaseInventory
		}
		return fake.privilege(ctx, request)
	}
	// A non-nil identity enables the real poll path; all commands still use the fixture.
	priv := a.sessionPrivilege(s)
	s.client = &ssh.Client{}
	priv.client, page.client = s.client, s.client
	var statusReads atomic.Int32
	scans := make(chan struct{}, 4)
	page.read = func(ctx context.Context, script string, input io.Reader, progress func(string)) (string, string, error) {
		if script == monitor.NginxProcessesCommand {
			scans <- struct{}{}
			return siteProcessRow, "", nil
		}
		out, stderr, err := fake.read(ctx, script, input, progress)
		if script == monitor.NginxStatusCommand {
			statusReads.Add(1)
			if changed.Load() {
				out = strings.Replace(out, "certbot\n", "", 1)
			}
		}
		return out, stderr, err
	}
	tester := ui.NewTester(func(c *ui.Context) { a.serverSitesSection(c, s) }, 1280, 820)
	platform.tt = tester
	t.Cleanup(func() { a.stopPoll(&page.statusPoll) })
	tester.Frame()
	platform.until(t, "initial sites and status poll", func() bool {
		return page.loaded && len(page.processScan.Processes) == 1 && statusReads.Load() >= 2
	})
	<-scans
	changed.Store(true)
	page.statusPoll.pollNow()
	platform.until(t, "legacy refresh from the poll starts", func() bool { return page.reading })
	select {
	case <-inventoryStarted:
	case <-time.After(time.Second):
		t.Fatal("the status poll did not start the legacy inventory refresh")
	}
	select {
	case <-scans:
		t.Fatal("status poll's legacy refresh started a process scan")
	case <-time.After(150 * time.Millisecond):
	}
	a.refreshServerSection(s)
	select {
	case <-scans:
	case <-time.After(time.Second):
		t.Fatal("the active legacy refresh blocked an explicit process scan")
	}
	if !page.reading {
		t.Fatal("the legacy inventory refresh did not stay in flight")
	}
	releaseInventory <- struct{}{}
	platform.until(t, "legacy refresh from the poll ends", func() bool {
		return !page.reading && !page.status.Certbot && fake.refresh.Load() == 2
	})
	select {
	case <-scans:
		t.Fatal("a single explicit refresh started multiple process scans")
	case <-inventoryStarted:
		t.Fatal("explicit refresh duplicated the in-flight legacy refresh")
	case <-time.After(150 * time.Millisecond):
	}
}

func TestSitesNginxProcessScanStartsOnFirstVisibleFrameAfterReconnect(t *testing.T) {
	for _, inventoryPending := range []bool{false, true} {
		name := "inventory loaded"
		if inventoryPending {
			name = "inventory still loading"
		}
		t.Run(name, func(t *testing.T) {
			a, platform, s, fake := sitesSetup(t)
			page := &s.server.sites
			var reconnected atomic.Bool
			reads := make(chan struct{}, 4)
			inventoryStarted, release := make(chan struct{}, 1), make(chan struct{}, 1)
			defer close(release)
			s.overview.memory.privilegeRunner = func(ctx context.Context, request monitor.PrivilegeRequest) (monitor.PrivilegeResult, error) {
				if inventoryPending && reconnected.Load() && strings.HasSuffix(request.Action, monitor.NginxDumpCommand) {
					inventoryStarted <- struct{}{}
					<-release
				}
				return fake.privilege(ctx, request)
			}
			page.read = fake.readWithProcessScan(func(context.Context) (string, string, error) {
				reads <- struct{}{}
				if reconnected.Load() {
					return otherSiteProcessRow, "", nil
				}
				return siteProcessRow, "", nil
			})
			a.openDesktop(s)
			window := a.desktopOpen(s, "srv-sites", nil)
			tester := ui.NewTester(a.View, 1280, 820)
			platform.tt = tester
			t.Cleanup(func() { a.stopPoll(&page.statusPoll) })
			tester.Frame()
			platform.until(t, "first connection's sites and candidates", func() bool { return page.loaded && len(page.processScan.Processes) == 1 })
			<-reads
			a.desktopOpen(s, appAppCenter, nil)
			s.status = statusConnecting
			tester.Frame()

			// Replace the connection identity without opening any SSH channel.
			priv := s.overview.memory.privilege
			s.client = &ssh.Client{}
			priv.client, s.overview.client = s.client, s.client
			reconnected.Store(true)
			s.status = statusConnected
			tester.Frame()
			if window.minimized || page.client != s.client || a.desktopToolsViewing(s, "srv-sites") {
				t.Fatal("the reconnected sites window did not render in the background")
			}
			if inventoryPending {
				select {
				case <-inventoryStarted:
				case <-time.After(time.Second):
					t.Fatal("the background legacy refresh did not begin")
				}
			} else {
				platform.until(t, "background legacy refresh", func() bool { return page.loaded })
			}
			select {
			case <-reads:
				t.Fatal("candidate scan started on an unfocused window")
			case <-time.After(100 * time.Millisecond):
			}
			a.desktopFocus(window)
			tester.Frame()
			select {
			case <-reads:
			case <-time.After(time.Second):
				t.Fatal("first foreground frame did not start a scan for the new connection")
			}
			platform.until(t, "new connection's candidates", func() bool {
				return len(page.processScan.Processes) == 1 && page.processScan.Processes[0].PID == 808
			})
			if inventoryPending {
				if !page.reading {
					t.Fatal("candidate scan waited for the legacy refresh")
				}
				release <- struct{}{}
				platform.until(t, "legacy refresh complete", func() bool { return page.loaded })
			}
			tester.Frame()
			select {
			case <-reads:
				t.Fatal("another foreground frame started a second first scan")
			case <-time.After(100 * time.Millisecond):
			}
		})
	}
}

func TestSitesNginxProcessScanWaitsForReadyReader(t *testing.T) {
	a, platform, s, fake := sitesSetup(t)
	page := &s.server.sites
	page.read = nil
	a.openDesktop(s)
	a.desktopOpen(s, "srv-sites", nil)
	tester := ui.NewTester(a.View, 1280, 820)
	platform.tt = tester
	tester.Frame()
	if page.reading || page.processRead != nil {
		t.Fatal("sites attempted a read before a connection was ready")
	}
	page.read = fake.readWithProcessScan(func(context.Context) (string, string, error) { return siteProcessRow, "", nil })
	tester.Frame()
	platform.until(t, "sites and candidates after the reader becomes available", func() bool {
		return page.loaded && len(page.processScan.Processes) == 1
	})
}

func sitesChoose(t *testing.T, tester *ui.Tester, name string) {
	t.Helper()
	if err := tester.ChooseMenuItem(name); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
}

func sitesNoCall(t *testing.T, fake *sitesFixture) {
	t.Helper()
	select {
	case call := <-fake.calls:
		t.Fatalf("unconfirmed execution: %s", call.command)
	default:
	}
}

func TestSitesListFilterSortAndToggle(t *testing.T) {
	_, platform, tester, s, fake := sitesTestApp(t)
	page := &s.server.sites
	wantTexts(t, tester, "sites", "front.example.org", "api.example.org", "preview.example.org", "PID 421")
	page.sites.query = "PREVIEW"
	page.sites.sort = ui.SortOrder{Column: "port", Descending: true}
	tester.Frame()
	if !tester.HasText("preview.example.org") || tester.HasText("front.example.org") || page.sites.list.Label(0) != "preview.example.org" {
		t.Fatalf("filter did not work: %q", tester.Texts())
	}
	tester.RightClickAt(rowCenter(t, tester, "preview.example.org"))
	tester.Frame()
	systemWantMenuDisabled(t, tester, locales.SiteDisable())
	sitesChoose(t, tester, locales.SiteEnable())
	systemClick(t, tester, locales.Cancel())
	sitesNoCall(t, fake)
	systemClick(t, tester, locales.SiteActions())
	sitesChoose(t, tester, locales.SiteEnable())
	systemClick(t, tester, locales.SvcConfirm())
	call := systemNext(t, platform, fake.calls)
	expected, err := page.inventory.ToggleCommand([]string{"preview.conf"}, true, true, true)
	if err != nil || call.command != expected || call.input != "" {
		t.Fatalf("unexpected toggle: %+v; %v", call, err)
	}
	platform.until(t, "sites reread", func() bool { return !page.reading && fake.refresh.Load() > 1 })
	if fake.probes.Load() != 1 || page.inventory.Links["preview.conf"] != "enabled" {
		t.Fatal("action did not use cached root authentication or refresh")
	}
	page.sites.query = ""
	tester.Frame()
	if page.sites.list.Label(0) != "api.example.org" {
		t.Fatalf("unexpected descending port order: %s", page.sites.list.Label(0))
	}
}

func sitesEditFailure(t *testing.T, a *App, platform *fakePlatform, tester *ui.Tester, s *Session, fake *sitesFixture) {
	t.Helper()
	page := &s.server.sites
	a.siteEditor(s, siteExampleFile, true)
	platform.until(t, "site editor", func() bool { return page.dialog != nil && page.dialog.body != nil && !page.dialog.busy })
	tester.Frame()
	clickNamed(t, tester, locales.SiteConfig())
	tester.Key(ui.Cmd, ui.KeyA)
	bad := strings.Replace(siteExampleOriginal, "listen 80", "listen invalid", 1)
	tester.Type(bad)
	tester.Frame()
	systemClick(t, tester, locales.Save())
	systemClick(t, tester, locales.Cancel())
	sitesNoCall(t, fake)
	systemClick(t, tester, locales.Save())
	fake.failTest.Store(true)
	systemClick(t, tester, locales.SvcConfirm())
	write, test := systemNext(t, platform, fake.calls), systemNext(t, platform, fake.calls)
	expected, _ := monitor.NginxActionCommand("reload", true, monitor.NginxMain)
	if write.input != bad || test.command != expected || !strings.Contains(write.command, "'ln' '-T'") || strings.Contains(write.command, bad) {
		t.Fatalf("wrong write or validation: input %q, test %q", write.input, test.command)
	}
	// The refused change is undone at once from its backup.
	if undo := systemNext(t, platform, fake.calls); !strings.Contains(undo.command, "Backup changed; refusing restore") {
		t.Fatalf("no automatic restore after the failed test: %q", undo.command)
	}
	if fake.failUndo.Load() {
		platform.until(t, "failed configuration test", func() bool { return page.recovery != nil && !page.dialog.busy })
		tester.Frame()
		if !strings.Contains(page.dialog.failure, "invalid listen port") || !strings.Contains(page.dialog.output, page.recovery.Backup) {
			t.Fatal("failed test output or backup path missing")
		}
		return
	}
	platform.until(t, "refused change undone", func() bool {
		return !page.dialog.busy && page.recovery == nil && strings.Contains(page.dialog.output, locales.SiteAutoRestored())
	})
	tester.Frame()
	if !strings.Contains(page.dialog.failure, "invalid listen port") || page.dialog.body == nil || page.dialog.done {
		t.Fatalf("after the automatic restore: failure %q, editor %v, done %v", page.dialog.failure, page.dialog.body != nil, page.dialog.done)
	}
	if field, ok := tester.AccessByRole(ui.RoleTextField, locales.SiteConfig()); !ok || !strings.Contains(field.Value, "listen invalid") {
		t.Fatalf("the editor lost the user's edits: %+v", field)
	}
}

// A change nginx refuses is put back at once, so that the next start of
// nginx does not fail, and the editor shows the user's text again.
func TestSitesEditorUndoesRefusedChange(t *testing.T) {
	a, platform, tester, s, fake := sitesTestApp(t)
	sitesEditFailure(t, a, platform, tester, s, fake)
	saveShot(t, tester, "sites-editor-undone.png")
}

func TestSitesEditorRestoreAndServiceConfirmation(t *testing.T) {
	a, platform, tester, s, fake := sitesTestApp(t)
	page := &s.server.sites
	fake.failUndo.Store(true) // the manual restore is the way left
	sitesEditFailure(t, a, platform, tester, s, fake)
	fake.failTest.Store(false)
	fake.failUndo.Store(false)
	systemClick(t, tester, locales.SiteRestore())
	systemClick(t, tester, locales.Cancel())
	sitesNoCall(t, fake)
	systemClick(t, tester, locales.SiteRestore())
	backup := page.recovery.Backup
	systemClick(t, tester, locales.SvcConfirm())
	restore, test := systemNext(t, platform, fake.calls), systemNext(t, platform, fake.calls)
	if !strings.Contains(restore.command, "'cat' '"+backup+"'") || test.command != "'nginx' '-t'" {
		t.Fatalf("unexpected restore: %q / %q", restore.command, test.command)
	}
	platform.until(t, "restored configuration", func() bool { return page.recovery == nil && !page.reading })
	tester.Frame()
	systemClick(t, tester, locales.Close())
	for _, item := range []struct{ action, label string }{{"reload", locales.SiteReload()}, {"restart", locales.SiteRestart()}} {
		systemClick(t, tester, "Nginx")
		sitesChoose(t, tester, item.label)
		systemClick(t, tester, locales.Cancel())
		sitesNoCall(t, fake)
		systemClick(t, tester, "Nginx")
		sitesChoose(t, tester, item.label)
		systemClick(t, tester, locales.SvcConfirm())
		want, _ := monitor.NginxActionCommand(item.action, true, monitor.NginxMain)
		if call := systemNext(t, platform, fake.calls); call.command != want {
			t.Fatalf("%s: %q", item.action, call.command)
		}
		platform.until(t, "action completion and refresh", func() bool { return page.dialog.done && !page.reading })
		tester.Frame()
		systemClick(t, tester, locales.Close())
	}
}

func TestSitesCreateDisableAndIssue(t *testing.T) {
	_, platform, tester, s, fake := sitesTestApp(t)
	page := &s.server.sites
	done := func() {
		t.Helper()
		platform.until(t, "mutation complete and list refreshed", func() bool { return page.dialog.done && !page.reading })
		tester.Frame()
		systemClick(t, tester, locales.Close())
	}
	selectItem := func(current, option string) {
		t.Helper()
		systemClick(t, tester, current)
		sitesChoose(t, tester, option)
	}
	fill := func(label, text string) {
		t.Helper()
		field, found := tester.AccessByRole(ui.RoleTextField, label)
		if !found {
			t.Fatalf("missing field %q", label)
		}
		tester.ClickAt(field.Bounds.X+field.Bounds.W/2, field.Bounds.Y+field.Bounds.H/2)
		tester.Type(text)
		tester.Frame()
	}
	recheckConfirmation := func(label string) {
		t.Helper()
		systemClick(t, tester, label)
		systemClick(t, tester, locales.Cancel())
		sitesNoCall(t, fake)
		systemClick(t, tester, label)
		systemClick(t, tester, locales.SvcConfirm())
	}

	systemClick(t, tester, locales.SiteNew())
	fill(locales.SiteName(), "cdn")
	fill(locales.SiteDomains(), "cdn.example.org")
	fill(locales.SiteDocumentRoot(), "/srv/cdn")
	recheckConfirmation(locales.SiteCreate())
	call := systemNext(t, platform, fake.calls)
	wantContent, _ := (monitor.NginxTemplate{Names: []string{"cdn.example.org"}, Root: "/srv/cdn"}).Render()
	wantScript, _ := page.inventory.CreateCommand("cdn", wantContent, true, true)
	if call.input != wantContent || call.command != wantScript {
		t.Fatalf("unexpected creation payload: %+v", call)
	}
	done()

	page.sites.selected.Add("/etc/nginx/sites-enabled/front.conf:1")
	tester.Frame()
	selectItem(locales.SiteActions(), locales.SiteDisable())
	systemClick(t, tester, locales.Cancel())
	sitesNoCall(t, fake)
	selectItem(locales.SiteActions(), locales.SiteDisable())
	systemClick(t, tester, locales.SvcConfirm())
	call = systemNext(t, platform, fake.calls)
	wantScript, _ = page.inventory.ToggleCommand([]string{"front.conf"}, false, true, true)
	if call.command != wantScript || call.input != "" {
		t.Fatalf("unexpected disabling payload: %+v", call)
	}
	done()

	page.tabs = 1
	tester.Frame()
	selectItem(locales.CertTools(), locales.CertIssue())
	fill(locales.SiteDomains(), "api.example.org")
	fill(locales.CertEmail(), "admin@example.org")
	recheckConfirmation(locales.CertIssueNext())
	call = systemNext(t, platform, fake.calls)
	issue := monitor.CertbotIssueCommand([]string{"api.example.org"}, "admin@example.org")
	if !strings.HasSuffix(call.command, issue+" 2>&1") || !strings.Contains(call.command, "'ln' '-T'") || call.input != "" {
		t.Fatalf("unexpected ACME issuance: %+v", call)
	}
	done()
}

func TestSitesCertificatesToolsAndProbes(t *testing.T) {
	_, platform, tester, s, fake := sitesTestApp(t)
	page := &s.server.sites
	page.tabs = 1
	tester.Frame()
	wantTexts(t, tester, "certificates", "api.example.org", "Certbot")
	for _, dry := range []bool{true, false} {
		label := locales.CertRenew()
		if dry {
			label = locales.CertDryRun()
		}
		systemClick(t, tester, locales.CertTools())
		sitesChoose(t, tester, label)
		systemClick(t, tester, locales.Cancel())
		sitesNoCall(t, fake)
		systemClick(t, tester, locales.CertTools())
		sitesChoose(t, tester, label)
		systemClick(t, tester, locales.SvcConfirm())
		if call := systemNext(t, platform, fake.calls); !strings.HasSuffix(call.command, monitor.CertbotRenewCommand(dry)+" 2>&1") {
			t.Fatalf("unexpected renewal: %q", call.command)
		}
		platform.until(t, "certificate refresh", func() bool { return page.dialog.done && !page.reading })
		if !strings.Contains(page.dialog.output, "simulated operation complete") {
			t.Fatalf("missing output: %q", page.dialog.output)
		}
		tester.Frame()
		systemClick(t, tester, locales.Close())
	}
	page.certbotNginx = false
	tester.Frame()
	systemClick(t, tester, locales.CertTools())
	systemWantMenuDisabled(t, tester, locales.CertIssue())
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	systemClick(t, tester, locales.CertCheck())
	clickNamed(t, tester, locales.CertDomain())
	tester.Type("api.example.org")
	tester.Frame()
	systemClick(t, tester, locales.CertCheckRun())
	platform.until(t, "dual TLS check", func() bool { return page.dialog.done })
	if !strings.Contains(page.dialog.output, locales.CertFromServer()) || !strings.Contains(page.dialog.output, locales.CertFromComputer()) || !strings.Contains(page.dialog.output, locales.CertVerified()) {
		t.Fatalf("unexpected TLS comparison: %q", page.dialog.output)
	}
	sitesNoCall(t, fake)
}

func TestSitesScreenshots(t *testing.T) {
	if os.Getenv("SHOT_DIR") == "" {
		t.Skip("SHOT_DIR not set")
	}
	for _, language := range []string{"en", "zh-Hans"} {
		t.Run(language, func(t *testing.T) {
			a, platform, tester, s, fake := sitesTestApp(t)
			platform.SetLocale(language)
			done := make(chan struct{})
			term, err := terminal.New(terminal.Options{Conn: idleConn{done}, Font: a.termFont, Theme: a.termTheme, DarkTheme: a.termTheme})
			if err != nil {
				close(done)
				t.Fatal(err)
			}
			t.Cleanup(func() { close(done); term.Close() })
			s.setTerm(term)
			term.Feed([]byte("\x1b[32moperator@web-example\x1b[0m:~$ "))
			page := &s.server.sites
			page.certificates = []monitor.Certificate{fake.cert, {
				File: "/etc/nginx/tls/docs.pem", Subject: "CN=docs.example.org", Issuer: "CN=Example CA", KeyType: "RSA", SANs: []string{"docs.example.org"},
				NotBefore: time.Now().Add(-75 * 24 * time.Hour), NotAfter: time.Now().Add(18 * 24 * time.Hour),
			}}
			page.certFailures = nil
			sitesEditFailure(t, a, platform, tester, s, fake)
			failed := page.dialog
			page.dialog = nil
			page.recovery = nil
			for _, mode := range []string{"light", "dark"} {
				tester.SetDark(mode == "dark")
				shot := func(scene string) {
					tester.Frame()
					tester.Frame()
					saveShot(t, tester, "sites-"+scene+"-"+language+"-"+mode+".png")
				}
				for _, view := range []struct {
					tab  int
					name string
				}{{0, "list"}, {1, "certificates"}} {
					page.tabs = view.tab
					a.openPanelTab(s, tabSystem)
					shot(view.name + "-full")
					a.active = 0
					a.openServerPage(s, serverSecSites)
					shot(view.name + "-short")
					a.setPanelOnRight(true)
					shot(view.name + "-right")
					a.setPanelOnRight(false)
				}
				page.tabs, page.dialog = 0, failed
				a.openPanelTab(s, tabSystem)
				shot("editor-failed-full")
				a.active = 0
				a.openServerPage(s, serverSecSites)
				shot("editor-failed-short")
				page.dialog = nil
			}
		})
	}
}

// TestSitesNginxSettings stops nginx after asking, and saves performance
// settings to nginx.conf, tested and reloaded.
func TestSitesNginxSettings(t *testing.T) {
	a, platform, tester, s, fake := sitesTestApp(t)
	page := &s.server.sites
	if err := tester.Click(locales.SiteSettingsTab()); err != nil {
		t.Fatalf("no settings tab: %v; %q", err, tester.Texts())
	}
	tester.Frame()
	platform.until(t, "nginx.conf read", func() bool { return page.tuning.loaded && !page.tuning.reading })
	tester.Frame()
	if page.tuning.err != "" || page.tuning.values == nil {
		t.Fatalf("settings: %q", page.tuning.err)
	}
	if item, ok := tester.AccessByRole(ui.RoleButton, locales.SiteStart()); !ok || !item.Disabled {
		t.Fatal("Start is not disabled while nginx runs")
	}
	saveShot(t, tester, "nginx-settings.png")
	// Stop asks first.
	systemClick(t, tester, locales.SiteStop())
	systemClick(t, tester, locales.Cancel())
	sitesNoCall(t, fake)
	systemClick(t, tester, locales.SiteStop())
	systemClick(t, tester, locales.SvcConfirm())
	want, _ := monitor.NginxActionCommand("stop", true, monitor.NginxMain)
	if call := systemNext(t, platform, fake.calls); call.command != want {
		t.Fatalf("stop: %q", call.command)
	}
	platform.until(t, "stopped", func() bool { return page.dialog.done && !page.reading })
	tester.Frame()
	systemClick(t, tester, locales.Close())
	platform.until(t, "nginx.conf read again", func() bool { return page.tuning.loaded && !page.tuning.reading })
	tester.Frame()
	// The settings: a larger upload limit and gzip on, saved.
	page.tuning.edits["client_max_body_size"] = "100m"
	page.tuning.edits["gzip"] = "on"
	tester.Frame()
	// Below the fold of the window: enabled, and pressed.
	if item, ok := tester.AccessByRole(ui.RoleButton, locales.Save()); !ok || item.Disabled {
		t.Fatal("Save is not enabled with changes")
	}
	a.saveNginxTuning(s, nginxTuningChanges(&page.tuning))
	tester.Frame()
	if !tester.HasText("client_max_body_size: 1m → 100m") {
		t.Fatalf("the question does not list the changes: %q", tester.Texts())
	}
	systemClick(t, tester, locales.SvcConfirm())
	write, test := systemNext(t, platform, fake.calls), systemNext(t, platform, fake.calls)
	if !strings.Contains(write.input, "http {\n    client_max_body_size 100m;\n    gzip on;\n    error_log") || !strings.Contains(test.command, "'nginx' '-t'") {
		t.Fatalf("saved %q, then %q", write.input, test.command)
	}
	platform.until(t, "saved", func() bool { return page.dialog.done && !page.reading })
}
