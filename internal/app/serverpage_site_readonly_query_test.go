package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/monitor"
	"golang.org/x/crypto/ssh"
)

var readOnlyQueryProcess = monitor.NginxProcess{PID: 421, StartTicks: 383, Executable: "/opt/nginx/sbin/nginx", MountNamespace: "mnt:[4026531841]"}

type readOnlyQueryAnswer struct {
	status siteReadOnlyQueryStatus
	value  string
}

func readOnlyQueryReceive[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for the query")
		var zero T
		return zero
	}
}

func readOnlyQueryEmpty[T any](t *testing.T, events <-chan T) {
	t.Helper()
	if len(events) != 0 {
		t.Error("unexpected query event")
	}
}

func readOnlyQueryFrame(text string) string {
	return fmt.Sprintf("NGINX_MANUAL_PREVIEW_V1 %d\n%s", len(text), text)
}

func readOnlyQueryHintFrame(path string) string {
	return fmt.Sprintf("NGINX_SYSTEMD_HINT_V1 %d\n%s", len(path), path)
}

func selectReadOnlyQueryProcess(t *testing.T, a *App, s *Session, process monitor.NginxProcess) {
	t.Helper()
	s.server.sites.applySiteProcessScan(monitor.NginxProcessScan{Processes: []monitor.NginxProcess{process}})
	if !a.selectSiteProcess(s, siteScopeFor(s), process) {
		t.Fatal("could not select process")
	}
}

func TestSiteReadOnlyQueryManualAndHintStaySeparate(t *testing.T) {
	a, platform, s, privilege := siteSelectionFixture(t)
	var q siteReadOnlyQueries
	a.setSiteReadOnly(s, true)
	const path = "/srv/nginx/user-chosen.conf"
	const text = "include /etc/nginx/not-opened/*.conf;\n"
	const candidate = "/etc/nginx/candidate.conf"
	scripts := make(chan string, 8)
	file, hint := make(chan readOnlyQueryAnswer, 2), make(chan readOnlyQueryAnswer, 2)
	fileDone := func(status siteReadOnlyQueryStatus, value string) { file <- readOnlyQueryAnswer{status, value} }
	hintDone := func(status siteReadOnlyQueryStatus, value string) { hint <- readOnlyQueryAnswer{status, value} }
	s.server.sites.read = func(_ context.Context, script string, input io.Reader, progress func(string)) (string, string, error) {
		if input != nil || progress != nil {
			t.Error("read must not stream progress or input")
		}
		scripts <- script
		if strings.Contains(script, "NGINX_MANUAL_PREVIEW_V1") {
			return readOnlyQueryFrame(text), "", nil
		}
		return readOnlyQueryHintFrame(candidate), "", nil
	}
	if !q.readFile(a, s, siteScopeFor(s), path, fileDone) {
		t.Fatal("manual preview needs no process selection")
	}
	if script := readOnlyQueryReceive(t, scripts); !strings.Contains(script, "'"+path+"'") || strings.Contains(script, candidate) {
		t.Fatal("manual preview did not read exactly the explicit path")
	}
	post := readOnlyQueryReceive(t, platform.posts)
	readOnlyQueryEmpty(t, file)
	post()
	if got := readOnlyQueryReceive(t, file); got != (readOnlyQueryAnswer{siteReadOnlyQueryOK, text}) {
		t.Fatal("manual preview did not publish its accepted contents")
	}

	selectReadOnlyQueryProcess(t, a, s, readOnlyQueryProcess)
	if !q.readHint(a, s, siteScopeFor(s), hintDone) {
		t.Fatal("selected process was rejected")
	}
	script := readOnlyQueryReceive(t, scripts)
	for _, arg := range []string{"'421'", "'383'", "'/opt/nginx/sbin/nginx'", "'mnt:[4026531841]'"} {
		if !strings.Contains(script, arg) {
			t.Errorf("hint lacks selected identity field %s", arg)
		}
	}
	post = readOnlyQueryReceive(t, platform.posts)
	readOnlyQueryEmpty(t, hint)
	post()
	if got := readOnlyQueryReceive(t, hint); got != (readOnlyQueryAnswer{siteReadOnlyQueryOK, candidate}) {
		t.Fatal("hint did not publish the candidate path alone")
	}
	readOnlyQueryEmpty(t, file)
	readOnlyQueryEmpty(t, scripts)
	readOnlyQueryEmpty(t, privilege)
	page := &s.server.sites
	if page.dialog != nil || page.reading || page.statusPoll.run != nil || s.overview.memory.privilege != nil {
		t.Fatal("queries started a dialog, legacy read, polling or privilege")
	}
}

func TestSiteReadOnlyQueryRejectsNonReadOnlyAndUnselected(t *testing.T) {
	a, platform, s, privilege := siteSelectionFixture(t)
	var q siteReadOnlyQueries
	s.server.sites.read = func(context.Context, string, io.Reader, func(string)) (string, string, error) {
		t.Error("rejected request reached SSH")
		return "", "", nil
	}
	done := func(siteReadOnlyQueryStatus, string) { t.Error("rejected request published a result") }
	legacy := siteScopeFor(s)
	if q.readFile(a, s, legacy, "/etc/nginx/user.conf", done) || q.readHint(a, s, legacy, done) {
		t.Fatal("legacy mode accepted a read-only query")
	}
	a.setSiteReadOnly(s, true)
	if q.readFile(a, s, legacy, "/etc/nginx/user.conf", done) || q.readHint(a, s, siteScopeFor(s), done) {
		t.Fatal("a stale mode or an unselected process was accepted")
	}
	if q.readFile(a, s, siteScopeFor(s), "", done) {
		t.Fatal("a missing explicit path was accepted")
	}
	selectReadOnlyQueryProcess(t, a, s, monitor.NginxProcess{PID: 421})
	if q.readHint(a, s, siteScopeFor(s), done) {
		t.Fatal("an incomplete selected identity was accepted")
	}
	selectReadOnlyQueryProcess(t, a, s, readOnlyQueryProcess)
	s.Host.NoMonitor = true
	if q.readFile(a, s, siteScopeFor(s), "/etc/nginx/user.conf", done) || q.readHint(a, s, siteScopeFor(s), done) {
		t.Fatal("disabling remote execution did not gate read-only queries")
	}
	readOnlyQueryEmpty(t, platform.posts)
	readOnlyQueryEmpty(t, privilege)
}

func TestSiteReadOnlyQueryReturnsFixedFailureStatuses(t *testing.T) {
	for _, tc := range []struct {
		name, stdout, stderr string
		err                  error
		hint                 bool
		want                 siteReadOnlyQueryStatus
	}{
		{name: "manual tool unavailable", stdout: "NGINX_MANUAL_PREVIEW_V1 unavailable\n", want: siteReadOnlyQueryUnavailable},
		{name: "manual diagnostics", stdout: readOnlyQueryFrame("# private diagnostics\n"), stderr: "private stderr", err: errors.New("private SSH error"), want: siteReadOnlyQueryFailed},
		{name: "manual sensitive contents", stdout: readOnlyQueryFrame("proxy_set_header Authorization private;\n"), want: siteReadOnlyQueryFailed},
		{name: "hint tool unavailable", err: errors.New("private SSH error"), stderr: "private stderr", stdout: "/might-be-private.conf\n", hint: true, want: siteReadOnlyQueryUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, platform, s, privilege := siteSelectionFixture(t)
			var q siteReadOnlyQueries
			a.setSiteReadOnly(s, true)
			s.server.sites.read = func(context.Context, string, io.Reader, func(string)) (string, string, error) {
				return tc.stdout, tc.stderr, tc.err
			}
			answers := make(chan readOnlyQueryAnswer, 1)
			done := func(status siteReadOnlyQueryStatus, value string) { answers <- readOnlyQueryAnswer{status, value} }
			var accepted bool
			if tc.hint {
				selectReadOnlyQueryProcess(t, a, s, readOnlyQueryProcess)
				accepted = q.readHint(a, s, siteScopeFor(s), done)
			} else {
				accepted = q.readFile(a, s, siteScopeFor(s), "/etc/nginx/user.conf", done)
			}
			if !accepted {
				t.Fatal("request was not accepted")
			}
			readOnlyQueryReceive(t, platform.posts)()
			if got := readOnlyQueryReceive(t, answers); got != (readOnlyQueryAnswer{status: tc.want}) {
				t.Errorf("expected fixed status %v and no payload", tc.want)
			}
			readOnlyQueryEmpty(t, privilege)
		})
	}
}

func TestSiteReadOnlyQueryRetainsOnlyLatestRequestPerKind(t *testing.T) {
	a, platform, s, _ := siteSelectionFixture(t)
	var q siteReadOnlyQueries
	a.setSiteReadOnly(s, true)
	selectReadOnlyQueryProcess(t, a, s, readOnlyQueryProcess)
	scope := siteScopeFor(s)
	type call struct {
		script string
		reply  chan string
	}
	calls := make(chan call, 16)
	s.server.sites.read = func(_ context.Context, script string, _ io.Reader, _ func(string)) (string, string, error) {
		// Model NewSession blocking even after context cancellation.
		reply := make(chan string, 1)
		calls <- call{script, reply}
		select {
		case out := <-reply:
			return out, "", nil
		case <-t.Context().Done():
			return "", "", t.Context().Err()
		}
	}
	stale := func(siteReadOnlyQueryStatus, string) { t.Error("superseded callback ran") }
	answers := make(chan readOnlyQueryAnswer, 2)
	latest := func(status siteReadOnlyQueryStatus, value string) { answers <- readOnlyQueryAnswer{status, value} }
	if !q.readFile(a, s, scope, "/etc/nginx/first.conf", stale) {
		t.Fatal("first manual query was rejected")
	}
	firstFile := readOnlyQueryReceive(t, calls)
	if !q.readHint(a, s, scope, stale) {
		t.Fatal("hint was blocked by a different kind of query")
	}
	firstHint := readOnlyQueryReceive(t, calls)
	// Leaving and returning to the view cannot bypass the blocked SSH slots.
	q.invalidate()
	for range 8 {
		if !q.readFile(a, s, scope, "/etc/nginx/ignored.conf", stale) || !q.readHint(a, s, scope, stale) {
			t.Fatal("explicit replacement was rejected")
		}
	}
	if !q.readFile(a, s, scope, "/etc/nginx/latest.conf", latest) || !q.readHint(a, s, scope, latest) {
		t.Fatal("latest replacements were rejected")
	}
	readOnlyQueryEmpty(t, calls)
	// Changing the hook here must not change the runner captured by either request.
	s.server.sites.read = func(context.Context, string, io.Reader, func(string)) (string, string, error) {
		t.Error("started a queued request with a runner other than the one it captured")
		return "", "", errors.New("unexpected runner")
	}
	firstFile.reply <- readOnlyQueryFrame("# discarded\n")
	readOnlyQueryReceive(t, platform.posts)()
	lastFile := readOnlyQueryReceive(t, calls)
	if !strings.Contains(lastFile.script, "'/etc/nginx/latest.conf'") {
		t.Fatal("did not keep the newest explicit manual request")
	}
	firstHint.reply <- readOnlyQueryHintFrame("/etc/nginx/discarded.conf")
	readOnlyQueryReceive(t, platform.posts)()
	lastHint := readOnlyQueryReceive(t, calls)
	if lastHint.script != firstHint.script {
		t.Fatal("replacement hint did not retain the selected identity")
	}
	lastFile.reply <- readOnlyQueryFrame("# latest\n")
	readOnlyQueryReceive(t, platform.posts)()
	lastHint.reply <- readOnlyQueryHintFrame("/etc/nginx/latest-hint.conf")
	readOnlyQueryReceive(t, platform.posts)()
	for _, want := range []string{"# latest\n", "/etc/nginx/latest-hint.conf"} {
		if got := readOnlyQueryReceive(t, answers); got != (readOnlyQueryAnswer{siteReadOnlyQueryOK, want}) {
			t.Fatal("did not publish the latest request")
		}
	}
	readOnlyQueryEmpty(t, calls)
}

func TestSiteReadOnlyQueryDropsExpiredResultsAndPendingWork(t *testing.T) {
	for _, tc := range []struct {
		reason string
		queued bool
	}{
		{"instance replaced", false}, {"instance replaced", true},
		{"mode round trip", false}, {"mode round trip", true},
		{"connection ended", false},
		{"execution revoked", false},
		{"view left", true},
	} {
		t.Run(fmt.Sprintf("%s/queued=%t", tc.reason, tc.queued), func(t *testing.T) {
			a, platform, s, _ := siteSelectionFixture(t)
			var q siteReadOnlyQueries
			a.setSiteReadOnly(s, true)
			s.ctx, s.cancel = context.WithCancel(t.Context())
			selectReadOnlyQueryProcess(t, a, s, readOnlyQueryProcess)
			calls := make(chan string, 4)
			s.server.sites.read = func(_ context.Context, script string, _ io.Reader, _ func(string)) (string, string, error) {
				calls <- script
				return readOnlyQueryHintFrame("/etc/nginx/stale.conf"), "", nil
			}
			done := func(siteReadOnlyQueryStatus, string) { t.Error("obsolete result was published") }
			scope := siteScopeFor(s)
			if !q.readHint(a, s, scope, done) {
				t.Fatal("initial hint was rejected")
			}
			readOnlyQueryReceive(t, calls)
			post := readOnlyQueryReceive(t, platform.posts)
			if tc.queued && !q.readHint(a, s, scope, done) {
				t.Fatal("queued hint was rejected")
			}
			switch tc.reason {
			case "instance replaced":
				replacement := readOnlyQueryProcess
				replacement.StartTicks++
				selectReadOnlyQueryProcess(t, a, s, replacement)
			case "mode round trip":
				a.setSiteReadOnly(s, false)
				a.setSiteReadOnly(s, true)
				selectReadOnlyQueryProcess(t, a, s, readOnlyQueryProcess)
			case "connection ended":
				s.cancel()
			case "execution revoked":
				s.Host.NoMonitor = true
			case "view left":
				q.invalidate()
			}
			post()
			if q.hint.latest != nil || len(q.hint.running) != 0 {
				t.Fatal("obsolete work was left queued or dispatched again")
			}
			readOnlyQueryEmpty(t, calls)
		})
	}
}

func TestSiteReadOnlyQueryReconnectDoesNotWaitForOldChannel(t *testing.T) {
	a, platform, s, _ := siteSelectionFixture(t)
	var q siteReadOnlyQueries
	a.setSiteReadOnly(s, true)
	oldStarted, release := make(chan struct{}), make(chan struct{})
	s.server.sites.read = func(context.Context, string, io.Reader, func(string)) (string, string, error) {
		close(oldStarted)
		select {
		case <-release:
		case <-t.Context().Done():
		}
		return readOnlyQueryFrame("# old\n"), "", nil
	}
	oldScope := siteScopeFor(s)
	if !q.readFile(a, s, oldScope, "/etc/nginx/old.conf", func(siteReadOnlyQueryStatus, string) {
		t.Error("old connection published after reconnect")
	}) {
		t.Fatal("first request was rejected")
	}
	readOnlyQueryReceive(t, oldStarted)

	s.client = &ssh.Client{}
	a.syncSiteSession(s)
	s.server.sites.read = func(context.Context, string, io.Reader, func(string)) (string, string, error) {
		return readOnlyQueryFrame("# current\n"), "", nil
	}
	answer := make(chan readOnlyQueryAnswer, 1)
	if !q.readFile(a, s, siteScopeFor(s), "/etc/nginx/current.conf", func(status siteReadOnlyQueryStatus, value string) {
		answer <- readOnlyQueryAnswer{status, value}
	}) {
		t.Fatal("request for new connection was rejected")
	}
	readOnlyQueryReceive(t, platform.posts)()
	if got := readOnlyQueryReceive(t, answer); got != (readOnlyQueryAnswer{siteReadOnlyQueryOK, "# current\n"}) {
		t.Fatal("latest connection did not publish independently")
	}
	close(release)
	readOnlyQueryReceive(t, platform.posts)()
}
