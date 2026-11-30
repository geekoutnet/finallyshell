package app

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func TestDockerComposeProjectNotesAndBulk(t *testing.T) {
	a, p, tt, reader, calls := composePageTestApp(t)
	s := a.sessions[0]
	state := &s.docker.compose
	choose := func(button, item string) {
		t.Helper()
		if err := tt.Click(button); err != nil {
			t.Fatal(err)
		}
		chooseDockerAction(t, tt, item)
	}
	choose(locales.DockerCmpActions(), locales.DockerComposeXEditNote())
	state.dialog.remark = "Storefront production"
	composeClickButton(t, tt, locales.Save())
	p.until(t, "stored project note", func() bool { return state.dialog == nil && !state.reading && tt.HasText("Storefront production") })
	state.projectFilter = "STOREFRONT"
	tt.Frame()
	if tt.HasText("warehouse") || !tt.HasText("shop") {
		t.Fatalf("project search: %q", tt.Texts())
	}
	state.projectFilter = ""
	state.projectSelected.Add("shop")
	state.projectSelected.Add("warehouse")
	tt.Frame()
	choose(locales.DockerComposeXBulk(), locales.DockerCmpDown())
	wantTexts(t, tt, "named targets", "shop, warehouse")
	composeClickButton(t, tt, locales.Cancel())
	select {
	case call := <-calls:
		t.Fatalf("cancellation ran %s", call.script)
	default:
	}
	choose(locales.DockerComposeXBulk(), locales.DockerCmpDown())
	composeClickButton(t, tt, locales.DockerCmpDown())
	first := waitDockerAction(t, calls, "'-p' 'shop'")
	if !strings.HasSuffix(first.script, "'down'\n") {
		t.Fatalf("default bulk options: %q", first.script)
	}
	first.reply <- "done"
	second := waitDockerAction(t, calls, "'-p' 'warehouse'")
	second.reply <- "error: failed"
	p.until(t, "bulk result", func() bool { return state.dialog.work.view.done })
	wantTexts(t, tt, "bulk output", locales.DockerComposeXBulkDone(), locales.DockerComposeXBulkFailed(), "warehouse")
	reader.next(t).reply <- dockerReply{d: s.overview.docker.d}
	p.until(t, "refreshed", func() bool { return !state.reading && !s.overview.docker.loading })
}

func TestDockerComposeTemplateProjectWritesSameContent(t *testing.T) {
	a, p, tt, reader, calls := composePageTestApp(t)
	s := a.sessions[0]
	state := &s.docker.compose
	entry, err := config.PutComposeTemplate(config.ComposeTemplate{Name: "Frontend", Remark: "Production", Compose: composeStarter, Env: "PORT=8080\n"})
	if err != nil {
		t.Fatal(err)
	}
	remote := &fakeComposeFiles{files: map[string]string{}}
	state.files = remote
	a.openComposeNew(s)
	d := state.dialog
	applyComposeTemplate(d, entry)
	d.name, d.templateName, d.saveTemplate, d.deploy = "preview", "Frontend copy", true, true
	tt.Frame()
	composeClickButton(t, tt, locales.DockerCmpCreate())
	p.until(t, "project creation starts", func() bool { return d.work != nil || d.validation != "" })
	if d.validation != "" {
		t.Fatal(d.validation)
	}
	call := waitDockerAction(t, calls, "'-p' 'preview' '-f' 'compose.yaml' 'config' '-q'")
	call.reply <- "valid"
	call = waitDockerAction(t, calls, "'-p' 'preview' '-f' 'compose.yaml' 'up' '-d'")
	call.reply <- "deployed"
	p.until(t, "project deployed", func() bool { return d.work.view.done })
	entries, err := config.LoadComposeTemplates()
	if err != nil || len(entries) != 2 || entries[1].Compose != remote.files["/opt/compose/preview/compose.yaml"] || entries[1].Env != remote.files["/opt/compose/preview/.env"] {
		t.Fatalf("saved template: %+v, %v", entries, err)
	}
	registrations, err := readComposeRegistry(composeRegistryPath(s))
	if err != nil || registrations[len(registrations)-1].Template != entry.ID || registrations[len(registrations)-1].Remark != entry.Remark {
		t.Fatalf("registration: %+v, %v", registrations, err)
	}
	reader.next(t).reply <- dockerReply{d: s.overview.docker.d}
	p.until(t, "refreshed", func() bool { return !state.reading && !s.overview.docker.loading })
}

func TestDockerComposeContainerActions(t *testing.T) {
	a, p, tt, reader, calls := composePageTestApp(t)
	s := a.sessions[0]
	state := &s.overview.docker
	s.dockerSiteEngine = &dockerSiteEngineCheck{
		client: s.client, connection: s.ctx, cmd: monitor.CmdOf(&state.d),
		snapshot: state.at, checked: time.Now(), result: "remote",
	}
	rows := s.docker.compose.serviceRows
	for i := range rows {
		rows[i].Running = rows[i].Status == "running"
	}
	s.overview.docker.d.Containers = rows
	tt.Frame()
	x, y := rowCenter(t, tt, "shop-web-1")
	tt.RightClickAt(x, y)
	if err := tt.ChooseMenuItem(locales.DockerComposeXContainer(), locales.DockerDetails()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.ctrDlg == nil || a.ctrDlg.id != rows[2].ID {
		t.Fatalf("container details: %+v", a.ctrDlg)
	}
	top := waitDockerAction(t, calls, "'top' '"+rows[2].ID+"'")
	top.reply <- "PID USER %CPU %MEM ELAPSED COMMAND\n43 root 0.2 2.5 00:21 nginx"
	composeClickButton(t, tt, locales.Close())
	label := dockerKill.title(false)
	tt.RightClickAt(x, y)
	if err := tt.ChooseMenuItem(locales.DockerComposeXContainer(), label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	composeClickButton(t, tt, locales.Cancel())
	select {
	case call := <-calls:
		t.Fatalf("cancel ran %s", call.script)
	default:
	}
	tt.RightClickAt(x, y)
	if err := tt.ChooseMenuItem(locales.DockerComposeXContainer(), label); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, label); !ok {
		t.Fatalf("force-stop confirmation: %q", tt.Texts())
	}
	composeClickButton(t, tt, label)
	call := waitDockerAction(t, calls, "'kill'")
	if !strings.Contains(call.script, rows[2].ID) {
		t.Fatalf("wrong target: %s", call.script)
	}
	call.reply <- "done"
	p.until(t, "Docker refresh", func() bool { return s.overview.docker.loading })
	reader.next(t).reply <- dockerReply{d: s.overview.docker.d}
}

func TestDockerComposeConflicts(t *testing.T) {
	yaml := `services:
  app:
    container_name: app-01
    ports:
      - "127.0.0.1:8080:80"
      - target: 443
        published: 8443
      - "3000"
`
	containers := []monitor.Container{{Name: "app-01", Ports: []monitor.PortBinding{{HostPort: 8080}, {HostPort: 8443}, {HostPort: 3000}}}}
	if got := composeConflicts(yaml, containers); got != "8080, 8443, app-01" {
		t.Fatalf("conflicts: %q", got)
	}
	if name := composeScannedTemplateName(filepath.ToSlash("/srv/my-app/docker-compose.yaml")); name != "my-app" {
		t.Fatalf("scanned name: %q", name)
	}
}

func TestDockerComposeBackupConfirmsBeforeRunning(t *testing.T) {
	a, p, tt, reader, calls := composePageTestApp(t)
	s := a.sessions[0]
	state := &s.docker.compose
	if err := tt.Click(locales.DockerCmpActions()); err != nil {
		t.Fatal(err)
	}
	chooseDockerAction(t, tt, locales.DockerComposeXBackups())
	state.dialog.backup.dir = "/tmp/compose-backups"
	tt.Frame()
	composeClickButton(t, tt, locales.DockerComposeXBackup())
	d := state.dialog
	archive := d.backup.file
	if !strings.HasPrefix(archive, "/tmp/compose-backups/shop-") || !strings.HasSuffix(archive, ".tar.gz") {
		t.Fatalf("backup target: %q", archive)
	}
	composeClickButton(t, tt, locales.Cancel())
	select {
	case call := <-calls:
		t.Fatalf("cancel ran %s", call.script)
	default:
	}
	composeClickButton(t, tt, locales.DockerComposeXBackup())
	composeClickButton(t, tt, locales.DockerComposeXBackup())
	call := waitDockerAction(t, calls, "archive="+composeShellArg(d.backup.file))
	if call.progress == nil || !strings.Contains(call.script, "'--status' 'running'") {
		t.Fatalf("backup should stop and resume the running services: %q", call.script)
	}
	call.reply <- "error: permission denied"
	p.until(t, "backup error", func() bool { return d.work != nil && d.work.view.done })
	wantTexts(t, tt, "backup failure", "permission denied")
	reader.next(t).reply <- dockerReply{d: s.overview.docker.d}
}
