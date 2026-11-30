package app

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"finallyshell/internal/cloudsync"
	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

func TestDockerComposeTemplateSync(t *testing.T) {
	remote := &memRemote{}
	one := newDevice(t, remote)
	entry, err := config.PutComposeTemplate(config.ComposeTemplate{Name: "Sample", Compose: composeStarter, Env: "TOKEN=only-in-secrets"})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(one.a.localPayload())
	if err != nil || strings.Contains(string(raw), entry.Env) || !strings.Contains(string(raw), cloudsync.ListComposeTemplates) {
		t.Fatalf("public payload: %s, %v", raw, err)
	}
	one.a.settings.Sync.Passwords = true
	one.sync(t)
	two := newDevice(t, remote)
	two.a.settings.Sync.Passwords = true
	two.sync(t)
	two.p.until(t, "the template environment", func() bool {
		value, _, _ := composeTemplateEnv(entry.ID)
		return value == entry.Env
	})
	two.a.settings.Sync.Passwords = false
	entry.Env = "TOKEN=kept-locally"
	if _, err := config.PutComposeTemplate(entry); err != nil {
		t.Fatal(err)
	}
	two.sync(t)
	one.use(t)
	templates, err := config.LoadComposeTemplates()
	if err != nil || len(templates) != 1 || templates[0].Env != "TOKEN=only-in-secrets" {
		t.Fatalf("source templates: %+v, %v", templates, err)
	}
	one.sync(t)
	if err := config.UpdateComposeTemplates(func([]config.ComposeTemplate) ([]config.ComposeTemplate, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	one.sync(t)
	two.sync(t)
	if templates, err := config.LoadComposeTemplates(); err != nil || len(templates) != 0 {
		t.Fatalf("deleted template did not sync: %+v, %v", templates, err)
	}
}

func TestDockerComposeTemplateUI(t *testing.T) {
	a, platform, tester, reader, calls := composePageTestApp(t)
	s := a.sessions[0]
	p := &s.docker.compose.templates
	pulls := make(chan string, 1)
	s.docker.compose.templateInput = func(_ context.Context, _ *ssh.Client, input monitor.DockerInput, report func(string)) (string, error) {
		pulls <- input.Script()
		report("pull failed\n")
		return "pull failed", &monitor.DockerExit{Status: 1}
	}
	if _, err := config.PutComposeTemplate(config.ComposeTemplate{Name: "Redis cache", Remark: "shared", Compose: "services:\n  cache:\n    image: redis:7\n"}); err != nil {
		t.Fatal(err)
	}
	composeClickButton(t, tester, locales.DockerTplTitle())
	platform.until(t, "templates loaded", func() bool { return !p.loading && tester.HasText("Redis cache") })
	wantTexts(t, tester, "template metadata", "shared", "redis:7", locales.DockerTplServices(1))
	clickNamed(t, tester, locales.DockerTplSearch())
	tester.Type("missing")
	tester.Frame()
	wantTexts(t, tester, "search", locales.DockerTplEmpty())
	p.filter = ""
	tester.Frame()
	tester.Frame()
	templateRowMenu(t, tester, "Redis cache", locales.DockerTplDuplicate())
	wantTexts(t, tester, "copy editor", locales.DockerTplNew())
	composeClickButton(t, tester, locales.Save())
	platform.until(t, "template copy", func() bool { return p.dialog == nil && tester.HasText("Redis cache (2)") })
	templateRowMenu(t, tester, "Redis cache (2)", locales.DockerTplPull())
	wantTexts(t, tester, "pull confirmation", locales.DockerTplPullConfirm("Redis cache (2)"))
	composeClickButton(t, tester, locales.Cancel())
	select {
	case call := <-calls:
		t.Fatalf("cancel ran %s", call.script)
	case script := <-pulls:
		t.Fatalf("cancel started a pull: %s", script)
	default:
	}
	templateRowMenu(t, tester, "Redis cache (2)", locales.DockerTplPull())
	composeClickButton(t, tester, locales.DockerTplPull())
	platform.until(t, "pull failure", func() bool {
		d := s.docker.compose.dialog
		return d != nil && d.work != nil && d.work.view.done
	})
	if script := <-pulls; !strings.Contains(script, "'-p' 'fs-template' '-f' 'compose.yaml' 'pull'") {
		t.Fatalf("unexpected pull command: %s", script)
	}
	wantTexts(t, tester, "pull output", "pull failed")
	reader.next(t).reply <- dockerReply{d: s.overview.docker.d}
	platform.until(t, "pull refresh", func() bool { return !s.docker.compose.reading && !s.overview.docker.loading })
	composeClickButton(t, tester, locales.Close())
	templateRowMenu(t, tester, "Redis cache (2)", locales.DockerTplDelete())
	composeClickButton(t, tester, locales.Cancel())
	if !tester.HasText("Redis cache (2)") {
		t.Fatal("cancel removed template")
	}
	templateRowMenu(t, tester, "Redis cache (2)", locales.DockerTplDelete())
	composeClickButton(t, tester, locales.DockerTplDelete())
	platform.until(t, "template removed", func() bool { return p.dialog == nil && !p.loading && !tester.HasText("Redis cache (2)") })
	templateRowMenu(t, tester, "Redis cache", locales.DockerTplUse())
	if d := s.docker.compose.dialog; d == nil || d.source != composeFromTemplate || d.remark != "shared" || !strings.Contains(d.code.Buffer.String(), "redis:7") {
		t.Fatalf("template source: %+v", d)
	}
}

func templateRowMenu(t *testing.T, tt *ui.Tester, name, action string) {
	t.Helper()
	r, ok := tt.Find(name)
	if !ok {
		t.Fatalf("no template row %s: %q", name, tt.Texts())
	}
	tt.RightClickAt(r.X+8, r.Y+r.H/2)
	if err := tt.ChooseMenuItem(action); err != nil {
		t.Fatalf("template %q at %+v: %v; menu %q", name, r, err, tt.Menu())
	}
	tt.Frame()
}

func TestDockerComposeExpandedScreenshots(t *testing.T) {
	if os.Getenv("SHOT_DIR") == "" {
		t.Skip("SHOT_DIR is not set")
	}
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			a, p, tt, _, _ := composePageTestApp(t)
			s := a.sessions[0]
			p.SetLocale(lang)
			tt.SetLocale(lang)
			entry, err := config.PutComposeTemplate(config.ComposeTemplate{Name: "Redis cache", Remark: "Shared session storage", Compose: "services:\n  cache:\n    image: redis:7\n", Env: "TZ=UTC\n"})
			if err != nil {
				t.Fatal(err)
			}
			for _, size := range []struct {
				w, h int
				name string
			}{{1280, 820, "1280x820"}, {900, 600, "900x600"}} {
				for _, mode := range []string{"light", "dark"} {
					tt.SetSize(size.w, size.h)
					tt.SetDark(mode == "dark")
					shot := func(scene string) {
						tt.Frame()
						tt.Frame()
						saveShot(t, tt, "compose-"+scene+"-"+size.name+"-"+lang+"-"+mode+".png")
					}
					state := &s.docker.compose
					state.templates.open = false
					state.templates.dialog, state.dialog = nil, nil
					shot("projects")
					composeClickButton(t, tt, locales.DockerTplTitle())
					p.until(t, "template rows", func() bool { return !state.templates.loading && tt.HasText(entry.Name) })
					shot("templates")
					state.templates.dialog = newComposeTemplateDialog(entry)
					shot("template-editor")
					state.templates.open, state.templates.dialog = false, nil
					a.openComposeNew(s)
					applyComposeTemplate(state.dialog, entry)
					state.dialog.name = "cache"
					state.dialog.saveTemplate = true
					shot("new-from-template")
					state.dialog = &composeDialog{client: s.client, project: state.projects(&s.overview.docker.d)[0], title: locales.DockerComposeXBackups(), backup: &composeBackupDialog{dir: "/var/backups/finallyshell/compose/shop", stop: true}}
					shot("backups")
				}
			}
		})
	}
}

func TestDockerComposeTemplateNeedsConnectionOnlyForServerActions(t *testing.T) {
	a, _, tt, _, _ := composePageTestApp(t)
	s := a.sessions[0]
	p := &s.docker.compose.templates
	p.open = true
	tt.Frame()
	p.dialog = newComposeTemplateDialog(config.ComposeTemplate{Compose: composeStarter})
	s.docker.compose.cli.Flavor = ""
	tt.Frame()
	control, found := tt.AccessByRole(ui.RoleButton, locales.DockerTplValidate())
	if !found || !control.Disabled {
		t.Fatalf("server validate must be disabled: %+v", control)
	}
	control, found = tt.AccessByRole(ui.RoleButton, locales.Save())
	if !found || control.Disabled {
		t.Fatalf("local save must be available: %+v", control)
	}
}

func TestDockerComposeTemplateOfflinePanel(t *testing.T) {
	a, p := testApp(t)
	a.NewTab()
	a.openBottomTab(tabDocker)
	if _, err := config.PutComposeTemplate(config.ComposeTemplate{Name: "Offline template", Compose: composeStarter}); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(a.View, 900, 600)
	p.tt = tt
	tt.Frame()
	composeClickButton(t, tt, locales.DockerTplTitle())
	p.until(t, "offline template", func() bool { return tt.HasText("Offline template") })
	if s := a.connSession(); s.client != nil {
		t.Fatal("template library opened a connection")
	}
}
