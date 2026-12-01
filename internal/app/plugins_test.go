package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"finallyshell/internal/config"
	"finallyshell/internal/pluginhost"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// pluginTestRelease is the plugins release with the repository's ossfs
// plugin published, signed with the repository's key.
func pluginTestRelease(t *testing.T) map[string][]byte {
	t.Helper()
	zipData, err := pluginhost.Pack(filepath.Join("..", "..", "plugins", "ossfs"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := pluginhost.Load(filepath.Join("..", "..", "plugins", "ossfs"))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(zipData)
	file := "ossfs-" + p.Version + ".zip"
	index := pluginhost.Index{Plugins: []pluginhost.IndexPlugin{{
		ID: p.ID, Name: p.Name, Description: p.Description, Icon: p.Icon, Tint: p.Tint,
		Versions: []pluginhost.IndexVersion{{Version: p.Version, File: file, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(zipData)), Permissions: p.Permissions}},
	}}}
	data, _ := json.Marshal(index)
	key, err := os.ReadFile(filepath.Join("..", "..", "tools", "plugins", "signing.key"))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := pluginhost.Sign(data, string(key))
	if err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{
		pluginhost.ReleaseURL + pluginhost.IndexFile:     data,
		pluginhost.ReleaseURL + pluginhost.SignatureFile: sig,
		pluginhost.ReleaseURL + file:                     zipData,
	}
}

// pluginTestServer is a server for the ossfs plugin: its scripts run with
// sh over files of a temporary folder, stubs stand for ossfs, fusermount
// and ps, and its OSS API lists one bucket.
type pluginTestServer struct {
	dir    string
	env    []string
	client *http.Client
}

func newPluginTestServer(t *testing.T) *pluginTestServer {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	for name, body := range map[string]string{
		"ossfs": `if [ "$1" = --version ]; then echo 'Aliyun Open Storage Service File System V1.91.12'; exit 0; fi
echo "ossfs $2 fuse.ossfs rw 0 0" >> "$OSSFS_MOUNTS"`,
		"fusermount": `grep -v " $2 fuse.ossfs " "$OSSFS_MOUNTS" > "$OSSFS_MOUNTS.tmp"; mv "$OSSFS_MOUNTS.tmp" "$OSSFS_MOUNTS"`,
		"ps":         `exit 0`,
		"chkconfig":  `exit 0`,
	} {
		os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755)
	}
	os.WriteFile(filepath.Join(dir, "mounts"), nil, 0o644)
	slash := filepath.ToSlash
	srv := &pluginTestServer{dir: dir, env: append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"OSSFS_MOUNTS="+slash(filepath.Join(dir, "mounts")),
		"OSSFS_PASSWD="+slash(filepath.Join(dir, "passwd")),
		"OSSFS_INIT="+slash(filepath.Join(dir, "init")),
		"OSSFS_ROOT="+slash(filepath.Join(dir, "root")),
	)}
	oss := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "OSS LTAItest:") {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `<Error><Code>InvalidAccessKeyId</Code><Message>no</Message></Error>`)
			return
		}
		io.WriteString(w, `<ListAllMyBucketsResult><Buckets><Bucket><Name>demo-bucket</Name><Location>oss-cn-shanghai</Location></Bucket></Buckets></ListAllMyBucketsResult>`)
	}))
	t.Cleanup(oss.Close)
	target, _ := url.Parse(oss.URL)
	srv.client = &http.Client{Transport: pluginTestTransport{target}}
	return srv
}

type pluginTestTransport struct{ target *url.URL }

func (p pluginTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = p.target.Scheme, p.target.Host
	return http.DefaultTransport.RoundTrip(req)
}

func (srv *pluginTestServer) HTTPClient() *http.Client { return srv.client }

func (srv *pluginTestServer) Run(ctx context.Context, script string, root bool, output func(string)) (string, string, int, error) {
	cmd := exec.CommandContext(ctx, "sh", "-s")
	cmd.Stdin, cmd.Env = strings.NewReader(script), srv.env
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if output != nil {
		output(stdout.String())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return stdout.String(), stderr.String(), exit.ExitCode(), nil
	}
	return stdout.String(), stderr.String(), 0, err
}

// pluginTestApp is a desktop whose plugin center reads the test release,
// and whose plugins run against srv.
func pluginTestApp(t *testing.T) (*App, *fakePlatform, *ui.Tester, *Session, *pluginTestServer) {
	t.Helper()
	a, p, tt, s := desktopTestApp(t)
	srv := newPluginTestServer(t)
	release := pluginTestRelease(t)
	a.plugins.fetch = func(_ context.Context, _ *http.Client, u string) ([]byte, error) {
		if data, ok := release[u]; ok {
			return data, nil
		}
		return nil, errPluginNotPublished
	}
	a.plugins.newHost = func(*App, *Session) pluginHostIO { return srv }
	t.Cleanup(func() {
		for id := range a.plugins.registered {
			a.unregisterDesktopApp(pluginAppID(id))
		}
	})
	return a, p, tt, s, srv
}

// pluginPlace moves the window of app on s's desktop to the left, clear of
// the server's card, whose clicks the tester gives the card.
func pluginPlace(a *App, s *Session, app desktopAppID) {
	for _, w := range a.desktopOf(s).windowsOf(app) {
		w.x, w.y = 10, 10
	}
}

func click(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q: %v (texts %q)", label, err, tt.Texts())
	}
	tt.Frame()
}

func TestPluginCenterInstallsAndRunsOSSFS(t *testing.T) {
	a, p, tt, s, srv := pluginTestApp(t)
	if app := desktopAppByID(appPluginCenter); app == nil || app.category != desktopCatPlugins || desktopCenterDescription(app) != locales.PluginCenterAbout() {
		t.Fatal("the plugin center is not in the plugins group")
	}
	if a.desktopOpen(s, appPluginCenter, nil) == nil {
		t.Fatal("the plugin center did not open")
	}
	pluginPlace(a, s, appPluginCenter)
	p.until(t, "the index", func() bool { return a.plugins.index != nil || a.plugins.indexErr != nil })
	if a.plugins.indexErr != nil {
		t.Fatal(a.plugins.indexErr)
	}
	wantTexts(t, tt, "store", locales.PluginCenter(), "Object Storage Mount", locales.PluginPermRoot(), locales.PluginPermHTTP("*.aliyuncs.com"))
	saveShot(t, tt, "plugins-store-en.png")

	click(t, tt, locales.PluginInstall())
	version := a.plugins.index.Plugin("ossfs").Latest().Version
	wantTexts(t, tt, "install question", locales.PluginInstallTitle("Object Storage Mount", version), locales.PluginInstallPerms())
	click(t, tt, locales.PluginInstallNow())
	p.until(t, "the install", func() bool { return a.plugins.registered["ossfs"] })
	app := desktopAppByID(pluginAppID("ossfs"))
	if app == nil || app.category != desktopCatPlugins || app.name() != "Object Storage Mount" || app.available == nil || !app.available(s) {
		t.Fatalf("app = %+v", app)
	}
	tt.Frame()
	wantTexts(t, tt, "installed", locales.PluginInstalled(version), locales.PluginOpen())

	// Open it: no keys yet, so its banner asks for them.
	click(t, tt, locales.PluginOpen())
	pluginPlace(a, s, app.id)
	w := a.desktopOf(s).windowsOf(app.id)
	if len(w) != 1 {
		t.Fatal("the plugin window did not open")
	}
	pw := w[0].state.(*pluginWindow)
	p.until(t, "the list", func() bool { return pw.loaded })
	wantTexts(t, tt, "no keys", "Alibaba Cloud", "Add Bucket", "Access Keys", "Add the Alibaba Cloud AccessKey under Access Keys to list the account's buckets")

	// Keys the API refuses are not kept.
	click(t, tt, "Access Keys")
	d := pw.dialog
	if d == nil || d.kind != pluginDialogSettings {
		t.Fatal("no settings dialog")
	}
	p.until(t, "the settings", func() bool { return d.loading == 0 })
	d.values["accessKeyId"], d.values["accessKeySecret"] = "LTAIwrong", "x"
	click(t, tt, locales.Save())
	p.until(t, "the refusal", func() bool { return d.err != "" })
	if !strings.Contains(d.err, "The AccessKey ID does not exist") || pw.dialog != d {
		t.Fatalf("err = %q", d.err)
	}
	d.values["accessKeyId"], d.values["accessKeySecret"] = "LTAItest", "s3cret"
	click(t, tt, locales.Save())
	p.until(t, "the keys", func() bool { return pw.dialog == nil && !pw.loading && len(pw.rows) == 1 })
	if v, _, _ := p.SecretGet("plugin/ossfs/host/" + s.Host.ID + "/accessKeySecret"); v != "s3cret" {
		t.Fatal("the secret is not in the credential store")
	}
	tt.Frame()
	wantTexts(t, tt, "the bucket", "demo-bucket", "China (Shanghai)", "Mount", locales.PluginSettingsSaved())
	saveShot(t, tt, "plugins-ossfs-en.png")

	// Mount it from its row's link, with the form BaoTa shows.
	click(t, tt, "Mount")
	d = pw.dialog
	if d == nil || d.title != "Mount demo-bucket on This Server" {
		t.Fatalf("mount form = %+v", d)
	}
	p.until(t, "the form", func() bool { return d.loading == 0 })
	if d.values["path"] != "/www/ossfs/alioss/demo-bucket" {
		t.Fatalf("default path %q", d.values["path"])
	}
	d.bools["intranet"] = true
	// The dialog's button has the link's name, under it: submit as it does.
	a.pluginSubmit(w[0], pw, d)
	p.until(t, "the mount", func() bool { return d.kind == pluginDialogLog && !d.running })
	if d.failed {
		t.Fatalf("mount failed: %s\n%s", d.result, d.log)
	}
	tt.Frame()
	saveShot(t, tt, "plugins-ossfs-mounted-en.png")
	if passwd, _ := os.ReadFile(filepath.Join(srv.dir, "passwd")); string(passwd) != "demo-bucket:LTAItest:s3cret\n" {
		t.Fatalf("passwd = %q", passwd)
	}
	pw.dialog = nil // its Close button shares the title bar's name
	p.until(t, "the mounted row", func() bool { return !pw.loading && len(pw.rows) == 1 && pw.rows[0]["mounted"] == true })
	wantTexts(t, tt, "mounted", "/www/ossfs/alioss/demo-bucket", "Unmount")

	// Unmount asks first.
	click(t, tt, "Unmount")
	if pw.dialog == nil || pw.dialog.kind != pluginDialogConfirm || pw.dialog.text != "Unmount demo-bucket?" {
		t.Fatalf("confirm = %+v", pw.dialog)
	}
	a.pluginRunAction(w[0], pw, pw.dialog.button, pw.dialog.row)
	d = pw.dialog
	p.until(t, "the unmount", func() bool { return d != nil && !d.running })
	if d.failed {
		t.Fatalf("unmount failed: %s", d.result)
	}

	// Turning it off closes its window and hides it; uninstalling removes it.
	a.setPluginOff("ossfs", true)
	if desktopAppByID(pluginAppID("ossfs")) != nil || len(a.desktopOf(s).windowsOf(app.id)) != 0 || pw.life.Err() == nil {
		t.Fatal("the plugin stayed after it was turned off")
	}
	a.setPluginOff("ossfs", false)
	if desktopAppByID(pluginAppID("ossfs")) == nil {
		t.Fatal("turning it on did not bring it back")
	}
	a.uninstallPlugin("ossfs", true)
	p.until(t, "the secrets' deletion", func() bool { return a.secrets.queue.idle() })
	if desktopAppByID(pluginAppID("ossfs")) != nil || slices.Contains(a.plugins.store.IDs(), "ossfs") {
		t.Fatal("the plugin stayed after it was uninstalled")
	}
	if _, ok, _ := p.SecretGet("plugin/ossfs/host/" + s.Host.ID + "/accessKeySecret"); ok {
		t.Fatal("uninstalling with purge kept the secret")
	}
}

func TestPluginCenterChineseAndMissingRelease(t *testing.T) {
	a, p, tt, s, _ := pluginTestApp(t)
	a.setLanguage("zh-Hans")
	a.plugins.fetch = func(context.Context, *http.Client, string) ([]byte, error) { return nil, errPluginNotPublished }
	a.desktopOpen(s, appPluginCenter, nil)
	pluginPlace(a, s, appPluginCenter)
	p.until(t, "the index", func() bool { return a.plugins.indexErr != nil })
	tt.Frame()
	wantTexts(t, tt, "missing release", "插件中心", locales.PluginIndexMissing())
	release := pluginTestRelease(t)
	a.plugins.fetch = func(_ context.Context, _ *http.Client, u string) ([]byte, error) { return release[u], nil }
	click(t, tt, locales.ServerRefresh())
	p.until(t, "the index", func() bool { return a.plugins.index != nil })
	tt.Frame()
	wantTexts(t, tt, "chinese store", "对象存储自动挂载", "以 root 身份在服务器上执行命令")
	saveShot(t, tt, "plugins-store-zh.png")
}

func TestPluginIndexRejectsATamperedRelease(t *testing.T) {
	a, p, _, _, _ := pluginTestApp(t)
	release := pluginTestRelease(t)
	release[pluginhost.ReleaseURL+pluginhost.IndexFile] = append(release[pluginhost.ReleaseURL+pluginhost.IndexFile], ' ')
	a.plugins.fetch = func(_ context.Context, _ *http.Client, u string) ([]byte, error) { return release[u], nil }
	a.refreshPluginIndex()
	p.until(t, "the index", func() bool { return !a.plugins.fetching })
	if !errors.Is(a.plugins.indexErr, pluginhost.ErrSignature) || a.plugins.index != nil {
		t.Fatalf("index err = %v", a.plugins.indexErr)
	}
	// A zip that differs from the index is refused.
	release = pluginTestRelease(t)
	a.plugins.fetch = func(_ context.Context, _ *http.Client, u string) ([]byte, error) { return release[u], nil }
	a.refreshPluginIndex()
	p.until(t, "the index", func() bool { return a.plugins.index != nil })
	v := *a.plugins.index.Plugin("ossfs").Latest()
	release[pluginhost.ReleaseURL+v.File] = append([]byte{}, release[pluginhost.ReleaseURL+v.File][:v.Size-1]...)
	a.installPlugin("ossfs", v)
	p.until(t, "the install", func() bool { return a.plugins.busy["ossfs"] == "" })
	if a.plugins.errs["ossfs"] == nil || a.plugins.registered["ossfs"] {
		t.Fatal("a zip that differs from the index installed")
	}
}

func TestPluginDevModeReloads(t *testing.T) {
	a, p, _, s, _ := pluginTestApp(t)
	dir := t.TempDir()
	src := filepath.Join("..", "..", "plugins", "ossfs")
	filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		rel, _ := filepath.Rel(src, path)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dir, rel), 0o755)
		}
		data, _ := os.ReadFile(path)
		return os.WriteFile(filepath.Join(dir, rel), data, 0o644)
	})
	p.folder = dir
	a.addDevPlugin()
	p.until(t, "the dev plugin", func() bool { return a.plugins.registered["ossfs"] })
	a.desktopOpen(s, pluginAppID("ossfs"), nil)
	if len(a.desktopOf(s).windowsOf(pluginAppID("ossfs"))) != 1 {
		t.Fatal("no window")
	}
	// A change to its files reloads it, closing its window.
	manifest := filepath.Join(dir, "plugin.json")
	data, _ := os.ReadFile(manifest)
	old := `"version": "` + a.plugins.loaded["ossfs"].Version + `"`
	os.WriteFile(manifest, []byte(strings.Replace(string(data), old, `"version": "99.0.0"`, 1)), 0o644)
	future := a.plugins.devSeen["ossfs"].Add(2e9)
	os.Chtimes(manifest, future, future)
	a.pluginDevTick()
	if a.plugins.loaded["ossfs"].Version != "99.0.0" || !a.plugins.loaded["ossfs"].Dev || len(a.desktopOf(s).windowsOf(pluginAppID("ossfs"))) != 0 {
		t.Fatal("the dev plugin did not reload")
	}
	// Uninstalling it leaves the folder.
	a.uninstallPlugin("ossfs", false)
	if _, err := os.Stat(manifest); err != nil {
		t.Fatal("uninstalling removed the developer's folder")
	}
}

// A plugin's settings and passwords reach a new computer with the sync,
// before the plugin is even installed there, and their deletion follows.
func TestSyncPluginSettings(t *testing.T) {
	r := &memRemote{}
	one := newDevice(t, r)
	one.a.settings.Sync.Passwords = true
	one.addHost("h1", "web")
	one.a.saveHosts(one.a.hosts)
	d := one.a.plugins.store.Data("ossfs")
	d.Set("h1", "accessKeyId", "LTAIsync")
	key := d.SecretKey("h1", "accessKeySecret")
	one.p.stored[key] = "s3cret"
	d.NoteSecret(key)
	one.sync(t)

	two := newDevice(t, r)
	two.a.settings.Sync.Passwords = true
	two.sync(t)
	two.p.until(t, "the store", storeSettled(two.a, two.p))
	if v, _ := two.a.plugins.store.Data("ossfs").Get("h1", "accessKeyId"); v != "LTAIsync" {
		t.Fatalf("setting %q", v)
	}
	if two.p.stored[key] != "s3cret" || !slices.Contains(two.a.plugins.store.Data("ossfs").SecretKeys(), key) {
		t.Fatalf("password: %v %v", two.p.stored, two.a.plugins.store.Data("ossfs").SecretKeys())
	}

	// Deleting the host for good on one deletes its plugin settings on two.
	one.use(t)
	one.a.forgetHostPlugins("h1")
	one.p.until(t, "the store", storeSettled(one.a, one.p))
	one.sync(t)
	two.sync(t)
	two.p.until(t, "the store", storeSettled(two.a, two.p))
	if _, ok := two.a.plugins.store.Data("ossfs").Get("h1", "accessKeyId"); ok {
		t.Fatal("the setting stayed")
	}
	if _, ok := two.p.stored[key]; ok {
		t.Fatal("the password stayed")
	}
}

func TestPluginSecretKeyShapes(t *testing.T) {
	for key, want := range map[string][2]string{
		"plugin/ossfs/host/h1/accessKeySecret": {"ossfs", "h1"},
		"plugin/demo/global/token":             {"demo", ""},
	} {
		if p, h, ok := pluginSecretHost(key); !ok || p != want[0] || h != want[1] {
			t.Errorf("%s: %s %s %v", key, p, h, ok)
		}
	}
	for _, key := range []string{"plugin/ossfs/host/h1", "plugin//global/x", "host/h1/password", "plugin/ossfs/other/h1/x"} {
		if _, _, ok := pluginSecretHost(key); ok {
			t.Errorf("%s accepted", key)
		}
	}
}

// A desktop layout saved before the plugin center gets its icon once:
// removed by the user, it stays off.
func TestDesktopOffersThePluginCenterToSavedLayouts(t *testing.T) {
	a, _, tt, s := desktopTestApp(t)
	has := func() bool {
		return slices.ContainsFunc(a.desktopHostIcons(s, a.desktopHost(s)), func(i config.DesktopIcon) bool { return i.App == string(appPluginCenter) })
	}
	if !has() {
		t.Fatal("the default layout has no plugin center")
	}
	removeIt := func() {
		a.changeDesktopIcons(s, func(h *config.DesktopHost) {
			h.Icons = slices.DeleteFunc(h.Icons, func(i config.DesktopIcon) bool { return i.App == string(appPluginCenter) })
		})
	}
	// A saved layout from before the plugin center.
	removeIt()
	a.changeDesktopIcons(s, func(h *config.DesktopHost) { h.Offered = nil })
	if has() {
		t.Fatal("the layout kept the icon")
	}
	a.openDesktop(s)
	tt.Frame()
	if !has() || !slices.Contains(a.desktopHost(s).Offered, string(appPluginCenter)) {
		t.Fatal("the saved layout did not get the plugin center")
	}
	if _, ok := tt.Find(locales.PluginCenter()); !ok {
		t.Fatal("no Plugin Center icon on the desktop")
	}
	// The user removes it: it stays off.
	removeIt()
	a.openDesktop(s)
	if has() {
		t.Fatal("the plugin center came back after the user removed it")
	}
}

// The settings dialog clears the keys after asking; the table then shows
// the server's state without the account's buckets.
func TestPluginWindowClearsSettings(t *testing.T) {
	a, p, tt, s, _ := pluginTestApp(t)
	a.desktopOpen(s, appPluginCenter, nil)
	p.until(t, "the index", func() bool { return a.plugins.index != nil })
	a.installPlugin("ossfs", *a.plugins.index.Plugin("ossfs").Latest())
	p.until(t, "the install", func() bool { return a.plugins.registered["ossfs"] })
	for _, cw := range a.desktopOf(s).windowsOf(appPluginCenter) {
		a.desktopClose(cw)
	}
	w := a.desktopOpen(s, pluginAppID("ossfs"), nil)
	pluginPlace(a, s, pluginAppID("ossfs"))
	pw := w.state.(*pluginWindow)
	if err := pw.inst.SaveSettings(context.Background(), map[string]string{"accessKeyId": "LTAItest", "accessKeySecret": "s3cret"}); err != nil {
		t.Fatal(err)
	}
	a.pluginRefresh(w, pw)
	p.until(t, "the list", func() bool { return !pw.loading && len(pw.rows) == 1 })
	pw.row = 0
	tt.Frame()
	wantTexts(t, tt, "the actions column", "Actions", "Delete", "Mount")
	saveShot(t, tt, "plugins-ossfs-selected-en.png")

	click(t, tt, "Access Keys")
	d := pw.dialog
	p.until(t, "the settings", func() bool { return d.loading == 0 })
	if !d.stored {
		t.Fatal("the dialog found nothing to clear")
	}
	click(t, tt, locales.PluginSettingsClear())
	if !d.clearAsk {
		t.Fatal("clearing did not ask first")
	}
	wantTexts(t, tt, "the question", locales.PluginSettingsClearAsk())
	click(t, tt, locales.PluginSettingsClear())
	p.until(t, "the clearing", func() bool { return pw.dialog == nil && !pw.loading })
	if _, ok, _ := p.SecretGet("plugin/ossfs/host/" + s.Host.ID + "/accessKeySecret"); ok {
		t.Fatal("the secret stayed")
	}
	if v, ok := a.plugins.store.Data("ossfs").Get(s.Host.ID, "accessKeyId"); ok {
		t.Fatalf("the key ID stayed: %q", v)
	}
	if len(pw.rows) != 0 || pw.toast != locales.PluginSettingsCleared() {
		t.Fatalf("rows %v, toast %q", pw.rows, pw.toast)
	}
}
