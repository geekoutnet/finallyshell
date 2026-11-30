package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/monitor"
)

func TestDockerLiveComposeExtended(t *testing.T) {
	spec := os.Getenv("FINALLYSHELL_TEST_SSH")
	address := spec[strings.LastIndexByte(spec, '@')+1:]
	host, port, err := net.SplitHostPort(address)
	clone := os.Getenv("TESTBOX_NAME")
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" || !strings.HasPrefix(spec, "root:") || err != nil || host != "127.0.0.1" || port == "2222" || !regexp.MustCompile(`^fs-testbox-[0-9]+$`).MatchString(clone) {
		t.Skip("requires the mutation opt-in and root on a loopback testbox clone")
	}
	a, p, s := connectTestServer(t)
	defer a.CloseAll()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	remoteHost, _, err := monitor.RunScript(ctx, s.client, "hostname")
	if err != nil || strings.TrimSpace(remoteHost) != clone {
		t.Fatal("not a local testbox clone")
	}
	p.until(t, "SFTP", func() bool { return s.sftp != nil })
	cli := monitor.ComposeCLI{Engine: monitor.DockerCmd{Tool: "docker"}, Flavor: monitor.ComposeV2}
	name := fmt.Sprintf("fscmp%x", time.Now().UnixNano())
	root := "/tmp/" + name
	project := monitor.Compose{Project: name, Dir: root + "/project", Files: []string{"compose.yaml"}}
	copy := monitor.Compose{Project: name + "clone", Dir: root + "/clone", Files: project.Files}
	archive := root + "/backups/project.tar.gz"
	run := func(script string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		out, err := monitor.RunDocker(ctx, s.client, script)
		if err != nil {
			t.Fatalf("command failed: %v\n%s\n%s", err, script, out)
		}
		return out
	}
	plain := func(script string) string { return run(script, nil) }
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, proj := range []monitor.Compose{project, copy} {
			line := cli.Engine.Line("compose", "-p", proj.Project, "-f", proj.Dir+"/compose.yaml", "down", "-v")
			monitor.RunDocker(cleanup, s.client, "test ! -f "+composeShellArg(proj.Dir+"/compose.yaml")+" || "+line)
		}
		monitor.RunDocker(cleanup, s.client, "rm -rf --one-file-system -- "+composeShellArg(root))
	}()
	yaml := "services:\n  worker:\n    image: alpine:3.20\n    command: [sleep, '900']\n    volumes: [./data:/data]\n"
	plain("set -e\nmkdir -p -- " + composeShellArg(project.Dir+"/data") + "\nprintf '%s' " + composeShellArg(yaml) + " >" + composeShellArg(project.Dir+"/compose.yaml") + "\nprintf '%s' retained >" + composeShellArg(project.Dir+"/data/file") + "\nprintf '%s\\n' SAMPLE=fixture >" + composeShellArg(project.Dir+"/.env"))
	if files := monitor.ParseComposeScan(root, run(monitor.ComposeScanScript(root, true))); !slices.Equal(files, []string{project.Dir + "/compose.yaml"}) {
		t.Fatalf("scan: %q", files)
	}
	remote := a.composeReadFiles(s)
	if got, err := remote.readText(ctx, project.Dir+"/compose.yaml", false); err != nil || got != yaml {
		t.Fatalf("server YAML: %q, %v", got, err)
	}
	if got, err := remote.readText(ctx, project.Dir+"/.env", true); err != nil || got != "SAMPLE=fixture\n" {
		t.Fatalf("server .env: %q, %v", got, err)
	}
	for _, action := range []monitor.ComposeAction{monitor.ComposeValidate, monitor.ComposePull} {
		input, err := cli.TemplateCommand(yaml, "SAMPLE=fixture\n", action)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := input.Run(ctx, s.client, func(string) {}); err != nil {
			t.Fatalf("template %s: %v, %s", action, err, out)
		}
	}
	run(cli.Script(project, monitor.ComposeUp, monitor.ComposeOptions{}))
	run(cli.BackupScript(project, archive, true, "tester"))
	if got := strings.TrimSpace(plain("stat -c '%U:%a' -- " + composeShellArg(archive))); got != "tester:600" {
		t.Fatalf("backup ownership: %q", got)
	}
	ps := run(cli.Script(project, monitor.ComposePS, monitor.ComposeOptions{}))
	rows, err := monitor.ParseComposeServices(ps, project.Project)
	if err != nil || len(rows) != 1 || rows[0].Status != "running" {
		t.Fatalf("backup did not resume the running service: %v, %s", err, ps)
	}
	if got := monitor.ParseComposeBackupList(root+"/backups", run(monitor.ComposeBackupListScript(root+"/backups"))); !slices.Equal(got, []string{archive}) {
		t.Fatalf("listed archives: %q", got)
	}
	manifest, err := monitor.ParseComposeBackup(run(monitor.ComposeBackupReadScript(archive)))
	if err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(t.TempDir(), "project.tar.gz")
	if err := copyComposeBackup(ctx, s.client, local, archive, false, func(string) {}); err != nil {
		t.Fatal(err)
	}
	upload := root + "/uploaded/copied.tar.gz"
	if err := copyComposeBackup(ctx, s.client, local, upload, true, func(string) {}); err != nil {
		t.Fatal(err)
	}
	plain("printf '%s' edited >" + composeShellArg(project.Dir+"/data/file"))
	run(cli.RestoreScript(project, project, upload, manifest, "replace", true))
	if got := strings.TrimSpace(plain("cat -- " + composeShellArg(project.Dir+"/data/file") + " " + composeShellArg(project.Dir+".fs-restore-bak-replace/data/file"))); got != "retainededited" {
		t.Fatalf("restore and previous data: %q", got)
	}
	run(cli.RestoreScript(copy, monitor.Compose{}, upload, manifest, "newproject", true))
	if got := strings.TrimSpace(plain("cat -- " + composeShellArg(copy.Dir+"/data/file"))); got != "retained" {
		t.Fatalf("cloned data: %q", got)
	}
	run(monitor.ComposeBackupDeleteScript(upload))
	plain("test ! -e " + composeShellArg(upload))
}
