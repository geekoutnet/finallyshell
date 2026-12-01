package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/icons"
	"finallyshell/internal/monitor"
	"finallyshell/internal/pluginhost"
	"finallyshell/locales"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

// Plugins: the plugin center (plugins_center.go) installs the plugins
// published as the assets of this repository's "plugins" release; each
// installed plugin is a desktop app of the plugins category, whose window
// plugins_window.go draws from its ui.json and whose main.js runs in
// internal/pluginhost, with pluginHost as its way to the session's server.

// appPluginCenter is the plugin center's desktop app.
const appPluginCenter desktopAppID = "plugincenter"

// pluginAppPrefix starts the desktop app ID of an installed plugin.
const pluginAppPrefix = "plugin-"

func pluginAppID(id string) desktopAppID { return desktopAppID(pluginAppPrefix + id) }

func init() {
	registerDesktopApp(desktopApp{
		id: appPluginCenter, icon: "store", tint: ui.Hex("#16a34a"), name: locales.PluginCenter,
		category: desktopCatPlugins, order: 400, onDesktop: true, single: true,
		size: desktopSize{W: 760, H: 540}, minSize: desktopSize{W: 460, H: 360},
		view: (*App).pluginCenterView, opened: (*App).pluginCenterOpened,
	})
	desktopCenterDescriptions[appPluginCenter] = locales.PluginCenterAbout
}

// pluginsState is the app's plugins.
type pluginsState struct {
	store   *pluginhost.Store
	openErr error
	// loaded are the installed plugins that load, by ID; broken those that
	// do not, with why.
	loaded map[string]*pluginhost.Plugin
	broken map[string]error
	// registered are the plugins registered as desktop apps.
	registered map[string]bool

	index    *pluginhost.Index
	indexErr error
	fetching bool
	// busy says what is being done to a plugin; note what was done last.
	busy map[string]string
	note map[string]string
	errs map[string]error

	page    int // 0 the store, 1 the installed plugins
	dialog  *pluginCenterDialog
	devErr  error
	devSeen map[string]time.Time // the dev plugins' newest file times

	// newHost and fetch stand in for the server and the network in tests.
	newHost func(a *App, s *Session) pluginHostIO
	fetch   func(ctx context.Context, client *http.Client, url string) ([]byte, error)
}

// initPlugins opens the store in the config folder and registers the
// installed plugins that are on.
func (a *App) initPlugins() {
	st := &a.plugins
	st.loaded, st.broken, st.registered = map[string]*pluginhost.Plugin{}, map[string]error{}, map[string]bool{}
	st.busy, st.note, st.errs = map[string]string{}, map[string]string{}, map[string]error{}
	st.devSeen = map[string]time.Time{}
	st.store, st.openErr = pluginhost.OpenStore(filepath.Join(config.Dir(), "plugins"))
	if st.store == nil {
		return
	}
	for _, id := range st.store.IDs() {
		a.reloadPlugin(id)
	}
}

// reloadPlugin reads the installed plugin id again and registers it as a
// desktop app, or unregisters it when it is off, gone or broken.
func (a *App) reloadPlugin(id string) {
	st := &a.plugins
	installed := st.store.State().Plugins[id]
	delete(st.loaded, id)
	delete(st.broken, id)
	if installed != nil {
		if p, err := st.store.Load(id); err != nil {
			st.broken[id] = err
		} else {
			st.loaded[id] = p
		}
	}
	p := st.loaded[id]
	if st.registered[id] {
		a.unregisterDesktopApp(pluginAppID(id))
		delete(st.registered, id)
	}
	if p == nil || installed.Disabled {
		return
	}
	a.registerPluginApp(p)
	st.registered[id] = true
}

func (a *App) registerPluginApp(p *pluginhost.Plugin) {
	icon := p.Icon
	if !icons.Has(icon) {
		icon = "package"
	}
	tint := ui.Hex("#475569")
	if strings.HasPrefix(p.Tint, "#") && len(p.Tint) == 7 {
		tint = ui.Hex(p.Tint)
	}
	size := desktopSize{W: max(p.Window.Width, 480), H: max(p.Window.Height, 320)}
	app := desktopApp{
		id: pluginAppID(p.ID), icon: icon, tint: tint, name: func() string { return p.Name.In(i18n.Locale()) },
		category: desktopCatPlugins, order: 410, onDesktop: true, single: true,
		size: size, minSize: desktopSize{W: 460, H: 300},
		view: (*App).pluginWindowView, opened: (*App).pluginWindowOpened, closed: (*App).pluginWindowClosed,
	}
	if p.Scope == pluginhost.ScopeServer {
		app.available = func(s *Session) bool { return s.Host != nil && !s.isLocal() && !s.isDeviceSession() }
	}
	registerDesktopApp(app)
	desktopCenterDescriptions[app.id] = func() string { return p.Description.In(i18n.Locale()) }
}

// pluginInstalledVersion is the version of id installed, "" for none.
func (a *App) pluginInstalledVersion(id string) string {
	if a.plugins.store == nil {
		return ""
	}
	if in := a.plugins.store.State().Plugins[id]; in != nil {
		return in.Version
	}
	return ""
}

// pluginsClient is the HTTP client the store downloads through: the
// network chosen in the plugin center, as a subscription's.
func (a *App) pluginsClient() (*http.Client, error) {
	state := a.plugins.store.State()
	return a.mihomoHTTPClient(config.MihomoVia(state.Via), state.ViaNode)
}

func (a *App) pluginsFetch(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	if f := a.plugins.fetch; f != nil {
		return f(ctx, client, url)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errPluginNotPublished
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
}

var errPluginNotPublished = errors.New("not published")

// refreshPluginIndex downloads the signed index of published plugins.
func (a *App) refreshPluginIndex() {
	st := &a.plugins
	if st.store == nil || st.fetching {
		return
	}
	client, err := a.pluginsClient()
	if err != nil {
		st.indexErr = err
		return
	}
	st.fetching, st.indexErr = true, nil
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		var x *pluginhost.Index
		data, err := a.pluginsFetch(ctx, client, pluginhost.ReleaseURL+pluginhost.IndexFile)
		if err == nil {
			var sig []byte
			if sig, err = a.pluginsFetch(ctx, client, pluginhost.ReleaseURL+pluginhost.SignatureFile); err == nil {
				x, err = pluginhost.ParseIndex(data, sig)
			}
		}
		a.post(func() {
			st.fetching = false
			if err != nil {
				st.indexErr = err
				return
			}
			st.index = x
		})
	}()
}

// installPlugin downloads version v of the published plugin id and
// installs it, replacing the version installed.
func (a *App) installPlugin(id string, v pluginhost.IndexVersion) {
	st := &a.plugins
	if st.store == nil || st.busy[id] != "" {
		return
	}
	client, err := a.pluginsClient()
	if err != nil {
		st.errs[id] = err
		return
	}
	st.busy[id], st.errs[id], st.note[id] = locales.PluginInstalling(), nil, ""
	store := st.store
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		data, err := a.pluginsFetch(ctx, client, pluginhost.ReleaseURL+v.File)
		if err == nil {
			_, err = store.Install(id, &v, data)
		}
		a.post(func() {
			delete(st.busy, id)
			if err != nil {
				st.errs[id] = err
				return
			}
			st.note[id] = locales.PluginInstalled(v.Version)
			a.reloadPlugin(id)
		})
	}()
}

// uninstallPlugin removes the plugin id, and its settings and passwords
// with purge.
func (a *App) uninstallPlugin(id string, purge bool) {
	st := &a.plugins
	keys, err := st.store.Uninstall(id, purge)
	for _, key := range keys {
		a.deleteSecret(key)
	}
	if err != nil {
		st.errs[id] = err
	}
	delete(st.note, id)
	a.reloadPlugin(id)
}

// setPluginOff turns the plugin id off or on.
func (a *App) setPluginOff(id string, off bool) {
	st := &a.plugins
	if err := st.store.SetDisabled(id, off); err != nil {
		st.errs[id] = err
		return
	}
	a.reloadPlugin(id)
}

// addDevPlugin asks for a plugin's folder and loads it in developer mode.
func (a *App) addDevPlugin() {
	st := &a.plugins
	go func() {
		dir, err := a.plat.OpenFolder(WindowMain, locales.PluginDevChoose())
		if err != nil || dir == "" {
			return
		}
		a.post(func() {
			p, err := st.store.AddDev(dir)
			st.devErr = err
			if err == nil {
				st.devSeen[p.ID] = pluginNewest(p.Dir)
				a.reloadPlugin(p.ID)
				st.note[p.ID] = locales.PluginDevLoaded()
			}
		})
	}()
}

// pluginNewest is the newest modification time of the files in dir.
func pluginNewest(dir string) time.Time {
	var newest time.Time
	filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil && info.ModTime().After(newest) {
				newest = info.ModTime()
			}
		}
		return nil
	})
	return newest
}

// pluginDevTick reloads the developer mode plugins whose files changed:
// their windows open again with the new code. The plugin center calls it
// while it is open.
func (a *App) pluginDevTick() {
	st := &a.plugins
	if st.store == nil {
		return
	}
	if st.devSeen == nil {
		st.devSeen = map[string]time.Time{}
	}
	for id, in := range st.store.State().Plugins {
		if in.Dev == "" {
			continue
		}
		newest := pluginNewest(in.Dev)
		if seen, ok := st.devSeen[id]; ok && newest.After(seen) {
			a.reloadPlugin(id)
			st.note[id] = locales.PluginDevReloaded()
		}
		st.devSeen[id] = newest
	}
}

// forgetHostPlugins deletes what the plugins keep for the host id, as it
// is deleted for good.
func (a *App) forgetHostPlugins(id string) {
	st := &a.plugins
	if st.store == nil {
		return
	}
	for _, pid := range st.store.DataIDs() {
		for _, key := range st.store.Data(pid).ForgetHost(id) {
			a.deleteSecret(key)
		}
	}
}

// pluginHostIO is the server side of pluginhost.Host: what a test fakes.
type pluginHostIO interface {
	Run(ctx context.Context, script string, root bool, output func(string)) (string, string, int, error)
}

// pluginHost is the pluginhost.Host of a plugin window: the session's
// server, the system proxy, the credential store.
type pluginHost struct {
	a     *App
	title string
	id    string
	lang  string

	mu sync.Mutex
	io pluginHostIO
}

// sessionIO runs commands on a session's server: as its user over an
// exec channel, or as root through the session's privilege.
type sessionIO struct {
	client *ssh.Client
	priv   *privilegeSession
}

func (s sessionIO) Run(ctx context.Context, script string, root bool, output func(string)) (string, string, int, error) {
	if s.client == nil {
		return "", "", 0, errors.New(locales.NotConnected())
	}
	var stdout, stderr string
	var err error
	if root {
		stdout, stderr, err = s.priv.runner.Run(ctx, script, monitor.PrivilegeOptions{ScriptStdin: true, Progress: output})
	} else {
		stdout, stderr, err = monitor.RunOpsStream(ctx, s.client, script, output)
	}
	var exit interface{ ExitStatus() int }
	if errors.As(err, &exit) {
		return stdout, stderr, exit.ExitStatus(), nil
	}
	return stdout, stderr, 0, err
}

// update points h at s's connection as it is now: on the UI thread,
// before each call.
func (h *pluginHost) update(s *Session) {
	var io pluginHostIO
	switch {
	case h.a.plugins.newHost != nil:
		io = h.a.plugins.newHost(h.a, s)
	case s != nil && s.client != nil && s.status == statusConnected:
		io = sessionIO{client: s.client, priv: h.a.sessionPrivilege(s)}
	default:
		io = sessionIO{}
	}
	h.mu.Lock()
	h.io, h.lang = io, i18n.Locale()
	h.mu.Unlock()
}

func (h *pluginHost) Run(ctx context.Context, script string, root bool, output func(string)) (string, string, int, error) {
	h.mu.Lock()
	io := h.io
	h.mu.Unlock()
	return io.Run(ctx, script, root, output)
}

func (h *pluginHost) HTTPClient() *http.Client {
	h.mu.Lock()
	io := h.io
	h.mu.Unlock()
	if withClient, ok := io.(interface{ HTTPClient() *http.Client }); ok {
		return withClient.HTTPClient()
	}
	client, err := h.a.mihomoHTTPClient(config.MihomoViaSystem, "")
	if err != nil {
		return http.DefaultClient
	}
	client.Timeout = 2 * time.Minute
	return client
}

// SecretGet and SecretSet wait for the credential store's queue, on the
// plugin's goroutine.
func (h *pluginHost) SecretGet(key string) (string, bool, error) {
	type result struct {
		v   string
		ok  bool
		err error
	}
	done := make(chan result, 1)
	h.a.secrets.queue.do(func() {
		v, ok, err := h.a.plat.SecretGet(key)
		done <- result{v, ok, err}
	})
	r := <-done
	if errors.Is(r.err, errors.ErrUnsupported) {
		return "", false, nil
	}
	return r.v, r.ok, r.err
}

func (h *pluginHost) SecretSet(key, value string) error {
	done := make(chan error, 1)
	h.a.secrets.queue.do(func() { done <- h.a.plat.SecretSet(key, value) })
	if err := <-done; err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			return errors.New(locales.PluginNoKeychain())
		}
		return err
	}
	return nil
}

func (h *pluginHost) SecretDelete(key string) error {
	done := make(chan error, 1)
	h.a.secrets.queue.do(func() { done <- h.a.plat.SecretDelete(key) })
	if err := <-done; err != nil && !errors.Is(err, errors.ErrUnsupported) {
		return err
	}
	return nil
}

func (h *pluginHost) HostID() string    { return h.id }
func (h *pluginHost) HostTitle() string { return h.title }
func (h *pluginHost) Lang() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.lang
}

// pluginPermissions describes what a plugin may do, for the store and the
// question before installing it.
func pluginPermissions(p pluginhost.Permissions) []string {
	var out []string
	if p.Can("root") {
		out = append(out, locales.PluginPermRoot())
	} else if p.Can("exec") {
		out = append(out, locales.PluginPermExec())
	}
	if len(p.HTTP) > 0 {
		out = append(out, locales.PluginPermHTTP(strings.Join(p.HTTP, ", ")))
	}
	if len(out) == 0 {
		out = append(out, locales.PluginPermNone())
	}
	return out
}

// pluginSorted are the index's plugins sorted by name.
func pluginSorted(x *pluginhost.Index) []pluginhost.IndexPlugin {
	if x == nil {
		return nil
	}
	out := slices.Clone(x.Plugins)
	lang := i18n.Locale()
	slices.SortFunc(out, func(p, q pluginhost.IndexPlugin) int { return strings.Compare(p.Name.In(lang), q.Name.In(lang)) })
	return out
}
