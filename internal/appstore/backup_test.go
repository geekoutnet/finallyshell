package appstore

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"os/exec"
	"path"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"finallyshell/internal/monitor"
)

func TestAppRestoreArchive(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux; run in the isolated testbox")
	}
	for _, tc := range []struct {
		name, errorText                                 string
		truncated, extraFile, link, failUp, backupFirst bool
		builtinOwnership                                bool
		trace                                           string
	}{
		{name: "success", trace: "down\nup\n"},
		{name: "success with prior backup", backupFirst: true, trace: "stop\nstart\ndown\nup\n"},
		{name: "builtin data ownership", builtinOwnership: true, trace: "down\nup\n"},
		{name: "truncated gzip", truncated: true, backupFirst: true, errorText: "Invalid application archive"},
		{name: "missing override", extraFile: true, errorText: "Invalid application archive"},
		{name: "unsupported link", link: true, errorText: "Invalid application archive"},
		{name: "failed start", failUp: true, trace: "down\nup\ndown\nup\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.builtinOwnership && os.Getuid() != 0 {
				t.Skip("requires root to verify the built-in data owner")
			}
			root := t.TempDir()
			project := monitor.Compose{Project: "demo", Dir: path.Join(root, "demo"), Files: []string{ComposeFile}}
			if tc.extraFile {
				project.Files = append(project.Files, path.Join(project.Dir, GPUFile))
			}
			backupRoot := path.Join(root, "backups")
			for _, dir := range []string{project.Dir, path.Join(backupRoot, project.Project), path.Join(root, "bin")} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			const fakeDocker = `#!/bin/sh
case "$*" in
  *' stop app') echo stop >>"$TRACE" ;;
  *' start app') echo start >>"$TRACE" ;;
  *' up -d')
    echo up >>"$TRACE"
    if [ "$FAIL_UP" = yes ] && grep -qx restored compose.yaml; then exit 1; fi ;;
  *' down') echo down >>"$TRACE" ;;
  *) exit 3 ;;
esac
`
			if err := os.WriteFile(path.Join(root, "bin/docker"), []byte(fakeDocker), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path.Join(project.Dir, ComposeFile), []byte("original\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			archive := path.Join(backupRoot, project.Project, "demo.tar.gz")
			writeRestoreFixture(t, archive, tc.link)
			if tc.truncated {
				stat, err := os.Stat(archive)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Truncate(archive, stat.Size()-4); err != nil {
					t.Fatal(err)
				}
			}
			cli := monitor.ComposeCLI{Flavor: monitor.ComposeV2, Engine: monitor.DockerCmd{Tool: "docker"}}
			var script string
			var err error
			const prior = "before.tar.gz"
			if tc.builtinOwnership {
				script, err = RestoreApplicationScript(cli, project, "demo.tar.gz", "test-id", "", nil, catalogFixture(t).App("redis").Chown)
			} else if tc.backupFirst {
				script, err = RestoreWithBackupScript(cli, project, "demo.tar.gz", "test-id", prior, []string{"app"})
			} else {
				script, err = RestoreScript(cli, project, "demo.tar.gz", "test-id")
			}
			if err != nil {
				t.Fatal(err)
			}
			traceFile := path.Join(root, "trace")
			cmd := exec.CommandContext(t.Context(), "sh", "-s")
			cmd.Stdin = strings.NewReader(strings.ReplaceAll(script, BackupRoot, backupRoot))
			cmd.Env = append(os.Environ(), "PATH="+path.Join(root, "bin")+":"+os.Getenv("PATH"), "TRACE="+traceFile, "FAIL_UP=")
			if tc.failUp {
				cmd.Env = append(cmd.Env, "FAIL_UP=yes")
			}
			out, err := cmd.CombinedOutput()
			if (err != nil) != (tc.errorText != "" || tc.failUp) || !strings.Contains(string(out), tc.errorText) {
				t.Fatalf("restore: %v, output %q", err, out)
			}
			trace, traceErr := os.ReadFile(traceFile)
			if tc.trace == "" && !os.IsNotExist(traceErr) || tc.trace != "" && (traceErr != nil || string(trace) != tc.trace) {
				t.Fatalf("Compose trace: %q, %v", trace, traceErr)
			}
			if tc.backupFirst {
				priorFile := path.Join(backupRoot, project.Project, prior)
				if err == nil {
					stat, err := os.Stat(priorFile)
					if err != nil || stat.Mode() != 0o600 || stat.Size() == 0 {
						t.Fatalf("prior backup: %v, %v", stat, err)
					}
				} else if _, err := os.Stat(priorFile); !os.IsNotExist(err) {
					t.Fatalf("invalid restore created a prior backup: %v", err)
				}
			}
			want := "original\n"
			if err == nil {
				want = "restored\n"
				assertBackupFile(t, path.Join(project.Dir+".restore-test-id", ComposeFile), "original\n", 0o600)
				assertBackupFile(t, path.Join(project.Dir, EnvFile), "APP_NAME='demo'\n", 0o600)
				assertBackupFile(t, path.Join(project.Dir, "data", strings.Repeat("x", 110)), "saved\n", 0o755)
				owner, err := exec.CommandContext(t.Context(), "stat", "-c", "%u:%g", path.Join(project.Dir, ComposeFile)).Output()
				wantOwner := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid())
				if err != nil || strings.TrimSpace(string(owner)) != wantOwner {
					t.Fatalf("file owner: %q, want %s: %v", owner, wantOwner, err)
				}
				if tc.builtinOwnership {
					owner, err := exec.CommandContext(t.Context(), "stat", "-c", "%u:%g", path.Join(project.Dir, "data", strings.Repeat("x", 110))).Output()
					if err != nil || strings.TrimSpace(string(owner)) != "999:999" {
						t.Fatalf("built-in data owner: %q, want 999:999: %v", owner, err)
					}
				}
			}
			if tc.failUp {
				assertBackupFile(t, path.Join(project.Dir+".failed-test-id", ComposeFile), "restored\n", 0o640)
			}
			content, readErr := os.ReadFile(path.Join(project.Dir, ComposeFile))
			if readErr != nil || string(content) != want {
				t.Fatalf("active project: %q, %v", content, readErr)
			}
			entries, readErr := os.ReadDir(root)
			if readErr != nil {
				t.Fatal(readErr)
			}
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), ".restore-") {
					t.Fatalf("staging directory left behind: %s", entry.Name())
				}
			}
		})
	}
}

func TestAppRestoreBuiltinDataOwnership(t *testing.T) {
	project := monitor.Compose{Project: "demo", Dir: "/opt/compose/demo", Files: []string{ComposeFile}}
	cli := monitor.ComposeCLI{Flavor: monitor.ComposeV2, Engine: monitor.DockerCmd{Tool: "docker"}}
	owners := catalogFixture(t).App("redis").Chown
	script, err := RestoreApplicationScript(cli, project, "demo.tar.gz", "fixture", "", nil, owners)
	if err != nil {
		t.Fatal(err)
	}
	archive := strings.Index(script, "python3 -I -")
	data := strings.Index(script, `data="$stage/tree/"'data'`)
	owner := strings.Index(script, "chown -hR -- '999:999'")
	change := strings.Index(script, "\nswitching=1\n")
	if archive < 0 || data <= archive || owner <= data || change <= owner {
		t.Fatal("built-in data ownership must be applied to the validated staging tree before switching projects")
	}
	plain, err := RestoreScript(cli, project, "demo.tar.gz", "fixture")
	if err != nil || strings.Contains(plain, "chown -hR") {
		t.Fatal("plain restore changed data ownership")
	}
	cli.Engine.Tool, cli.Flavor = "podman", monitor.ComposePodman
	podman, err := RestoreApplicationScript(cli, project, "demo.tar.gz", "fixture", "", nil, owners)
	if err != nil || !strings.Contains(podman, cli.Engine.Line("unshare", "chown")+" -hR") {
		t.Fatalf("rootless Podman ownership mapping missing: %v", err)
	}
	if _, err := BackupPath(project.Project, "demo.rdb"); err != nil {
		t.Fatalf("Redis logical backup name: %v", err)
	}
}

func TestAppBackupPrivatePublish(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getuid() != 0 {
		t.Skip("requires root in the isolated Linux testbox")
	}
	root := t.TempDir()
	backupRoot := path.Join(root, "backups")
	p := monitor.Compose{Project: "demo", Dir: path.Join(root, "demo"), Files: []string{ComposeFile}}
	if err := os.Mkdir(p.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const name = "demo.tar.gz"
	prepare, err := BackupUploadDirectoryScript(p.Project)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := BackupScript(monitor.ComposeCLI{}, p, name, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	run := func(script string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), "sh", "-s")
		cmd.Stdin = strings.NewReader(strings.ReplaceAll(script, BackupRoot, backupRoot))
		cmd.Env = append(os.Environ(), "FS_APP_BACKUP_USER=nobody")
		return cmd.CombinedOutput()
	}
	for _, script := range []string{prepare, backup} {
		if out, err := run(script); err != nil {
			t.Fatalf("publish: %v, %s", err, out)
		}
	}
	destination := path.Join(backupRoot, p.Project, name)
	ownerMode, err := exec.CommandContext(t.Context(), "stat", "-c", "%U %a", destination).Output()
	if err != nil || strings.TrimSpace(string(ownerMode)) != "nobody 600" {
		t.Fatalf("published backup owner and mode: %q, %v", ownerMode, err)
	}
	first, err := os.ReadFile(destination)
	if err != nil || len(first) == 0 {
		t.Fatalf("read published backup: %v", err)
	}
	if _, err := run(backup); err == nil {
		t.Fatal("a second backup replaced the existing name")
	}
	after, err := os.ReadFile(destination)
	if err != nil || string(first) != string(after) {
		t.Fatalf("existing backup changed: %v", err)
	}
	deleteScript, err := BackupDelete(p.Project, name)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := run(deleteScript); err != nil {
		t.Fatalf("delete: %v, %s", err, out)
	}
	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatalf("backup remained after deletion: %v", err)
	}
	entries, err := os.ReadDir(backupRoot)
	if err != nil || len(entries) != 1 || entries[0].Name() != p.Project {
		t.Fatalf("private backup staging was not cleaned up: %v, %v", entries, err)
	}
}

func writeRestoreFixture(t *testing.T, archive string, link bool) {
	t.Helper()
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	z := gzip.NewWriter(f)
	w := tar.NewWriter(z)
	write := func(name, content string, kind byte, mode int64, target string) {
		t.Helper()
		if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: kind, Mode: mode, Uid: 12345, Gid: 12345, Size: int64(len(content)), Linkname: target, Format: tar.FormatGNU}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	write("./", "", tar.TypeDir, 0o755, "")
	write("./"+ComposeFile, "restored\n", tar.TypeReg, 0o640, "")
	write("./"+EnvFile, "APP_NAME='demo'\n", tar.TypeReg, 0o644, "")
	write("./"+ManifestFile, "{}\n", tar.TypeReg, 0o644, "")
	write("./data/", "", tar.TypeDir, 0o775, "")
	write("./data/"+strings.Repeat("x", 110), "saved\n", tar.TypeReg, 0o4777, "")
	if link {
		write("./settings", "", tar.TypeSymlink, 0o777, ComposeFile)
	}
	for _, close := range []func() error{w.Close, z.Close, f.Close} {
		if err := close(); err != nil {
			t.Fatal(err)
		}
	}
}

func assertBackupFile(t *testing.T, file, content string, mode os.FileMode) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil || string(data) != content {
		t.Fatalf("%s: %q, %v", file, data, err)
	}
	stat, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if stat.Mode() != mode {
		t.Fatalf("%s: mode %v, want %v", file, stat.Mode(), mode)
	}
}
