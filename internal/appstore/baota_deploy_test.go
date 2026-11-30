package appstore

import (
	"archive/zip"
	"bytes"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"finallyshell/internal/appstore/baota"

	"github.com/goccy/go-yaml"
)

const baotaTestCompose = `# synthetic vendor template
services:
  demo:
    image: "example.invalid/sample/demo:${APP_VERSION}"
    ports:
      - "${HOST_IP}:${PUBLIC_PORT}:8080/tcp"
    environment:
      DEMO_TITLE: "${TITLE}"
      DEMO_SECRET: "${DEMO_SECRET}"
`

func TestBaotaDeploymentRender(t *testing.T) {
	const title = `chosen $TITLE ${BAOTA_PARAM_TITLE} $$ # literal`
	row := baotaTestRow(t, `,
		"appversion":[{"m_version":"1","s_version":["2","3"]}],
		"field":[
			{"attr":"PUBLIC_PORT","type":"number","default":18080},
			{"attr":"HOST_IP","type":"text","default":"0.0.0.0"},
			{"attr":"UNUSED","type":"text","default":"sample-unused"}
		],
		"env":[
			{"key":"PUBLIC_PORT","type":"port","default":18080},
			{"key":"TITLE","type":"text","default":"sample-catalog"},
			{"key":"DEMO_SECRET","type":"text","default":"sample-secret"}
		]`)
	archive := baotaTestOpen(t, baotaTestZIP(t, baotaTestCompose, "PUBLIC_PORT=9999\nTITLE=sample-dotenv\nBIND_IP=0.0.0.0\n",
		baotaTestMember{"baota-container.env", "DEMO_TITLE=sample-archive\nDEMO_UNUSED=sample-archive\n"}))
	app, err := BaotaDeployment(row, archive, "synthetic catalog")
	if err != nil {
		t.Fatal(err)
	}
	if app.Source != "synthetic catalog" || app.ID != row.ID || app.Name != row.Title || app.License != "" || app.Homepage != "" {
		t.Fatalf("unexpected deployment identity: %+v", app)
	}
	if len(app.Params) != 3 || app.DefaultVersion() != "1.2" || !VersionAllowed(app, "1.3") {
		t.Fatalf("unexpected form or versions: %+v, %+v", app.Params, app.Versions)
	}
	for _, forbidden := range []string{"vendor template", "sample-catalog", "sample-secret", "sample-unused", "0.0.0.0", "9999"} {
		if strings.Contains(app.Compose, forbidden) {
			t.Errorf("converted Compose retained %q", forbidden)
		}
	}
	for _, tc := range []struct {
		name, bind string
		external   bool
	}{
		{"default binding", "127.0.0.1", false},
		{"explicit external binding", "0.0.0.0", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := RenderBaotaDeployment(app, Install{Name: "sample", Version: "1.3", External: tc.external,
				Values: map[string]string{"BAOTA_PARAM_TITLE": title, "HOST_IP": "0.0.0.0", "BIND_IP": "0.0.0.0"}})
			if err != nil {
				t.Fatal(err)
			}
			values, err := ParseEnv(r.Env)
			if err != nil {
				t.Fatal(err)
			}
			if values["BIND_IP"] != tc.bind || values["VERSION"] != "1.3" || r.Values["BAOTA_PARAM_TITLE"] != title || !slices.Equal(r.Ports, []int{18080}) {
				t.Fatal("unexpected rendered binding, version, title or ports")
			}
			if values["BAOTA_PARAM_TITLE"] != "" || values["BAOTA_PARAM_DEMO_SECRET"] != "" || !slices.Contains(r.Secrets, "BAOTA_PARAM_TITLE") {
				t.Fatal("container environment was duplicated in the project dotenv or kept as public metadata")
			}
			secret := r.Values["BAOTA_PARAM_DEMO_SECRET"]
			if len(secret) != 20 || secret == "sample-secret" || !slices.Contains(r.Secrets, "BAOTA_PARAM_DEMO_SECRET") {
				t.Fatal("missing generated secret or secret marking")
			}
			compose := r.Files[ComposeFile]
			service := baotaTestService(t, compose)
			if service.Image != "example.invalid/sample/demo:1.3" || !slices.Equal(service.Ports, []string{tc.bind + ":18080:8080"}) {
				t.Fatalf("unexpected rendered image or ports: %q, %v", service.Image, service.Ports)
			}
			if service.Environment != nil || bytes.ContainsRune(compose, '$') || bytes.Contains(compose, []byte(secret)) {
				t.Error("rendered Compose contains inline environment, interpolation or the generated secret")
			}
			if !slices.Equal(service.EnvFile, []string{"baota-container.env"}) {
				t.Errorf("unexpected service env_file: %v", service.EnvFile)
			}
			wantEnv := "DEMO_SECRET='" + secret + "'\nDEMO_TITLE='" + title + "'\n"
			if len(r.Files) != 2 || string(r.Files["baota-container.env"]) != wantEnv {
				t.Error("expected only the rendered Compose and its single-quoted container environment")
			}
			if service.Labels[LabelVersion] != "1.3" || service.Labels[LabelApp] != row.ID {
				t.Fatalf("unexpected rendered ownership labels: %+v", service.Labels)
			}
		})
	}
	for _, tc := range []Install{
		{Name: "sample", Version: "1.99"},
		{Name: "sample", Values: map[string]string{"BAOTA_PARAM_PUBLIC_PORT": "0", "BAOTA_PARAM_TITLE": "title"}},
		{Name: "sample", Values: map[string]string{"BAOTA_PARAM_PUBLIC_PORT": "1:2", "BAOTA_PARAM_TITLE": "title"}},
		{Name: "sample", CustomCompose: app.Compose},
		{Name: "sample", Values: map[string]string{"BAOTA_PARAM_TITLE": `sample\'`}},
		{Name: "sample", GPU: true},
		{Name: "sample", Databases: map[int]DatabaseTarget{0: {}}},
	} {
		if _, err := RenderBaotaDeployment(app, tc); err == nil {
			t.Errorf("unsafe or incomplete install accepted: %+v", tc)
		}
	}
	if _, err := RenderBaotaDeployment(app, Install{Name: "sample"}); err != (FieldError{"BAOTA_PARAM_TITLE"}) {
		t.Fatalf("expected catalog and dotenv title defaults to be ignored, got %v", err)
	}
	if UpdateAllowed(app, "1.2", "1.3") {
		t.Fatal("updating only .env would leave the rendered image unchanged")
	}
	if err := ValidateBaotaDeployment(app, row, archive, "synthetic catalog"); err != nil {
		t.Fatalf("unchanged deployment rejected: %v", err)
	}
	withEnvFile := *app
	withEnvFile.Compose += "    env_file: ['sample.env']\n"
	if _, err := RenderBaotaDeployment(&withEnvFile, Install{Name: "sample", Values: map[string]string{"BAOTA_PARAM_TITLE": title}}); err != (FieldError{"COMPOSE"}) {
		t.Fatalf("expected a supplied env_file to be rejected, got %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*App)
	}{
		{"compose replacement", func(app *App) { app.Compose = "services:\n  demo:\n    image: demo:1\n" }},
		{"validation change", func(app *App) { app.Params[0].Type = ParamString }},
		{"adjacent file", func(app *App) { app.Files = map[string][]byte{"sample.txt": []byte("sample")} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			modified := *app
			modified.Params = slices.Clone(app.Params)
			tc.edit(&modified)
			if err := ValidateBaotaDeployment(&modified, row, archive, "synthetic catalog"); !errors.Is(err, ErrBaotaIncompatible) {
				t.Fatalf("expected modified deployment to be rejected, got %v", err)
			}
		})
	}
}

func TestBaotaDeploymentFixedImage(t *testing.T) {
	row := baotaTestRow(t, `,"appversion":[{"m_version":"2","s_version":[]}]`)
	compose := "version: '3.8'\nservices:\n  demo:\n    image: demo:1.4\n    ports: ['18080:8080', '127.0.0.1:18081:8081/tcp']\n"
	app, err := BaotaDeployment(row, baotaTestOpen(t, baotaTestZIP(t, compose, "")), "  ")
	if err != nil {
		t.Fatal(err)
	}
	if app.Source == "" || app.DefaultVersion() != "1.4" || VersionAllowed(app, "2") {
		t.Fatalf("fixed image has wrong source or versions: %q, %+v", app.Source, app.Versions)
	}
	r, err := RenderBaotaDeployment(app, Install{Name: "sample", External: true})
	if err != nil {
		t.Fatal(err)
	}
	service := baotaTestService(t, r.Files[ComposeFile])
	if service.Image != "demo:1.4" || !slices.Equal(service.Ports, []string{"127.0.0.1:18080:8080", "127.0.0.1:18081:8081"}) {
		t.Fatalf("unexpected fixed image or ports: %+v", service)
	}
	if !slices.Equal(r.Ports, []int{18080, 18081}) {
		t.Fatalf("fixed ports missing from conflict checks: %v", r.Ports)
	}
	if len(service.EnvFile) != 0 || len(r.Files) != 1 {
		t.Fatal("unexpected env_file for a service without environment")
	}
}

func TestBaotaDeploymentRejectsUnsupportedInstallOptions(t *testing.T) {
	row := baotaTestRow(t, "")
	archive := baotaTestOpen(t, baotaTestZIP(t, "services:\n  demo:\n    image: demo:1\n", ""))
	app, err := BaotaDeployment(row, archive, "sample-source")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Render(app, Install{Name: "sample"}); !errors.Is(err, ErrBaotaIncompatible) {
		t.Fatal("generic renderer accepted a BaoTa deployment")
	}
	for _, in := range []Install{
		{Name: "sample", Domain: "sample.invalid"},
		{Name: "sample", CPU: 2},
		{Name: "sample", MemoryMB: 128},
		{Name: "sample", Timezone: "Asia/Shanghai"},
	} {
		if _, err := RenderBaotaDeployment(app, in); !errors.Is(err, ErrBaotaIncompatible) {
			t.Errorf("unsupported installation option accepted: %v", err)
		}
	}
}

func TestBaotaDeploymentPortParameters(t *testing.T) {
	compose := `services:
  demo:
    image: demo:1
    ports: ['127.0.0.1:${PUBLISHED}:80', '18081:81']
    environment:
      INTERNAL_PORT: '${INTERNAL}'
      REPEATED_PORT: '${PUBLISHED}'
`
	row := baotaTestRow(t, `,"field":[{"attr":"PUBLISHED","type":"port","default":65536}],
		"env":[{"key":"INTERNAL","type":"port","default":81}]`)
	app, err := BaotaDeployment(row, baotaTestOpen(t, baotaTestZIP(t, compose, "")), "")
	if err != nil {
		t.Fatal(err)
	}
	in := Install{Name: "sample", External: true, Values: map[string]string{"BAOTA_PARAM_INTERNAL": "081"}}
	if _, err := RenderBaotaDeployment(app, in); err != (FieldError{"BAOTA_PARAM_PUBLISHED"}) {
		t.Fatalf("expected invalid default to require a user value, got %v", err)
	}
	in.Values["BAOTA_PARAM_PUBLISHED"] = "18081"
	if _, err := RenderBaotaDeployment(app, in); err == nil {
		t.Fatal("accepted duplicate fixed and selected host port")
	}
	in.Values["BAOTA_PARAM_PUBLISHED"] = "018080"
	r, err := RenderBaotaDeployment(app, in)
	if err != nil {
		t.Fatal(err)
	}
	service := baotaTestService(t, r.Files[ComposeFile])
	if !slices.Equal(r.Ports, []int{18080, 18081}) || !slices.Equal(service.Ports, []string{"127.0.0.1:18080:80", "127.0.0.1:18081:81"}) {
		t.Fatalf("unexpected host port check or bindings: %v, %v", r.Ports, service.Ports)
	}
	if string(r.Files["baota-container.env"]) != "INTERNAL_PORT='81'\nREPEATED_PORT='18080'\n" {
		t.Fatal("expected validated and normalized port parameters in the container environment")
	}
}

func TestBaotaDeploymentFailures(t *testing.T) {
	row := baotaTestRow(t, "")
	if app, err := BaotaDeployment(row, nil, ""); app != nil || !errors.Is(err, ErrBaotaTemplateMissing) {
		t.Fatalf("missing archive: app=%v err=%v", app, err)
	}
	if _, err := baota.OpenArchive(bytes.NewReader([]byte("synthetic")), 9, "."); !errors.Is(err, baota.ErrInvalid) {
		t.Fatalf("bad ZIP: %v", err)
	}
	emptyZIP := baotaTestZIP(t, "", "DEMO=sample\n")
	if _, err := baota.OpenArchive(bytes.NewReader(emptyZIP), int64(len(emptyZIP)), "."); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing Compose member: %v", err)
	}
	valid := "services:\n  demo:\n    image: demo:1\n"
	badCRC := baotaTestZIP(t, valid, "")
	i := bytes.Index(badCRC, []byte("demo:1"))
	if i < 0 {
		t.Fatal("fixture requires a stored member")
	}
	badCRC[i] = 's'
	if app, err := BaotaDeployment(row, baotaTestOpen(t, badCRC), ""); app != nil || !errors.Is(err, ErrBaotaTemplateInvalid) {
		t.Fatalf("bad CRC: app=%v err=%v", app, err)
	}
	for _, tc := range []struct{ name, compose string }{
		{"multi document", valid + "---\n" + valid},
		{"invalid YAML", valid + "    ports: [\n"},
		{"duplicate key", valid + "    'image': demo:2\n"},
		{"duplicate environment key", valid + "    environment: {TITLE: '${A}', 'TITLE': '${B}'}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, err := BaotaDeployment(row, baotaTestOpen(t, baotaTestZIP(t, tc.compose, "")), "")
			if app != nil || !errors.Is(err, ErrBaotaTemplateInvalid) {
				t.Fatalf("app=%v err=%v", app, err)
			}
		})
	}
}

func TestBaotaDeploymentIncompatible(t *testing.T) {
	base := "services:\n  demo:\n    image: demo:1\n"
	row := baotaTestRow(t, `,"env":[{"key":"TITLE","type":"text"}]`)
	for _, tc := range []struct{ name, compose, reason string }{
		{"anchor", "services:\n  demo: &demo\n    image: demo:1\n", "anchor"},
		{"alias", base + "    environment: {TITLE: *label}\n", "alias"},
		{"tag", "services:\n  demo:\n    image: !!str demo:1\n", "tag"},
		{"unknown top level", base + "x-example: sample\n", "x-example"},
		{"multiple services", base + "  second:\n    image: demo:1\n", "service"},
		{"multiple reasons", base + "    command: [sample]\n    entrypoint: [sample]\n", "line 4: service field \"command\" is unsupported\nline 5: service field \"entrypoint\" is unsupported"},
		{"image repository variable", "services:\n  demo:\n    image: '${REPOSITORY}:1'\n", "image"},
		{"version fallback", "services:\n  demo:\n    image: 'demo:${VERSION:-sample}'\n", "image"},
		{"unlisted versions", "services:\n  demo:\n    image: 'demo:${VERSION}'\n", "appversion"},
		{"host alias without metadata", base + "    ports: ['${HOST_IP}:18080:80']\n", "HOST_IP"},
		{"port without metadata", base + "    ports: ['${PUBLISHED}:80']\n", "PUBLISHED"},
		{"wildcard host", base + "    ports: ['0.0.0.0:18080:80']\n", "ports"},
		{"UDP", base + "    ports: ['18080:80/udp']\n", "ports"},
		{"invalid port", base + "    ports: ['65536:80']\n", "ports"},
		{"long port notation", base + "    ports: [{target: 80, published: 18080}]\n", "ports"},
		{"literal environment", base + "    environment: {TITLE: sample}\n", "environment"},
		{"ambient environment", base + "    environment: {TITLE: null}\n", "environment"},
		{"unknown environment", base + "    environment: {TITLE: '${UNDECLARED}'}\n", "UNDECLARED"},
		{"embedded environment", base + "    environment: {TITLE: 'prefix-${TITLE}'}\n", "environment"},
		{"nonportable environment key", base + "    environment: {demo_title: '${TITLE}'}\n", "environment requires a valid key"},
		{"external environment file", base + "    env_file: ['baota-container.env']\n", "env_file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, err := BaotaDeployment(row, baotaTestOpen(t, baotaTestZIP(t, tc.compose, "")), "")
			if app != nil || !errors.Is(err, ErrBaotaIncompatible) || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("app=%v err=%v, want %q", app, err, tc.reason)
			}
		})
	}
	for _, key := range strings.Fields("build privileged volumes devices label_file configs secrets network_mode pid ipc cap_add post_start pre_stop healthcheck runtime gpus depends_on extends restart container_name") {
		t.Run(key, func(t *testing.T) {
			row := baotaTestRow(t, "")
			compose := base + "    " + key + ": sample\n"
			app, err := BaotaDeployment(row, baotaTestOpen(t, baotaTestZIP(t, compose, "")), "")
			if app != nil || !errors.Is(err, ErrBaotaIncompatible) || !strings.Contains(err.Error(), key) {
				t.Fatalf("app=%v err=%v, want %s", app, err, key)
			}
		})
	}
	row = baotaTestRow(t, `,"scripts":{"sample":"sample"},"volumes":{"sample":{"type":"file"}},"depend":[{"appname":"sample"}],"gpu":true`)
	app, err := BaotaDeployment(row, baotaTestOpen(t, baotaTestZIP(t, base, "")), "")
	if app != nil || !errors.Is(err, ErrBaotaIncompatible) {
		t.Fatalf("app=%v err=%v", app, err)
	}
	for _, reason := range []string{"depend", "gpu", "scripts", "volumes"} {
		if !slices.Contains(strings.Split(err.Error(), "\n"), reason) {
			t.Errorf("expected separate reason %q in %v", reason, err)
		}
	}
}

func baotaTestRow(t *testing.T, config string) baota.App {
	t.Helper()
	data := `[{"appid":1,"appname":"demo","appstatus":1,"apptitle":"Sample Demo","appdesc":"Synthetic fixture","apptype":"sample"` + config + `}]`
	catalog, err := baota.ParseCatalog(strings.NewReader(data), nil)
	if err != nil || len(catalog.Apps) != 1 {
		t.Fatalf("bad fixture catalog: %+v, %v", catalog, err)
	}
	return catalog.Apps[0]
}

type baotaTestMember struct{ name, content string }

func baotaTestZIP(t *testing.T, compose, dotenv string, extra ...baotaTestMember) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, file := range append([]baotaTestMember{{"docker-compose.yml", compose}, {EnvFile, dotenv}}, extra...) {
		if file.content == "" {
			continue
		}
		out, err := w.CreateHeader(&zip.FileHeader{Name: file.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.Write([]byte(file.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func baotaTestOpen(t *testing.T, raw []byte) *baota.Archive {
	t.Helper()
	archive, err := baota.OpenArchive(bytes.NewReader(raw), int64(len(raw)), ".")
	if err != nil {
		t.Fatal(err)
	}
	return archive
}

type baotaTestServiceSpec struct {
	Image       string
	Ports       []string
	Environment map[string]string
	EnvFile     []string `yaml:"env_file"`
	Labels      map[string]string
}

func baotaTestService(t *testing.T, data []byte) baotaTestServiceSpec {
	t.Helper()
	var doc struct {
		Services map[string]baotaTestServiceSpec
	}
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Services) != 1 {
		t.Fatalf("invalid rendered Compose: %s (%v)", data, err)
	}
	return doc.Services["demo"]
}
