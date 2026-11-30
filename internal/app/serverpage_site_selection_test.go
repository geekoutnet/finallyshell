package app

import (
	"context"
	"io"
	"testing"
	"time"

	"finallyshell/internal/monitor"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

func TestSitesSelectionScopes(t *testing.T) {
	a, _, s, _ := siteSelectionFixture(t)
	first := monitor.NginxProcess{PID: 421, StartTicks: 23, Executable: "/usr/sbin/nginx", MountNamespace: "mnt:[1]"}
	other := monitor.NginxProcess{PID: 808, StartTicks: 24, Executable: "/opt/nginx", MountNamespace: "mnt:[2]"}
	page := &s.server.sites
	page.applySiteProcessScan(monitor.NginxProcessScan{Processes: []monitor.NginxProcess{first, other}})
	if a.selectSiteProcess(s, siteScopeFor(s), first) {
		t.Fatal("a scan candidate changed the legacy mode")
	}
	a.setSiteReadOnly(s, true)
	if page.selectedProcess != (monitor.NginxProcess{}) {
		t.Fatal("an instance was selected without an explicit choice")
	}
	for _, impostor := range []monitor.NginxProcess{
		{PID: first.PID},
		{PID: first.PID, StartTicks: first.StartTicks + 1, Executable: first.Executable, MountNamespace: first.MountNamespace},
		{PID: first.PID, StartTicks: first.StartTicks, Executable: other.Executable, MountNamespace: first.MountNamespace},
		{PID: first.PID, StartTicks: first.StartTicks, Executable: first.Executable, MountNamespace: other.MountNamespace},
	} {
		if a.selectSiteProcess(s, siteScopeFor(s), impostor) {
			t.Fatalf("non-candidate selected: %+v", impostor)
		}
	}
	choose := func(process monitor.NginxProcess) siteScope {
		t.Helper()
		if !a.selectSiteProcess(s, siteScopeFor(s), process) {
			t.Fatalf("current candidate was rejected: %+v", process)
		}
		return siteScopeFor(s)
	}
	oldFirst := choose(first)
	page.applySiteProcessScan(monitor.NginxProcessScan{Processes: []monitor.NginxProcess{first, other}})
	if !siteScopeCurrent(s, oldFirst) {
		t.Fatal("refresh invalidated the exact same selection")
	}
	page.dialog, page.recovery = &systemDialog{}, &monitor.NginxChange{}
	second := choose(other)
	if page.dialog != nil || page.recovery != nil {
		t.Fatal("selection retained the previous instance's dialog or recovery context")
	}
	newFirst := choose(first)
	if newFirst.process != first || !siteScopeCurrent(s, newFirst) || siteScopeCurrent(s, oldFirst) || siteScopeCurrent(s, second) {
		t.Fatal("A to B to A revived an old scope or lost the current identity")
	}
	if a.selectSiteProcess(s, oldFirst, other) {
		t.Fatal("a stale candidate callback could change selection")
	}

	replacement := first
	replacement.StartTicks++
	page.applySiteProcessScan(monitor.NginxProcessScan{Processes: []monitor.NginxProcess{replacement, other}})
	if siteScopeCurrent(s, newFirst) || page.selectedProcess != (monitor.NginxProcess{}) {
		t.Fatal("reusing a PID did not invalidate its previous selection")
	}
	removed := choose(replacement)
	page.applySiteProcessScan(monitor.NginxProcessScan{Processes: []monitor.NginxProcess{other}, Incomplete: true})
	if siteScopeCurrent(s, removed) || page.selectedProcess != (monitor.NginxProcess{}) {
		t.Fatal("a missing candidate stayed selected")
	}
	beforeReconnect := choose(other)
	otherSession := demoSession(a, "second-selection", "192.0.2.51")
	otherSession.server.sites = *page
	if siteScopeCurrent(otherSession, beforeReconnect) || a.selectSiteProcess(otherSession, beforeReconnect, other) {
		t.Fatal("another SSH session accepted the original selection scope")
	}
	s.client = &ssh.Client{}
	if siteScopeCurrent(s, beforeReconnect) || a.selectSiteProcess(s, beforeReconnect, other) {
		t.Fatal("the old connection's scope survived a reconnect")
	}
	a.syncSiteSession(s)
	if !page.readOnly || page.selectedProcess != (monitor.NginxProcess{}) || len(page.processScan.Processes) != 0 {
		t.Fatal("reconnecting did not clear old candidates or preserve read-only mode")
	}
	page.applySiteProcessScan(monitor.NginxProcessScan{Processes: []monitor.NginxProcess{other}})
	newConnection := choose(other)
	if newConnection.client != s.client || siteScopeCurrent(s, beforeReconnect) || !siteScopeCurrent(s, newConnection) {
		t.Fatal("choice was not bound to the new SSH connection")
	}
}

func TestSitesSelectionDropsLegacyConfirmAfterModeRoundTrip(t *testing.T) {
	a, _, s, calls := siteSelectionFixture(t)
	page := &s.server.sites
	a.siteCommand(s, siteReadLogIntent, "legacy action", "nginx", "warning", "fake-work", nil, false)
	confirm := page.dialog.confirm
	a.setSiteReadOnly(s, true)
	if page.dialog != nil || page.recovery != nil || page.inventory.Main != "" {
		t.Fatal("entering read-only mode retained legacy action context")
	}
	a.setSiteReadOnly(s, false)
	confirm()
	if s.overview.memory.privilege != nil || len(calls) != 0 {
		t.Fatal("a legacy confirmation from before the mode change reached execution")
	}
}

func TestSitesUnboundDispatchAndOldConfirmRejectEveryMutationIntent(t *testing.T) {
	a, _, s, calls := siteSelectionFixture(t)
	d := &systemDialog{client: s.client}
	s.server.sites.dialog = d
	for _, intent := range []siteOperationIntent{
		0, 255, siteWriteIntent, siteCreateIntent, siteToggleIntent, siteRestoreIntent, siteTuneIntent,
		siteLifecycleIntent, siteValidateIntent, siteCertIssueIntent, siteCertRenewIntent, siteCertDryRunIntent,
	} {
		called := false
		confirm := siteLegacyConfirm(s, d, intent, func() { called = true })
		confirm() // Still in the same legacy view, with a valid current dialog.
		a.siteWork(s, d, intent, "fake-work", nil, false)
		if called || d.busy || s.overview.memory.privilege != nil || len(calls) != 0 {
			t.Fatalf("unbound intent %d passed confirmation or reached execution", intent)
		}
	}
}

func TestSitesSelectionPreservesPendingRecovery(t *testing.T) {
	a, _, s, _ := siteSelectionFixture(t)
	page := &s.server.sites
	recovery := &monitor.NginxChange{Backup: "/tmp/test-recovery"}
	page.recovery = recovery
	if a.setSiteReadOnly(s, true) || page.readOnly || page.recovery != recovery {
		t.Fatal("switching modes discarded a pending manual recovery")
	}
}

func TestSitesStatusSkipsSecondReadAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls int
	_, err := readSiteStatus(ctx, func(_ context.Context, _ string, _ io.Reader, _ func(string)) (string, string, error) {
		calls++
		cancel()
		return "nginx\tnginx version: nginx/1.26.3\n", "", nil
	})
	if calls != 1 || err != context.Canceled {
		t.Fatalf("status cancellation: got %d reads and %v; want one read and cancellation", calls, err)
	}
}

func TestSitesSelectionWaitsForLegacyInventoryRead(t *testing.T) {
	a, platform, s, _ := siteSelectionFixture(t)
	page := &s.server.sites
	started, release := make(chan struct{}), make(chan struct{}, 1)
	defer close(release)
	page.read = func(_ context.Context, _ string, _ io.Reader, _ func(string)) (string, string, error) {
		close(started)
		<-release
		return "", "", nil
	}
	a.refreshLegacySiteData(s)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("legacy inventory refresh did not start")
	}
	if a.setSiteReadOnly(s, true) || page.readOnly {
		t.Fatal("mode changed while legacy inventory discovery was in progress")
	}
	release <- struct{}{}
	platform.until(t, "legacy inventory completes", func() bool { return !page.reading })
	if !a.setSiteReadOnly(s, true) || !page.readOnly {
		t.Fatal("finished legacy inventory still blocked read-only mode")
	}
}

func TestSitesSelectionRefreshUsesOnlyCandidateScan(t *testing.T) {
	a, platform, s, calls := siteSelectionFixture(t)
	a.openPanelTab(s, tabSystem)
	a.openServerPage(s, serverSecSites)
	page := &s.server.sites
	ordinary := make(chan string, 8)
	page.read = func(_ context.Context, script string, _ io.Reader, _ func(string)) (string, string, error) {
		ordinary <- script
		return siteProcessRow + otherSiteProcessRow, "", nil
	}
	a.setSiteReadOnly(s, true)
	page.tabs = 2 // Even the old settings tab must not render or load tuning.
	tester := ui.NewTester(func(c *ui.Context) { a.serverSitesSection(c, s) }, 1280, 820)
	tester.Frame()
	platform.until(t, "initial read-only scan", func() bool { return len(page.processScan.Processes) == 2 })
	a.refreshServerSites(s)
	platform.until(t, "explicit read-only scan", func() bool { return page.processRead == nil })
	if len(ordinary) != 2 {
		t.Fatalf("ordinary calls = %d, want exactly two candidate scans", len(ordinary))
	}
	for range 2 {
		if <-ordinary != monitor.NginxProcessesCommand {
			t.Fatal("read-only refresh ran a command other than candidate discovery")
		}
	}
	if page.selectedProcess != (monitor.NginxProcess{}) || page.loaded || page.reading || page.statusPoll.run != nil || s.overview.memory.privilege != nil || len(calls) != 0 {
		t.Fatal("read-only refresh used the legacy inventory, polling, selection or privilege")
	}
}

func TestSitesSelectionRefusesReadOnlyDuringLegacyPrivilege(t *testing.T) {
	for _, script := range []string{"fake-work", "editor", "settings"} {
		for _, blockProbe := range []bool{true, false} {
			phase := "action"
			if blockProbe {
				phase = "probe"
			}
			t.Run(script+"/"+phase, func(t *testing.T) {
				a, platform, s, calls := siteSelectionFixture(t)
				page := &s.server.sites
				blocked, release := make(chan struct{}), make(chan struct{}, 1)
				defer close(release)
				execute := s.overview.memory.privilegeRunner
				s.overview.memory.privilegeRunner = func(ctx context.Context, request monitor.PrivilegeRequest) (monitor.PrivilegeResult, error) {
					if request.Probe == blockProbe {
						select {
						case <-blocked:
						default:
							close(blocked)
							<-release
						}
					}
					return execute(ctx, request)
				}
				dialog := &systemDialog{client: s.client}
				page.dialog = dialog
				switch script {
				case "fake-work":
					a.siteWork(s, dialog, siteReadLogIntent, script, nil, false)
				case "editor":
					a.siteEditor(s, monitor.NginxMain)
				case "settings":
					a.readNginxTuning(s)
				}
				select {
				case <-blocked:
				case <-time.After(5 * time.Second):
					t.Fatal("legacy privilege runner did not reach the blocked phase")
				}
				// Starting another dialog must not hide the active operation.
				page.dialog = &systemDialog{client: s.client}
				entered := a.setSiteReadOnly(s, true)
				if entered != page.readOnly {
					t.Fatal("mode switch return value differed from page state")
				}
				release <- struct{}{}
				if probe := siteSelectionPrivilegeCall(t, calls); !probe.Probe {
					t.Fatal("legacy operation did not start with its privilege probe")
				}
				if action := siteSelectionPrivilegeCall(t, calls); entered || action.Action == "" {
					t.Fatalf("legacy action executed even though read-only was allowed: entered=%t, action=%q", entered, action.Action)
				}
				platform.until(t, "mode change after legacy privilege finished", func() bool {
					a.setSiteReadOnly(s, true)
					return page.readOnly
				})
			})
		}
	}
}

func siteSelectionFixture(t *testing.T) (*App, *fakePlatform, *Session, <-chan monitor.PrivilegeRequest) {
	t.Helper()
	a, platform := testApp(t)
	s := demoSession(a, "nginx-selection", "192.0.2.50")
	calls := make(chan monitor.PrivilegeRequest, 16)
	s.overview.memory.privilegeRunner = func(_ context.Context, request monitor.PrivilegeRequest) (monitor.PrivilegeResult, error) {
		calls <- request
		if request.Probe {
			return monitor.PrivilegeResult{Stdout: "root"}, nil
		}
		result := monitor.PrivilegeResult{Started: true}
		return result, nil
	}
	s.server.sites.inventory.Main = monitor.NginxMain
	return a, platform, s, calls
}

func siteSelectionPrivilegeCall(t *testing.T, calls <-chan monitor.PrivilegeRequest) monitor.PrivilegeRequest {
	t.Helper()
	select {
	case request := <-calls:
		return request
	case <-time.After(5 * time.Second):
		t.Fatal("site action did not reach the substitute privilege runner")
		return monitor.PrivilegeRequest{}
	}
}

func TestSitesSelectionExecutionGuard(t *testing.T) {
	for _, op := range []struct {
		name, script string
		invoke       func(*App, *Session, *systemDialog)
	}{
		{"work", "fake-work", func(a *App, s *Session, d *systemDialog) {
			a.siteWork(s, d, siteReadLogIntent, "fake-work", nil, false)
		}},
		{"write", "fake-write", func(a *App, s *Session, d *systemDialog) {
			a.siteWriteConfig(s, d, monitor.NginxChange{}, "fake-write", "fixture text", false, false, nil)
		}},
	} {
		t.Run(op.name, func(t *testing.T) {
			for _, state := range []string{"previous SSH connection", "detached dialog", "read only without selection", "read only with selection", "legacy"} {
				t.Run(state, func(t *testing.T) {
					a, _, s, calls := siteSelectionFixture(t)
					dialog := &systemDialog{client: s.client}
					s.server.sites.dialog = dialog
					switch state {
					case "previous SSH connection":
						dialog.client = &ssh.Client{}
					case "detached dialog":
						s.server.sites.dialog = &systemDialog{client: s.client}
					case "read only without selection", "read only with selection":
						a.setSiteReadOnly(s, true)
						page := &s.server.sites
						p := monitor.NginxProcess{PID: 421, StartTicks: 23, Executable: "/usr/sbin/nginx", MountNamespace: "mnt:[1]"}
						page.applySiteProcessScan(monitor.NginxProcessScan{Processes: []monitor.NginxProcess{p}})
						if state == "read only with selection" && !a.selectSiteProcess(s, siteScopeFor(s), p) {
							t.Fatal("current process was not selectable")
						}
						// Preserve a viable legacy inventory and a live dialog so a
						// guard based only on missing data or ownership cannot pass.
						page.inventory.Main = monitor.NginxMain
						page.dialog = dialog
					}
					op.invoke(a, s, dialog)
					if state != "legacy" || op.name == "write" {
						if dialog.busy {
							first := siteSelectionPrivilegeCall(t, calls)
							t.Errorf("stale action entered execution: privilege probe=%v", first.Probe)
						}
						if s.overview.memory.privilege != nil {
							t.Error("stale action acquired the privilege runner")
						}
						if len(calls) != 0 {
							t.Error("stale action called the privilege runner")
						}
						return
					}
					if call := siteSelectionPrivilegeCall(t, calls); !call.Probe {
						t.Fatal("legacy action did not probe privilege")
					}
					if call := siteSelectionPrivilegeCall(t, calls); call.Action != monitor.NginxToolPath+op.script {
						t.Errorf("legacy command = %q, want %q", call.Action, op.script)
					}
				})
			}
		})
	}
}
