package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/dockerhub"
	"finallyshell/internal/monitor"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

type imgHubFixture struct{}

func (imgHubFixture) Library(context.Context) ([]dockerhub.Repository, error) {
	return []dockerhub.Repository{
		{Name: "demo", Description: "A lightweight runtime for distributed applications", Official: true, Pulls: 1400000, Stars: 392, Updated: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)},
		{Name: "redis", Description: "In-memory data store", Official: true, Pulls: 800000, Stars: 129},
		{Name: "nginx", Description: "HTTP server and reverse proxy", Official: true, Pulls: 500000, Stars: 320},
	}, nil
}

func (imgHubFixture) Search(_ context.Context, term string, page int) ([]dockerhub.Repository, bool, error) {
	if term != "demo" || page != 1 {
		return nil, false, errors.New("fixture hub unavailable")
	}
	return []dockerhub.Repository{{Name: "team/demo", Description: "Community fixture", Stars: 18, Pulls: 1024}}, true, nil
}

func (imgHubFixture) Tags(_ context.Context, _ dockerhub.Repository, filter string, page int) ([]dockerhub.Tag, bool, error) {
	if (filter != "" && filter != "stable") || page != 1 {
		return nil, false, errors.New("fixture tag load failed")
	}
	return []dockerhub.Tag{{Name: "stable", Digest: imgTestID, Size: 50000000, Updated: time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC), Images: []dockerhub.Platform{
		{OS: "linux", Architecture: "amd64"}, {OS: "linux", Architecture: "arm64", Variant: "v8"},
	}}}, false, nil
}

func TestDockerOnlineImages(t *testing.T) {
	a, p, tt, _, calls := imagesTestApp(t)
	s := a.sessions[0]
	page := &s.docker.images
	page.mode, page.hub.source = 1, imgHubFixture{}
	tt.Frame()
	wantTexts(t, tt, "consent", locales.DockerImgXHubConsent())
	if page.hub.results.request != nil {
		t.Fatal("Docker Hub request ran before consent")
	}
	clickImgButton(t, tt, locales.DockerImgXEnableHub())
	p.until(t, "recommended images", func() bool { return page.hub.results.read })
	wantTexts(t, tt, "recommended", "demo", locales.DockerImgXLocalTags(2), "1400000")
	rowMenu(t, tt, "demo", locales.DockerImgXChooseTag())
	p.until(t, "Hub tags", func() bool { return page.hub.tags != nil && page.hub.tags.load.read })
	wantTexts(t, tt, "tag details", "stable", "linux/amd64, linux/arm64/v8")
	rowMenu(t, tt, "stable", locales.DockerImgXUseTag())
	tt.Frame()
	if page.dialog == nil || page.dialog.value != "docker.io/library/demo:stable" || len(page.dialog.hubPlatformChoices) != 2 {
		t.Fatal("tag selection did not populate the pull dialog")
	}
	clickImgButton(t, tt, locales.Cancel())
	if len(calls) != 0 {
		t.Fatal("cancelling tagged pull sent a command")
	}
	page.hub.query = "demo"
	clickImgButton(t, tt, locales.DockerImgXSearch())
	p.until(t, "Hub search", func() bool { return page.hub.results.read && page.hub.term == "demo" })
	wantTexts(t, tt, "Hub search result", "team/demo", locales.DockerImgXCommunity())
	tt.RightClickAt(rowCenter(t, tt, "team/demo"))
	if err := tt.ChooseMenuItem(locales.DockerImgXRemoveLocal()); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatal("remove should be disabled for an online-only image")
	}
	chooseDockerAction(t, tt, locales.DockerImgRun())
	if a.ctrDlg == nil || a.ctrDlg.ctr.form.config.Image != "docker.io/team/demo:latest" || !a.ctrDlg.ctr.form.config.Pull {
		t.Fatal("online image did not open a prefilled container form")
	}
	a.ctrDlg = nil
	a.openDockerPage(s, dockerSecImages)
	page.hub.query = "bad"
	tt.Frame()
	clickImgButton(t, tt, locales.DockerImgXSearch())
	p.until(t, "Hub error", func() bool { return page.hub.results.err != nil })
	wantTexts(t, tt, "Hub error", locales.DockerImgXHubError(), "fixture hub unavailable")
}

func TestDockerImageContainerLinks(t *testing.T) {
	a, _, tt, _, _ := imagesTestApp(t)
	s := a.sessions[0]
	ct := s.overview.docker.d.Containers[0]
	rowMenu(t, tt, "library/demo:stable", locales.DockerImgXContainers(), ct.Name)
	if s.docker.section != dockerSecContainers || a.ctrDlg == nil || a.ctrDlg.id != ct.ID {
		t.Fatal("image user menu did not open the container")
	}
	a.ctrDlg = nil
	a.openDockerPage(s, dockerSecImages)
	tt.Frame()
	rowMenu(t, tt, "library/demo:stable", locales.DockerImgRun())
	if s.docker.section != dockerSecContainers || a.ctrDlg == nil || a.ctrDlg.ctr == nil || a.ctrDlg.ctr.form == nil {
		t.Fatal("run image did not prefill the new container form")
	}
	form := a.ctrDlg.ctr.form
	if form.edit || form.config.Image != "library/demo:stable" || form.config.Restart != "unless-stopped" || !form.config.Pull ||
		form.noteEditable != (a.hosts.Host(s.Host.ID) != nil) {
		t.Fatalf("unexpected tagged image form: %+v", form.config)
	}
	clickButton(t, tt, locales.Cancel())
	a.openDockerPage(s, dockerSecImages)
	tt.Frame()
	rowMenu(t, tt, locales.DockerImgDangling(), locales.DockerImgRun())
	if a.ctrDlg == nil || a.ctrDlg.ctr == nil || a.ctrDlg.ctr.form == nil {
		t.Fatal("untagged image did not open the new container form")
	}
	if cfg := a.ctrDlg.ctr.form.config; cfg.Image != imgTestLooseID || cfg.Pull || cfg.Restart != "unless-stopped" {
		t.Fatalf("unexpected untagged image form: %+v", cfg)
	}
}

func TestDockerImageTransferWizard(t *testing.T) {
	a, p, tt, reader, calls := imagesTestApp(t)
	s := a.sessions[0]
	a.hosts.Add(s.Host)
	s.Host.DockerDefaultRegistry = "private.example:5000"
	s.Host.DockerRegistries = []config.DockerRegistry{{Address: s.Host.DockerDefaultRegistry, Namespace: "dev"}}
	page := &s.docker.images
	for _, tc := range []struct {
		op     dockerImgOp
		change func(*dockerImgDialog)
		want   string
	}{
		{imgPull, func(d *dockerImgDialog) { d.value = "cache:v1" }, "docker 'image' 'pull' '--' 'private.example:5000/dev/cache:v1'"},
		{imgPull, func(d *dockerImgDialog) { d.value, d.mirror = "docker.io/nginx:stable", "mirror.example" }, "docker 'image' 'pull' '--' 'mirror.example/library/nginx:stable'"},
		{imgPush, func(d *dockerImgDialog) { d.pushTag = "release" }, "docker 'image' 'push' '--' 'private.example:5000/dev/demo:release'"},
	} {
		var rows []monitor.ImageRow
		if tc.op == imgPush {
			rows = page.rows[:1]
		}
		open := func() {
			a.openDockerImgDialog(s, tc.op, rows)
			tc.change(page.dialog)
			tt.Frame()
		}
		open()
		clickImgButton(t, tt, locales.Cancel())
		if page.dialog != nil || len(calls) != 0 {
			t.Fatal("cancelling image operation ran a command")
		}
		open()
		clickImgButton(t, tt, page.dialog.title())
		call := waitDockerAction(t, calls, tc.want)
		call.reply <- "complete"
		p.until(t, "image refresh", func() bool { return page.dialog.work.done && len(reader.reads) > 0 && !page.loading })
		reader.next(t).reply <- dockerReply{d: s.overview.docker.d}
		clickImgButton(t, tt, locales.Close())
	}
	input := make(chan string, 1)
	a.dockerResources(s).input = func(_ context.Context, _ *ssh.Client, in monitor.DockerInput, report func(string)) (string, error) {
		input <- in.Script()
		report("inline build output")
		return "inline build output", nil
	}
	a.openDockerImgDialog(s, imgBuild, nil)
	page.dialog.buildMode = 1
	page.dialog.dockerfile = "FROM scratch\nLABEL fixture=yes\n"
	tt.Frame()
	clickImgButton(t, tt, locales.Cancel())
	if len(input) != 0 {
		t.Fatal("cancelled inline build sent input")
	}
	a.openDockerImgDialog(s, imgBuild, nil)
	page.dialog.buildMode = 1
	page.dialog.dockerfile = "FROM scratch\nLABEL fixture=yes\n"
	tt.Frame()
	clickImgButton(t, tt, locales.DockerImgBuild())
	p.until(t, "inline build done", func() bool { return page.dialog.work.done && len(input) == 1 })
	if command := <-input; !strings.Contains(command, `cat > "$temp/Dockerfile"`) || strings.Contains(command, "fixture=yes") {
		t.Fatal("Dockerfile should be sent over stdin")
	}
	wantTexts(t, tt, "inline output", "inline build output")
}

func TestDockerImageRegistryAndVolumeUI(t *testing.T) {
	a, p, s, tt, page, calls := resourceTestApp(t)
	a.hosts.Add(s.Host)
	a.openDockerPage(s, dockerSecRegistry)
	tt.Frame()
	p.until(t, "registry", func() bool { return s.docker.registry.load.read })
	clickImgButton(t, tt, locales.DockerRegAdd())
	resourceType(t, tt, locales.DockerSysRegistry(), "private.example:5000")
	resourceType(t, tt, locales.FieldName(), "Builds")
	resourceType(t, tt, locales.DockerRegNamespace(), "dev")
	clickImgButton(t, tt, locales.Save())
	rowMenu(t, tt, "private.example:5000", locales.DockerRegSetDefault())
	clickImgButton(t, tt, locales.Cancel())
	if s.Host.DockerDefaultRegistry != "" {
		t.Fatal("cancelled default was saved")
	}
	rowMenu(t, tt, "private.example:5000", locales.DockerRegSetDefault())
	clickImgButton(t, tt, locales.Save())
	if host := a.hosts.Host(s.Host.ID); host.DockerDefaultRegistry != "private.example:5000" || len(host.DockerRegistries) != 1 || host.DockerRegistries[0].Namespace != "dev" {
		t.Fatal("registry bookmark or default not saved")
	}
	rowMenu(t, tt, "registry.example", locales.DockerRegTest())
	resourceType(t, tt, locales.FieldUser(), "reader")
	resourceType(t, tt, locales.FieldPassword(), "fixture secret")
	clickImgButton(t, tt, locales.Cancel())
	resourceNoCall(t, calls, "'login'")
	rowMenu(t, tt, "registry.example", locales.DockerRegTest())
	resourceType(t, tt, locales.FieldUser(), "reader")
	resourceType(t, tt, locales.FieldPassword(), "fixture secret")
	clickImgButton(t, tt, locales.DockerRegTest())
	script := resourceCall(t, calls, `docker '--config' "$config" 'login' '--username' 'reader' '--password-stdin' 'registry.example'`)
	if strings.Contains(script, "fixture secret") {
		t.Fatal("registry secret leaked into the command")
	}
	p.until(t, "registry test complete", func() bool { return page.work == nil })
	clickImgButton(t, tt, locales.Close())
	a.openDockerPage(s, dockerSecVolumes)
	a.createDockerVolume(s, page)
	tt.Frame()
	resourceType(t, tt, locales.FieldName(), "v")
	wantTexts(t, tt, "volume name validation", locales.DockerImgXVolumeName())
	if button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerResCreate()); !ok || !button.Disabled {
		t.Fatal("one-character volume accepted")
	}
}

func TestDockerRegistryPodmanReason(t *testing.T) {
	a, p, tt, _, calls := imagesTestApp(t)
	s := a.sessions[0]
	s.overview.docker.d.Tool = "podman"
	a.openDockerPage(s, dockerSecRegistry)
	tt.Frame()
	p.until(t, "Docker-only registry message", func() bool { return tt.HasText(locales.DockerRegDockerOnly()) })
	if _, ok := tt.AccessByRole(ui.RoleButton, locales.DockerSysLogin()); ok || len(calls) != 0 {
		t.Fatal("Podman offered Docker registry login")
	}
}

func TestDockerImageBatchShots(t *testing.T) {
	if os.Getenv("SHOT_DIR") == "" {
		t.Skip("no screenshot destination")
	}
	for _, lang := range []string{"en", "zh-Hans"} {
		for _, dark := range []bool{false, true} {
			for _, small := range []bool{false, true} {
				width, height := 1280, 820
				if small {
					width, height = 900, 600
				}
				mode := "light"
				if dark {
					mode = "dark"
				}
				name := fmt.Sprintf("%s-%s-%d", lang, mode, width)
				t.Run(name, func(t *testing.T) {
					a, p, tt, _, _ := imagesTestApp(t)
					s := a.sessions[0]
					a.hosts.Add(s.Host)
					p.SetLocale(lang)
					tt.SetDark(dark)
					tt.SetSize(width, height)
					a.terminalPct = 50
					page := &s.docker.images
					shot := func(scene string) { tt.Frame(); saveShot(t, tt, "btd-img-"+scene+"-"+name+".png") }
					shot("local")
					page.hub.source, page.mode, a.settings.DockerHubSearch = imgHubFixture{}, 1, true
					tt.Frame()
					p.until(t, "Hub library", func() bool { return page.hub.results.read })
					shot("online")
					a.openDockerHubTags(s, &page.hub, page.hub.results.rows[0])
					p.until(t, "Hub tags", func() bool { return page.hub.tags.load.read })
					shot("tags")
					page.hub.tags = nil
					a.openDockerImgDialog(s, imgPull, nil)
					page.dialog.value, page.dialog.mirror = "nginx:stable", "mirror.example"
					page.dialog.hubPlatformChoices = []string{"linux/amd64", "linux/arm64/v8"}
					shot("pull")
					a.openDockerImgDialog(s, imgBuild, nil)
					page.dialog.buildMode = 1
					shot("build")
					a.openDockerImgDialog(s, imgPush, page.rows[:1])
					page.dialog.setRegistry(config.DockerRegistry{Address: "registry.example", Namespace: "dev"})
					shot("push")
					page.dialog = nil
					a.openDockerPage(s, dockerSecRegistry)
					tt.Frame()
					p.until(t, "registry", func() bool { return s.docker.registry.load.read })
					shot("registries")
					a.openDockerLogin(s, a.dockerResources(s))
					shot("login")
				})
			}
		}
	}
}
