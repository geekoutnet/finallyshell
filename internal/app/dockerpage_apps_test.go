package app

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/appstore"
	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

func dockerAppsTest(t *testing.T) (*App, *Session, *fakePlatform, *ui.Tester, <-chan dockerActionCall) {
	t.Helper()
	a, p, _, _ := dockerApp(t, demoDocker())
	s := a.sessions[0]
	cat, err := appstore.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	engine := &s.overview.docker.d
	engine.Containers = nil
	s.docker.compose = dockerComposePage{client: s.client, read: true, cli: monitor.ComposeCLI{Engine: monitor.CmdOf(engine), Flavor: monitor.ComposeV2}}
	redis := cat.App("redis")
	project := monitor.ComposeProject{Compose: monitor.Compose{Project: "test-redis", Dir: "/opt/compose/test-redis", Files: []string{appstore.ComposeFile}}, Total: 1}
	project.Services = []monitor.Container{{ID: "abc123", Project: project.Project, Name: "test-redis", Service: "redis", Status: "exited", Ports: []monitor.PortBinding{{HostPort: 6379, Proto: "tcp"}}}}
	row := dockerInstalledApp{redis, appstore.Installed{ID: "redis", Name: project.Project, Version: "7.4", Marker: "test-marker", Params: map[string]string{"REDIS_PORT": "6379"}, Secrets: []string{"REDIS_PASSWORD"}}, project}
	s.docker.apps = dockerAppsPage{client: s.client, catalog: cat, rows: []dockerInstalledApp{row}, read: true, at: time.Now(), engineAt: s.overview.docker.at}
	calls := make(chan dockerActionCall, 8)
	s.overview.docker.run = func(ctx context.Context, _ *ssh.Client, script string, progress func(string)) (string, error) {
		if strings.Contains(script, "'version'") || strings.Contains(script, "timedatectl") || strings.Contains(script, "find /opt/compose") {
			return "", nil
		}
		if strings.Contains(script, "'ls' '-a'") {
			return "[]", nil
		}
		call := dockerActionCall{script: script, reply: make(chan string, 1), progress: progress}
		calls <- call
		select {
		case out := <-call.reply:
			if out == "failure" {
				return out, &monitor.DockerExit{Status: 1}
			}
			return out, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	a.openPanelTab(s, tabDocker)
	a.openDockerPage(s, dockerSecApps)
	tt := ui.NewTester(a.View, 1280, 820)
	p.tt = tt
	tt.Frame()
	tt.Frame()
	return a, s, p, tt, calls
}

func TestDockerAppStoreActions(t *testing.T) {
	a, s, p, tt, calls := dockerAppsTest(t)
	wantTexts(t, tt, "store", "Redis", locales.DockerAppInstall(), locales.DockerAppStore())
	composeClickButton(t, tt, locales.DockerAppInstall())
	if s.docker.apps.install == nil {
		t.Fatal("install form did not open")
	}
	s.docker.apps.install.in.Values["REDIS_PASSWORD"] = ""
	tt.Frame()
	button, _ := tt.AccessByRole(ui.RoleButton, locales.DockerAppInstall())
	if !button.Disabled || !tt.HasText(locales.DockerAppInvalid("Password")) {
		t.Fatalf("invalid field remained actionable: %v %q", button.Disabled, tt.Texts())
	}
	composeClickButton(t, tt, locales.Cancel())
	s.docker.apps.mode = 1
	tt.Frame()
	row := s.docker.apps.rows[0]
	tt.RightClickAt(rowCenter(t, tt, row.project.Project))
	tt.Frame()
	wantTexts(t, tt, "disabled state", locales.DockerAppNeedsRunning())
	tt.ClickAt(3, 3)
	tt.Frame()
	a.dockerAppOpenDialog(s, row, string(monitor.ComposeUp))
	tt.Frame()
	composeClickButton(t, tt, locales.Close())
	select {
	case <-calls:
		t.Fatal("canceled action ran a command")
	default:
	}
	a.dockerAppOpenDialog(s, row, string(monitor.ComposeUp))
	tt.Frame()
	composeClickButton(t, tt, locales.DockerStart())
	call := waitDockerAction(t, calls, "'-p' 'test-redis' '-f' 'compose.yaml' 'up' '-d'")
	call.reply <- "failure"
	p.until(t, "app action error", func() bool { return s.docker.apps.job != nil && s.docker.apps.job.work.work.view.done })
	if !tt.HasText("failure") || !tt.HasText(locales.DockerAppFailure("exit status 1")) {
		t.Fatalf("action error missing: %q", tt.Texts())
	}
}

func TestDockerAppImportedInstallReview(t *testing.T) {
	a, s, p, tt, calls := dockerAppsTest(t)
	const source = "local-catalog"
	const secret = "synthetic-password-78264510"
	imported := *s.docker.apps.catalog.App("redis")
	imported.Source = source
	imported.Compose = strings.ReplaceAll(imported.Compose, "${REDIS_PASSWORD}", secret)
	remoteFiles := &fakeComposeFiles{files: make(map[string]string)}
	s.docker.compose.files = remoteFiles
	a.network.api = &fakeNetwork{}
	a.dockerAppOpenInstall(s, &imported, "test")
	form := s.docker.apps.install
	form.in.Values["REDIS_PORT"] = "16379"
	form.in.Values["REDIS_PASSWORD"] = secret
	tt.Frame()
	wantTexts(t, tt, "imported install", "External catalog · "+source)
	composeClickButton(t, tt, "Review deployment")
	p.until(t, "install review", func() bool { return tt.HasText("Trust source and install") })
	if tt.HasText(secret) || remoteFiles.made {
		t.Fatal("review showed a password by default or wrote project files")
	}
	select {
	case <-calls:
		t.Fatal("review ran a Docker command")
	default:
	}
	clickNamed(t, tt, "Show Compose files (may contain secrets)")
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), secret) {
		t.Fatal("requested Compose preview did not show the rendered file")
	}
	_, rendered, reason := form.render()
	if reason != "" {
		t.Fatal(reason)
	}
	// The reviewed files are pinned even if input state changes before the
	// confirm callback runs.
	form.in.Values["REDIS_PORT"] = "16380"
	composeClickButton(t, tt, "Trust source and install")
	call := waitDockerAction(t, calls, "'network' 'inspect'")
	call.reply <- ""
	call = waitDockerAction(t, calls, "'config'")
	call.reply <- ""
	call = waitDockerAction(t, calls, "'up' '-d'")
	if call.progress != nil {
		t.Fatal("external deployment exposed a progress log")
	}
	call.reply <- secret
	p.until(t, "external deployment", func() bool { return s.docker.apps.job != nil && s.docker.apps.job.work.work.view.done })
	if s.docker.apps.job.work.work.view.output != "" || tt.HasText(secret) {
		t.Fatal("external deployment exposed unfiltered output")
	}
	file := composeDefaultDir(form.in.Name) + "/" + appstore.ComposeFile
	if remoteFiles.files[file] != string(rendered.Files[appstore.ComposeFile]) {
		t.Fatal("deployment did not write the reviewed Compose file")
	}
	if remoteFiles.files[composeDefaultDir(form.in.Name)+"/"+appstore.EnvFile] != rendered.Env {
		t.Fatal("deployment did not write the environment paired with the reviewed files")
	}
}

func TestDockerAppRestoreConfirmation(t *testing.T) {
	a, s, _, tt, calls := dockerAppsTest(t)
	row := s.docker.apps.rows[0]
	a.dockerAppOpenDialog(s, row, "restore")
	dialog := s.docker.apps.dialog
	dialog.file = "demo.tar.gz"
	tt.Frame()
	wantTexts(t, tt, "archive restore", locales.DockerAppRestoreText(dialog.file, row.project.Project), locales.DockerAppArchiveRestoreWarning())
	if button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerAppRestore()); ok && !button.Disabled {
		t.Fatal("restore is available before acknowledging the archive")
	}
	a.dockerAppBackupJob(s, dialog)
	if s.docker.apps.job != nil {
		t.Fatal("unconfirmed restore started a job")
	}
	clickNamed(t, tt, locales.DockerAppTrustRestore())
	composeClickButton(t, tt, locales.DockerAppRestore())
	call := waitDockerAction(t, calls, "FS_APP_RESTORE")
	if beforeBackup, snapshot := strings.Index(call.script, "env -u TAR_OPTIONS tar"), strings.Index(call.script, "python3 -I -"); snapshot < 0 || beforeBackup < snapshot {
		t.Fatal("pre-restore backup is not gated by archive validation")
	}
	call.reply <- ""
}

func TestDockerAppPortConflict(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:8000", "0.0.0.0:8000", "[::]:8000"} {
		socket := monitor.Socket{Proto: "tcp", State: "LISTEN", Local: netip.MustParseAddrPort(addr)}
		if port := dockerAppPortConflict([]int{8000}, []monitor.Socket{socket}, nil); port != 8000 {
			t.Errorf("missed %s", addr)
		}
	}
	ct := monitor.Container{Ports: []monitor.PortBinding{{HostPort: 8000}}}
	if port := dockerAppPortConflict([]int{8000}, nil, []monitor.Container{ct}); port != 8000 {
		t.Fatal("missed Docker binding")
	}
}

func TestDockerAppStoreScreenshots(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		for _, appearance := range []config.Appearance{config.AppearanceLight, config.AppearanceDark} {
			for _, size := range [][2]int{{1280, 820}, {900, 600}} {
				name := fmt.Sprintf("%s-%s-%dx%d", lang, appearance, size[0], size[1])
				t.Run(name, func(t *testing.T) {
					a, s, _, tt, _ := dockerAppsTest(t)
					a.setLanguage(lang)
					t.Cleanup(func() { a.setLanguage("en") })
					a.settings.Appearance = appearance
					tt.SetDark(appearance == config.AppearanceDark)
					tt.SetSize(size[0], size[1])
					tt.Frame()
					tt.Frame()
					saveShot(t, tt, "store-"+name+".png")
					page := &s.docker.apps
					a.dockerAppOpenInstall(s, page.catalog.App("redis"), page.catalog.Version)
					tt.Frame()
					tt.Frame()
					saveShot(t, tt, "install-"+name+".png")
					page.install, page.mode = nil, 1
					tt.Frame()
					tt.Frame()
					saveShot(t, tt, "installed-"+name+".png")
				})
			}
		}
	}
}
