package app

import (
	"context"
	"io"
	"strings"
	"testing"

	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

func TestSiteReadOnlyOpensInSitesWithoutLegacyReads(t *testing.T) {
	for _, desktop := range []bool{false, true} {
		name := "system"
		if desktop {
			name = "desktop"
		}
		t.Run(name, func(t *testing.T) {
			a, platform, s, privilege := siteSelectionFixture(t)
			var window *desktopWindow
			if desktop {
				window = a.desktopOpen(s, "srv-sites", nil)
			} else {
				a.openPanelTab(s, tabSystem)
				a.openServerPage(s, serverSecSites)
			}
			page := &s.server.sites
			page.loaded = true // The existing sites page has already loaded.
			const candidate, manual, content = "/synthetic/candidate.conf", "/synthetic/manual.conf", "worker_processes auto;\n"
			scripts := make(chan string, 8)
			blocked, release := make(chan context.Context, 1), make(chan struct{})
			manualStarted, manualRelease := make(chan context.Context, 1), make(chan struct{}, 1)
			defer close(release)
			defer close(manualRelease)
			page.read = func(ctx context.Context, script string, _ io.Reader, _ func(string)) (string, string, error) {
				scripts <- script
				switch {
				case script == monitor.NginxProcessesCommand:
					return siteProcessRow + otherSiteProcessRow, "", nil
				case strings.Contains(script, "NGINX_SYSTEMD_HINT_V1"):
					if strings.Contains(script, "'808'") {
						blocked <- ctx
						<-release
					}
					return readOnlyQueryHintFrame(candidate), "", nil
				case strings.Contains(script, "NGINX_MANUAL_PREVIEW_V1"):
					manualStarted <- ctx
					<-manualRelease
					return readOnlyQueryFrame(content), "", nil
				}
				return "", "", nil
			}
			tt := ui.NewTester(a.View, 1360, 860)
			platform.tt = tt
			platform.until(t, "candidate scan", func() bool { return len(page.processScan.Processes) == 2 })
			if script := readOnlyQueryReceive(t, scripts); script != monitor.NginxProcessesCommand {
				t.Fatal("the fixture did not start with process discovery")
			}
			if err := tt.Click(locales.SiteReadonlyTitle()); err != nil {
				t.Fatalf("open read-only view: %v", err)
			}
			tt.Frame()
			siteReadonlyRequireText(t, tt, locales.SiteReadonlyNoSelection(), locales.SiteReadonlyPID(421), locales.SiteReadonlyPID(808))
			if !page.readOnly || tt.HasText(locales.SiteSettingsTab()) || page.statusPoll.run != nil {
				t.Fatal("read-only view still displayed or polled legacy settings")
			}
			readOnlyQueryEmpty(t, scripts)
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err)
				}
			}
			click(locales.SiteReadonlyPID(421))
			platform.until(t, "first candidate hint", func() bool { return page.readOnlyView.candidatePath == candidate })
			siteReadonlyRequireText(t, tt, candidate)
			if call := readOnlyQueryReceive(t, scripts); !strings.Contains(call, "'421'") || strings.Contains(call, "NGINX_MANUAL_PREVIEW_V1") {
				t.Fatal("choosing a process read anything other than its service declaration")
			}
			readOnlyQueryEmpty(t, scripts)
			if field, ok := tt.AccessByRole(ui.RoleTextField, locales.SiteReadonlyManualPath()); !ok || field.Value != "" {
				t.Fatal("candidate hint filled the separate manual input")
			}
			click(locales.SiteReadonlyManualPath())
			tt.Type(manual)
			click(locales.SiteReadonlyPreview())
			manualCtx := readOnlyQueryReceive(t, manualStarted)
			if call := readOnlyQueryReceive(t, scripts); !strings.Contains(call, "'"+manual+"'") || strings.Contains(call, candidate) {
				t.Fatal("the manual preview did not use the requested path")
			}
			click(locales.SiteReadonlyPID(808))
			ctx := readOnlyQueryReceive(t, blocked)
			if call := readOnlyQueryReceive(t, scripts); !strings.Contains(call, "'808'") || tt.HasText(candidate) {
				t.Fatal("switching instance did not hide the previous hint immediately")
			}
			if !page.readOnlyView.previewPending || manualCtx.Err() != nil {
				t.Fatal("switching instance canceled the independent manual preview")
			}
			manualRelease <- struct{}{}
			platform.until(t, "manual preview", func() bool { return page.readOnlyView.preview != nil })
			if field, ok := tt.AccessByRole(ui.RoleTextField, locales.SiteReadonlyPreviewScope()); !ok || !field.ReadOnly || field.Value != content {
				t.Fatal("manual preview was absent, editable or incorrect")
			}
			if desktop {
				a.desktopMinimize(a.desktopOf(s), window)
			} else {
				a.openServerPage(s, serverSecServices)
			}
			tt.Frame()
			if page.readOnlyView.preview != nil || ctx.Err() != context.Canceled {
				t.Fatal("leaving the read-only view did not clear the preview and cancel pending work")
			}
			readOnlyQueryEmpty(t, scripts)
			readOnlyQueryEmpty(t, privilege)
		})
	}
}

func TestSiteReadOnlyMinimizeClearsPreviewBeforeAnyFrame(t *testing.T) {
	a, _, s, _ := siteSelectionFixture(t)
	a.setSiteReadOnly(s, true)
	a.settings.LockOnMinimize = false
	a.visibleSiteReadOnly = s
	s.server.sites.readOnlyView.preview = &siteReadonlyPreview{Path: "/tmp/test.conf", Text: "# synthetic\n"}
	a.WindowMinimized()
	if a.visibleSiteReadOnly != nil || s.server.sites.readOnlyView.preview != nil {
		t.Fatal("minimizing left the preview available while the main window is hidden")
	}
}

func TestSiteReadOnlyMonitorRevocationDiscardsPendingQueries(t *testing.T) {
	a, platform, s, _ := siteSelectionFixture(t)
	q := &s.server.siteQueries
	a.setSiteReadOnly(s, true)
	started, release := make(chan context.Context, 3), make(chan struct{})
	s.server.sites.read = func(ctx context.Context, _ string, _ io.Reader, _ func(string)) (string, string, error) {
		started <- ctx
		select {
		case <-release:
		case <-t.Context().Done():
		}
		return readOnlyQueryFrame("# test-only configuration\n"), "", nil
	}
	done := func(siteReadOnlyQueryStatus, string) { t.Error("revoked request published a result") }
	scope := siteScopeFor(s)
	if !q.readFile(a, s, scope, "/etc/nginx/running.conf", done) {
		t.Fatal("initial request was not accepted")
	}
	ctx := readOnlyQueryReceive(t, started)
	if _, ok := ctx.Deadline(); !ok {
		t.Error("the SSH query had no deadline")
	}
	if !q.readFile(a, s, scope, "/etc/nginx/queued.conf", done) {
		t.Fatal("second request was not queued")
	}
	ed := &connEditor{id: s.Host.ID, kind: s.Host.Kind, name: s.Host.Name, addr: s.Host.Addr, user: s.Host.User, auth: s.Host.Auth}
	if !a.saveEditorFields(ed, "") || execAllowed(s.Host) {
		t.Fatal("editor did not revoke remote execution")
	}
	ed.monitor = true
	if !a.saveEditorFields(ed, "") || !execAllowed(s.Host) {
		t.Fatal("editor did not restore remote execution")
	}
	if q.file.latest != nil {
		t.Error("permission round trip did not invalidate the queued request")
	}
	if ctx.Err() != context.Canceled {
		t.Error("permission revocation did not cancel the running query context")
	}
	if len(q.file.running) != 1 {
		t.Error("permission change released the SSH slot before it returned")
	}
	close(release)
	platform.until(t, "revoked request leaves its slot", func() bool { return len(q.file.running) == 0 })
	readOnlyQueryEmpty(t, started)
}
