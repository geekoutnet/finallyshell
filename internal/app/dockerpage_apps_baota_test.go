package app

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"finallyshell/internal/appstore"
	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

const dockerBaotaTestName = "web_sample"
const dockerBaotaTestID = "baota-7765625f73616d706c65"
const dockerBaotaTestCompose = `services:
  demo:
    image: example.invalid/synthetic:1.4
    ports: ['127.0.0.1:${PUBLIC_PORT}:8080']
    environment:
      SAMPLE_TOKEN: '${SAMPLE_TOKEN}'
      SAMPLE_TEXT: '${SAMPLE_TEXT}'
`

func dockerBaotaTestArchive(t *testing.T, compose string) []byte {
	t.Helper()
	var archive bytes.Buffer
	w := zip.NewWriter(&archive)
	for name, value := range map[string]string{
		"docker-compose.yml":  compose,
		".env":                "SAMPLE_TOKEN=synthetic-vendor-default\n",
		"baota-container.env": "SAMPLE_TOKEN=synthetic-archive-file\n",
	} {
		if value == "" {
			continue
		}
		f, err := w.Create(dockerBaotaTestName + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func dockerBaotaTestFolder(t *testing.T, title string, archive []byte) string {
	t.Helper()
	dir := t.TempDir()
	apps := `[{"appid":3,"appname":"web_sample","apptitle":"` + title + `","appdesc":"Local synthetic app",` +
		`"appstatus":1,"apptype":"web","field":[{"attr":"PUBLIC_PORT","type":"port","default":17892}],` +
		`"env":[{"key":"SAMPLE_TOKEN","type":"text"},{"key":"SAMPLE_TEXT","type":"text"}]},` +
		`{"appid":"invalid","appname":"discarded","appstatus":1}]`
	for name, content := range map[string]string{
		"apps.json": apps, "apptags.json": `[{"type":"web","desc":"Local Web","sort":1}]`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if archive != nil {
		if err := os.Mkdir(filepath.Join(dir, "templates"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "templates", dockerBaotaTestName+".zip"), archive, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func dockerBaotaTestImport(t *testing.T, s *Session, p *fakePlatform, tt *ui.Tester, dir string) *appstore.Catalog {
	t.Helper()
	p.folder = dir
	clickNamed(t, tt, locales.DockerAppImport())
	if err := tt.ChooseMenuItem(locales.DockerAppImportFolder()); err != nil {
		t.Fatal(err)
	}
	p.until(t, "local catalog import", func() bool { return !s.docker.apps.importing && !s.docker.apps.reading })
	page := &s.docker.apps
	if len(page.imports) != 1 || page.imports[0].Baota == nil {
		t.Fatalf("BaoTa catalog was not loaded: %v", page.err)
	}
	return page.imports[0]
}

func TestDockerAppBaotaBrowseWithoutTemplate(t *testing.T) {
	_, s, p, tt, calls := dockerAppsTest(t)
	catalog := dockerBaotaTestImport(t, s, p, tt, dockerBaotaTestFolder(t, "Synthetic Web", nil))
	wantTexts(t, tt, "local BaoTa catalog", "Synthetic Web", "Local synthetic app", dockerBaotaTestName,
		"Local Web", "Browse only", locales.DockerAppSource(catalog.Source), catalog.Source+" · Catalog rows skipped: 1")
	if button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerAppInstall()); ok && !button.Disabled {
		t.Fatal("browse-only entry can be installed")
	}
	p.SetLocale("zh-Hans")
	tt.Frame()
	wantTexts(t, tt, "local BaoTa catalog in Chinese", "仅浏览", "Synthetic Web", "Local Web")
	if s.docker.apps.install != nil || len(calls) != 0 {
		t.Fatal("browsing examined a remote deployment")
	}
}

func TestDockerAppBaotaRejectsUnverifiedTemplate(t *testing.T) {
	for _, tc := range []struct {
		name, english, chinese string
		archive                func(*testing.T) []byte
	}{
		{"damaged", "The BaoTa template ZIP is damaged or invalid.", "宝塔模板 ZIP 已损坏或无效。", func(*testing.T) []byte {
			return []byte("synthetic-archive-file")
		}},
		{"missing Compose", "The BaoTa template ZIP or its Compose file is missing.", "缺少宝塔模板 ZIP 或其中的 Compose 文件。", func(t *testing.T) []byte {
			return dockerBaotaTestArchive(t, "")
		}},
		{"unsupported", "The BaoTa template format is incompatible.", "宝塔模板格式不兼容。", func(t *testing.T) []byte {
			return dockerBaotaTestArchive(t, dockerBaotaTestCompose+"    command: [synthetic-vendor-default]\n")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, s, p, tt, calls := dockerAppsTest(t)
			dockerBaotaTestImport(t, s, p, tt, dockerBaotaTestFolder(t, "Synthetic Web", tc.archive(t)))
			if !tt.HasText("Template available, checked before installation") {
				t.Fatalf("template was not listed before its verification: %q", tt.Texts())
			}
			composeClickButton(t, tt, locales.DockerAppInstall())
			p.until(t, "template rejection", func() bool { return tt.HasText(tc.english) || s.docker.apps.install != nil })
			wantTexts(t, tt, "rejected BaoTa template", tc.english, "Synthetic Web")
			p.SetLocale("zh-Hans")
			tt.Frame()
			wantTexts(t, tt, "rejected BaoTa template in Chinese", tc.chinese)
			text := strings.Join(tt.Texts(), "\n")
			if s.docker.apps.install != nil || len(calls) != 0 || strings.Contains(text, "synthetic-") {
				t.Fatal("invalid template opened an install form, contacted Docker or exposed archive contents")
			}
		})
	}
}

func TestDockerAppBaotaReviewPinsLocalDeployment(t *testing.T) {
	a, s, p, tt, calls := dockerAppsTest(t)
	remoteFiles := &fakeComposeFiles{files: make(map[string]string)}
	s.docker.compose.files = remoteFiles
	a.network.api = &fakeNetwork{}
	dir := dockerBaotaTestFolder(t, "Synthetic Web", dockerBaotaTestArchive(t, dockerBaotaTestCompose))
	catalog := dockerBaotaTestImport(t, s, p, tt, dir)
	const different = "services:\n  demo:\n    image: example.invalid/replaced:2\n"
	replacement := dockerBaotaTestArchive(t, different)
	if err := os.WriteFile(filepath.Join(dir, "templates", dockerBaotaTestName+".zip"), replacement, 0o600); err != nil {
		t.Fatal(err)
	}
	composeClickButton(t, tt, locales.DockerAppInstall())
	p.until(t, "verified local template form", func() bool { return s.docker.apps.install != nil })
	f := s.docker.apps.install
	if f.app.ID != dockerBaotaTestID || f.app.Source != catalog.Source || f.in.Version != "1.4" {
		t.Fatal("installation form came from the wrong row or source")
	}
	if f.in.Values["BAOTA_PARAM_SAMPLE_TOKEN"] == "" || len(calls) != 0 {
		t.Fatal("opening the verified local form did not generate its private value locally")
	}
	wantTexts(t, tt, "verified local template", "Verified template, ready to install")
	const chosen, chosenText = "synthetic-chosen-$SAMPLE_TOKEN", "synthetic chosen text"
	f.in.Values["BAOTA_PARAM_SAMPLE_TOKEN"] = chosen
	f.in.Values["BAOTA_PARAM_SAMPLE_TEXT"] = chosenText
	f.advanced = true
	tt.Frame()
	if tt.HasText(locales.DockerAppEditCompose()) {
		t.Fatal("BaoTa exposed a Compose override")
	}
	f.in.CustomCompose = different
	if _, _, reason := f.render(); reason == "" {
		t.Error("BaoTa accepted an injected Compose override")
	}
	a.dockerAppCheckInstall(s, f)
	p.until(t, "injected Compose rejected", func() bool { return !f.checking })
	if f.review != nil || f.reason != "The BaoTa template format is incompatible." {
		t.Fatal("Compose override entered deployment review")
	}
	f.in.CustomCompose = ""
	converted := f.app.Compose
	f.app.Compose = different
	a.dockerAppCheckInstall(s, f)
	p.until(t, "modified conversion rejected", func() bool { return !f.checking })
	if f.review != nil || f.reason != "The BaoTa template format is incompatible." {
		t.Fatal("modified conversion was not rejected before review")
	}
	f.app.Compose = converted
	// A review must use the archive already loaded when the form opened.
	snapshot := filepath.Join(config.AppCatalogsDir(), catalog.Source, "templates", dockerBaotaTestName+".zip")
	if err := os.WriteFile(snapshot, replacement, 0o600); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	composeClickButton(t, tt, locales.DockerAppReviewDeployment())
	p.until(t, "reviewed local deployment", func() bool { return f.review != nil })
	wantTexts(t, tt, "actual deployment values", "example.invalid/synthetic:1.4", "127.0.0.1:17892:8080")
	clickNamed(t, tt, "Show rendered Compose")
	text := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(text, "baota-container.env") || strings.Contains(text, "SAMPLE_TOKEN=") ||
		strings.Contains(text, chosen) || strings.Contains(text, chosenText) || remoteFiles.made || len(calls) != 0 {
		t.Fatal("review exposed a secret, wrote files or ran Docker")
	}
	_, rendered, reason := f.render()
	if reason != "" {
		t.Fatal(reason)
	}
	f.in.Values["BAOTA_PARAM_SAMPLE_TOKEN"] = "synthetic-later-value"
	f.in.Values["BAOTA_PARAM_PUBLIC_PORT"] = "17893"
	f.app.Compose = different
	p.SetLocale("zh-Hans")
	tt.Frame()
	wantTexts(t, tt, "BaoTa confirmation in Chinese", "将部署的镜像", "实际 TCP 端口绑定", "信任此来源并安装")
	composeClickButton(t, tt, locales.DockerAppTrustInstall())
	call := waitDockerAction(t, calls, "'config' '-q'")
	call.reply <- ""
	call = waitDockerAction(t, calls, "'up' '-d'")
	if call.progress != nil || strings.Contains(call.script, chosen) {
		t.Fatal("the installation exposed an environment value to the command or progress log")
	}
	call.reply <- chosen
	p.until(t, "local deployment completed", func() bool { return s.docker.apps.job != nil && s.docker.apps.job.work.work.view.done })
	if work := s.docker.apps.job.work.work.view; work.err != nil || work.output != "" {
		t.Fatal("deployment failed or exposed unfiltered output")
	}
	project := composeDefaultDir(f.in.Name)
	if remoteFiles.files[project+"/compose.yaml"] != string(rendered.Files[appstore.ComposeFile]) {
		t.Fatal("deployed Compose did not match the review")
	}
	if env := remoteFiles.files[project+"/baota-container.env"]; env != "SAMPLE_TEXT='"+chosenText+"'\nSAMPLE_TOKEN='"+chosen+"'\n" {
		t.Fatal("container environment was not generated from the reviewed values")
	}
	if env := remoteFiles.files[project+"/.env"]; strings.Contains(env, "SAMPLE_TOKEN") || strings.Contains(env, "SAMPLE_TEXT") || !strings.Contains(env, "APP_NAME=") {
		t.Fatal("project dotenv exposed the container environment or lost the project identity")
	}
	manifest := remoteFiles.files[project+"/"+appstore.ManifestFile]
	if !strings.Contains(manifest, `"baotaAppName": "web_sample"`) || !strings.Contains(manifest, `"source": "`+catalog.Source+`"`) ||
		strings.Contains(manifest, chosen) || strings.Contains(manifest, chosenText) {
		t.Fatal("manifest lost the original identity or exposed the service environment")
	}
	composeClickButton(t, tt, locales.Close())
	if s.docker.apps.siteAfterInstall != nil || s.docker.apps.dialog != nil {
		t.Fatal("BaoTa installation opened a website or database setup")
	}
}

func TestDockerAppBaotaOnlyDockerComposeV2(t *testing.T) {
	_, s, p, tt, calls := dockerAppsTest(t)
	dockerBaotaTestImport(t, s, p, tt, dockerBaotaTestFolder(t, "Synthetic Web", dockerBaotaTestArchive(t, dockerBaotaTestCompose)))
	s.docker.compose.cli.Flavor = monitor.ComposeV1
	tt.Frame()
	wantTexts(t, tt, "unsupported Compose engine", "BaoTa installation requires Docker Compose v2 (docker compose).")
	p.SetLocale("zh-Hans")
	tt.Frame()
	wantTexts(t, tt, "unsupported Compose engine in Chinese", "宝塔安装需要 Docker Compose v2（docker compose）。")
	button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerAppInstall())
	if !ok || !button.Disabled || len(calls) != 0 {
		t.Fatal("unverified engine can start BaoTa installation")
	}
}

func TestDockerAppBaotaReviewChecksPublishedPort(t *testing.T) {
	a, s, p, tt, calls := dockerAppsTest(t)
	a.network.api = &fakeNetwork{}
	dockerBaotaTestImport(t, s, p, tt, dockerBaotaTestFolder(t, "Synthetic Web", dockerBaotaTestArchive(t, dockerBaotaTestCompose)))
	composeClickButton(t, tt, locales.DockerAppInstall())
	p.until(t, "verified local template form", func() bool { return s.docker.apps.install != nil })
	f := s.docker.apps.install
	f.in.Values["BAOTA_PARAM_SAMPLE_TEXT"] = "sample text"
	s.overview.docker.d.Containers = []monitor.Container{{Ports: []monitor.PortBinding{{HostPort: 17892, Proto: "tcp"}}}}
	tt.Frame()
	composeClickButton(t, tt, locales.DockerAppReviewDeployment())
	p.until(t, "published port checked", func() bool { return !f.checking })
	if f.review != nil || !tt.HasText(locales.DockerAppPortBusy(17892)) || len(calls) != 0 {
		t.Fatal("conflicting published port entered deployment review")
	}
}

func TestDockerAppBaotaDiscardsStaleTemplateCheck(t *testing.T) {
	for _, transition := range []string{"leave section", "close panel", "switch session", "disconnect"} {
		t.Run(transition, func(t *testing.T) {
			a, s, p, tt, _ := dockerAppsTest(t)
			catalog := dockerBaotaTestImport(t, s, p, tt, dockerBaotaTestFolder(t, "Synthetic Web", dockerBaotaTestArchive(t, dockerBaotaTestCompose)))
			p.drain()
			page := &s.docker.apps
			composeClickButton(t, tt, locales.DockerAppInstall())
			check := page.baotaCheck
			if check == nil {
				t.Fatal("template check was not pending")
			}
			a.dockerBaotaOpenInstall(s, catalog, dockerBaotaTestID)
			if page.baotaCheck != check {
				t.Fatal("second click replaced the pending check")
			}
			var finish func()
			select {
			case finish = <-p.posts:
			case <-time.After(5 * time.Second):
				t.Fatal("template check did not post its result")
			}
			switch transition {
			case "leave section":
				s.docker.section = dockerSecContainers
			case "close panel":
				a.closeSession(a.current())
			case "switch session":
				a.sessions = append(a.sessions, &Session{ID: nextSessionID.Add(1), status: statusClosed})
				a.active = len(a.sessions) - 1
			case "disconnect":
				s.status = statusClosed
			}
			tt.Frame()
			finish()
			p.drain()
			if page.baotaCheck != nil || page.install != nil {
				t.Fatal("stale template check opened a form")
			}
		})
	}
}

func TestDockerAppBaotaManagementAfterRemovingCatalog(t *testing.T) {
	a, s, p, tt, calls := dockerAppsTest(t)
	store := config.AppCatalogsDir()
	original, err := appstore.Import(store, dockerBaotaTestFolder(t, "Original name", nil), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"apps.json", "apptags.json", "."} {
		if err := os.Remove(filepath.Join(store, original.Source, file)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := appstore.Import(store, dockerBaotaTestFolder(t, "Other source", dockerBaotaTestArchive(t, dockerBaotaTestCompose)), false); err != nil {
		t.Fatal(err)
	}
	const project = "baota-managed"
	const manifestFile = "/opt/compose/" + project + "/" + appstore.ManifestFile
	manifest := `{"id":"` + dockerBaotaTestID + `","name":"` + project + `","version":"1.4",` +
		`"marker":"sample-marker","source":"` + original.Source + `","baotaAppName":"web_sample"}`
	run := s.overview.docker.run
	var removed atomic.Bool
	s.overview.docker.run = func(ctx context.Context, client *ssh.Client, script string, progress func(string)) (string, error) {
		switch {
		case strings.Contains(script, "find /opt/compose"):
			if !removed.Load() {
				return manifestFile + "\n", nil
			}
			return "", nil
		case strings.Contains(script, "cat --") && strings.Contains(script, manifestFile):
			return manifest, nil
		case strings.Contains(script, "mv -T --no-clobber --") && strings.Contains(script, manifestFile):
			removed.Store(true)
			return "", nil
		default:
			return run(ctx, client, script, progress)
		}
	}
	a.readDocker = func(context.Context, *ssh.Client) (monitor.Docker, error) {
		return monitor.Docker{Tool: "docker", State: monitor.DockerOK}, nil
	}
	page := &s.docker.apps
	page.mode = 1
	a.refreshDockerApps(s)
	p.until(t, "offline project discovery", func() bool { return !page.reading })
	if len(page.rows) != 1 || page.rows[0].info.Source != original.Source || page.rows[0].app != nil {
		t.Fatal("installed BaoTa project disappeared or switched catalog sources")
	}
	row := page.rows[0]
	wantTexts(t, tt, "offline BaoTa project", project, "web_sample · 1.4 · "+locales.DockerAppUndeployed(), "Update BaoTa projects by editing Compose manually.")
	for _, action := range []struct {
		mode, label, command string
	}{
		{string(monitor.ComposeUp), locales.DockerStart(), "'up' '-d'"},
		{string(monitor.ComposeStop), locales.DockerStop(), "'stop'"},
		{"logs", locales.DockerLogs(), "'logs'"},
		{"uninstall", locales.DockerAppUninstall(), "'down'"},
	} {
		a.dockerAppOpenDialog(s, row, action.mode)
		tt.Frame()
		composeClickButton(t, tt, action.label)
		call := waitDockerAction(t, calls, "'-p' 'baota-managed' '-f' 'compose.yaml' "+action.command)
		call.reply <- ""
		p.until(t, action.mode, func() bool { return page.job != nil && page.job.work.work.view.done })
		if err := page.job.work.work.view.err; err != nil {
			t.Fatal(err)
		}
		composeClickButton(t, tt, locales.Close())
		p.until(t, "project refresh", func() bool { return !page.reading && !s.docker.compose.reading && !s.overview.docker.loading })
	}
	if !removed.Load() || len(page.rows) != 0 {
		t.Fatal("ordinary uninstall did not remove the installed registration")
	}
}
