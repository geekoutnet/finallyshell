package app

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/appstore"
	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
)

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
	catalog, err := appstore.Builtin()
	if err != nil {
		t.Fatal(err)
	}
	fixtures, err := appstore.Load(os.DirFS("../appstore/testdata"), "database", "")
	if err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(t.TempDir(), "compose.json")
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	install := func(app *appstore.App, instance string, options appstore.Install, deps map[int]dockerInstalledApp) dockerInstalledApp {
		t.Helper()
		options.Name = "fslive-" + instance + "-" + suffix
		project := monitor.ComposeProject{Compose: monitor.Compose{Project: options.Name, Dir: "/opt/compose/" + options.Name, Files: []string{appstore.ComposeFile}}}
		rendered, err := appstore.Render(app, options)
		if err != nil {
			t.Fatal(err)
		}
		manifest := appstore.NewInstalled(app, rendered, catalog.Version, "", config.NewHostID(), time.Now())
		row := dockerInstalledApp{app, manifest, project}
		t.Cleanup(func() {
			clean, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			_, _ = remote.action(clean, project.Compose, monitor.ComposeDown, monitor.ComposeOptions{Volumes: true}, nil)
			_ = remote.removeDir(clean, row)
		})
		if out, err := remote.install(ctx, project.Compose, app, rendered, manifest, deps, registry, nil); err != nil {
			t.Fatalf("install %s: %v\n%s", instance, err, out)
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
	backup, err := remote.backup(ctx, redis, true, false, nil)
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
	restore, err := appstore.RestoreApplicationScript(cli, redis.project.Compose, backups[0].Name, "live-test", "", nil, redisTemplate.ID)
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
	use := appstore.DatabaseTarget{Kind: "postgres", Host: db.project.Project, Project: db.project.Project, Port: 5432}
	shared := install(fixtures.App("client-test"), "shared", appstore.Install{Databases: map[int]appstore.DatabaseTarget{0: use}}, map[int]dockerInstalledApp{0: db})
	checkDB(shared)
	if out, err := remote.backup(ctx, db, false, true, nil); err != nil {
		t.Fatalf("logical backup: %v\n%s", err, out)
	}
	if err := remote.dropDependencies(ctx, shared.info.Dependencies, fixtures); err != nil {
		t.Fatal(err)
	}
	password := appstore.RandomPassword(20)
	change, err := appstore.PasswordSQL("postgres", "postgres", password)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := appstore.AdminLine(cli, db.project.Compose, db.app)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.sql(ctx, admin, change); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.ssh.exec(ctx, false, admin, "postgres", []byte("SELECT 1;\n")); err == nil {
		t.Fatal("database still accepts the former credential")
	}
}
