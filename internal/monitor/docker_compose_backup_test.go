package monitor

import (
	"strings"
	"testing"
)

func TestComposeBackupCommands(t *testing.T) {
	cli := ComposeCLI{Flavor: ComposeV2, Engine: DockerCmd{Tool: "docker"}}
	p := Compose{Project: "web", Dir: "/srv/web", Files: []string{"/srv/web/nested/compose.yaml"}}
	script, err := cli.BackupScript(p, "/srv/backup/web's.tar.gz", true, "tester")
	if err != nil || !strings.Contains(script, `'/srv/backup/web'\''s.tar.gz'`) || !strings.Contains(script, "--status' 'running'") {
		t.Fatalf("backup command: %s, %v", script, err)
	}
	if _, err := cli.BackupScript(p, "/srv/web/sub/archive.tar.gz", false, ""); err == nil {
		t.Fatal("accepted archive inside the project")
	}
	p.Files = []string{"/srv/outside.yaml"}
	if _, err := cli.BackupScript(p, "/srv/backup/backup.tar.gz", false, ""); err == nil {
		t.Fatal("accepted external Compose file")
	}
}

func TestComposeBackupManifest(t *testing.T) {
	if _, err := ParseComposeBackup(`{"version":1,"project":"web","files":["../outside.yaml"]}`); err == nil {
		t.Fatal("accepted path outside the project")
	}
	if m, err := ParseComposeBackup(`{"version":1,"project":"web","files":["a.yaml","nested/b.yml"]}`); err != nil || len(m.Files) != 2 {
		t.Fatalf("manifest: %+v, %v", m, err)
	}
}
