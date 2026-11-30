package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"finallyshell/internal/monitor"
	"finallyshell/internal/sshx"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

const boundTrialConfig = "/synthetic/a/nginx.conf"

func boundTrialProcesses() []monitor.NginxProcess {
	return monitor.ParseNginxProcessScan(siteProcessRow+otherSiteProcessRow, "").Processes
}

func boundTrialPresent(t *testing.T, a *App, s *Session, index int) {
	t.Helper()
	a.openPanelTab(s, tabSystem)
	a.openServerPage(s, serverSecSites)
	if !a.setSiteReadOnly(s, true) {
		t.Fatal("cannot enter the synthetic selected view")
	}
	processes := boundTrialProcesses()
	s.server.sites.applySiteProcessScan(monitor.NginxProcessScan{Processes: processes})
	boundTrialSelect(t, a, s, index)
	a.visibleSiteReadOnly = s
}

func boundTrialSelect(t *testing.T, a *App, s *Session, index int) {
	t.Helper()
	if !a.selectSiteProcess(s, siteScopeFor(s), boundTrialProcesses()[index]) {
		t.Fatal("cannot select the synthetic process")
	}
}

func boundTrialFixture(t *testing.T) (*siteBoundTrial, *fakePlatform, *Session) {
	t.Helper()
	a, platform, s, _ := siteSelectionFixture(t)
	s.client = &ssh.Client{}
	s.sshPeer = sshx.PeerIdentity{Endpoint: "example.invalid:22", Fingerprint: "SHA256:synthetic"}
	boundTrialPresent(t, a, s, 0)
	return &siteBoundTrial{app: a}, platform, s
}

func boundTrialPost(t *testing.T, platform *fakePlatform) {
	t.Helper()
	readOnlyQueryReceive(t, platform.posts)()
}

func TestSitesBoundInFlightInvalidation(t *testing.T) {
	for _, tc := range []struct {
		name       string
		invalidate func(*testing.T, *siteBoundTrial, *Session)
	}{
		{"selection A-B-A", func(t *testing.T, trial *siteBoundTrial, s *Session) {
			boundTrialSelect(t, trial.app, s, 1)
			boundTrialSelect(t, trial.app, s, 0)
		}},
		{"selection B", func(t *testing.T, trial *siteBoundTrial, s *Session) {
			boundTrialSelect(t, trial.app, s, 1)
		}},
		{"leave", func(_ *testing.T, trial *siteBoundTrial, s *Session) {
			trial.app.openServerPage(s, serverSecServices)
		}},
		{"visible round trip", func(_ *testing.T, trial *siteBoundTrial, s *Session) {
			trial.app.openServerPage(s, serverSecServices)
			trial.invalidateView()
			trial.app.openServerPage(s, serverSecSites)
		}},
		{"lock", func(_ *testing.T, trial *siteBoundTrial, _ *Session) {
			trial.app.settings.LockEnabled = true
			trial.app.LockNow()
		}},
		{"lock and unlock", func(_ *testing.T, trial *siteBoundTrial, s *Session) {
			trial.app.settings.LockEnabled = true
			trial.app.LockNow()
			trial.app.unlockApp()
			trial.app.visibleSiteReadOnly = s
		}},
		{"revoke", func(_ *testing.T, _ *siteBoundTrial, s *Session) {
			s.Host.NoMonitor = true
		}},
		{"revoke and regrant", func(t *testing.T, trial *siteBoundTrial, s *Session) {
			s.Host.NoMonitor = true
			trial.app.revokeSiteReadOnly(s.Host)
			s.Host.NoMonitor = false
			boundTrialPresent(t, trial.app, s, 0)
		}},
		{"new SSH client", func(_ *testing.T, _ *siteBoundTrial, s *Session) {
			s.client = &ssh.Client{}
		}},
		{"changed SSH peer", func(_ *testing.T, _ *siteBoundTrial, s *Session) {
			s.sshPeer.Fingerprint = "SHA256:other-synthetic-peer"
		}},
	} {
		for _, phase := range []string{"before confirmation", "waiting for permission", "before dispatch"} {
			t.Run(tc.name+"/"+phase, func(t *testing.T) {
				trial, platform, s := boundTrialFixture(t)
				var permit func(bool)
				writes := make(chan struct{}, 1)
				confirm := trial.prepare(s, boundTrialConfig, siteBoundTrialHooks{
					permit:  func(done func(bool)) { permit = done },
					execute: func() error { writes <- struct{}{}; return nil },
					record:  func(error) { t.Error("an undispatched request recorded a result") },
					publish: func(error) { t.Error("a stale request published to the view") },
				})
				if phase == "before confirmation" {
					tc.invalidate(t, trial, s)
					confirm()
					boundTrialPost(t, platform)
					if permit != nil {
						t.Fatal("a stale confirmation reached permission")
					}
				} else {
					confirm()
					boundTrialPost(t, platform)
					if permit == nil {
						t.Fatal("current confirmation did not request permission")
					}
					if phase == "before dispatch" {
						permit(true)
						boundTrialPost(t, platform)
					}
					tc.invalidate(t, trial, s)
					if phase == "waiting for permission" {
						permit(true)
					}
					boundTrialPost(t, platform)
				}
				if len(trial.active) != 0 || len(writes) != 0 || len(platform.posts) != 0 {
					t.Fatal("a stale request reached fake dispatch or kept a slot")
				}
			})
		}
	}
}

func TestSitesBoundResultAndDomainOutliveView(t *testing.T) {
	trial, platform, s := boundTrialFixture(t)
	var permit func(bool)
	started, release := make(chan struct{}), make(chan struct{}, 1)
	defer close(release)
	originalResult := errors.New("synthetic result from A")
	var ledger []error
	confirm := trial.prepare(s, boundTrialConfig, siteBoundTrialHooks{
		permit:  func(done func(bool)) { permit = done },
		execute: func() error { close(started); <-release; return originalResult },
		record:  func(result error) { ledger = append(ledger, result) },
		publish: func(error) { t.Error("original transaction touched the replacement view") },
	})
	confirm()
	boundTrialPost(t, platform)
	if permit == nil {
		t.Fatal("current confirmation did not reach permission")
	}
	permit(true)
	boundTrialPost(t, platform)
	boundTrialPost(t, platform)
	readOnlyQueryReceive(t, started)
	boundTrialSelect(t, trial.app, s, 1)
	boundTrialSelect(t, trial.app, s, 0)
	confirm() // Neither replay nor invalidation can release the running entry.
	boundTrialPost(t, platform)

	other := demoSession(trial.app, "synthetic reconnect", "192.0.2.50")
	other.client, other.sshPeer = &ssh.Client{}, s.sshPeer
	other.sshPeer.Endpoint = "alias.example.invalid:22"
	boundTrialPresent(t, trial.app, other, 0)
	trial.invalidateView()
	for _, contender := range []struct {
		config    string
		selection int
	}{
		{boundTrialConfig, 1},              // same host/config, new SSH client and process
		{"/synthetic/alias/nginx.conf", 0}, // same instance, different config domain
	} {
		boundTrialSelect(t, trial.app, other, contender.selection)
		trial.prepare(other, contender.config, siteBoundTrialHooks{
			permit:  func(func(bool)) { t.Error("contender reached permission while the original executor was blocked") },
			execute: func() error { return nil },
			record:  func(error) { t.Error("contender received an original result") },
		})()
		boundTrialPost(t, platform)
	}
	if len(trial.active) != 1 || len(ledger) != 0 {
		t.Fatal("the in-flight slot or ledger changed before execution returned")
	}

	release <- struct{}{}
	boundTrialPost(t, platform)
	if len(ledger) != 1 || ledger[0] != originalResult || len(trial.active) != 0 {
		t.Fatalf("after actual return: ledger=%v, active=%d", ledger, len(trial.active))
	}

	var callbacks []string
	trial.prepare(other, boundTrialConfig, siteBoundTrialHooks{
		permit:  func(done func(bool)) { done(true); done(true) },
		execute: func() error { return nil },
		record:  func(error) { callbacks = append(callbacks, "current ledger") },
		publish: func(error) { callbacks = append(callbacks, "current view") },
	})()
	for range 5 { // confirm, both permission callbacks, dispatch, result
		boundTrialPost(t, platform)
	}
	if strings.Join(callbacks, ", ") != "current ledger, current view" || len(trial.active) != 0 || len(platform.posts) != 0 {
		t.Fatalf("the fresh transaction did not complete exactly once: callbacks=%v, active=%d", callbacks, len(trial.active))
	}
}

func TestSitesBoundPermissionDenial(t *testing.T) {
	trial, platform, s := boundTrialFixture(t)
	var requests int
	confirm := trial.prepare(s, boundTrialConfig, siteBoundTrialHooks{
		permit:  func(done func(bool)) { requests++; done(false); done(true) },
		execute: func() error { return nil },
		record:  func(error) { t.Error("a denied request reached the executor") },
	})
	confirm()
	confirm()
	for range 4 {
		boundTrialPost(t, platform)
	}
	if requests != 1 || len(trial.active) != 0 || len(platform.posts) != 0 {
		t.Fatal("denied permission did not consume the confirmation and release the slot")
	}
}

func TestSitesBoundStalePermissionDoesNotTakeNewSlot(t *testing.T) {
	trial, platform, s := boundTrialFixture(t)
	var oldPermit, newPermit func(bool)
	prepare := func(permit *func(bool)) func() {
		return trial.prepare(s, boundTrialConfig, siteBoundTrialHooks{
			permit:  func(done func(bool)) { *permit = done },
			execute: func() error { return nil },
			record:  func(error) { t.Error("unexpected fake execution") },
		})
	}
	prepare(&oldPermit)()
	boundTrialPost(t, platform)
	if oldPermit == nil {
		t.Fatal("original confirmation did not reach permission")
	}
	boundTrialSelect(t, trial.app, s, 1)
	boundTrialSelect(t, trial.app, s, 0)
	prepare(&newPermit)()
	boundTrialPost(t, platform)
	if newPermit == nil || len(trial.active) != 1 {
		t.Fatal("stale permission blocked a fresh confirmation")
	}
	oldPermit(true)
	boundTrialPost(t, platform)
	if len(trial.active) != 1 || len(platform.posts) != 0 {
		t.Fatal("the stale callback dispatched or displaced the fresh confirmation")
	}
	newPermit(false)
	boundTrialPost(t, platform)
	if len(trial.active) != 0 {
		t.Fatal("the fresh confirmation no longer owned its slot")
	}
}

func TestSitesBoundNoRemoteWiring(t *testing.T) {
	a, platform, s, privilege := siteSelectionFixture(t)
	a.openPanelTab(s, tabSystem)
	a.openServerPage(s, serverSecSites)
	page := &s.server.sites
	page.loaded = true
	page.read = func(_ context.Context, script string, _ io.Reader, _ func(string)) (string, string, error) {
		switch {
		case script == monitor.NginxProcessesCommand:
			return siteProcessRow + otherSiteProcessRow, "", nil
		case strings.Contains(script, "NGINX_SYSTEMD_HINT_V1"):
			return readOnlyQueryHintFrame(boundTrialConfig), "", nil
		case script == monitor.NginxStatusCommand:
			// Keep the ordinary background refresh from proceeding to certificate discovery.
			return "", "", monitor.ErrPrivilegeCancelled
		default:
			t.Errorf("unexpected ordinary command: %q", script)
			return "", "", nil
		}
	}
	tester := ui.NewTester(a.View, 1280, 820)
	platform.tt = tester
	tester.Frame()
	platform.until(t, "synthetic candidates", func() bool { return len(page.processScan.Processes) == 2 })
	systemClick(t, tester, locales.SiteReadonlyTitle())
	for _, pid := range []int{421, 808, 421} {
		if err := tester.Click(locales.SiteReadonlyPID(pid)); err != nil {
			t.Fatal(err)
		}
		platform.until(t, "read-only candidate hint", func() bool {
			return page.readOnlyView.candidateFor.PID == pid && page.readOnlyView.candidateChecked
		})
		if page.selectedProcess.PID != pid || tester.HasText(locales.Save()) || tester.HasText(locales.SiteReload()) {
			t.Fatal("the selected view did not stay read-only")
		}
	}
	if s.overview.memory.privilege != nil {
		t.Fatal("selected view acquired privilege")
	}
	systemClick(t, tester, locales.SiteReadonlyBack())
	platform.until(t, "ordinary sites", func() bool { return !page.readOnly && page.loaded && !page.reading })
	page.status.Installed = true // Render the ordinary menu without a privileged inventory read.
	tester.Frame()
	systemClick(t, tester, "Nginx")
	for _, label := range []string{locales.SiteTest(), locales.SiteStart(), locales.SiteStop(), locales.SiteReload(), locales.SiteRestart()} {
		systemWantMenuDisabled(t, tester, label)
	}
	select {
	case req := <-privilege:
		t.Fatalf("unexpected privilege request: probe=%t action=%q", req.Probe, req.Action)
	default:
	}
}
