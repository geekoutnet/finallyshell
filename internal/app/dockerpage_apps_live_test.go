package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"finallyshell/internal/appstore"
	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/sshtest"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// TestDockerAppStoreLive exercises the lower-level catalog deployment,
// explicit ownership restore and database helpers on test fixtures.
func TestDockerAppStoreLive(t *testing.T) {
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" || !regexp.MustCompile(`^root:[^@]+@127\.0\.0\.1:[0-9]+$`).MatchString(os.Getenv("FINALLYSHELL_TEST_SSH")) {
		t.Skip("requires mutation opt-in and a local root testbox account")
	}
	name := os.Getenv("TESTBOX_NAME")
	if !regexp.MustCompile(`^fs-testbox-[0-9]+$`).MatchString(name) {
		t.Skip("requires a named testbox clone")
	}
	a, _, s := connectTestServer(t)
	t.Cleanup(a.CloseAll)
	host, _, err := monitor.RunScript(t.Context(), s.client, "hostname")
	if err != nil || strings.TrimSpace(host) != name {
		t.Fatal("SSH target is not the named local testbox clone")
	}
	cli := monitor.ComposeCLI{Engine: monitor.DockerCmd{Tool: "docker"}, Flavor: monitor.ComposeV2}
	remote := dockerAppRemote{client: s.client, cli: cli, run: a.composeRunner(s)}
	remote.files = a.composeFilesOf(s)
	remote.ssh = remote.files.(composeSSHFiles)
	remote.root = remote.run
	ctx := t.Context()
	catalog := dockerAppCatalogFixture(t)
	fixtures, err := appstore.Load(os.DirFS("../appstore/testdata"), "database", "")
	if err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(t.TempDir(), "compose.json")
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	install := func(app *appstore.App, instance string, options appstore.Install, provision func(appstore.Rendered) []appstore.Dependency) dockerInstalledApp {
		t.Helper()
		options.Name = "fslive-" + instance + "-" + suffix
		project := monitor.ComposeProject{Compose: monitor.Compose{Project: options.Name, Dir: "/opt/compose/" + options.Name, Files: []string{appstore.ComposeFile}}}
		rendered, err := appstore.Render(app, options)
		if err != nil {
			t.Fatal(err)
		}
		manifest := appstore.NewInstalled(app, rendered, catalog.Version, "", config.NewHostID(), time.Now())
		if provision != nil {
			manifest.Dependencies = provision(rendered)
		}
		row := dockerInstalledApp{app, manifest, project}
		t.Cleanup(func() {
			clean, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, _ = remote.action(clean, project.Compose, monitor.ComposeDown, monitor.ComposeOptions{Volumes: true}, nil)
			_ = remote.removeDir(clean, row)
		})
		if err := remote.deploy(ctx, project.Compose, app, rendered, manifest, registry, nil); err != nil {
			t.Fatalf("install %s: %v", instance, err)
		}
		data, err := remote.readFile(ctx, path.Join(project.Dir, appstore.ManifestFile))
		if err != nil {
			t.Fatal(err)
		}
		row.info, err = appstore.ParseInstalled([]byte(data))
		if err != nil || row.info.Params["APP_NAME"] != options.Name {
			t.Fatal("invalid durable manifest")
		}
		modes, err := remote.command(ctx, "stat -c '%a' -- "+appstore.ShellArgs(path.Join(project.Dir, appstore.EnvFile), path.Join(project.Dir, appstore.ManifestFile)), nil)
		if err != nil || strings.Join(strings.Fields(modes), ",") != "600,600" {
			t.Fatalf("private file modes: %q: %v", modes, err)
		}
		return row
	}
	exec := func(row dockerInstalledApp, service string, args ...string) (string, error) {
		line, err := appstore.ExecLine(cli, row.project.Compose, service, args...)
		if err != nil {
			return "", err
		}
		return remote.command(ctx, line, nil)
	}
	wait := func(check func() (string, error), expected string) {
		t.Helper()
		deadline := time.Now().Add(45 * time.Second)
		for {
			out, err := check()
			if err == nil && strings.Contains(out, expected) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("did not become ready: %v\n%s", err, out)
			}
			time.Sleep(250 * time.Millisecond)
		}
	}
	redisTemplate := catalog.App("redis")
	redis := install(redisTemplate, "redis", appstore.Install{Values: map[string]string{"REDIS_PORT": "36379"}}, nil)
	redis.project.Services = []monitor.Container{{Service: "redis", Status: "running"}}
	redisCLI := func(args ...string) (string, error) {
		text, err := remote.readFile(ctx, path.Join(redis.project.Dir, appstore.EnvFile))
		if err != nil {
			return "", err
		}
		values, err := appstore.ParseEnv(text)
		if err != nil {
			return "", err
		}
		line, err := appstore.ExecLine(cli, redis.project.Compose, "redis", append([]string{"sh", "-c", `IFS= read -r REDISCLI_AUTH; export REDISCLI_AUTH; exec redis-cli "$@"`, "cli"}, args...)...)
		if err != nil {
			return "", err
		}
		return remote.ssh.exec(ctx, false, line, "redis", []byte(values["REDIS_PASSWORD"]+"\n"))
	}
	wait(func() (string, error) { return redisCLI("ping") }, "PONG")
	if out, err := redisCLI("set", "fs-apps-probe", "before"); err != nil || out != "OK" {
		t.Fatalf("write Redis fixture: %v", err)
	}
	backup, err := remote.backup(ctx, redis, true, nil, nil)
	if err != nil {
		t.Fatalf("backup redis: %v\n%s", err, backup)
	}
	list, _ := appstore.BackupList(redis.project.Project)
	out, err := remote.command(ctx, list, nil)
	backups := appstore.ParseBackups(out)
	if err != nil || len(backups) != 1 {
		t.Fatalf("backup list: %v\n%s", err, out)
	}
	for _, version := range redisTemplate.Versions {
		if version.Tag != redis.info.Version && appstore.UpdateAllowed(redisTemplate, redis.info.Version, version.Tag) {
			t.Fatal("a Redis major upgrade must require a manual migration")
		}
	}
	if out, err := redisCLI("set", "fs-apps-probe", "after"); err != nil || out != "OK" {
		t.Fatalf("update Redis fixture: %v", err)
	}
	restore, err := appstore.RestoreApplicationScript(cli, redis.project.Compose, backups[0].Name, "live-test", "", nil, redisTemplate.Chown)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := remote.command(ctx, restore, nil); err != nil {
		t.Fatalf("restore redis: %v\n%s", err, out)
	}
	wait(func() (string, error) { return redisCLI("ping") }, "PONG")
	if out, err := redisCLI("get", "fs-apps-probe"); err != nil || out != "before" {
		t.Fatalf("restored Redis value: %q %v", out, err)
	}
	deleteBackup, _ := appstore.BackupDelete(redis.project.Project, backups[0].Name)
	if out, err := remote.command(ctx, deleteBackup, nil); err != nil {
		t.Fatalf("delete backup: %v\n%s", err, out)
	}
	if out, err := remote.action(ctx, redis.project.Compose, monitor.ComposeDown, monitor.ComposeOptions{Volumes: true}, nil); err != nil {
		t.Fatalf("uninstall redis: %v\n%s", err, out)
	}
	if err := remote.removeDir(ctx, redis); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.readFile(ctx, path.Join(redis.project.Dir, appstore.ManifestFile)); err == nil {
		t.Fatal("application was not removed")
	}
	checkDB := func(row dockerInstalledApp) {
		wait(func() (string, error) { return exec(row, "client", "psql", "-X", "-Atc", "SELECT 42") }, "42")
	}
	own := install(fixtures.App("client-test"), "own", appstore.Install{}, nil)
	checkDB(own)
	db := install(fixtures.App("db-test"), "db", appstore.Install{}, nil)
	wait(func() (string, error) { return exec(db, "postgres", "pg_isready", "-h", "127.0.0.1") }, "accepting connections")
	admin, err := appstore.AdminLine(cli, db.project.Compose, db.app)
	if err != nil {
		t.Fatal(err)
	}
	sql := func(query string) {
		t.Helper()
		if _, err := remote.ssh.exec(ctx, false, admin, "database", []byte(query)); err != nil {
			t.Fatal(err)
		}
	}
	use := appstore.DatabaseTarget{Kind: "postgres", Host: db.project.Project, Project: db.project.Project, Port: 5432}
	shared := install(fixtures.App("client-test"), "shared", appstore.Install{Databases: map[int]appstore.DatabaseTarget{0: use}}, func(rendered appstore.Rendered) []appstore.Dependency {
		name, user := rendered.Values["DB_NAME"], rendered.Values["DB_USER"]
		query, err := appstore.DatabaseSQL("postgres", name, user, rendered.Values["DB_PASSWORD"], false)
		if err != nil {
			t.Fatal(err)
		}
		sql(query)
		return []appstore.Dependency{{Project: db.project.Project, Directory: db.project.Dir, Kind: "postgres", Database: name, User: user}}
	})
	checkDB(shared)
	if out, err := remote.backup(ctx, db, false, db.app.Dump, nil); err != nil {
		t.Fatalf("logical backup: %v\n%s", err, out)
	}
	if len(shared.info.Dependencies) != 1 {
		t.Fatalf("invalid shared database registration: %+v", shared.info.Dependencies)
	}
	dep := shared.info.Dependencies[0]
	name, user := shared.info.Params["DB_NAME"], shared.info.Params["DB_USER"]
	if dep.Project != db.project.Project || dep.Directory != db.project.Dir || dep.Kind != "postgres" || dep.Database != name || dep.User != user {
		t.Fatalf("unexpected fixture database dependency: %+v", dep)
	}
	drop, err := appstore.DatabaseSQL("postgres", name, user, "", true)
	if err != nil {
		t.Fatal(err)
	}
	sql(drop)
	password := appstore.RandomPassword(20)
	change, err := appstore.PasswordSQL("postgres", "postgres", password)
	if err != nil {
		t.Fatal(err)
	}
	sql(change)
	if _, err := remote.ssh.exec(ctx, false, admin, "postgres", []byte("SELECT 1;\n")); err == nil {
		t.Fatal("database still accepts the former credential")
	}
}

// TestDockerAppLegacyManagementLive uses a catalog-free workspace and the
// PostgreSQL image already prepared for the database fixture. The same local
// image also supplies the worker's shell. Neither fixture can pull an image.
func TestDockerAppLegacyManagementLive(t *testing.T) {
	client := sshtest.DialRootTestbox(t)
	a, p := testApp(t)
	t.Cleanup(a.CloseAll)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	run := func(ctx context.Context, script string) (string, error) {
		out, stderr, err := monitor.RunScript(ctx, client, script)
		if err != nil {
			return "", fmt.Errorf("%w: %s %s", err, strings.TrimSpace(out), strings.TrimSpace(stderr))
		}
		return strings.TrimSpace(out), nil
	}
	check := func(script string) string {
		t.Helper()
		out, err := run(ctx, script)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	docker := (monitor.DockerCmd{Tool: "docker"}).Line
	// Check the CLI's effective context as well as the SSH endpoint.
	if host := check(docker("context", "inspect", "--format", "{{.Endpoints.docker.Host}}")); host != "unix:///var/run/docker.sock" {
		t.Fatal("requires the testbox's own Docker socket")
	}
	check("set -e\ntest -S /var/run/docker.sock\ncommand -v mountpoint >/dev/null\nif mountpoint -q /var/run/docker.sock; then exit 1; fi\n" + docker("compose", "version"))
	if host := check(docker("info", "--format", "{{.Name}}")); host != os.Getenv("FINALLYSHELL_TESTBOX_NAME") {
		t.Fatal("Docker daemon is not running in the selected testbox clone")
	}
	const image = "postgres:16-alpine"
	check(docker("image", "inspect", "--format", "{{.Id}}", image))

	project := "fslive-legacy-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	dir := "/opt/compose/" + project
	worker, volume, database := project+"-worker", project+"_data", project+"-db"
	dbDir := "/opt/compose/" + database
	composeFile := path.Join(dir, appstore.ComposeFile)
	const dbName, dbUser, marker = "legacy_app", "legacy_user", "legacy-marker"
	manifest := appstore.Installed{
		ID: "legacy-worker", Name: project, Version: "1", Directory: dir, Marker: marker,
		Dependencies: []appstore.Dependency{{Project: database, Directory: dbDir, Kind: "postgres", Database: dbName, User: dbUser}},
	}
	manifestData, err := manifest.Encode()
	if err != nil {
		t.Fatal(err)
	}
	q := composeShellArg
	check("set -e\nmkdir -p -- /opt/compose\n[ \"$(cd /opt/compose && pwd -P)\" = /opt/compose ]")
	writeProject := func(name, folder, contents string) func(...string) string {
		t.Helper()
		file := path.Join(folder, appstore.ComposeFile)
		command := func(args ...string) string {
			return docker(append([]string{"compose", "-p", name, "-f", file}, args...)...)
		}
		check("mkdir -- " + q(folder))
		t.Cleanup(func() {
			clean, stop := context.WithTimeout(context.Background(), 30*time.Second)
			defer stop()
			script := "set -e\ntest ! -f " + q(file) + " || " + command("down", "-v") + "\nrm -rf --one-file-system -- " + q(folder)
			if _, err := run(clean, script); err != nil {
				t.Errorf("clean up %s: %v", name, err)
			}
		})
		check("umask 077\nprintf '%s' " + q(contents) + " > " + q(file))
		return command
	}
	yaml := fmt.Sprintf(`services:
  worker:
    image: %s
    pull_policy: never
    container_name: %s
    network_mode: none
    stop_grace_period: 5s
    entrypoint: [sh, -ec]
    command:
      - |
        [ -e /fixture/probe ] || echo retained-volume > /fixture/probe
        trap 'exit 0' TERM
        while :; do sleep 1; done
    volumes: [data:/fixture]
volumes:
  data:
`, image, worker)
	compose := writeProject(project, dir, yaml)
	dbCompose := writeProject(database, dbDir, fmt.Sprintf(`services:
  postgres:
    image: %s
    pull_policy: never
    container_name: %s
    network_mode: none
    environment:
      POSTGRES_HOST_AUTH_METHOD: trust
      POSTGRES_DB: %s
      POSTGRES_USER: %s
`, image, database, dbName, dbUser))
	manifestFile, envFile := path.Join(dir, appstore.ManifestFile), path.Join(dir, appstore.EnvFile)
	const envData = "FS_LEGACY=retained\n"
	check("set -e\numask 077\n" +
		"printf '%s' " + q(envData) + " > " + q(envFile) + "\n" +
		"printf '%s' " + q(string(manifestData)) + " > " + q(manifestFile) + "\n" +
		"touch -- " + q(path.Join(dir, composeMarker(marker))))
	check(dbCompose("up", "-d", "--pull", "never"))
	psql := func(query string) string {
		return docker("exec", database, "psql", "-X", "-v", "ON_ERROR_STOP=1", "-h", "127.0.0.1", "-U", dbUser, "-d", dbName, "-Atc", query)
	}
	ready, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	for {
		_, err := run(ready, psql("SELECT 1"))
		if err == nil {
			break
		}
		if ready.Err() != nil {
			t.Fatalf("legacy database fixture did not become ready: %v", err)
		}
		time.Sleep(250 * time.Millisecond)
	}
	check(psql("CREATE TABLE legacy_probe (value text); INSERT INTO legacy_probe VALUES ('retained-database')"))

	// Attach the verified SSH connection to the App. Reads and actions use the
	// normal SSH runners and the per-test config directory is empty.
	addr, port, _ := net.SplitHostPort(client.RemoteAddr().String())
	portNum, _ := strconv.Atoi(port)
	s := newSession(&config.Host{ID: "legacy-testbox", Addr: addr, Port: portNum, User: client.User(), Auth: config.AuthPassword})
	s.ctx, s.cancel = context.WithCancel(ctx)
	s.client, s.status, s.ip = client, statusConnected, addr
	s.sftp, err = sftp.NewClient(client)
	if err != nil {
		t.Fatal(err)
	}
	a.sessions, a.active = []*Session{s}, 0
	a.openPanelTab(s, tabDocker)
	a.openDockerPage(s, dockerSecApps)
	page := &s.docker.apps
	tt := ui.NewTester(a.View, 1280, 820)
	p.tt = tt
	tt.Frame()
	find := func() int {
		return slices.IndexFunc(page.rows, func(row dockerInstalledApp) bool { return row.project.Project == project })
	}
	p.until(t, "the legacy manifest before deployment", func() bool {
		return find() >= 0 && !page.reading && dockerAppEngineReason(s) == ""
	})
	page.mode, page.search = 1, project
	tt.Frame()
	wantTexts(t, tt, "legacy project without a catalog", project)
	row := page.rows[find()]
	if page.err != nil || len(page.imports) != 0 || row.app != nil || row.info.Source != "" || row.project.Dir != dir || row.project.Total != 0 ||
		!slices.Equal(row.info.Dependencies, manifest.Dependencies) {
		t.Fatalf("unexpected legacy project before deployment: %+v, %v", row, page.err)
	}
	open := func(label string) {
		t.Helper()
		tt.RightClickAt(rowCenter(t, tt, project))
		tt.Frame()
		chooseDockerAction(t, tt, label)
	}
	finish := func(label string) {
		t.Helper()
		composeClickButton(t, tt, label)
		if page.job == nil {
			t.Fatalf("%s did not start an application job", label)
		}
		work := page.job.work.work
		p.until(t, label+" job", func() bool { return work.view.done })
		if work.view.err != nil {
			t.Fatalf("%s: %v\n%s", label, work.view.err, work.view.output)
		}
		composeClickButton(t, tt, locales.Close())
		p.until(t, "the refreshed application and engine", func() bool {
			return !page.reading && !s.overview.docker.loading && !s.docker.compose.at.After(page.at) && !s.overview.docker.at.After(page.engineAt) && dockerAppEngineReason(s) == ""
		})
	}
	state := docker("inspect", "--format", "{{.State.Status}}", worker)
	action := func(label, wantState string) {
		t.Helper()
		open(label)
		finish(label)
		if got := check(state); got != wantState {
			t.Fatalf("%s left worker %q, want %q", label, got, wantState)
		}
	}
	action(locales.DockerStart(), "running")
	action(locales.DockerStop(), "exited")
	action(locales.DockerStart(), "running")
	if got := check(docker("exec", worker, "cat", "/fixture/probe")); got != "retained-volume" {
		t.Fatalf("named volume fixture: %q", got)
	}

	open(locales.DockerAppUninstall())
	d := page.dialog
	if box, ok := tt.AccessByRole(ui.RoleCheckBox, locales.DockerAppRemoveDatabase(database+"/"+dbName)); !ok || !box.Disabled {
		t.Fatalf("unverified database cleanup is available: %+v", box)
	}
	// Exercise the action guard even though the UI disables the checkbox.
	// Count outgoing commands here while passing them through to real SSH.
	var sent atomic.Int64
	s.overview.docker.run = func(ctx context.Context, target *ssh.Client, script string, report func(string)) (string, error) {
		sent.Add(1)
		if report != nil {
			return monitor.RunComposeStream(ctx, target, script, report)
		}
		return monitor.RunDocker(ctx, target, script)
	}
	d.database = true
	a.dockerAppUninstall(s, d)
	if d.err == nil || d.err.Error() != locales.DockerAppDatabaseOwnershipUnavailable() || page.job != nil || page.dialog != d || sent.Load() != 0 {
		t.Fatal("dependency cleanup was not refused before sending a Compose command")
	}
	s.overview.docker.run = nil
	if got := check(state); got != "running" {
		t.Fatalf("refused uninstall left worker %q", got)
	}
	d.database = false
	tt.Frame()
	finish(locales.DockerAppUninstall())
	if got := check(compose("ps", "-a", "-q")); got != "" || find() >= 0 {
		t.Fatalf("uninstall left the project active or listed: containers %q, listed %t", got, find() >= 0)
	}
	check("set -e\n[ ! -e " + q(manifestFile) + " ]\ntest -f " + q(path.Join(dir, composeMarker(marker))) +
		"\nset -- " + q(manifestFile) + ".uninstalled-*\n[ \"$#\" -eq 1 ]\ntest -f \"$1\"\n" +
		"printf '%s' " + q(string(manifestData)) + " | cmp - \"$1\"\n" +
		"printf '%s' " + q(yaml) + " | cmp - " + q(composeFile) + "\n" +
		"printf '%s' " + q(envData) + " | cmp - " + q(envFile))
	mount := check(docker("volume", "inspect", "--format", "{{.Mountpoint}}", volume))
	if got := check("cat -- " + q(path.Join(mount, "probe"))); got != "retained-volume" {
		t.Fatalf("uninstall changed named volume data: %q", got)
	}
	if got := check(psql("SELECT value FROM legacy_probe")); got != "retained-database" {
		t.Fatalf("uninstall changed the related database: %q", got)
	}
}
