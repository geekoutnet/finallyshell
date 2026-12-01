package app

import (
	"context"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"finallyshell/internal/appstore"
	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"golang.org/x/crypto/ssh"
)

const dockerAppCatalogFixturePath = "../appstore/testdata/catalog"

func dockerAppCatalogFixture(t *testing.T) *appstore.Catalog {
	t.Helper()
	catalog, err := appstore.Load(os.DirFS(dockerAppCatalogFixturePath), ".", "test-catalog")
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func dockerAppsTest(t *testing.T, prepare ...func(*App)) (*App, *Session, *fakePlatform, *ui.Tester, <-chan dockerActionCall) {
	t.Helper()
	a, p, _, _ := dockerApp(t, demoDocker())
	for _, fn := range prepare {
		fn(a)
	}
	s := a.sessions[0]
	cat := dockerAppCatalogFixture(t)
	engine := &s.overview.docker.d
	engine.Containers = nil
	engineCmd := monitor.CmdOf(engine)
	s.docker.compose = dockerComposePage{client: s.client, read: true, cli: monitor.ComposeCLI{Engine: engineCmd, Flavor: monitor.ComposeV2}}
	redis := cat.App("redis")
	project := monitor.ComposeProject{Compose: monitor.Compose{Project: "test-redis", Dir: "/opt/compose/test-redis", Files: []string{appstore.ComposeFile}}, Total: 1}
	project.Services = []monitor.Container{{ID: "abc123", Project: project.Project, Name: "test-redis", Service: "redis", Status: "exited", Ports: []monitor.PortBinding{{HostPort: 6379, Proto: "tcp"}}}}
	row := dockerInstalledApp{redis, appstore.Installed{ID: "redis", Name: project.Project, Version: redis.DefaultVersion(), Source: redis.Source, Marker: "test-marker", Params: map[string]string{"REDIS_PORT": "6379"}, Secrets: []string{"REDIS_PASSWORD"}}, project}
	s.docker.apps = dockerAppsPage{client: s.client, imports: []*appstore.Catalog{cat}, rows: []dockerInstalledApp{row}, read: true, at: time.Now(), engineAt: s.overview.docker.at}
	calls := make(chan dockerActionCall, 8)
	s.overview.docker.run = func(ctx context.Context, _ *ssh.Client, script string, progress func(string)) (string, error) {
		if script == engineCmd.LocalEngine() {
			return "local", nil
		}
		if script == engineCmd.GPUScript() {
			return "", nil
		}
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

func TestDockerAppStoreWithoutCatalogs(t *testing.T) {
	a, s, p, tt, _ := dockerAppsTest(t)
	a.refreshDockerApps(s)
	p.until(t, "empty store refresh", func() bool { return !s.docker.apps.reading })
	wantTexts(t, tt, "empty store", "No application catalogs. Import a folder or ZIP file to get started.")
	if tt.HasText("Redis") {
		t.Error("the store listed a bundled application")
	}
	p.folder = dockerAppCatalogFixturePath
	clickNamed(t, tt, locales.DockerAppImport())
	if err := tt.ChooseMenuItem(locales.DockerAppImportFolder()); err != nil {
		t.Fatal(err)
	}
	p.until(t, "imported catalog displayed", func() bool { return !s.docker.apps.importing && !s.docker.apps.reading && tt.HasText("Redis") })
	if len(s.docker.apps.imports) != 1 {
		t.Fatal("import did not populate the store")
	}
}

func TestDockerAppDiscoversLegacyManifestWithoutMatchingSource(t *testing.T) {
	for _, tc := range []struct {
		name, source      string
		imported, labeled bool
	}{
		{name: "no catalogs"},
		{name: "legacy source with same ID", imported: true},
		{name: "different source with same ID", source: "another-source", imported: true},
		{name: "recorded version with stale container label", labeled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s, p, tt, _ := dockerAppsTest(t)
			if tc.imported {
				if _, err := appstore.Import(config.AppCatalogsDir(), dockerAppCatalogFixturePath, false); err != nil {
					t.Fatal(err)
				}
			}
			const manifestPath = "/opt/compose/old-cache/.finallyshell-app.json"
			manifest := `{"id":"redis","name":"old-cache","version":"6.2-original","marker":"old-marker","source":"` + tc.source + `"}`
			if tc.labeled {
				s.overview.docker.d.Containers = []monitor.Container{{Project: "old-cache", ComposeDir: "/opt/compose/old-cache", ComposeFiles: "/opt/compose/old-cache/compose.yaml", Status: "exited",
					Labels: map[string]string{appstore.LabelApp: "redis", appstore.LabelVersion: "5.0-stale"}}}
			}
			s.overview.docker.run = func(_ context.Context, _ *ssh.Client, script string, _ func(string)) (string, error) {
				switch {
				case strings.Contains(script, "find /opt/compose"):
					return manifestPath + "\n", nil
				case strings.Contains(script, manifestPath):
					return manifest, nil
				default:
					return "", nil
				}
			}
			s.docker.apps.mode = 1
			a.refreshDockerApps(s)
			p.until(t, "legacy manifest discovery", func() bool { return !s.docker.apps.reading })
			if tc.imported && len(s.docker.apps.imports) != 1 {
				t.Fatal("same-ID catalog was not loaded")
			}
			rows := s.docker.apps.rows
			if len(rows) != 1 || rows[0].app != nil || rows[0].info.Name != "old-cache" || rows[0].info.Version != "6.2-original" || rows[0].info.Marker != "old-marker" {
				t.Fatalf("discovered rows: %+v", rows)
			}
			status := locales.DockerAppUndeployed()
			if tc.labeled {
				status = locales.DockerAppStopped()
			}
			wantTexts(t, tt, "legacy app", "old-cache", "redis · 6.2-original · "+status)
			composeClickButton(t, tt, locales.DockerAppDetails())
			wantTexts(t, tt, "legacy details", "/opt/compose/old-cache")
		})
	}
}

func TestDockerAppLegacyManagement(t *testing.T) {
	a, s, p, tt, calls := dockerAppsTest(t)
	const project, dir = "test-redis", "/opt/compose/test-redis"
	manifestPath := dir + "/" + appstore.ManifestFile
	manifest := `{"id":"redis","name":"test-redis","version":"6.2-original","marker":"legacy-marker","dependencies":[{"Project":"legacy-db","Directory":"/opt/compose/legacy-db","Kind":"postgres","Database":"legacy_app","User":"legacy_user"}]}`
	run := s.overview.docker.run
	var archived atomic.Bool
	s.overview.docker.run = func(ctx context.Context, client *ssh.Client, script string, progress func(string)) (string, error) {
		switch {
		case strings.Contains(script, "find /opt/compose"):
			if archived.Load() {
				return "", nil
			}
			return manifestPath + "\n", nil
		case strings.Contains(script, manifestPath) && strings.Contains(script, "cat --"):
			if archived.Load() {
				return "", &monitor.DockerExit{Status: 40}
			}
			return manifest, nil
		case strings.Contains(script, "mv -T --no-clobber -- '"+manifestPath+"' '"+manifestPath+".uninstalled-"):
			out, err := run(ctx, client, script, progress)
			if err == nil {
				archived.Store(true)
			}
			return out, err
		}
		return run(ctx, client, script, progress)
	}
	a.readDocker = func(context.Context, *ssh.Client) (monitor.Docker, error) {
		return monitor.Docker{Tool: "docker", State: monitor.DockerOK}, nil
	}
	page := &s.docker.apps
	page.mode = 1
	a.refreshDockerApps(s)
	p.until(t, "legacy project discovered", func() bool { return !page.reading })
	if len(page.imports) != 0 || len(page.rows) != 1 || page.rows[0].app != nil || page.rows[0].info.Source != "" ||
		page.rows[0].project.Project != project || page.rows[0].project.Dir != dir {
		t.Fatalf("legacy projects without a catalog: %+v", page.rows)
	}
	row := page.rows[0]
	waitJob := func() {
		t.Helper()
		p.until(t, "application job result", func() bool { return page.job != nil && page.job.work.work.view.done })
		if err := page.job.work.work.view.err; err != nil {
			t.Fatal(err)
		}
	}
	compose := func(action monitor.ComposeAction, label string) {
		t.Helper()
		a.dockerAppOpenDialog(s, row, string(action))
		tt.Frame()
		composeClickButton(t, tt, label)
		call := waitDockerAction(t, calls, "cd '"+dir+"'")
		want := "'-p' '" + project + "' '-f' 'compose.yaml' '" + string(action) + "'"
		if !strings.Contains(call.script, want) {
			t.Fatalf("wrong project or action: %s", call.script)
		}
		call.reply <- ""
		waitJob()
		composeClickButton(t, tt, locales.Close())
		p.until(t, "application and Compose refreshed", func() bool { return !page.reading && !s.docker.compose.reading && !s.overview.docker.loading })
	}
	compose(monitor.ComposeUp, locales.DockerStart())
	compose(monitor.ComposeStop, locales.DockerStop())
	compose(monitor.ComposeUp, locales.DockerStart())
	a.dockerAppOpenDialog(s, row, "uninstall")
	d := page.dialog
	d.database = true
	a.dockerAppUninstall(s, d)
	if d.err == nil || d.err.Error() != locales.DockerAppDatabaseOwnershipUnavailable() || page.job != nil || page.dialog != d {
		t.Fatal("dependency cleanup did not fail before creating an uninstall job")
	}
	select {
	case call := <-calls:
		t.Fatalf("refused uninstall sent a command: %s", call.script)
	default:
	}
	d.database = false
	tt.Frame()
	composeClickButton(t, tt, locales.DockerAppUninstall())
	call := waitDockerAction(t, calls, "'-p' 'test-redis' '-f' 'compose.yaml' 'down'\n")
	call.reply <- ""
	call = waitDockerAction(t, calls, "mv -T --no-clobber -- '"+manifestPath+"' '"+manifestPath+".uninstalled-")
	call.reply <- ""
	waitJob()
	entries, err := readComposeRegistry(composeRegistryPath(s))
	if err != nil || len(entries) != 0 {
		t.Fatalf("uninstall left the project registered: %+v, %v", entries, err)
	}
	composeClickButton(t, tt, locales.Close())
	p.until(t, "uninstalled project refreshed", func() bool { return !page.reading && !s.docker.compose.reading && !s.overview.docker.loading })
	if len(page.rows) != 0 {
		t.Fatalf("uninstalled project still listed: %+v", page.rows)
	}
}

func TestDockerAppLegacyDatabaseDeletionRefusedBeforeComposeDown(t *testing.T) {
	a, s, p, tt, calls := dockerAppsTest(t)
	row := s.docker.apps.rows[0]
	row.app, row.info.Source, s.docker.apps.imports = nil, "", nil
	row.info.Dependencies = []appstore.Dependency{{Project: "legacy-db", Directory: "/opt/compose/legacy-db", Kind: "postgres", Database: "legacy_app", User: "legacy_user"}}
	a.dockerAppOpenDialog(s, row, "uninstall")
	d := s.docker.apps.dialog
	tt.Frame()
	wantTexts(t, tt, "unverifiable database", "Database ownership cannot be verified. Uninstalling will keep the linked databases and connections.")
	name := locales.DockerAppRemoveDatabase("legacy-db/legacy_app")
	if checkbox, ok := tt.AccessByRole(ui.RoleCheckBox, name); !ok || !checkbox.Disabled {
		t.Errorf("linked database deletion is available: %+v", checkbox)
	}
	d.database = true
	a.dockerAppUninstall(s, d)
	if s.docker.apps.job != nil || s.docker.apps.dialog != d || d.err == nil {
		t.Fatal("unverified linked deletion was not rejected before starting the uninstall")
	}
	select {
	case call := <-calls:
		t.Fatalf("unverified linked deletion issued a command: %s", call.script)
	default:
	}
	d.database = false
	a.dockerAppUninstall(s, d)
	call := waitDockerAction(t, calls, "'-p' 'test-redis' '-f' 'compose.yaml' 'down'")
	if strings.Contains(call.script, "'--volumes'") {
		t.Fatal("ordinary uninstall removes volumes by default")
	}
	call.reply <- ""
	call = waitDockerAction(t, calls, "mv -T --no-clobber --")
	call.reply <- ""
	p.until(t, "legacy uninstall finished", func() bool { return s.docker.apps.job != nil && s.docker.apps.job.work.work.view.done })
	if err := s.docker.apps.job.work.work.view.err; err != nil {
		t.Fatal(err)
	}
}

func TestDockerAppLegacyBackupWithoutCatalog(t *testing.T) {
	a, s, p, tt, calls := dockerAppsTest(t)
	row := s.docker.apps.rows[0]
	row.app = nil
	a.dockerAppOpenDialog(s, row, "backup")
	d := s.docker.apps.dialog
	tt.Frame()
	wantTexts(t, tt, "missing backup template", "The original catalog template is unavailable for this application.")
	d.logical = true
	a.dockerAppBackupJob(s, d)
	if s.docker.apps.job != nil || d.err == nil {
		t.Fatal("a logical backup request was silently changed to a directory backup")
	}
	d.logical = false
	composeClickButton(t, tt, locales.DockerAppBackup())
	call := waitDockerAction(t, calls, "env -u TAR_OPTIONS tar -czf")
	call.reply <- ""
	p.until(t, "legacy archive created", func() bool { return s.docker.apps.job != nil && s.docker.apps.job.work.work.view.done })
	if err := s.docker.apps.job.work.work.view.err; err != nil {
		t.Fatal(err)
	}
}

func TestDockerAppProfileRequiresDeclaredDatabase(t *testing.T) {
	row := dockerInstalledApp{
		app:     &appstore.App{ID: "redis", Provides: "redis"},
		info:    appstore.Installed{Params: map[string]string{"REDIS_PORT": "6379"}},
		project: monitor.ComposeProject{Compose: monitor.Compose{Project: "cache"}},
	}
	if _, _, ok := dockerAppProfile(row); ok {
		t.Fatal("an application name was treated as database metadata")
	}
	row.app.Database = &appstore.Database{Service: "cache", Port: "REDIS_PORT", Internal: 6379, Password: "REDIS_PASSWORD"}
	if profile, _, ok := dockerAppProfile(row); !ok || profile.Port != 6379 {
		t.Fatalf("declared database profile: %+v", profile)
	}
}

func TestDockerAppStoreActions(t *testing.T) {
	a, s, p, tt, calls := dockerAppsTest(t)
	wantTexts(t, tt, "store", "Redis", locales.DockerAppInstall(), locales.DockerAppStore())
	composeClickButton(t, tt, locales.DockerAppInstall())
	if s.docker.apps.install == nil {
		t.Fatal("install form did not open")
	}
	composeClickButton(t, tt, locales.Cancel())
	catalog := s.docker.apps.imports[0]
	a.dockerAppOpenInstall(s, catalog.App("redis"), catalog.Version)
	s.docker.apps.install.in.Values["REDIS_PASSWORD"] = ""
	tt.Frame()
	button, _ := tt.AccessByRole(ui.RoleButton, locales.DockerAppReviewDeployment())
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
	case call := <-calls:
		t.Fatalf("canceled action ran a command: %.300s", call.script)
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
	imported := *s.docker.apps.imports[0].App("redis")
	imported.Source = source
	imported.Chown = nil // The synthetic executor only handles unprivileged commands.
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
	case call := <-calls:
		t.Fatalf("review ran a Docker command: %.300s", call.script)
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
	for _, file := range slices.Sorted(maps.Keys(imported.Files)) {
		call = waitDockerAction(t, calls, "chmod 644 -- ")
		if !strings.Contains(call.script, "/files/"+file+"'") {
			t.Fatalf("missing permissions for the reviewed helper %s", file)
		}
		call.reply <- ""
	}
	call = waitDockerAction(t, calls, "'config'")
	call.reply <- ""
	call = waitDockerAction(t, calls, "'up' '-d'")
	if call.progress == nil {
		t.Fatal("external deployment did not stream its log")
	}
	call.progress("Creating cache with " + secret + "\n")
	call.reply <- secret
	p.until(t, "external deployment", func() bool { return s.docker.apps.job != nil && s.docker.apps.job.work.work.view.done })
	if output := s.docker.apps.job.work.work.view.output; !strings.Contains(output, "Creating cache with ******") ||
		strings.Contains(output, secret) || tt.HasText(secret) {
		t.Fatalf("external deployment log was missing or exposed a secret: %q", output)
	}
	file := composeDefaultDir(form.in.Name) + "/" + appstore.ComposeFile
	if remoteFiles.files[file] != string(rendered.Files[appstore.ComposeFile]) {
		t.Fatal("deployment did not write the reviewed Compose file")
	}
	if remoteFiles.files[composeDefaultDir(form.in.Name)+"/"+appstore.EnvFile] != rendered.Env {
		t.Fatal("deployment did not write the environment paired with the reviewed files")
	}
	for file, data := range imported.Files {
		if remoteFiles.files[composeDefaultDir(form.in.Name)+"/files/"+file] != string(data) {
			t.Fatalf("deployment did not write helper %s", file)
		}
	}
}

func TestDockerAppRestoreConfirmation(t *testing.T) {
	a, s, _, tt, calls := dockerAppsTest(t)
	row := s.docker.apps.rows[0]
	app := *row.app
	row.app = &app
	row.info.Source, app.Source = "external", "external"
	a.dockerAppOpenDialog(s, row, "restore")
	dialog := s.docker.apps.dialog
	dialog.file = "demo.tar.gz"
	tt.Frame()
	wantTexts(t, tt, "archive restore", locales.DockerAppRestoreText(dialog.file, row.project.Project), locales.DockerAppArchiveRestoreWarning())
	wantTexts(t, tt, "archive ownership warning", "Directory archives restore regular files and directories without their original ownership. If the project runs as a custom user or group, you may need to adjust data directory permissions manually. Keep the original directory until you verify the application works.")
	a.setLanguage("zh-Hans")
	tt.Frame()
	wantTexts(t, tt, "Chinese archive ownership warning", "目录归档按普通文件和目录恢复，不保留原文件的属主和属组。使用自定义用户或组的项目可能需要手动调整数据目录权限。请保留原目录，直到确认应用正常运行。")
	a.setLanguage("en")
	tt.Frame()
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

func TestDockerAppExternalLogicalRestoreDoesNotRunTemplate(t *testing.T) {
	a, s, _, tt, _ := dockerAppsTest(t)
	row := s.docker.apps.rows[0]
	app := *row.app
	app.Source = "external"
	app.Dump = &appstore.Dump{Ext: "sql", Restore: []string{"fixture"}}
	row.app, row.info.Source = &app, app.Source
	a.dockerAppOpenDialog(s, row, "restore")
	dialog := s.docker.apps.dialog
	dialog.file, dialog.trustBackup = "demo.sql", true
	tt.Frame()
	wantTexts(t, tt, "external template restore", locales.DockerAppRestoreUnavailable())
	a.dockerAppBackupJob(s, dialog)
	if s.docker.apps.job != nil {
		t.Fatal("backup trust allowed a command from an external catalog")
	}
}

func TestDockerAppEditedComposeReview(t *testing.T) {
	a, s, p, tt, calls := dockerAppsTest(t)
	a.network.api = &fakeNetwork{}
	catalog := s.docker.apps.imports[0]
	app := catalog.App("redis")
	a.dockerAppOpenInstall(s, app, catalog.Version)
	form := s.docker.apps.install
	form.in.Values["REDIS_PORT"] = "16379"
	form.code = &editor.State{Buffer: editor.NewBuffer(app.Compose)}
	tt.Frame()
	composeClickButton(t, tt, locales.DockerAppReviewDeployment())
	p.until(t, "edited deployment review", func() bool { return tt.HasText(locales.DockerAppTrustInstall()) })
	wantTexts(t, tt, "edited deployment warning", locales.DockerAppEditedComposeTrust())
	composeClickButton(t, tt, locales.Edit())
	if form.review != nil || s.docker.apps.job != nil {
		t.Fatal("returning to edit retained the approval or started deployment")
	}
	select {
	case call := <-calls:
		t.Fatalf("edited deployment ran a command before approval: %.300s", call.script)
	default:
	}
}

func TestDockerAppSiteUsesCurrentProjectBindings(t *testing.T) {
	a, p, tt, s, _ := caddySiteUI(t, nil, nil)
	dockerSiteLocalFixture(s)
	s.server.sites.loaded = true
	row := dockerInstalledApp{
		app:     &appstore.App{Web: &appstore.Web{Param: "WEB_PORT", WebSocket: true}},
		info:    appstore.Installed{Name: "catalog-name", Domain: "app.example.test", Params: map[string]string{"WEB_PORT": "8090"}},
		project: monitor.ComposeProject{Compose: monitor.Compose{Project: "actual-project", Dir: "/opt/compose/actual-project", Files: []string{appstore.ComposeFile}}},
	}
	container := monitor.Container{Project: "actual-project", ComposeDir: row.project.Dir, Status: "running", Ports: []monitor.PortBinding{
		{HostIP: "127.0.0.1", HostPort: 8081, Proto: "tcp"}, {HostIP: "127.0.0.1", HostPort: 8070, Proto: "udp"},
	}}
	foreign, stopped, wrongDir := container, container, container
	foreign.Project, stopped.Status, wrongDir.ComposeDir = "other-project", "exited", "/srv/another-project"
	for _, ct := range []*monitor.Container{&foreign, &stopped, &wrongDir} {
		ct.Ports = []monitor.PortBinding{{HostIP: "127.0.0.1", HostPort: 8090, Proto: "tcp"}}
	}
	s.overview.docker.d.Containers = []monitor.Container{foreign, stopped, wrongDir}
	if ports := row.siteTarget(s.overview.docker.d.Containers, false).Ports; len(ports) != 0 {
		t.Fatalf("unrelated or stopped container produced candidate ports: %v", ports)
	}
	s.overview.docker.d.Containers = append(s.overview.docker.d.Containers, container)
	target := row.siteTarget(s.overview.docker.d.Containers, false)
	if target.Project != "actual-project" || !slices.Equal(target.Ports, []int{8081}) {
		t.Fatalf("incorrect website target: %+v", target)
	}
	a.openDockerSiteWizard(s, target)
	p.until(t, "app site preview", func() bool { return tt.HasText(locales.DockerSitePreview()) })
	wizard := a.dockerSite
	if wizard.port != "8081" || wizard.domains != "app.example.test" || !wizard.websocket {
		t.Fatalf("website defaults: %q %q %v", wizard.port, wizard.domains, wizard.websocket)
	}
	if _, _, reason := wizard.binding(); reason != "" {
		t.Fatal(reason)
	}
	s.overview.docker.d.Containers = s.overview.docker.d.Containers[:3]
	if _, _, reason := wizard.binding(); reason != locales.DockerSiteBindNoLoopback() {
		t.Fatalf("removed binding remained usable: %q", reason)
	}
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
					catalog := page.imports[0]
					a.dockerAppOpenInstall(s, catalog.App("redis"), catalog.Version)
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
