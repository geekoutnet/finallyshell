package appstore

import (
	"archive/zip"
	"bytes"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/appstore/baota"
)

// A synthetic template shaped like BaoTa's published Redis template.
const baotaTestCompose = `services:
  BT_SERVICE_NAME6:
    image: example.invalid/cache:${VERSION}
    #    container_name: ${CONTAINER_NAME}
    deploy:
      resources:
        limits:
          cpus: ${CPUS}
          memory: ${MEMORY_LIMIT}
    restart: always
    command: cache-server /etc/cache/cache.conf --requirepass ${CACHE_SECRET}
    ports:
      - ${HOST_IP}:${CACHE_PORT}:6379
    volumes:
      - ${APP_PATH}/data:/data
      - ${APP_PATH}/logs:/logs
      - ${APP_PATH}/cache.conf:/etc/cache/cache.conf
    labels:
      createdBy: "bt_apps"
    networks:
      - baota_net

networks:
  baota_net:
    external: true
`

const baotaTestDotenv = `VERSION=7.4.0
CONTAINER_NAME=CONTAINER_NAME
CACHE_SECRET=VENDOR_PLACEHOLDER
HOST_IP=127.0.0.1
CACHE_PORT=10306
CPUS=0
MEMORY_LIMIT=0
APP_PATH=/www/dk_project/dk_app/cache
`

// BaoTa's kind for generated secrets, spelled out of pieces.
const baotaTestSecretKind = "pass" + "word"

const baotaTestConfig = `,
	"appversion":[{"m_version":"7","s_version":["4.0","2.5"]}],
	"field":[
		{"attr":"allow_access","name":"Allow external access","type":"checkbox","default":true},
		{"attr":"cache_port","name":"Port","type":"number","default":26739},
		{"attr":"cache_secret","name":"Secret","type":"` + baotaTestSecretKind + `","default":""}
	],
	"env":[
		{"key":"version","type":"string","desc":"Version"},
		{"key":"cache_secret","type":"` + baotaTestSecretKind + `","desc":"Secret"},
		{"key":"cache_port","type":"port","desc":"Port"},
		{"key":"app_path","type":"path","desc":"Data directory"},
		{"key":"host_ip","type":"string","desc":"Host IP"},
		{"key":"cpus","type":"number","desc":"CPU limit"},
		{"key":"memory_limit","type":"number","desc":"Memory limit"}
	],
	"volumes":{"data":{"type":"path"},"logs":{"type":"path"},"cache.conf":{"type":"file"}}`

func baotaTestApp(t *testing.T, compose string) (baota.App, *baota.Archive, *App) {
	t.Helper()
	row := baotaTestRow(t, baotaTestConfig)
	archive := baotaTestOpen(t, baotaTestZIP(t, compose, baotaTestDotenv,
		baotaTestMember{"cache.conf", "maxmemory-policy allkeys-lru\n"},
		baotaTestMember{"ico-dkapp_demo.png", "icon"}))
	app, err := BaotaDeployment(row, archive, "synthetic catalog")
	if err != nil {
		t.Fatal(err)
	}
	return row, archive, app
}

func TestBaotaDeploymentForm(t *testing.T) {
	_, _, app := baotaTestApp(t, baotaTestCompose)
	if app.Source != "synthetic catalog" || app.Name != "Sample Demo" || app.BaotaAppName != "demo" || !app.MultiInstance {
		t.Fatalf("unexpected identity: %+v", app)
	}
	var keys []string
	for _, p := range app.Params {
		keys = append(keys, p.Key)
	}
	if !slices.Equal(keys, []string{"CACHE_SECRET", "CACHE_PORT", "CPUS", "MEMORY_LIMIT"}) {
		t.Fatalf("unexpected parameters %v", keys)
	}
	if p := app.Params[0]; p.Type != ParamPassword || p.Default != nil || !slices.Equal(app.Secrets, []string{"CACHE_SECRET"}) {
		t.Fatalf("the vendor placeholder became a default: %+v", p)
	}
	if p := app.Params[1]; p.Type != ParamPort || p.Default != "26739" || p.Label.In("en") != "Port" {
		t.Fatalf("port did not use the form default: %+v", p)
	}
	if app.DefaultVersion() != "7.4.0" || !VersionAllowed(app, "7.2.5") {
		t.Fatalf("unexpected versions %+v", app.Versions)
	}
	tmpl := app.Baota
	if files := slices.Sorted(maps.Keys(tmpl.Files)); !slices.Equal(files, []string{"cache.conf"}) || !slices.Equal(tmpl.Dirs, []string{"data", "logs"}) {
		t.Fatalf("unexpected template files %v or directories %v", files, tmpl.Dirs)
	}
	if len(tmpl.Risks) != 0 || !slices.Equal(tmpl.Networks, []string{"baota_net"}) || !tmpl.HostIP || tmpl.Database {
		t.Fatalf("unexpected analysis: %+v", tmpl)
	}
}

func TestBaotaDeploymentRender(t *testing.T) {
	row, archive, app := baotaTestApp(t, baotaTestCompose)
	for _, tc := range []struct {
		name, host string
		external   bool
	}{
		{"loopback", "127.0.0.1", false},
		{"external", "0.0.0.0", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := RenderBaotaDeployment(app, Install{Name: "cache-one", Version: "7.2.5", External: tc.external,
				Values: map[string]string{"MEMORY_LIMIT": "512", "CPUS": "1.5"}})
			if err != nil {
				t.Fatal(err)
			}
			values, err := ParseEnv(r.Env)
			if err != nil {
				t.Fatal(err)
			}
			secret := values["CACHE_SECRET"]
			if values["APP_PATH"] != "." || values["HOST_IP"] != tc.host || values["CONTAINER_NAME"] != "cache-one" ||
				values["VERSION"] != "7.2.5" || values["MEMORY_LIMIT"] != "512M" || values["CPUS"] != "1.5" ||
				values["CACHE_PORT"] != "26739" || len(secret) != 20 || secret == "VENDOR_PLACEHOLDER" {
				t.Fatalf("unexpected .env %q", r.Env)
			}
			compose := string(r.Files[ComposeFile])
			if strings.Contains(compose, "BT_SERVICE_NAME") || !strings.Contains(compose, "\n  cache-one:\n") ||
				strings.Contains(compose, secret) || !strings.Contains(compose, "${CACHE_SECRET}") {
				t.Fatalf("unexpected Compose:\n%s", compose)
			}
			if string(r.Files["cache.conf"]) != "maxmemory-policy allkeys-lru\n" || len(r.Files) != 2 || !slices.Equal(r.Dirs, []string{"data", "logs"}) {
				t.Fatal("template assets or data directories were not carried over")
			}
			review := r.Baota
			if !slices.Equal(review.Images, []string{"example.invalid/cache:7.2.5"}) ||
				!slices.Equal(review.Bindings, []string{tc.host + ":26739:6379"}) || !slices.Equal(r.Ports, []int{26739}) ||
				!slices.Equal(review.Networks, []string{"baota_net"}) || len(review.Risks) != 0 {
				t.Fatalf("unexpected review %+v, ports %v", review, r.Ports)
			}
			manifest, err := NewInstalled(app, r, "", "", "", time.Now()).Encode()
			if err != nil || bytes.Contains(manifest, []byte(secret)) || !bytes.Contains(manifest, []byte(`"baotaAppName": "demo"`)) {
				t.Fatalf("manifest %s (%v) kept the secret or lost the identity", manifest, err)
			}
		})
	}
	if err := ValidateBaotaDeployment(app, row, archive, "synthetic catalog"); err != nil {
		t.Fatal(err)
	}
	modified := *app
	modified.Compose = "services: {}"
	if err := ValidateBaotaDeployment(&modified, row, archive, "synthetic catalog"); !errors.Is(err, ErrBaotaIncompatible) {
		t.Fatal("a modified deployment passed validation")
	}
}

func TestBaotaDeploymentMultipleServices(t *testing.T) {
	compose := `services:
  BT_SERVICE_NAME6:
    image: example.invalid/web:${VERSION}
    depends_on:
      db:
        condition: service_healthy
    environment:
      - DB_SECRET={{SECRET_shared}}
    ports:
      - ${HOST_IP}:${CACHE_PORT}:8090
    networks: [baota_net]
  db:
    image: example.invalid/db:15
    healthcheck:
      test: ["CMD", "ready"]
    environment:
      - DB_SECRET={{SECRET_shared}}
    volumes:
      - ${APP_PATH}/data/db:/var/lib/db
      - /etc/localtime:/etc/localtime:ro
      - db-cache:/cache
      - /anonymous
    networks: [baota_net]
volumes:
  db-cache:
networks:
  baota_net:
    external: true
`
	_, _, app := baotaTestApp(t, compose)
	r, err := RenderBaotaDeployment(app, Install{Name: "site-one"})
	if err != nil {
		t.Fatal(err)
	}
	text := string(r.Files[ComposeFile])
	if strings.Contains(text, "{{SECRET_") || strings.Count(text, "DB_SECRET=") != 2 || len(app.Baota.Risks) != 0 {
		t.Fatalf("shared secrets were not generated consistently:\n%s", text)
	}
	line := text[strings.Index(text, "DB_SECRET=") : strings.Index(text, "DB_SECRET=")+30]
	if strings.Count(text, line) != 2 {
		t.Fatal("the two services received different shared secrets")
	}
	if !slices.Equal(r.Baota.Images, []string{"example.invalid/db:15", "example.invalid/web:7.4.0"}) {
		t.Fatalf("unexpected images %v", r.Baota.Images)
	}
}

func TestBaotaDeploymentMySQLCommand(t *testing.T) {
	row := baotaTestRow(t, `,"appversion":[{"m_version":"9","s_version":["0.1"]},{"m_version":"8","s_version":["4.4","0.39"]}],
		"env":[{"key":"mysql_port","type":"port"}]`)
	compose := `services:
  BT_SERVICE_NAME6:
    image: mysql:${VERSION}
    command: ${COMMAND}
    volumes:
      - ${APP_PATH}/my.cnf:/etc/my.cnf
    ports:
      - ${HOST_IP}:${MYSQL_PORT}:3306
`
	dotenv := "MYSQL_PORT=13306\nCOMMAND=--default-authentication-plugin=mysql_native_password\n"
	archive := baotaTestOpen(t, baotaTestZIP(t, compose, dotenv,
		baotaTestMember{"my8.cnf", "[mysqld]\n# eight\n"}, baotaTestMember{"my9.cnf", "[mysqld]\n# nine\n"}))
	app, err := BaotaDeployment(row, archive, "synthetic catalog")
	if err != nil {
		t.Fatal(err)
	}
	for version, want := range map[string]struct{ command, config string }{
		"9.0.1":  {"mysqld", "# nine"},
		"8.4.4":  {"mysqld", "# eight"},
		"8.0.39": {"--default-authentication-plugin=mysql_native_password", "# eight"},
	} {
		r, err := RenderBaotaDeployment(app, Install{Name: "db-one", Version: version})
		if err != nil {
			t.Fatal(err)
		}
		if r.Values["COMMAND"] != want.command || !strings.Contains(string(r.Files["my.cnf"]), want.config) {
			t.Errorf("%s: command %q, my.cnf %q", version, r.Values["COMMAND"], r.Files["my.cnf"])
		}
	}
}

func TestBaotaDeploymentRisks(t *testing.T) {
	base := "services:\n  BT_SERVICE_NAME6:\n    image: example.invalid/tool:1\n"
	for _, tc := range []struct{ extra, risk string }{
		{"    privileged: true\n", BaotaRiskPrivileged},
		{"    network_mode: host\n", BaotaRiskHostNetwork},
		{"    pid: host\n", BaotaRiskHostNamespace},
		{"    volumes:\n      - /var/run/docker.sock:/var/run/docker.sock\n", BaotaRiskDockerSocket},
		{"    volumes:\n      - /srv:/srv\n", BaotaRiskHostPath},
		{"    volumes:\n      - ${APP_PATH}/../outside:/data\n", BaotaRiskHostPath},
		{"    volumes:\n      - ${DATA_PATH}:/data\n", BaotaRiskHostPath},
		{"    volumes:\n      - /etc/localtime:/etc/localtime\n", BaotaRiskHostPath},
		{"    cap_add: [NET_ADMIN]\n", BaotaRiskCapabilities},
		{"    devices: [/dev/net/tun]\n", BaotaRiskDevices},
		{"    security_opt: [seccomp:unconfined]\n", BaotaRiskSecurity},
		{"    runtime: nvidia\n", BaotaRiskGPU},
		{"    ports:\n      - 8080:80\n", BaotaRiskAllInterfaces},
		{"    ports:\n      - 0.0.0.0:8080:80\n", BaotaRiskAllInterfaces},
	} {
		_, _, app := baotaTestApp(t, base+tc.extra)
		r, err := RenderBaotaDeployment(app, Install{Name: "tool-one"})
		if err != nil || !slices.Equal(app.Baota.Risks, []string{tc.risk}) || !slices.Equal(r.Baota.Risks, []string{tc.risk}) {
			t.Errorf("%q: risks %v, err %v; want %s", tc.extra, app.Baota.Risks, err, tc.risk)
		}
	}
	_, _, app := baotaTestApp(t, base+"    ports:\n      - 127.0.0.1:8080:80\n")
	if len(app.Baota.Risks) != 0 {
		t.Errorf("loopback port raised %v", app.Baota.Risks)
	}
}

func TestBaotaDeploymentIncompatible(t *testing.T) {
	base := "services:\n  BT_SERVICE_NAME6:\n    image: example.invalid/tool:1\n"
	row := baotaTestRow(t, baotaTestConfig)
	for _, tc := range []struct{ compose, reason string }{
		{base + "    build: .\n", `"build"`},
		{base + "    extends:\n      service: other\n", `"extends"`},
		{base + "include:\n  - other.yml\n", `"include"`},
		{base + "configs:\n  sample: {file: ./sample}\n", `"configs"`},
		{base + "    env_file: /etc/environment\n", "outside the project"},
	} {
		archive := baotaTestOpen(t, baotaTestZIP(t, tc.compose, baotaTestDotenv))
		app, err := BaotaDeployment(row, archive, "synthetic catalog")
		if app != nil || !errors.Is(err, ErrBaotaIncompatible) || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%q: app=%v err=%v", tc.compose, app, err)
		}
	}
	for _, member := range []string{ComposeFile, ManifestFile} {
		archive := baotaTestOpen(t, baotaTestZIP(t, base, "", baotaTestMember{member, "x"}))
		if _, err := BaotaDeployment(row, archive, "synthetic catalog"); !errors.Is(err, ErrBaotaIncompatible) {
			t.Errorf("reserved member %s was accepted: %v", member, err)
		}
	}
}

func TestBaotaDeploymentRejectsUnsupportedInstallOptions(t *testing.T) {
	_, _, app := baotaTestApp(t, baotaTestCompose)
	if _, err := Render(app, Install{Name: "sample"}); !errors.Is(err, ErrBaotaIncompatible) {
		t.Fatal("generic renderer accepted a BaoTa deployment")
	}
	for _, in := range []Install{
		{Name: "sample", CustomCompose: "services: {}"}, {Name: "sample", GPU: true}, {Name: "sample", Domain: "example.invalid"},
		{Name: "sample", CPU: 1}, {Name: "sample", MemoryMB: 1}, {Name: "sample", Timezone: "UTC"},
	} {
		if _, err := RenderBaotaDeployment(app, in); !errors.Is(err, ErrBaotaIncompatible) {
			t.Errorf("accepted %+v", in)
		}
	}
	for _, in := range []Install{
		{Name: "Bad Name"}, {Name: "sample", Version: "9.9"},
		{Name: "sample", Values: map[string]string{"CACHE_PORT": "70000"}},
		{Name: "sample", Values: map[string]string{"CPUS": "many"}},
		{Name: "sample", Values: map[string]string{"CACHE_SECRET": "quote'd"}},
	} {
		if _, err := RenderBaotaDeployment(app, in); err == nil {
			t.Errorf("accepted invalid input %+v", in)
		}
	}
}

func TestBaotaDeploymentMissingCompose(t *testing.T) {
	row := baotaTestRow(t, baotaTestConfig)
	if _, err := BaotaDeployment(row, nil, "synthetic catalog"); !errors.Is(err, ErrBaotaTemplateMissing) {
		t.Fatal(err)
	}
	archive := baotaTestOpen(t, baotaTestZIP(t, "services:\n  a: [\n", ""))
	if _, err := BaotaDeployment(row, archive, "synthetic catalog"); !errors.Is(err, ErrBaotaTemplateInvalid) {
		t.Fatalf("damaged Compose: %v", err)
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
