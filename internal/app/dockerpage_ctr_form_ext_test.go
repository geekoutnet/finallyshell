package app

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/locales"
)

func TestDockerCtrImportPortsAndBoot(t *testing.T) {
	a, p, tt, reader, calls := ctrTestApp(t, true)
	a.overviewDockerPage(a.sessions[0]).gpu.load.read = true
	clickButton(t, tt, locales.DockerCtrNew())
	form := a.ctrDlg.ctr.form
	clickButton(t, tt, locales.DockerCtrFImport())
	form.importRun = "docker run alpine; false"
	tt.Frame()
	clickButton(t, tt, locales.Import())
	wantTexts(t, tt, "invalid import", locales.DockerCtrFImportInvalid())
	ctrNothingRan(t, calls)
	form.importRun = "docker run --name demo-ports -p 18080:80/tcp+udp alpine"
	tt.Frame()
	clickButton(t, tt, locales.Import())
	if form.config.Name != "demo-ports" || form.config.Ports[0].IP != "127.0.0.1" {
		t.Fatalf("imported form: %+v", form.config)
	}
	form.section = 5
	tt.Frame()
	call := waitDockerAction(t, calls, "systemctl is-enabled 'docker.service'")
	call.reply <- "disabled\n"
	p.until(t, "boot warning", func() bool { return tt.HasText(locales.DockerCtrFBoot()) })
	for _, cancel := range []bool{true, false} {
		clickButton(t, tt, locales.DockerCtrCreate())
		call = waitDockerAction(t, calls, monitor.CtrListeningScript)
		call.reply <- "tcp LISTEN 0 128 127.0.0.1:18080 0.0.0.0:*\n"
		p.until(t, "port warning", func() bool { return tt.HasText(locales.DockerCtrFConflict() + " · 18080/tcp") })
		if cancel {
			clickButton(t, tt, locales.Cancel())
			ctrNothingRan(t, calls)
		} else {
			clickButton(t, tt, locales.DockerCtrCreate())
			call = waitDockerAction(t, calls, "'--publish' '127.0.0.1:18080:80/tcp' '--publish' '127.0.0.1:18080:80/udp'")
			ctrReply(t, a, p, reader, call, "created")
		}
	}
}

func TestDockerCtrNetworkUpgradeAndGroups(t *testing.T) {
	a, p, tt, reader, calls := ctrTestApp(t, true)
	s := a.sessions[0]
	ct := dockerContainer(s, s.overview.docker.d.Containers[3].ID)
	rowMenu(t, tt, "gitea", locales.DockerCtrFJoin())
	view := a.ctrDlg.ctr.network
	view.name, view.ipv6, view.aliases = "app_net", "fd42::12", "git"
	tt.Frame()
	clickButton(t, tt, locales.Cancel())
	ctrNothingRan(t, calls)
	rowMenu(t, tt, "gitea", locales.DockerCtrFJoin())
	view = a.ctrDlg.ctr.network
	view.name, view.ipv6, view.aliases = "app_net", "fd42::12", "git"
	tt.Frame()
	clickButton(t, tt, strings.TrimSuffix(locales.DockerCtrFJoin(), "…"))
	call := waitDockerAction(t, calls, "'network' 'connect' '--ip6' 'fd42::12' '--alias' 'git' 'app_net' '"+ct.ID+"'")
	ctrReply(t, a, p, reader, call, "joined")
	clickButton(t, tt, locales.Close())
	rowMenu(t, tt, "gitea", locales.DockerCtrFUpgrade())
	upgrade := a.ctrDlg.ctr.upgrade
	upgrade.tag = "1.0.0"
	tt.Frame()
	wantTexts(t, tt, "downgrade", locales.DockerCtrFDowngrade())
	clickButton(t, tt, strings.TrimSuffix(locales.DockerCtrFUpgrade(), "…"))
	ctrNothingRan(t, calls)
	upgrade.downgrade = true
	tt.Frame()
	clickButton(t, tt, strings.TrimSuffix(locales.DockerCtrFUpgrade(), "…"))
	call = waitDockerAction(t, calls, "'pull' '--' '"+upgrade.repository+":1.0.0'")
	ctrReply(t, a, p, reader, call, "engine refused")
	wantTexts(t, tt, "upgrade error", locales.DockerActionFailed())
	clickButton(t, tt, locales.Close())
	s.overview.docker.d.Tool = "podman"
	tt.RightClickAt(rowCenter(t, tt, "gitea"))
	if err := tt.ChooseMenuItem(locales.DockerCtrFUpgrade()); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("Podman upgrade should be disabled: %v", err)
	}
	tt.CloseMenu()
	s.overview.docker.d.Tool = "docker"
	tt.RightClickAt(rowCenter(t, tt, "report-worker"))
	if err := tt.ChooseMenuItem(locales.DockerSiteCreate()); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("website without TCP ports should be disabled: %v", err)
	}
	tt.CloseMenu()
	clickNamed(t, tt, locales.DockerCtrFGroups())
	chooseDockerAction(t, tt, locales.DockerCtrFGroupNew())
	group := a.ctrDlg.ctr.group
	group.name, group.delay, group.order = "web", "0", []string{"report-worker", "worker-backup"}
	tt.Frame()
	clickButton(t, tt, locales.Save())
	if len(s.Host.DockerGroups) != 1 || !slices.Equal(s.Host.DockerGroups[0].Order, group.order) {
		t.Fatalf("host groups: %+v", s.Host.DockerGroups)
	}
	clickNamed(t, tt, locales.DockerCtrFGroups())
	if err := tt.ChooseMenuItem("web", locales.DockerCtrFGroupStop()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	clickButton(t, tt, strings.TrimSuffix(locales.DockerCtrFGroupStop(), "…"))
	call = waitDockerAction(t, calls, "'stop' '--' 'worker-backup'")
	if strings.Index(call.script, "'stop' '--' 'worker-backup'") >= strings.Index(call.script, "'stop' '--' 'report-worker'") {
		t.Fatal("group stopped in the wrong order")
	}
	ctrReply(t, a, p, reader, call, "stopped")
}

func TestDockerCtrBackupAndCommitArchive(t *testing.T) {
	a, p, tt, reader, calls := ctrTestApp(t, true)
	s := a.sessions[0]
	ct := dockerContainer(s, s.overview.docker.d.Containers[3].ID)
	ct.Mounts = []monitor.Mount{{Type: "volume", Source: "/var/lib/docker/volumes/gitea/_data", Destination: "/data"},
		{Type: "bind", Source: "/run/docker.sock", Destination: "/run/docker.sock"}}
	const archiveName = "mount-dab0e203c90a6d9a-example.tar.gz"
	rowMenu(t, tt, "gitea", locales.DockerCtrFBackup())
	call := waitDockerAction(t, calls, "find \"$dir\" -maxdepth 1")
	call.reply <- "/var/backups/finallyshell/docker/gitea/" + archiveName + "\t2048\t1700000000\n"
	call = waitDockerAction(t, calls, "[ -d '/run/docker.sock' ]")
	call.reply <- "yes\nno\n"
	p.until(t, "mounted directories", func() bool { return !a.ctrDlg.ctr.backup.loading })
	if !slices.Equal(a.ctrDlg.ctr.backup.checked, []bool{true, false}) {
		t.Fatal("the socket should not be selected")
	}
	view := a.ctrDlg.ctr.backup
	if len(view.files) != 1 || !view.files[0].Matches(ct.Mounts[0]) {
		t.Fatal("expected a backup matching the current mount")
	}
	view.section = 1
	tt.Frame()
	tt.ClickAt(rowCenter(t, tt, locales.DockerMore(archiveName)))
	systemWantMenuDisabled(t, tt, locales.DockerCtrFBackupRestore())
	wantTexts(t, tt, "restore unavailable", locales.DockerCtrFBackupRestoreDisabled())
	ctrNothingRan(t, calls)
	tt.CloseMenu()
	view.section = 0
	tt.Frame()
	clickButton(t, tt, locales.DockerCtrFBackupCreate())
	wantTexts(t, tt, "backup target", "/var/lib/docker/volumes/gitea/_data")
	clickButton(t, tt, locales.Cancel())
	ctrNothingRan(t, calls)
	clickButton(t, tt, locales.DockerCtrFBackupCreate())
	clickButton(t, tt, strings.TrimSuffix(locales.DockerCtrFBackupCreate(), "…"))
	call = waitDockerAction(t, calls, "tar -czf \"$tmp\" -C '/var/lib/docker/volumes/gitea/_data'")
	ctrReply(t, a, p, reader, call, "engine refused")
	wantTexts(t, tt, "backup error", locales.DockerActionFailed())
	a.closeCtrModal(a.ctrDlg)
	tt.Frame()
	rowMenu(t, tt, "gitea", locales.DockerCtrCommit())
	task := a.ctrDlg.ctr.task
	task.value, task.archive, task.saveArchive, task.gzip = "gitea:snapshot", "/tmp/gitea.tar.gz", true, true
	tt.Frame()
	clickButton(t, tt, locales.DockerCtrCommit())
	call = waitDockerAction(t, calls, "'commit'")
	if !strings.Contains(call.script, `gzip -c "$temp/archive.tar"`) || !strings.Contains(call.script, "'/tmp/gitea.tar.gz'") {
		t.Fatal("archive not appended to commit")
	}
	ctrReply(t, a, p, reader, call, "committed")
}

func TestDockerCtrExtendedScreenshots(t *testing.T) {
	if os.Getenv("SHOT_DIR") == "" {
		t.Skip("SHOT_DIR not set")
	}
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			a, p, tt, _, _ := ctrTestApp(t, true)
			p.SetLocale(lang)
			s := a.sessions[0]
			s.Host.DockerGroups = []config.DockerStartGroup{{Name: "Web", Interval: 30, Order: []string{"gitea", "report-worker"}}}
			target := dockerTarget{session: s, client: s.client}
			ct := dockerContainer(s, s.overview.docker.d.Containers[3].ID)
			mount := monitor.Mount{Type: "volume", Source: "/var/lib/docker/volumes/gitea/_data", Destination: "/data"}
			ct.Mounts = []monitor.Mount{mount}
			a.openCtrForm(target, nil, false, "")
			form := a.ctrDlg.ctr.form
			form.fill(monitor.CtrConfig{Name: "demo-web", Image: "nginx:alpine", Restart: "unless-stopped", MemoryReservation: "32m",
				Ports: []monitor.CtrPort{{IP: "127.0.0.1", Host: "8080", Container: "80", Protocol: "tcp+udp"}}, Network: "app_net", IPv6: "fd42::12",
				ExtraNetworks: []monitor.CtrNet{{Name: "backend", IPv4: "192.0.2.10"}}})
			form.boot = ctrBootCheck{started: true, disabled: true}
			shotForm := a.ctrDlg
			a.openCtrUpgrade(dockerRowTarget(s, ct), ct)
			shotUpgrade := a.ctrDlg
			shotUpgrade.ctr.upgrade.tag = "1.0.0"
			shotBackup := &containerDialog{s: s, ctr: &ctrModal{target: dockerRowTarget(s, ct), backup: &ctrBackupView{
				dir: "/var/backups/finallyshell/docker/gitea", mounts: []monitor.Mount{mount}, checked: []bool{true}, directories: []bool{true}}}}
			shotGroups := &containerDialog{s: s, ctr: &ctrModal{target: target, group: &ctrGroupView{original: "Web", name: "Web", delay: "30", order: []string{"gitea", "report-worker"}}}}
			shotShell := &containerDialog{s: s, ctr: &ctrModal{target: dockerRowTarget(s, ct), shell: &ctrShellChoice{shell: 2, root: true}}}
			shotJoin := &containerDialog{s: s, ctr: &ctrModal{target: dockerRowTarget(s, ct), network: &ctrNetworkChoice{name: "app_net", ipv6: "fd42::12"}}}
			shotCommit := &containerDialog{s: s, ctr: &ctrModal{target: dockerRowTarget(s, ct), task: &ctrTask{target: dockerRowTarget(s, ct),
				title: locales.DockerCtrCommit(), kind: "commit", names: []string{ct.Name}, value: "gitea:snapshot", pause: true,
				saveArchive: true, archive: "/tmp/gitea.tar.gz", gzip: true}}}
			for _, dimensions := range [][2]int{{1280, 820}, {900, 600}} {
				tt.SetSize(dimensions[0], dimensions[1])
				for _, style := range []string{"light", "dark"} {
					tt.SetDark(style == "dark")
					for _, scene := range []struct {
						name    string
						dialog  *containerDialog
						section int
					}{{"ports", shotForm, 1}, {"networks", shotForm, 4}, {"resources", shotForm, 5}, {"upgrade", shotUpgrade, 0}, {"backups", shotBackup, 0},
						{"groups", shotGroups, 0}, {"shell", shotShell, 0}, {"join", shotJoin, 0}, {"commit", shotCommit, 0}} {
						a.ctrDlg, form.section = scene.dialog, scene.section
						tt.Frame()
						tt.Frame()
						saveShot(t, tt, fmt.Sprintf("ctrb-%s-%s-%s-%dx%d.png", scene.name, style, lang, dimensions[0], dimensions[1]))
					}
				}
			}
		})
	}
}
