package app

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"golang.org/x/crypto/ssh"
)

const siteTLSProbeHost = "probe.example.test"

const (
	siteTLSProbeLocal = iota
	siteTLSProbeSSH
)

func TestSiteTLSProbeBlocksModeSwitchUntilBothRunnersReturn(t *testing.T) {
	for _, tc := range []struct {
		name        string
		firstReturn int
		afterCancel string
	}{
		{name: "closed with local blocked", firstReturn: siteTLSProbeSSH, afterCancel: "close"},
		{name: "replaced with SSH blocked", firstReturn: siteTLSProbeLocal, afterCancel: "replace"},
		{name: "current dialog with SSH blocked", firstReturn: siteTLSProbeLocal},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, platform, s, dialog := siteTLSProbeFixture(t)
			synctest.Test(t, func(t *testing.T) {
				page := &s.server.sites
				started := make(chan context.Context, 2)
				release := [2]chan struct{}{make(chan struct{}, 1), make(chan struct{}, 1)}
				defer close(release[0])
				defer close(release[1])
				fakeSiteTLSProbe(page, func(ctx context.Context, side int) {
					started <- ctx
					// Cancellation alone does not make this runner return.
					<-release[side]
				})
				a.siteTLSProbe(s, dialog, siteTLSProbeHost)
				synctest.Wait()
				if len(started) != 2 || !dialog.busy || dialog.cancel == nil {
					t.Fatal("the legacy dialog did not start both probes")
				}
				// The busy dialog's Cancel button invokes this without clearing the slot.
				dialog.cancel()
				switch tc.afterCancel {
				case "close":
					page.dialog = nil
				case "replace":
					page.dialog = &systemDialog{client: s.client, output: "replacement"}
				}
				current := page.dialog
				for range 2 {
					if err := (<-started).Err(); err != context.Canceled {
						t.Fatalf("probe context error = %v, want cancellation", err)
					}
				}
				drainSiteTLSProbePosts(platform)
				if a.setSiteReadOnly(s, true) || page.readOnly {
					t.Fatal("cancelling the dialog allowed read-only mode before either runner returned")
				}
				release[tc.firstReturn] <- struct{}{}
				drainSiteTLSProbePosts(platform)
				if a.setSiteReadOnly(s, true) || page.readOnly {
					t.Fatal("read-only mode was allowed while one runner was still blocked")
				}
				release[1-tc.firstReturn] <- struct{}{}
				drainSiteTLSProbePosts(platform)
				if page.dialog != current || tc.afterCancel == "replace" && current.output != "replacement" {
					t.Fatal("stale probe results changed the dialog slot or the replacement")
				}
				if dialog.output != "" || current != dialog && dialog.done {
					t.Errorf("canceled dialog received stale probe results: %q", dialog.output)
				}
				if current == dialog && (dialog.busy || dialog.cancel != nil) {
					t.Error("the current dialog did not clear its busy state and cancel handler after both runners returned")
				}
				if !a.setSiteReadOnly(s, true) || !page.readOnly {
					t.Fatal("read-only mode was still blocked after both runners returned")
				}
			})
		})
	}
}

func TestSiteTLSProbeRejectsInvalidDialog(t *testing.T) {
	for _, state := range []string{"read-only", "replaced", "previous SSH client"} {
		t.Run(state, func(t *testing.T) {
			a, platform, s, dialog := siteTLSProbeFixture(t)
			synctest.Test(t, func(t *testing.T) {
				page := &s.server.sites
				switch state {
				case "read-only":
					if !a.setSiteReadOnly(s, true) {
						t.Fatal("could not enter read-only mode")
					}
					page.dialog = dialog // Still current, so only the mode should reject it.
				case "replaced":
					page.dialog = &systemDialog{client: s.client}
				case "previous SSH client":
					dialog.client = &ssh.Client{}
				}
				started := make(chan struct{}, 2)
				fakeSiteTLSProbe(page, func(context.Context, int) { started <- struct{}{} })
				a.siteTLSProbe(s, dialog, siteTLSProbeHost)
				drainSiteTLSProbePosts(platform)
				if calls := len(started); calls != 0 || dialog.busy || dialog.done || dialog.cancel != nil {
					t.Fatalf("invalid dialog started probing: runner calls = %d", calls)
				}
			})
		})
	}
}

func TestSiteTLSProbePublishesOnlyForCurrentScope(t *testing.T) {
	for _, state := range []string{"current session", "canceled session", "canceled from dialog after queue"} {
		t.Run(state, func(t *testing.T) {
			a, platform, s, dialog := siteTLSProbeFixture(t)
			synctest.Test(t, func(t *testing.T) {
				page := &s.server.sites
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				s.ctx = ctx
				fakeSiteTLSProbe(page, func(context.Context, int) {})
				a.siteTLSProbe(s, dialog, siteTLSProbeHost)
				synctest.Wait()
				if len(platform.posts) != 1 {
					t.Fatal("both runners should have returned and queued the UI callback")
				}
				switch state {
				case "canceled session":
					cancel()
				case "canceled from dialog after queue":
					dialog.cancel()
				}
				drainSiteTLSProbePosts(platform)
				if state == "canceled from dialog after queue" {
					if dialog.output != "" {
						t.Errorf("results queued before user cancellation were published: %q", dialog.output)
					}
					if page.dialog != dialog || dialog.busy || dialog.cancel != nil {
						t.Error("the canceled dialog should remain open without a busy state or cancel handler")
					}
					if !a.setSiteReadOnly(s, true) {
						t.Error("the canceled probe still blocked switching after its UI callback ran")
					}
					return
				}
				if state == "canceled session" {
					if dialog.done || dialog.output != "" {
						t.Fatal("a canceled session received results despite retaining the same dialog")
					}
					return
				}
				if !dialog.done || dialog.busy || dialog.target != siteTLSProbeHost+":443" {
					t.Fatal("the current dialog did not complete normally")
				}
				for _, want := range []string{locales.CertFromServer(), "server.example.test", locales.CertFromComputer(), "computer.example.test", locales.CertVerified()} {
					if !strings.Contains(dialog.output, want) {
						t.Errorf("probe output = %q, want %q", dialog.output, want)
					}
				}
			})
		})
	}
}

func TestSiteTLSProbePublishesTimeout(t *testing.T) {
	a, platform, s, dialog := siteTLSProbeFixture(t)
	synctest.Test(t, func(t *testing.T) {
		page := &s.server.sites
		finished := make(chan error, 2)
		waitForTimeout := func(ctx context.Context) error {
			<-ctx.Done()
			err := ctx.Err()
			finished <- err
			return err
		}
		page.localTLS = func(ctx context.Context, _ string) (monitor.Certificate, error) {
			return monitor.Certificate{}, waitForTimeout(ctx)
		}
		page.read = func(ctx context.Context, _ string, _ io.Reader, _ func(string)) (string, string, error) {
			return "", "", waitForTimeout(ctx)
		}
		a.siteTLSProbe(s, dialog, siteTLSProbeHost)
		for range 2 {
			if err := <-finished; err != context.DeadlineExceeded {
				t.Fatalf("probe context error = %v, want a deadline exceeded error", err)
			}
		}
		drainSiteTLSProbePosts(platform)
		if !dialog.done || dialog.busy || strings.Count(dialog.output, context.DeadlineExceeded.Error()) != 2 {
			t.Fatalf("both timeout results should be shown in the finished dialog, got %q", dialog.output)
		}
	})
}

func siteTLSProbeFixture(t *testing.T) (*App, *fakePlatform, *Session, *systemDialog) {
	t.Helper()
	a, platform := testApp(t)
	s := demoSession(a, "certificate probe", "192.0.2.50")
	s.client = &ssh.Client{}
	a.syncSiteSession(s)
	a.siteCheckDomain(s, siteTLSProbeHost)
	return a, platform, s, s.server.sites.dialog
}

func fakeSiteTLSProbe(page *serverSitesPage, run func(context.Context, int)) {
	page.localTLS = func(ctx context.Context, _ string) (monitor.Certificate, error) {
		run(ctx, siteTLSProbeLocal)
		return monitor.Certificate{Subject: "CN=computer.example.test", NotAfter: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)}, nil
	}
	page.read = func(ctx context.Context, _ string, _ io.Reader, _ func(string)) (string, string, error) {
		run(ctx, siteTLSProbeSSH)
		return "subject=CN = server.example.test\nnotBefore=Nov 1 00:00:00 2026 GMT\nnotAfter=Dec 31 00:00:00 2026 GMT\n", "", nil
	}
}

func drainSiteTLSProbePosts(platform *fakePlatform) {
	synctest.Wait()
	for len(platform.posts) != 0 {
		(<-platform.posts)()
	}
}
