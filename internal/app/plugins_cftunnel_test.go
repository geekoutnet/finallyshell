package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cftunnelServer answers the Cloudflare Tunnel plugin's status script with
// two tunnels and a service of the system, and its download mirrors with
// a release list.
type cftunnelServer struct{ client *http.Client }

const cftunnelStatus = "os\tdebian\t12\tx86_64\t1\n" +
	"bin\t/usr/local/bin/cloudflared\t2026.12.0\nlocal\t2026.12.0\n" +
	"t\tweb\ttoken\tactive\tenabled\tTue 2026-12-08 10:00:00 UTC\t11111111-2222-3333-4444-555555555555\t0123456789abcdef0123456789abcdef\t\thttp2\t\t\t127.0.0.1:20300\t4\t\t\t\n" +
	"t\tdemo\tquick\tinactive\tdisabled\t\t\t\thttp://localhost:8080\t\t\t\t127.0.0.1:20301\t\t\t\t\n" +
	"sys\tcloudflared.service\tfailed\tenabled\t\tcloudflared\n"

func (c cftunnelServer) Run(ctx context.Context, script string, root bool, output func(string)) (string, string, int, error) {
	if strings.Contains(script, "# status: the system") {
		return cftunnelStatus, "", 0, nil
	}
	return "", "", 0, nil
}

func (c cftunnelServer) HTTPClient() *http.Client { return c.client }

func TestCFTunnelPluginWindow(t *testing.T) {
	a, p, tt, s, _ := pluginTestApp(t)
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"releases": []any{
			map[string]any{"tag": "2026.12.0", "published_at": "2026-12-03T15:00:24Z"},
			map[string]any{"tag": "2026.11.2", "published_at": "2026-11-23T13:03:00Z"},
		}})
	}))
	t.Cleanup(mirror.Close)
	target, _ := url.Parse(mirror.URL)
	a.plugins.newHost = func(*App, *Session) pluginHostIO {
		return cftunnelServer{client: &http.Client{Transport: pluginTestTransport{target}}}
	}
	dir := t.TempDir()
	src := filepath.Join("..", "..", "plugins", "cftunnel")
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
	p.until(t, "the dev plugin", func() bool { return a.plugins.registered["cftunnel"] })
	a.desktopOpen(s, pluginAppID("cftunnel"), nil)
	pluginPlace(a, s, pluginAppID("cftunnel"))
	p.until(t, "the tunnels", func() bool { tt.Frame(); return tt.HasText("Running · 4 connections · at boot") })
	for _, text := range []string{"Stopped", "Failed · at boot", "System service", "Logs", "Add by Token", "Cloudflare Dashboard", "cloudflared 2026.12.0 (/usr/local/bin/cloudflared) · 2 tunnels"} {
		if !tt.HasText(text) {
			t.Errorf("no %q in %q", text, tt.Texts())
		}
	}
	saveShot(t, tt, "cftunnel-tunnels.png")
	click(t, tt, "Versions")
	p.until(t, "the versions", func() bool { tt.Frame(); return tt.HasText("2026.12.0 (latest)") })
	if !tt.HasText("Installed") || !tt.HasText("Install") {
		t.Errorf("versions: %q", tt.Texts())
	}
	saveShot(t, tt, "cftunnel-versions.png")
}
