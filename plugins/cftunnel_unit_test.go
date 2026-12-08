package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"finallyshell/internal/pluginhost"
)

const cfAccount = "0123456789abcdef0123456789abcdef"

// cfStubs stand in for systemd, journald and curl on the fake server: unit
// state lives in files under $CF_STATE, and every call is logged in
// $CF_LOG.
var cfStubs = map[string]string{
	"systemctl": `echo "systemctl $*" >> "$CF_LOG"
S=$CF_STATE
q=0; op=$1; shift
[ "$1" = --quiet ] && { q=1; shift; }
case $op in
is-active) if [ -f "$S/active/$1" ]; then [ $q = 1 ] || echo active; exit 0; fi; [ $q = 1 ] || echo inactive; exit 3 ;;
is-enabled) if [ -f "$S/enabled/$1" ]; then echo enabled; exit 0; fi; echo disabled; exit 1 ;;
start|restart) [ -f "$S/fails/$1" ] && exit 1; touch "$S/active/$1" ;;
stop) rm -f "$S/active/$1" ;;
enable) touch "$S/enabled/$1" ;;
disable) [ "$1" = --now ] && { shift; rm -f "$S/active/$1"; }; rm -f "$S/enabled/$1" ;;
show) p=$2; u=$3
  case $p in
  ExecStart) [ -f "$S/exec/$u" ] && echo "ExecStart={ path=/usr/bin/cloudflared ; argv[]=$(cat "$S/exec/$u") ; ignore_errors=no }" ;;
  ActiveEnterTimestamp) echo "ActiveEnterTimestamp=Tue 2026-12-08 10:00:00 UTC" ;;
  Description) echo "Description=cloudflared" ;;
  esac ;;
list-unit-files) for f in "$S/exec/"*; do [ -f "$f" ] && echo "$(basename "$f") enabled enabled"; done ;;
esac
exit 0`,
	"journalctl": `for a; do case $a in cftunnel@*|cloudflared*) u=$a ;; esac; done
cat "$CF_STATE/journal" 2>/dev/null`,
	// curl: the metrics of a tunnel, and downloads, which fail from the
	// first mirror and give a fake cloudflared of the URL's version.
	"curl": `out=''; url=''
while [ $# -gt 0 ]; do case $1 in -o) out=$2; shift ;; -m|--connect-timeout|--retry|-w) shift ;; -*) ;; *) url=$1 ;; esac; shift; done
case $url in
*/ready) [ -f "$CF_STATE/ready" ] && echo '{"status":200,"readyConnections":4,"connectorId":"x"}'; exit 0 ;;
*/quicktunnel) echo '{"hostname":"fast-blue-sky.trycloudflare.com"}'; exit 0 ;;
https://gh-raw.966788.xyz/*) exit 22 ;;
esac
echo "$url" >> "$CF_STATE/downloads"
v=$(echo "$url" | sed 's|.*/\([0-9.]*\)/cloudflared-linux-[a-z0-9]*$|\1|')
printf '#!/bin/sh\necho "cloudflared version %s (built test)"\n' "$v" > "$out"`,
	"uname": `echo x86_64`,
	"sleep": `exit 0`,
}

// cfBinary is what the curl stub downloads for version v.
func cfBinary(v string) string {
	return fmt.Sprintf("#!/bin/sh\necho \"cloudflared version %s (built test)\"\n", v)
}

func cfSHA(v string) string {
	sum := sha256.Sum256([]byte(cfBinary(v)))
	return hex.EncodeToString(sum[:])
}

type cfHost struct {
	*shHost
	state string
}

func newCFHost(t *testing.T) *cfHost {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	state := filepath.Join(dir, "state")
	for _, d := range []string{bin, state + "/active", state + "/enabled", state + "/exec", state + "/fails", dir + "/etc"} {
		os.MkdirAll(d, 0o755)
	}
	for name, body := range cfStubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "etc", "os-release"), []byte("ID=debian\nVERSION_ID=\"12\"\n"), 0o644)
	slash := filepath.ToSlash
	h := &shHost{t: t, dir: dir, secrets: map[string]string{}}
	h.env = append(os.Environ(),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"CF_STATE="+slash(state),
		"CF_LOG="+slash(filepath.Join(dir, "log")),
		"CFT_DIR="+slash(filepath.Join(dir, "etc", "cftunnel")),
		"CFT_BIN="+slash(filepath.Join(dir, "bin2", "cloudflared")),
		"CFT_UNIT="+slash(filepath.Join(dir, "etc", "cftunnel@.service")),
		"CFT_OSREL="+slash(filepath.Join(dir, "etc", "os-release")),
		"CFT_INIT=systemd",
	)
	server := httptest.NewServer(&fakeCF{})
	t.Cleanup(server.Close)
	target, _ := url.Parse(server.URL)
	h.client = &http.Client{Transport: toServer{target}}
	return &cfHost{shHost: h, state: state}
}

func (h *cfHost) touch(name string) {
	p := filepath.Join(h.state, filepath.FromSlash(name))
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, nil, 0o644)
}

func (h *cfHost) put(name, data string) {
	p := filepath.Join(h.state, filepath.FromSlash(name))
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(data), 0o644)
}

func (h *cfHost) exists(name string) bool {
	_, err := os.Stat(filepath.Join(h.dir, filepath.FromSlash(name)))
	return err == nil
}

func (h *cfHost) has(name string) bool {
	_, err := os.Stat(filepath.Join(h.state, filepath.FromSlash(name)))
	return err == nil
}

func startCFTunnel(t *testing.T, h *cfHost) *pluginhost.Instance {
	t.Helper()
	p, err := pluginhost.Load("cftunnel")
	if err != nil {
		t.Fatal(err)
	}
	store, _ := pluginhost.OpenStore(t.TempDir())
	in, err := pluginhost.Start(p, h, store.Data(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(in.Close)
	return in
}

// fakeCF is the download mirrors' index of cloudflared's releases.
type fakeCF struct{}

func (f *fakeCF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := r.Header.Get("X-Original-Host")
	if !strings.HasSuffix(host, ".xyz") && !strings.HasSuffix(host, ".qzz.io") {
		http.Error(w, "no", 404)
		return
	}
	f.mirror(w, r, host)
}

// mirror is a download mirror's index of cloudflared's releases; the
// first mirror is down.
func (f *fakeCF) mirror(w http.ResponseWriter, r *http.Request, host string) {
	if host == "gh-raw.966788.xyz" {
		http.Error(w, "down", 502)
		return
	}
	switch r.URL.Path {
	case "/cloudflared-releases/":
		releases := []any{}
		for _, v := range []string{"2026.12.0", "2026.11.2", "2026.11.1"} {
			releases = append(releases, map[string]any{"tag": v, "name": v, "prerelease": false, "draft": false, "published_at": "2026-12-03T15:00:24Z"})
		}
		json.NewEncoder(w).Encode(map[string]any{"repo": "cloudflare/cloudflared", "releases": releases})
	case "/cloudflared-releases/2026.12.0/", "/cloudflared-releases/2026.11.2/":
		v := strings.Split(r.URL.Path, "/")[2]
		sum := cfSHA(v)
		if v == "2026.11.2" {
			sum = strings.Repeat("0", 64) // a tampered download
		}
		json.NewEncoder(w).Encode(map[string]any{"tag": v, "body": "### SHA256 Checksums:\n```\ncloudflared-linux-386: " + strings.Repeat("1", 64) +
			"\ncloudflared-linux-amd64: " + sum + "\ncloudflared-linux-amd64.deb: " + strings.Repeat("2", 64) + "\n```"})
	default:
		http.Error(w, "no", 404)
	}
}

func fakeToken(account, tunnel string) string {
	data, _ := json.Marshal(map[string]string{"a": account, "t": tunnel, "s": "c2VjcmV0LXNlY3JldC1zZWNyZXQtc2VjcmV0"})
	return strings.TrimRight(strings.NewReplacer("+", "-", "/", "_").Replace(base64.StdEncoding.EncodeToString(data)), "=")
}

func cfFails(t *testing.T, in *pluginhost.Instance, action string, args map[string]any, want string) {
	t.Helper()
	_, err := in.Call(context.Background(), action, args, nil)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("%s(%v) = %v, want an error with %q", action, args, err, want)
	}
}

func cfRows(t *testing.T, in *pluginhost.Instance, menu string) (map[string]map[string]any, map[string]any) {
	t.Helper()
	got := call(t, in, "list", map[string]any{"menu": menu})
	out := map[string]map[string]any{}
	for _, r := range rowsOf(t, got) {
		out[pluginhost.Str(r["name"])] = r
	}
	banner, _ := got["banner"].(map[string]any)
	return out, banner
}

func TestCFTunnelInstallsThroughMirrors(t *testing.T) {
	h := newCFHost(t)
	in := startCFTunnel(t, h)

	rows, banner := cfRows(t, in, "tunnels")
	if len(rows) != 0 || banner == nil || banner["button"].(map[string]any)["form"] != "install" {
		t.Fatalf("no install banner: %v %v", rows, banner)
	}
	versions, _ := cfRows(t, in, "versions")
	if versions["2026.12.0（最新）"] == nil || versions["2026.11.1"]["canInstall"] != true {
		t.Fatalf("versions: %v", versions)
	}
	opts, _ := in.Call(context.Background(), "versionOptions", nil, nil)
	if first := opts.([]any)[0].(map[string]any); first["value"] != "2026.12.0" {
		t.Errorf("options: %v", opts)
	}
	cfFails(t, in, "install", map[string]any{"version": "2026.12.0; reboot"}, "请选择版本")

	// A download that does not match the release's SHA256 is refused from
	// every address.
	cfFails(t, in, "install", map[string]any{"version": "2026.11.2"}, "所有下载地址都失败了")
	if h.exists("bin2/cloudflared") {
		t.Fatal("a tampered download was installed")
	}

	var out strings.Builder
	if _, err := in.Call(context.Background(), "install", map[string]any{"version": "2026.12.0", "restart": true}, func(s string) { out.WriteString(s) }); err != nil {
		t.Fatal(err)
	}
	if got := h.read("bin2/cloudflared"); got != cfBinary("2026.12.0") {
		t.Fatalf("binary: %q", got)
	}
	if !strings.Contains(out.String(), "gh-raw.966788.xyz") || !strings.Contains(out.String(), "SHA256 校验通过") {
		t.Errorf("install log: %s", out.String())
	}
	if downloads := h.read("state/downloads"); !strings.Contains(downloads, "https://gh-raw.988669.xyz/cloudflared-releases/2026.12.0/cloudflared-linux-amd64\n") || strings.Contains(downloads, "gh-raw.966788.xyz") {
		t.Errorf("downloads: %q", downloads)
	}
	_, banner = cfRows(t, in, "tunnels")
	if !strings.Contains(pluginhost.Str(banner["text"]), "cloudflared 2026.12.0") {
		t.Errorf("banner: %v", banner)
	}
	if versions, _ = cfRows(t, in, "versions"); versions["2026.12.0（最新）"]["current"] != true {
		t.Errorf("current version: %v", versions)
	}
	call(t, in, "uninstall", nil)
	if h.exists("bin2/cloudflared") || h.exists("etc/cftunnel@.service") {
		t.Error("uninstall left files")
	}
}

func installedCF(t *testing.T) (*cfHost, *pluginhost.Instance) {
	t.Helper()
	h := newCFHost(t)
	in := startCFTunnel(t, h)
	call(t, in, "install", map[string]any{"version": "2026.12.0"})
	h.touch("ready")
	return h, in
}

func TestCFTunnelRunsManyTunnels(t *testing.T) {
	h, in := installedCF(t)
	tok := fakeToken(cfAccount, "11111111-2222-3333-4444-555555555555")

	cfFails(t, in, "addToken", map[string]any{"name": "Web", "token": tok}, "隧道名称")
	cfFails(t, in, "addToken", map[string]any{"name": "web;x", "token": tok}, "隧道名称")
	cfFails(t, in, "addToken", map[string]any{"name": "web", "token": "eyJhIjoibm9wZSJ9"}, "令牌无效")
	cfFails(t, in, "addToken", map[string]any{"name": "web", "token": tok, "proto": "udp"}, "无效的选项")

	var out strings.Builder
	if _, err := in.Call(context.Background(), "addToken", map[string]any{
		"name": "web", "token": "sudo cloudflared service install " + tok, "proto": "http2", "edge": "4", "level": "", "region": "",
		"autostart": true, "start": true}, func(s string) { out.WriteString(s) }); err != nil {
		t.Fatal(err)
	}
	env := h.read("etc/cftunnel/web.env")
	if want := "# Cloudflare Tunnel web, managed by Finallyshell\nCFT_MODE=token\nCFT_CREATED="; !strings.HasPrefix(env, want) {
		t.Fatalf("env: %q", env)
	}
	if want := "\nCFT_RUN=run\nCFT_TUNNEL_ID=11111111-2222-3333-4444-555555555555\nCFT_ACCOUNT=" + cfAccount + "\nTUNNEL_TOKEN=" + tok +
		"\nTUNNEL_METRICS=127.0.0.1:20300\nTUNNEL_TRANSPORT_PROTOCOL=http2\nTUNNEL_EDGE_IP_VERSION=4\n"; !strings.HasSuffix(env, want) {
		t.Fatalf("env: %q, want the end %q", env, want)
	}
	if !h.has("active/cftunnel@web.service") || !h.has("enabled/cftunnel@web.service") || !strings.Contains(out.String(), "已连接 Cloudflare（4 个连接）") {
		t.Errorf("not started: %s", out.String())
	}
	unit := h.read("etc/cftunnel@.service")
	if !strings.Contains(unit, "EnvironmentFile="+filepath.ToSlash(filepath.Join(h.dir, "etc", "cftunnel"))+"/%i.env") ||
		!strings.Contains(unit, "/bin2/cloudflared --no-autoupdate tunnel $CFT_RUN") || !strings.Contains(unit, "Restart=on-failure") {
		t.Errorf("unit: %s", unit)
	}
	cfFails(t, in, "addToken", map[string]any{"name": "web", "token": tok}, "已有名为 web")

	// A second, a quick tunnel, beside it on the next metrics port.
	cfFails(t, in, "addQuick", map[string]any{"name": "try", "url": "http://localhost:80$(id)"}, "本地服务地址")
	got := call(t, in, "addQuick", map[string]any{"name": "try", "url": "http://localhost:8080", "autostart": false, "start": true})
	if !strings.Contains(pluginhost.Str(got["msg"]), "https://fast-blue-sky.trycloudflare.com") {
		t.Errorf("quick: %v", got)
	}
	if env := h.read("etc/cftunnel/try.env"); !strings.Contains(env, "CFT_RUN=\nTUNNEL_URL=http://localhost:8080\nTUNNEL_METRICS=127.0.0.1:20301\n") {
		t.Errorf("quick env: %q", env)
	}

	rows, _ := cfRows(t, in, "tunnels")
	if w := rows["web"]; w["status"] != "运行中 · 4 个连接 · 自启" || w["isToken"] != true || !strings.Contains(pluginhost.Str(w["detail"]), "ID 11111111 · http2 · IPv4") {
		t.Errorf("web row: %v", w)
	}
	if q := rows["try"]; q["status"] != "运行中 · 4 个连接" || !strings.HasPrefix(pluginhost.Str(q["detail"]), "https://fast-blue-sky.trycloudflare.com → http://localhost:8080") {
		t.Errorf("try row: %v", q)
	}

	// Stop, start, boot.
	call(t, in, "stop", rows["web"])
	if h.has("active/cftunnel@web.service") {
		t.Error("not stopped")
	}
	if rows, _ = cfRows(t, in, "tunnels"); rows["web"]["status"] != "已停止 · 自启" || rows["web"]["stopped"] != true {
		t.Errorf("stopped row: %v", rows["web"])
	}
	call(t, in, "start", rows["web"])
	call(t, in, "disable", rows["web"])
	if h.has("enabled/cftunnel@web.service") {
		t.Error("still at boot")
	}
	// The unit named by the row is not trusted: the name is.
	cfFails(t, in, "stop", map[string]any{"ours": true, "name": "x y", "unit": "ssh.service"}, "隧道名称")
	cfFails(t, in, "stop", map[string]any{"sys": true, "name": "ssh", "unit": "ssh.service"}, "无效的服务名")

	// A tunnel that runs but never connects says so with its errors.
	os.Remove(filepath.Join(h.state, "ready"))
	h.put("journal", "2026-12-08T10:00:00Z INF Starting tunnel\n2026-12-08T10:00:01Z ERR Register tunnel error from server side error=\"Unauthorized: Invalid tunnel secret\"\n")
	_, err := in.Call(context.Background(), "restart", rows["web"], nil)
	if err == nil || !strings.Contains(err.Error(), "拒绝了它的令牌") {
		t.Errorf("restart without a connection: %v", err)
	}
	h.touch("ready")

	// trycloudflare.com refusing a quick tunnel (429): cloudflared says so
	// on its terminal, which journald keeps; the plugin says what it means.
	os.Remove(filepath.Join(h.state, "ready"))
	h.put("journal", "2026-12-08T10:00:00Z INF Requesting new quick Tunnel on trycloudflare.com...\nquick tunnel provisioning failed with status 429\n")
	if _, err := in.Call(context.Background(), "restart", rows["try"], nil); err == nil || !strings.Contains(err.Error(), "429") {
		t.Errorf("quick tunnel refused: %v", err)
	}
	h.touch("ready")
	h.put("journal", "2026-12-08T10:00:00Z INF Starting tunnel\n2026-12-08T10:00:01Z ERR Register tunnel error from server side error=\"Unauthorized: Invalid tunnel secret\"\n")

	// Editing keeps the token when none is given, and restarts it.
	form := call(t, in, "editForm", rows["web"])["values"].(map[string]any)
	if form["proto"] != "http2" || form["token"] != "" {
		t.Errorf("edit form: %v", form)
	}
	call(t, in, "editTunnel", map[string]any{"name": "web", "token": "", "proto": "", "edge": "6", "level": "warn", "region": "us", "autostart": true})
	env = h.read("etc/cftunnel/web.env")
	if !strings.Contains(env, "TUNNEL_TOKEN="+tok+"\n") || !strings.Contains(env, "TUNNEL_EDGE_IP_VERSION=6\nTUNNEL_LOGLEVEL=warn\nTUNNEL_REGION=us\n") ||
		strings.Contains(env, "PROTOCOL") || !strings.Contains(env, "TUNNEL_METRICS=127.0.0.1:20300") {
		t.Errorf("edited env: %q", env)
	}

	// Only the boot setting changed: no restart.
	restarts := strings.Count(h.read("log"), "restart cftunnel@web")
	call(t, in, "editTunnel", map[string]any{"name": "web", "token": "", "proto": "", "edge": "6", "level": "warn", "region": "us", "autostart": false})
	if h.has("enabled/cftunnel@web.service") || strings.Count(h.read("log"), "restart cftunnel@web") != restarts || !h.has("active/cftunnel@web.service") {
		t.Errorf("boot only: %s", h.read("log"))
	}

	// Logs: all lines, or only the errors.
	out.Reset()
	in.Call(context.Background(), "logs", map[string]any{"ours": true, "name": "web", "lines": "100", "only": true, "follow": "0"}, func(s string) { out.WriteString(s) })
	if !strings.Contains(out.String(), "Invalid tunnel secret") || strings.Contains(out.String(), "Starting tunnel") {
		t.Errorf("error logs: %q", out.String())
	}
	if !strings.Contains(h.read("log"), "systemctl") {
		t.Error("no systemctl calls")
	}

	// Deleting a tunnel takes its file and token; the other runs on.
	cfFails(t, in, "uninstall", nil, "还有隧道")
	call(t, in, "deleteTunnel", map[string]any{"name": "web"})
	call(t, in, "deleteTunnel", map[string]any{"name": "try"})
	if h.exists("etc/cftunnel/web.env") || h.exists("etc/cftunnel/try.env") || h.has("active/cftunnel@web.service") {
		t.Error("delete left the tunnel")
	}

	// Nothing shows the token.
	for _, s := range []string{out.String(), fmt.Sprint(rows)} {
		if strings.Contains(s, tok) || strings.Contains(s, "c2VjcmV0") {
			t.Fatal("the token was shown")
		}
	}
}

// A service made by `cloudflared service install` is listed, and taken
// over: a tunnel of the plugin with its token, the old service disabled.
func TestCFTunnelTakesOverServiceInstall(t *testing.T) {
	h, in := installedCF(t)
	tok := fakeToken(cfAccount, "11111111-2222-3333-4444-555555555555")
	h.put("exec/cloudflared.service", "/usr/bin/cloudflared --no-autoupdate tunnel run --token "+tok)
	h.touch("active/cloudflared.service")
	h.touch("enabled/cloudflared.service")
	rows, _ := cfRows(t, in, "tunnels")
	sys := rows["cloudflared.service"]
	if sys["adoptable"] != true || sys["status"] != "运行中 · 自启" || sys["kind"] != "系统服务" || strings.Contains(fmt.Sprint(sys), tok) {
		t.Fatalf("system row: %v", sys)
	}
	call(t, in, "stop", sys)
	if h.has("active/cloudflared.service") {
		t.Error("system service not stopped")
	}
	call(t, in, "adopt", map[string]any{"name": "main", "unit": "cloudflared.service", "autostart": true})
	if env := h.read("etc/cftunnel/main.env"); !strings.Contains(env, "TUNNEL_TOKEN="+tok+"\n") || !strings.Contains(env, "CFT_TUNNEL_ID=11111111-2222-3333-4444-555555555555\n") {
		t.Errorf("adopted env: %q", env)
	}
	if h.has("enabled/cloudflared.service") || !h.has("active/cftunnel@main.service") || !strings.Contains(h.read("log"), "systemctl stop cloudflared.service") || !strings.Contains(h.read("log"), "systemctl disable cloudflared.service") {
		t.Errorf("take over: %s", h.read("log"))
	}
	cfFails(t, in, "adopt", map[string]any{"name": "two", "unit": "sshd.service"}, "无效的服务名")
}

// cloudflared has no build for MIPS routers: the plugin says so instead
// of offering an install that cannot work.
func TestCFTunnelRefusesMIPS(t *testing.T) {
	h := newCFHost(t)
	os.WriteFile(filepath.Join(h.dir, "bin", "uname"), []byte("#!/bin/sh\necho mips\n"), 0o755)
	in := startCFTunnel(t, h)
	_, banner := cfRows(t, in, "tunnels")
	if banner["kind"] != "danger" || banner["button"] != nil || !strings.Contains(pluginhost.Str(banner["text"]), "mips") {
		t.Fatalf("banner: %v", banner)
	}
	cfFails(t, in, "install", map[string]any{"version": "2026.12.0"}, "没有 mips 架构的版本")
}
