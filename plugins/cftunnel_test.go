package plugins

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"finallyshell/internal/pluginhost"
)

// liveSSH runs every script of the plugin on a real server over SSH, with
// secrets in memory: only for the disposable test box.
type liveSSH struct {
	client  *ssh.Client
	mu      sync.Mutex
	secrets map[string]string
	scripts []string
}

func (l *liveSSH) Run(ctx context.Context, script string, root bool, output func(string)) (string, string, int, error) {
	s, err := l.client.NewSession()
	if err != nil {
		return "", "", 0, err
	}
	defer s.Close()
	l.mu.Lock()
	l.scripts = append(l.scripts, script)
	l.mu.Unlock()
	s.Stdin = strings.NewReader(script)
	var stdout, stderr strings.Builder
	var out writerFunc = func(p []byte) (int, error) {
		stdout.Write(p)
		if output != nil {
			output(string(p))
		}
		return len(p), nil
	}
	s.Stdout, s.Stderr = out, &stderr
	done := make(chan error, 1)
	go func() { done <- s.Run("sh -s") }()
	select {
	case err = <-done:
	case <-ctx.Done():
		s.Signal(ssh.SIGKILL)
		return stdout.String(), stderr.String(), 0, ctx.Err()
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		return stdout.String(), stderr.String(), exit.ExitStatus(), nil
	}
	return stdout.String(), stderr.String(), 0, err
}

type writerFunc func(p []byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

func (l *liveSSH) HTTPClient() *http.Client { return &http.Client{Timeout: 30 * time.Second} }
func (l *liveSSH) SecretGet(key string) (string, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	v, ok := l.secrets[key]
	return v, ok, nil
}
func (l *liveSSH) SecretSet(key, value string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.secrets[key] = value
	return nil
}
func (l *liveSSH) SecretDelete(key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.secrets, key)
	return nil
}
func (l *liveSSH) HostID() string    { return "live" }
func (l *liveSSH) HostTitle() string { return "live" }
func (l *liveSSH) Lang() string      { return "zh-Hans" }

func (l *liveSSH) sh(t *testing.T, cmd string) string {
	t.Helper()
	out, errOut, code, err := l.Run(context.Background(), cmd, true, nil)
	if err != nil {
		t.Fatalf("%s: %v", cmd, err)
	}
	if code != 0 {
		t.Logf("%s: exit %d: %s", cmd, code, errOut)
	}
	return out
}

// TestCFTunnelLiveTestbox runs the whole plugin on the disposable test box
// (testbox skill): installs cloudflared through the real mirrors, runs a
// quick tunnel to a web server on the box and reaches it from here through
// trycloudflare.com, edits, stops, starts, reads logs, takes over a
// `cloudflared service install` service, deletes everything. It needs
// CFTUNNEL_LIVE_SSH=root:password@127.0.0.1:port and
// FINALLYSHELL_TEST_MUTATE=1.
func TestCFTunnelLiveTestbox(t *testing.T) {
	target := os.Getenv("CFTUNNEL_LIVE_SSH")
	if target == "" || os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" {
		t.Skip("set CFTUNNEL_LIVE_SSH=root:password@127.0.0.1:port and FINALLYSHELL_TEST_MUTATE=1 for the test box")
	}
	at := strings.LastIndex(target, "@")
	user, password, _ := strings.Cut(target[:at], ":")
	client, err := ssh.Dial("tcp", target[at+1:], &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{ssh.Password(password)}, HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 20 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	host := &liveSSH{client: client, secrets: map[string]string{}}
	host.sh(t, "systemctl disable --now 'cftunnel@*' cloudflared.service cftest-web.service 2>/dev/null; rm -rf /etc/cftunnel /usr/local/bin/cloudflared /etc/systemd/system/cftunnel@.service /etc/systemd/system/cloudflared.service; systemctl daemon-reload")
	p, err := pluginhost.Load("cftunnel")
	if err != nil {
		t.Fatal(err)
	}
	store, _ := pluginhost.OpenStore(t.TempDir())
	in, err := pluginhost.Start(p, host, store.Data(p.ID))
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	ctx := context.Background()
	logged := func(action string, args map[string]any) map[string]any {
		t.Helper()
		var out strings.Builder
		got, err := in.Call(ctx, action, args, func(s string) { out.WriteString(s) })
		t.Logf("%s:\n%s", action, out.String())
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		m, _ := got.(map[string]any)
		t.Logf("%s → %v", action, m["msg"])
		return m
	}
	rows := func() map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, r := range rowsOf(t, call(t, in, "list", map[string]any{"menu": "tunnels"})) {
			out[pluginhost.Str(r["name"])] = r
			t.Logf("row %v | %v | %v | %v", r["name"], r["status"], r["kind"], r["detail"])
		}
		return out
	}

	list := call(t, in, "list", map[string]any{"menu": "tunnels"})
	if b, _ := list["banner"].(map[string]any); b == nil || b["button"] == nil {
		t.Fatalf("no install banner: %v", list["banner"])
	}
	versions := rowsOf(t, call(t, in, "list", map[string]any{"menu": "versions"}))
	if len(versions) < 10 {
		t.Fatalf("versions: %d", len(versions))
	}
	// An older version first, then the latest over it.
	older := pluginhost.Str(versions[1]["tag"])
	logged("install", map[string]any{"version": older, "restart": true})
	if got := host.sh(t, "/usr/local/bin/cloudflared --version"); !strings.Contains(got, older) {
		t.Fatalf("installed %q, want %s", got, older)
	}

	// A web server on the box, reached through a quick tunnel.
	host.sh(t, "mkdir -p /srv/cftest && echo cftunnel-live-ok > /srv/cftest/index.html && printf '[Service]\\nExecStart=/usr/bin/python3 -m http.server 18080 --bind 127.0.0.1 --directory /srv/cftest\\n' > /etc/systemd/system/cftest-web.service && systemctl daemon-reload && systemctl restart cftest-web")
	got := logged("addQuick", map[string]any{"name": "web", "url": "http://localhost:18080", "edge": "4", "autostart": true, "start": true})
	msg := pluginhost.Str(got["msg"])
	i := strings.Index(msg, "https://")
	if i < 0 {
		t.Fatalf("no trycloudflare address: %q", msg)
	}
	url := msg[i:]
	var body string
	for try := 0; try < 40; try++ {
		time.Sleep(3 * time.Second)
		if resp, err := http.Get(url); err == nil {
			data := make([]byte, 100)
			n, _ := resp.Body.Read(data)
			resp.Body.Close()
			body = string(data[:n])
			if strings.Contains(body, "cftunnel-live-ok") {
				break
			}
		}
	}
	if !strings.Contains(body, "cftunnel-live-ok") {
		t.Errorf("%s did not serve the box's page: %q", url, body)
	}
	if r := rows()["web"]; !strings.Contains(pluginhost.Str(r["status"]), "运行中") || !strings.Contains(pluginhost.Str(r["detail"]), "trycloudflare.com") || !strings.Contains(pluginhost.Str(r["detail"]), "IPv4") {
		t.Errorf("web row: %v", r)
	}
	if env := host.sh(t, "cat /etc/cftunnel/web.env; stat -c %a /etc/cftunnel/web.env"); !strings.Contains(env, "TUNNEL_EDGE_IP_VERSION=4") || !strings.Contains(env, "600") {
		t.Errorf("env: %s", env)
	}

	// Upgrading restarts the running tunnel on the new binary.
	logged("installVersion", map[string]any{"tag": versions[0]["tag"]})
	if r := rows()["web"]; !strings.Contains(pluginhost.Str(r["status"]), "运行中") {
		t.Errorf("after the upgrade: %v", r)
	}

	// A second tunnel beside it, with a token cloudflared refuses: it
	// fails to start and says why.
	fake := fakeTunnelToken("11111111-2222-3333-4444-555555555555")
	if _, err := in.Call(ctx, "addToken", map[string]any{"name": "bad", "token": "cloudflared service install " + fake, "autostart": true, "start": true}, nil); err == nil {
		t.Error("a refused token started")
	} else {
		t.Logf("refused token: %v", err)
	}
	r := rows()
	if r["bad"] == nil || r["web"] == nil {
		t.Fatalf("both tunnels should be listed: %v", r)
	}
	logged("logs", map[string]any{"ours": true, "name": "bad", "unit": "cftunnel@bad.service", "lines": "100", "only": true, "follow": "0"})
	logged("stop", map[string]any{"ours": true, "name": "bad"})
	logged("deleteTunnel", map[string]any{"name": "bad"})

	// Edit: back to automatic protocol, restarting it.
	call(t, in, "editTunnel", map[string]any{"name": "web", "url": "http://localhost:18080", "proto": "", "edge": "", "autostart": true})
	logged("stop", map[string]any{"ours": true, "name": "web"})
	if r := rows()["web"]; r["stopped"] != true {
		t.Errorf("stopped: %v", r)
	}
	logged("start", map[string]any{"ours": true, "name": "web"})
	logged("disable", map[string]any{"ours": true, "name": "web"})
	if got := host.sh(t, "systemctl is-enabled cftunnel@web"); !strings.Contains(got, "disabled") {
		t.Errorf("is-enabled: %s", got)
	}

	// A service made by `cloudflared service install`, taken over.
	host.sh(t, "printf '[Unit]\\nDescription=cloudflared\\n[Service]\\nExecStart=/usr/local/bin/cloudflared --no-autoupdate tunnel run --token "+fake+"\\nRestart=on-failure\\n[Install]\\nWantedBy=multi-user.target\\n' > /etc/systemd/system/cloudflared.service && systemctl daemon-reload && systemctl enable cloudflared")
	sys := rows()["cloudflared.service"]
	if sys == nil || sys["adoptable"] != true || pluginhost.Str(sys["tid"]) != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("system row: %v", sys)
	}
	if _, err := in.Call(ctx, "adopt", map[string]any{"name": "main", "unit": "cloudflared.service", "autostart": true}, nil); err == nil {
		t.Error("took over a service whose token cloudflared refuses")
	}
	if got := host.sh(t, "grep -c "+fake+" /etc/cftunnel/main.env; systemctl is-enabled cloudflared"); !strings.Contains(got, "1") || !strings.Contains(got, "enabled") {
		t.Errorf("adopt: %s", got)
	}
	logged("deleteTunnel", map[string]any{"name": "main"})

	logged("diagnose", nil)
	if _, err := in.Call(ctx, "uninstall", nil, nil); err == nil {
		t.Error("uninstalled with a tunnel left")
	}
	logged("deleteTunnel", map[string]any{"name": "web"})
	logged("uninstall", nil)
	if got := host.sh(t, "ls /usr/local/bin/cloudflared /etc/systemd/system/cftunnel@.service 2>&1"); !strings.Contains(got, "No such file") {
		t.Errorf("left: %s", got)
	}
	for _, s := range host.scripts {
		if strings.Contains(s, "set -x") {
			t.Error("a script traces its commands")
		}
	}
	host.sh(t, "systemctl disable --now cftest-web cloudflared 2>/dev/null; rm -f /etc/systemd/system/cftest-web.service /etc/systemd/system/cloudflared.service; rm -rf /srv/cftest; systemctl daemon-reload")
}

// fakeTunnelToken is a token of the shape Cloudflare's dashboard gives,
// for a tunnel that does not exist.
func fakeTunnelToken(tunnel string) string {
	return base64.StdEncoding.EncodeToString([]byte(`{"a":"0123456789abcdef0123456789abcdef","t":"` + tunnel + `","s":"c2VjcmV0LXNlY3JldC1zZWNyZXQtc2VjcmV0"}`))
}
