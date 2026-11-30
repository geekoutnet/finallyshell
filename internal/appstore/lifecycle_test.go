package appstore

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/monitor"
)

func TestAppImportCatalog(t *testing.T) {
	dir := t.TempDir()
	cat, err := Import(dir, "testdata/database", false)
	if err != nil || len(cat.Apps) != 2 || cat.Apps[0].Source == "" {
		t.Fatalf("folder import: %v", err)
	}
	archive := filepath.Join(t.TempDir(), "catalog.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	if _, err := w.Create("../escape.txt"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Import(dir, archive, true); err == nil {
		t.Fatal("unsafe import succeeded")
	}
	imports, err := Imports(dir)
	if err != nil || len(imports) != 1 || imports[0].App("db-test") == nil {
		t.Fatalf("reload imported catalog: %v", err)
	}
}

func TestAppUpdateEnvOnlyChangesVersion(t *testing.T) {
	const input = "# app comment\r\nA='a $b'\r\nVERSION='1'\r\nX=''\r\n"
	out, err := ChangeVersion(input, "2")
	if err != nil || out != strings.Replace(input, "VERSION='1'", "VERSION='2'", 1) {
		t.Fatalf("update env: %v", err)
	}
}

func TestAppManifestAndDatabaseRender(t *testing.T) {
	catalog, err := Load(os.DirFS("testdata"), "database", "fixture")
	if err != nil {
		t.Fatal(err)
	}
	a := catalog.App("client-test")
	in := Install{Name: "client-test"}
	own, err := Render(a, in)
	if err != nil || !strings.Contains(string(own.Files[ComposeFile]), "db:") {
		t.Fatalf("bundled database: %v", err)
	}
	in.Databases = map[int]DatabaseTarget{0: {Kind: "postgres", Host: "db-test", Project: "db-test", Port: 5432}}
	rendered, err := Render(a, in)
	if err != nil || rendered.Values["DB_HOST"] != "db-test" || strings.Contains(string(rendered.Files[ComposeFile]), "db:") {
		t.Fatalf("external database render: %v", err)
	}
	manifest := NewInstalled(a, rendered, catalog.Version, "", "test-marker", time.Now())
	data, err := manifest.Encode()
	if err != nil || strings.Contains(string(data), rendered.Values["DB_PASSWORD"]) {
		t.Fatal("manifest leaks credentials or failed to encode")
	}
	got, err := ParseInstalled(data)
	if err != nil || got.ID != a.ID || len(got.Secrets) != 1 || got.Params["DB_PASSWORD"] != "" {
		t.Fatalf("invalid registration: %v", err)
	}
	label := monitor.Container{Project: "new-project", Labels: map[string]string{LabelApp: "redis", LabelVersion: "8"}}
	if got := Identify([]monitor.Container{label}, got); got.ID != "redis" || got.Version != "8" {
		t.Fatal("container labels did not override a mismatched manifest")
	}
	values, err := ParseEnv(rendered.Env)
	if err != nil || values["DB_PASSWORD"] != rendered.Values["DB_PASSWORD"] {
		t.Fatal("dotenv round trip")
	}
}

func TestAppBackupAndModelCommands(t *testing.T) {
	cli := monitor.ComposeCLI{Flavor: monitor.ComposeV2, Engine: monitor.DockerCmd{Tool: "docker"}}
	p := monitor.Compose{Project: "demo", Dir: "/tmp/demo's app", Files: []string{ComposeFile}}
	for _, name := range []string{"../x.tar.gz", "/x.tar.gz", "-x.tar.gz", "x.txt"} {
		if _, err := BackupPath(p.Project, name); err == nil {
			t.Fatalf("accepted backup name %q", name)
		}
	}
	backup, err := BackupScript(cli, p, "demo.tar.gz", true, []string{"app"}, nil)
	if err != nil || !strings.Contains(backup, "'-f' 'compose.yaml' 'stop' 'app'") || !strings.Contains(backup, "ln -T") {
		t.Fatalf("backup command: %v\n%s", err, backup)
	}
	restore, err := RestoreScript(cli, p, "demo.tar.gz", "test-id")
	if err != nil || !strings.Contains(restore, "mv -T -- \"$dir\" \"$old\"") {
		t.Fatalf("restore command: %v\n%s", err, restore)
	}
	if b := ParseBackups("demo.tar.gz\t123\t1770000000.12\nwrong\t-4\t0\n"); len(b) != 1 || b[0].Size != 123 || b[0].Time.Unix() != 1770000000 {
		t.Fatalf("parse backups: %v", b)
	}
	if models := ParseModels("NAME ID SIZE MODIFIED\nqwen3:latest    7ab    5.1 GB    2 days ago\n"); len(models) != 1 || models[0].Size != "5.1 GB" || models[0].Modified != "2 days ago" {
		t.Fatalf("parse models: %v", models)
	}
	line, err := ModelCommand(cli, p, "pull", "qwen3:0.6b")
	if err != nil || !strings.Contains(line, "'exec' '-T' 'ollama' 'ollama' 'pull' 'qwen3:0.6b'") {
		t.Fatalf("model command: %v", err)
	}
	if _, err := ModelCommand(cli, p, "pull", "--help"); err == nil {
		t.Fatal("accepted option as model name")
	}
	if len(ModelSuggestions()) < 18 {
		t.Fatal("model suggestions missing")
	}
}
