package pluginhost

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeHost is a Host whose commands, requests and secrets are in memory.
type fakeHost struct {
	mu      sync.Mutex
	scripts []string
	roots   []bool
	run     func(script string) (string, string, int)
	client  *http.Client
	secrets map[string]string
}

func (h *fakeHost) Run(ctx context.Context, script string, root bool, output func(string)) (string, string, int, error) {
	h.mu.Lock()
	h.scripts, h.roots = append(h.scripts, script), append(h.roots, root)
	h.mu.Unlock()
	if h.run == nil {
		return "", "", 0, nil
	}
	out, errOut, code := h.run(script)
	if output != nil {
		output(out)
	}
	return out, errOut, code, nil
}

func (h *fakeHost) HTTPClient() *http.Client {
	if h.client != nil {
		return h.client
	}
	return http.DefaultClient
}

func (h *fakeHost) SecretGet(key string) (string, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.secrets[key]
	return v, ok, nil
}

func (h *fakeHost) SecretSet(key, value string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.secrets == nil {
		h.secrets = map[string]string{}
	}
	h.secrets[key] = value
	return nil
}

func (h *fakeHost) SecretDelete(key string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.secrets, key)
	return nil
}

func (h *fakeHost) HostID() string    { return "h1" }
func (h *fakeHost) HostTitle() string { return "web-1" }
func (h *fakeHost) Lang() string      { return "zh-Hans" }

const testManifest = `{
  "id": "demo", "name": {"en": "Demo", "zh-Hans": "演示"}, "version": "1.2.0", "scope": "server",
  "permissions": {"ssh": ["exec"], "http": ["*.example.com"]},
  "settings": [
    {"key": "user", "label": "User", "type": "text", "required": true},
    {"key": "token", "label": "Token", "type": "password"},
    {"key": "mode", "label": "Mode", "type": "select", "scope": "global", "default": "fast"}
  ]
}`

const testUI = `{
  "toolbar": [{"label": "Add", "form": "add"}, {"label": "Keys", "settings": true}],
  "table": {"source": "list", "columns": [{"field": "name", "title": "Name", "links": [{"label": "Drop", "action": "drop", "confirm": "Drop {name}?"}]}]},
  "forms": {"add": {"title": "Add", "submit": "add", "fields": [{"name": "name", "label": "Name", "type": "text", "pattern": "^[a-z]+$"}]}},
  "settings": {"validate": "check"}
}`

const testScript = `
exports.list = function (args) { return {rows: [{name: "a", menu: args.menu || ""}], lang: app.lang, host: host.title} }
exports.add = function (args) { if (args.name === "bad") throw new Error("名字不对"); return {ok: true, msg: "added " + args.name} }
exports.run = function (args) { var r = ssh.run("echo " + sh.quote(args.text), {log: true, root: !!args.root}); log("done"); return r }
exports.fetch = function (args) { return http.fetch(args.url, {method: "POST", headers: {"X-A": "1"}, body: "hi"}) }
exports.sign = function () { return crypto.hmac("sha1", "k", "data") + " " + crypto.hash("sha256", "abc") + " " + base64.encode("hi") }
exports.xml = function (args) { return xml.parse(args.text) }
exports.loop = function () { for (;;) {} }
exports.check = function (v) { if (v.user === "nobody") throw "unknown user"; if (v.token !== "t0ken") throw new Error("bad token " + v.token) }
exports.read = function () { return [settings.get("user"), settings.get("token"), settings.get("mode")] }
exports.script = function () { return plugin.file("scripts/hello.sh") }
`

func writePlugin(t *testing.T, dir string, files map[string]string) string {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func demoFiles() map[string]string {
	return map[string]string{"plugin.json": testManifest, "ui.json": testUI, "main.js": testScript, "scripts/hello.sh": "echo hello\n"}
}

func startDemo(t *testing.T, host *fakeHost) (*Instance, *Store) {
	t.Helper()
	p, err := Load(writePlugin(t, t.TempDir(), demoFiles()))
	if err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in, err := Start(p, host, store.Data(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(in.Close)
	return in, store
}

func TestTextIn(t *testing.T) {
	text := Text{"en": "Mount", "zh-Hans": "挂载"}
	if text.In("zh-Hans") != "挂载" || text.In("zh-Hant") != "挂载" || text.In("fr") != "Mount" || (Text{"": "x"}).In("en") != "x" || (Text{"ja": "y"}).In("en") != "y" {
		t.Fatal("Text.In")
	}
}

func TestPermissionsAllowsHost(t *testing.T) {
	p := Permissions{HTTP: []string{"*.aliyuncs.com", "api.example.com"}}
	for host, want := range map[string]bool{"oss-cn-hangzhou.aliyuncs.com": true, "a.b.aliyuncs.com": true, "aliyuncs.com": false, "evilaliyuncs.com": false, "api.example.com": true, "x.api.example.com": false} {
		if p.AllowsHost(host) != want {
			t.Errorf("%s: %v", host, !want)
		}
	}
}

func TestLoadRejectsBadPlugins(t *testing.T) {
	for name, change := range map[string]map[string]string{
		"bad id":         {"plugin.json": strings.Replace(testManifest, `"demo"`, `"Demo!"`, 1)},
		"bad version":    {"plugin.json": strings.Replace(testManifest, `"1.2.0"`, `"1.2"`, 1)},
		"bad permission": {"plugin.json": strings.Replace(testManifest, `["exec"]`, `["sudo"]`, 1)},
		"missing form":   {"ui.json": strings.Replace(testUI, `"form": "add"`, `"form": "nope"`, 1)},
		"two targets":    {"ui.json": strings.Replace(testUI, `"settings": true`, `"settings": true, "action": "x"`, 1)},
		"syntax error":   {"main.js": "exports.x = function ( {"},
		"http help":      {"ui.json": strings.Replace(testUI, `"fields"`, `"help": [{"label": "x", "url": "http://x"}], "fields"`, 1)},
		"http button":    {"ui.json": strings.Replace(testUI, `"settings": true`, `"url": "http://x"`, 1)},
		"url and form":   {"ui.json": strings.Replace(testUI, `"form": "add"`, `"form": "add", "url": "https://x"`, 1)},
	} {
		files := demoFiles()
		for k, v := range change {
			files[k] = v
		}
		if _, err := Load(writePlugin(t, t.TempDir(), files)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCallReturnsValuesAndErrors(t *testing.T) {
	in, _ := startDemo(t, &fakeHost{})
	got, err := in.Call(context.Background(), "list", map[string]any{"menu": "alioss"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := got.(map[string]any)
	rows := m["rows"].([]any)
	if rows[0].(map[string]any)["menu"] != "alioss" || m["lang"] != "zh-Hans" || m["host"] != "web-1" {
		t.Fatalf("list = %#v", got)
	}
	_, err = in.Call(context.Background(), "add", map[string]any{"name": "bad"}, nil)
	var actionErr *ActionError
	if !errors.As(err, &actionErr) || actionErr.Message != "名字不对" {
		t.Fatalf("throw: %v", err)
	}
	if _, err := in.Call(context.Background(), "nope", nil, nil); !errors.Is(err, ErrNoAction) {
		t.Fatalf("missing action: %v", err)
	}
	if !in.Has("add") || in.Has("nope") {
		t.Fatal("Has")
	}
	if got, _ := in.Call(context.Background(), "script", nil, nil); got != "echo hello\n" {
		t.Fatalf("plugin.file = %q", got)
	}
}

func TestSSHRunEnforcesRootAndStreams(t *testing.T) {
	host := &fakeHost{run: func(script string) (string, string, int) { return "hello\n", "", 3 }}
	in, _ := startDemo(t, host)
	var logged strings.Builder
	got, err := in.Call(context.Background(), "run", map[string]any{"text": "it's"}, func(s string) { logged.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	r := got.(map[string]any)
	if r["ok"] != false || r["code"] != int64(3) || r["stdout"] != "hello\n" || host.scripts[0] != `echo 'it'\''s'` || host.roots[0] {
		t.Fatalf("run = %#v, %q", r, host.scripts)
	}
	if logged.String() != "hello\ndone\n" {
		t.Fatalf("log = %q", logged.String())
	}
	if _, err := in.Call(context.Background(), "run", map[string]any{"text": "x", "root": true}, nil); err == nil || !strings.Contains(err.Error(), "as root") {
		t.Fatalf("root without permission: %v", err)
	}
	if len(host.scripts) != 1 {
		t.Fatal("the refused command ran")
	}
}

func TestFetchKeepsToDeclaredHosts(t *testing.T) {
	var got *http.Request
	var body string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://evil.test/", http.StatusFound)
			return
		}
		got = r
		data, _ := io.ReadAll(r.Body)
		body = string(data)
		w.Header().Set("X-Reply", "yes")
		w.WriteHeader(201)
		io.WriteString(w, "created")
	}))
	defer server.Close()
	target, _ := url.Parse(server.URL)
	client := &http.Client{Transport: rewrite{target: target}}
	in, _ := startDemo(t, &fakeHost{client: client})
	res, err := in.Call(context.Background(), "fetch", map[string]any{"url": "https://api.example.com/x"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := res.(map[string]any)
	if r["status"] != int64(201) || r["ok"] != true || r["body"] != "created" || r["headers"].(map[string]any)["x-reply"] != "yes" {
		t.Fatalf("fetch = %#v", r)
	}
	if got.Method != "POST" || got.Header.Get("X-A") != "1" || body != "hi" {
		t.Fatalf("request %v %v %q", got.Method, got.Header, body)
	}
	if _, err := in.Call(context.Background(), "fetch", map[string]any{"url": "https://other.org/"}, nil); err == nil || !strings.Contains(err.Error(), "permission to reach other.org") {
		t.Fatalf("undeclared host: %v", err)
	}
	if _, err := in.Call(context.Background(), "fetch", map[string]any{"url": "https://a.example.com/redirect"}, nil); err == nil || !strings.Contains(err.Error(), "evil.test") {
		t.Fatalf("redirect: %v", err)
	}
}

// rewrite sends every request to target.
type rewrite struct{ target *url.URL }

func (r rewrite) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Hostname() == "evil.test" {
		return nil, errors.New("reached evil.test")
	}
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = r.target.Scheme, r.target.Host
	return http.DefaultTransport.RoundTrip(req)
}

func TestCryptoAndXML(t *testing.T) {
	in, _ := startDemo(t, &fakeHost{})
	got, err := in.Call(context.Background(), "sign", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("abc"))
	// HMAC-SHA1("k", "data"), computed apart.
	if got != "lw3CJvIePCdAJLmp9cy/j+SsqqA= "+hex.EncodeToString(sum[:])+" aGk=" {
		t.Fatalf("sign = %q", got)
	}
	x, err := in.Call(context.Background(), "xml", map[string]any{"text": `<?xml version="1.0"?><R><Buckets><Bucket><Name>a</Name></Bucket><Bucket><Name>b</Name></Bucket></Buckets><IsTruncated>false</IsTruncated></R>`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := x.(map[string]any)["R"].(map[string]any)
	if r["IsTruncated"] != "false" || len(r["Buckets"].(map[string]any)["Bucket"].([]any)) != 2 {
		t.Fatalf("xml = %#v", x)
	}
}

func TestCallStopsAtTheDeadline(t *testing.T) {
	in, _ := startDemo(t, &fakeHost{})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := in.Call(ctx, "loop", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("loop: %v", err)
	}
	if _, err := in.Call(context.Background(), "list", nil, nil); err != nil {
		t.Fatalf("after the deadline: %v", err)
	}
	in.Close()
	if _, err := in.Call(context.Background(), "list", nil, nil); err == nil {
		t.Fatal("call after Close")
	}
}

func TestSettings(t *testing.T) {
	host := &fakeHost{}
	in, store := startDemo(t, host)
	if err := in.SaveSettings(context.Background(), map[string]string{"user": "", "token": "x"}); !errors.Is(err, ErrRequired) {
		t.Fatalf("required: %v", err)
	}
	err := in.SaveSettings(context.Background(), map[string]string{"user": "nobody", "token": "t0ken"})
	var actionErr *ActionError
	if !errors.As(err, &actionErr) || actionErr.Message != "unknown user" {
		t.Fatalf("validate: %v", err)
	}
	if err := in.SaveSettings(context.Background(), map[string]string{"user": "ada", "token": "t0ken", "mode": "slow"}); err != nil {
		t.Fatal(err)
	}
	if host.secrets["plugin/demo/host/h1/token"] != "t0ken" {
		t.Fatalf("secrets = %v", host.secrets)
	}
	// An empty password keeps the saved one, which validate sees.
	if err := in.SaveSettings(context.Background(), map[string]string{"user": "grace", "token": "", "mode": "slow"}); err != nil {
		t.Fatal(err)
	}
	st, err := in.Settings()
	if err != nil || st.Values["user"] != "grace" || st.Values["mode"] != "slow" || !st.Saved["token"] || st.Values["token"] != "" {
		t.Fatalf("Settings = %+v %v", st, err)
	}
	got, _ := in.Call(context.Background(), "read", nil, nil)
	if vals := got.([]any); vals[0] != "grace" || vals[1] != "t0ken" || vals[2] != "slow" {
		t.Fatalf("settings.get = %v", got)
	}
	d := store.Data("demo")
	if v, _ := d.Get("", "mode"); v != "slow" {
		t.Fatal("mode is global")
	}
	if v, _ := d.Get("h1", "user"); v != "grace" {
		t.Fatal("user is per host")
	}
	if gone := d.ForgetHost("h1"); len(gone) != 1 || gone[0] != "plugin/demo/host/h1/token" {
		t.Fatalf("ForgetHost = %v", gone)
	}
	if _, ok := d.Get("h1", "user"); ok {
		t.Fatal("host kept")
	}
}

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	dir := writePlugin(t, t.TempDir(), files)
	data, err := Pack(dir)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func versionOf(data []byte, version string) *IndexVersion {
	sum := sha256.Sum256(data)
	return &IndexVersion{Version: version, File: "demo-" + version + ".zip", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
}

func TestStoreInstallUpgradeUninstall(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := zipOf(t, demoFiles())
	again, _ := Pack(writePlugin(t, t.TempDir(), demoFiles()))
	if !bytes.Equal(data, again) {
		t.Fatal("Pack is not reproducible")
	}
	bad := versionOf(data, "1.2.0")
	bad.SHA256 = strings.Repeat("0", 64)
	if _, err := store.Install("demo", bad, data); err == nil {
		t.Fatal("a bad checksum installed")
	}
	if _, err := store.Install("demo", versionOf(data, "1.3.0"), data); !errors.Is(err, ErrInvalid) {
		t.Fatalf("version mismatch: %v", err)
	}
	p, err := store.Install("demo", versionOf(data, "1.2.0"), data)
	if err != nil || p.Version != "1.2.0" {
		t.Fatal(p, err)
	}
	files := demoFiles()
	files["plugin.json"] = strings.Replace(testManifest, "1.2.0", "1.3.0", 1)
	newer := zipOf(t, files)
	if _, err := store.Install("demo", versionOf(newer, "1.3.0"), newer); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store.Root(), "demo", "1.2.0")); !os.IsNotExist(err) {
		t.Fatal("the old version stayed")
	}
	if err := store.SetDisabled("demo", true); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(store.Root())
	if err != nil || reopened.State().Plugins["demo"].Version != "1.3.0" || !reopened.State().Plugins["demo"].Disabled {
		t.Fatalf("reopened %+v %v", reopened.State(), err)
	}
	if p, err := reopened.Load("demo"); err != nil || p.Version != "1.3.0" {
		t.Fatal(p, err)
	}
	d := reopened.Data("demo")
	_ = d.NoteSecret(d.SecretKey("h1", "token"))
	keys, err := reopened.Uninstall("demo", true)
	if err != nil || len(keys) != 1 {
		t.Fatal(keys, err)
	}
	if _, err := os.Stat(filepath.Join(store.Root(), "demo")); !os.IsNotExist(err) || len(reopened.IDs()) != 0 {
		t.Fatal("not removed")
	}
}

func TestStoreDevMode(t *testing.T) {
	store, _ := OpenStore(t.TempDir())
	dir := writePlugin(t, t.TempDir(), demoFiles())
	p, err := store.AddDev(dir)
	if err != nil || !p.Dev {
		t.Fatal(p, err)
	}
	loaded, err := store.Load("demo")
	if err != nil || !loaded.Dev || loaded.Dir != p.Dir {
		t.Fatal(loaded, err)
	}
	if _, err := store.Uninstall("demo", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal("uninstalling a dev plugin removed the user's folder")
	}
}

func TestUnpackRefusesEscapes(t *testing.T) {
	for _, name := range []string{"../evil", "/abs", "a/../../b", `a\b`} {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		f, _ := w.Create(name)
		f.Write([]byte("x"))
		w.Close()
		if err := Unpack(buf.Bytes(), filepath.Join(t.TempDir(), "p")); err == nil {
			t.Errorf("%q unpacked", name)
		}
	}
}

func TestIndexSignature(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	data := []byte(`{"plugins":[{"id":"demo","name":"Demo","versions":[{"version":"1.0.0","file":"demo-1.0.0.zip","sha256":"00","size":1}]}]}`)
	sig := []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(priv, data)))
	key := base64.StdEncoding.EncodeToString(pub)
	x, err := parseIndex(data, sig, key)
	if err != nil || x.Plugin("demo").Latest().Version != "1.0.0" {
		t.Fatal(x, err)
	}
	if _, err := parseIndex(append(data, ' '), sig, key); !errors.Is(err, ErrSignature) {
		t.Fatalf("changed index: %v", err)
	}
	if _, err := ParseIndex(data, sig); !errors.Is(err, ErrSignature) {
		t.Fatal("another key's signature passed")
	}
}

func TestVersions(t *testing.T) {
	if CompareVersions("1.10.0", "1.9.9") != 1 || CompareVersions("v2.0.67", "2.0.70") != -1 || CompareVersions("1.0.0", "1.0.0") != 0 {
		t.Fatal("CompareVersions")
	}
	if !AppAllows("", "2.0.1") || !AppAllows("2.0.70", "") || AppAllows("2.0.70", "v2.0.69") || !AppAllows("2.0.70", "2.0.70") {
		t.Fatal("AppAllows")
	}
}

func TestFillAndTruthy(t *testing.T) {
	if got := Fill("将【{bucket}】挂载 {n} {missing}", map[string]any{"bucket": "b1", "n": float64(3)}); got != "将【b1】挂载 3 {missing}" {
		t.Fatal(got)
	}
	if Truthy("") || Truthy(false) || Truthy(int64(0)) || Truthy(nil) || !Truthy("x") || !Truthy(true) || !Truthy(1.5) {
		t.Fatal("Truthy")
	}
}

func TestStoreSyncValues(t *testing.T) {
	store, _ := OpenStore(t.TempDir())
	d := store.Data("demo")
	d.Set("", "mode", "slow")
	d.Set("h1", "user", "ada")
	d.NoteSecret(d.SecretKey("h1", "token"))
	values, err := store.SyncValues()
	if err != nil || len(values) != 2 || values[0] != (SyncValue{"demo", "", "mode", "slow"}) || values[1] != (SyncValue{"demo", "h1", "user", "ada"}) {
		t.Fatal(values, err)
	}
	// Another device's settings replace these, adding and deleting.
	other, _ := OpenStore(t.TempDir())
	if err := other.ApplySync(values); err != nil {
		t.Fatal(err)
	}
	if v, _ := other.Data("demo").Get("h1", "user"); v != "ada" {
		t.Fatal("not applied")
	}
	if err := store.ApplySync([]SyncValue{{"demo", "h2", "user", "grace"}, {"bad id!", "", "x", "y"}, {"demo", "../x", "user", "z"}}); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.Get("h1", "user"); ok {
		t.Fatal("a setting deleted on another device stayed")
	}
	if v, _ := d.Get("h2", "user"); v != "grace" || len(d.SecretKeys()) != 1 {
		t.Fatal("applied wrong", v, d.SecretKeys())
	}
	// A settings file that does not read stops the sync of them.
	os.MkdirAll(filepath.Join(store.Root(), "data", "broken"), 0o755)
	os.WriteFile(filepath.Join(store.Root(), "data", "broken", "settings.json"), []byte("{"), 0o600)
	if _, err := store.SyncValues(); err == nil {
		t.Fatal("an unreadable settings file read as none")
	}
}

func TestClearSettings(t *testing.T) {
	host := &fakeHost{}
	in, store := startDemo(t, host)
	if err := in.SaveSettings(context.Background(), map[string]string{"user": "ada", "token": "t0ken", "mode": "slow"}); err != nil {
		t.Fatal(err)
	}
	if err := in.ClearSettings(); err != nil {
		t.Fatal(err)
	}
	d := store.Data("demo")
	if _, ok := d.Get("h1", "user"); ok {
		t.Fatal("the per-host setting stayed")
	}
	if _, ok := host.secrets["plugin/demo/host/h1/token"]; ok || len(d.SecretKeys()) != 0 {
		t.Fatalf("the password stayed: %v %v", host.secrets, d.SecretKeys())
	}
	// A server plugin's global setting serves every server: it stays.
	if v, _ := d.Get("", "mode"); v != "slow" {
		t.Fatal("the global setting went")
	}
	st, _ := in.Settings()
	if st.Saved["token"] || st.Values["user"] != "" {
		t.Fatalf("settings after clearing = %+v", st)
	}
}
