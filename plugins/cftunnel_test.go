package plugins

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"finallyshell/internal/pluginhost"
)

// cfLiveHost runs every script of the plugin on a real machine, over SSH or
// in a container with docker exec, with secrets in memory: only for
// disposable test machines.
type cfLiveHost struct {
	run     func(ctx context.Context, script string, output func(string)) (string, string, int, error)
	mu      sync.Mutex
	secrets map[string]string
	scripts []string
}

func (l *cfLiveHost) Run(ctx context.Context, script string, root bool, output func(string)) (string, string, int, error) {
	l.mu.Lock()
	l.scripts = append(l.scripts, script)
	l.mu.Unlock()
	return l.run(ctx, script, output)
}

type writerFunc func(p []byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

// sshRunner runs scripts with sh -s over an SSH connection.
func sshRunner(client *ssh.Client) func(context.Context, string, func(string)) (string, string, int, error) {
	return func(ctx context.Context, script string, output func(string)) (string, string, int, error) {
		s, err := client.NewSession()
		if err != nil {
			return "", "", 0, err
		}
		defer s.Close()
		s.Stdin = strings.NewReader(script)
		var stdout, stderr strings.Builder
		s.Stdout = writerFunc(func(p []byte) (int, error) {
			stdout.Write(p)
			if output != nil {
				output(string(p))
			}
			return len(p), nil
		})
		s.Stderr = &stderr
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
}

// dockerRunner runs scripts with sh -s in a container, as root, with env.
func dockerRunner(container string, env []string) func(context.Context, string, func(string)) (string, string, int, error) {
	return func(ctx context.Context, script string, output func(string)) (string, string, int, error) {
		args := []string{"exec", "-i"}
		for _, e := range env {
			args = append(args, "-e", e)
		}
		args = append(args, container, "sh", "-s")
		// No script takes this long: a docker exec that does not return
		// fails the test instead of holding it.
		ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "docker", args...)
		cmd.WaitDelay = 10 * time.Second
		cmd.Env = append(os.Environ(), "MSYS_NO_PATHCONV=1")
		cmd.Stdin = strings.NewReader(script)
		var stdout, stderr strings.Builder
		cmd.Stdout = writerFunc(func(p []byte) (int, error) {
			stdout.Write(p)
			if output != nil {
				output(string(p))
			}
			return len(p), nil
		})
		cmd.Stderr = &stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return stdout.String(), stderr.String(), exit.ExitCode(), nil
		}
		return stdout.String(), stderr.String(), 0, err
	}
}

func (l *cfLiveHost) HTTPClient() *http.Client { return &http.Client{Timeout: 30 * time.Second} }
func (l *cfLiveHost) SecretGet(key string) (string, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	v, ok := l.secrets[key]
	return v, ok, nil
}
func (l *cfLiveHost) SecretSet(key, value string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.secrets[key] = value
	return nil
}
func (l *cfLiveHost) SecretDelete(key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.secrets, key)
	return nil
}
func (l *cfLiveHost) HostID() string    { return "live" }
func (l *cfLiveHost) HostTitle() string { return "live" }
func (l *cfLiveHost) Lang() string      { return "zh-Hans" }

func (l *cfLiveHost) sh(t *testing.T, cmd string) string {
	t.Helper()
	out, errOut, code, err := l.run(context.Background(), cmd, nil)
	if err != nil {
		t.Fatalf("%s: %v", cmd, err)
	}
	if code != 0 {
		t.Logf("%s: exit %d: %s", cmd, code, errOut)
	}
	return out
}

// liveClean removes what the plugin and this test leave on a machine.
const liveClean = `for f in /etc/cftunnel/*.env; do [ -f "$f" ] || continue; n=$(basename "$f" .env)
systemctl disable --now "cftunnel@$n" 2>/dev/null; /etc/init.d/cftunnel-$n stop 2>/dev/null; /etc/init.d/cftunnel-$n disable 2>/dev/null
rc-service "cftunnel-$n" stop 2>/dev/null; rc-update del "cftunnel-$n" default 2>/dev/null; done
kill $(cat /var/run/cftunnel-*.pid /srv/cftest/pid 2>/dev/null) 2>/dev/null; pkill -f 'httpd.*18080' 2>/dev/null; pkill -f 'http.server 18080' 2>/dev/null
killall cloudflared 2>/dev/null
systemctl disable --now cloudflared.service 2>/dev/null; /etc/init.d/cloudflared stop 2>/dev/null; /etc/init.d/cloudflared disable 2>/dev/null
sed -i '/finallyshell cftunnel/d' /etc/rc.local 2>/dev/null; crontab -l 2>/dev/null | grep -v 'finallyshell cftunnel' | crontab - 2>/dev/null
rm -rf /etc/cftunnel /usr/local/bin/cloudflared /etc/systemd/system/cftunnel@.service /etc/systemd/system/cloudflared.service \
  /etc/init.d/cftunnel-* /etc/init.d/cloudflared /etc/config/cloudflared /var/log/cftunnel /var/run/cftunnel-*.pid /srv/cftest
systemctl daemon-reload 2>/dev/null; true`

// liveWeb serves a page on 127.0.0.1:18080 with whatever the machine has,
// apart from the session (docker exec ends the processes of its own).
const liveWeb = `mkdir -p /srv/cftest && echo cftunnel-live-ok > /srv/cftest/index.html
s=; command -v setsid >/dev/null && s=setsid
if command -v python3 >/dev/null; then $s python3 -m http.server 18080 --bind 127.0.0.1 --directory /srv/cftest >/dev/null 2>&1 </dev/null &
elif command -v uhttpd >/dev/null; then $s uhttpd -f -p 127.0.0.1:18080 -h /srv/cftest >/dev/null 2>&1 </dev/null &
elif command -v httpd >/dev/null; then $s httpd -f -p 127.0.0.1:18080 -h /srv/cftest >/dev/null 2>&1 </dev/null &
else $s busybox httpd -f -p 127.0.0.1:18080 -h /srv/cftest >/dev/null 2>&1 </dev/null &
fi
echo $! > /srv/cftest/pid; sleep 1`

// liveInit names the machine's service manager as lib.sh does.
const liveInit = `if [ -n "${CFT_INIT:-}" ]; then echo "$CFT_INIT"
elif [ -d /run/systemd/system ] && command -v systemctl >/dev/null; then echo systemd
elif [ -f /etc/rc.common ] && [ -x /sbin/procd ]; then echo procd
elif [ -x /sbin/openrc-run ] && command -v rc-service >/dev/null; then echo openrc
else echo none; fi`

// TestCFTunnelLive runs the whole plugin on a disposable machine:
// installs cloudflared through the real mirrors, runs a quick tunnel to a
// web server on it and reaches that from here through trycloudflare.com,
// upgrades, refuses a token Cloudflare refuses, edits, stops, starts,
// reads logs, takes over a system service where there is one, deletes
// everything. It needs FINALLYSHELL_TEST_MUTATE=1 and one of
// CFTUNNEL_LIVE_SSH=root:password@127.0.0.1:port (the testbox skill's
// boxes) or CFTUNNEL_LIVE_DOCKER=<container> (with CFTUNNEL_LIVE_INIT to
// force a service manager, as none on a box with systemd).
func TestCFTunnelLive(t *testing.T) {
	sshTarget, container := os.Getenv("CFTUNNEL_LIVE_SSH"), os.Getenv("CFTUNNEL_LIVE_DOCKER")
	if sshTarget == "" && container == "" || os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" {
		t.Skip("set CFTUNNEL_LIVE_SSH or CFTUNNEL_LIVE_DOCKER, and FINALLYSHELL_TEST_MUTATE=1, for a disposable machine")
	}
	host := &cfLiveHost{secrets: map[string]string{}}
	if container != "" {
		var env []string
		if init := os.Getenv("CFTUNNEL_LIVE_INIT"); init != "" {
			env = append(env, "CFT_INIT="+init)
		}
		host.run = dockerRunner(container, env)
	} else {
		at := strings.LastIndex(sshTarget, "@")
		user, password, _ := strings.Cut(sshTarget[:at], ":")
		client, err := ssh.Dial("tcp", sshTarget[at+1:], &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{ssh.Password(password)}, HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 20 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		host.run = sshRunner(client)
	}
	host.sh(t, liveClean)
	defer host.sh(t, liveClean)
	init := strings.TrimSpace(host.sh(t, liveInit))
	t.Logf("service manager: %s; %s", init, strings.TrimSpace(host.sh(t, "uname -m; head -n 2 /etc/os-release")))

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
		got := call(t, in, "list", map[string]any{"menu": "tunnels"})
		out := map[string]map[string]any{}
		for _, r := range rowsOf(t, got) {
			out[pluginhost.Str(r["name"])] = r
			t.Logf("row %v | %v | %v | %v", r["name"], r["status"], r["kind"], r["detail"])
		}
		if b, _ := got["banner"].(map[string]any); b != nil {
			t.Logf("banner: %v", b["text"])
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

	// A web server on the machine, reached through a quick tunnel.
	host.sh(t, liveWeb)
	got := logged("addQuick", map[string]any{"name": "web", "url": "http://localhost:18080", "edge": "4", "autostart": true, "start": true})
	url := ""
	if msg := pluginhost.Str(got["msg"]); strings.Contains(msg, "https://") {
		url = msg[strings.Index(msg, "https://"):]
	}
	// On a slow network it connects later, by itself.
	for try := 0; url == "" && try < 20; try++ {
		time.Sleep(5 * time.Second)
		url = pluginhost.Str(rows()["web"]["quickUrl"])
	}
	if url == "" {
		t.Fatal("the quick tunnel never got its address")
	}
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
		t.Errorf("%s did not serve the machine's page: %q", url, body)
	}
	if r := rows()["web"]; !strings.Contains(pluginhost.Str(r["status"]), "运行中 · 1 个连接") || !strings.Contains(pluginhost.Str(r["status"]), "自启") ||
		!strings.Contains(pluginhost.Str(r["detail"]), "trycloudflare.com") || !strings.Contains(pluginhost.Str(r["detail"]), "IPv4") {
		t.Errorf("web row: %v", r)
	}
	if env := host.sh(t, "cat /etc/cftunnel/web.env; ls -l /etc/cftunnel/web.env"); !strings.Contains(env, "TUNNEL_EDGE_IP_VERSION=4") || !strings.Contains(env, "-rw-------") {
		t.Errorf("env: %s", env)
	}
	if init == "none" {
		if got := host.sh(t, "cat /etc/rc.local 2>/dev/null; crontab -l 2>/dev/null"); !strings.Contains(got, "finallyshell cftunnel") {
			t.Errorf("no boot hook: %q", got)
		}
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
	} else if !strings.Contains(err.Error(), "拒绝了它的令牌") {
		t.Errorf("refused token: %v", err)
	}
	r := rows()
	if r["bad"] == nil || r["web"] == nil {
		t.Fatalf("both tunnels should be listed: %v", r)
	}
	logged("logs", map[string]any{"ours": true, "name": "bad", "lines": "100", "only": true, "follow": "0"})

	// The rest on the token tunnel, which reconnects without asking
	// trycloudflare.com for a new name each time (it allows few): edit,
	// stop, start, boot. Starting it fails with Cloudflare's refusal.
	refused := func(action string, args map[string]any) {
		t.Helper()
		if _, err := in.Call(ctx, action, args, nil); err == nil || !strings.Contains(err.Error(), "拒绝了它的令牌") {
			t.Errorf("%s: %v", action, err)
		}
	}
	refused("editTunnel", map[string]any{"name": "bad", "token": "", "proto": "http2", "edge": "", "autostart": true})
	if env := host.sh(t, "cat /etc/cftunnel/bad.env"); !strings.Contains(env, "TUNNEL_TRANSPORT_PROTOCOL=http2") || !strings.Contains(env, "TUNNEL_TOKEN="+fake) {
		t.Errorf("edited env: %s", env)
	}
	logged("stop", map[string]any{"ours": true, "name": "bad"})
	if r := rows()["bad"]; r["stopped"] != true {
		t.Errorf("bad not stopped: %v", r)
	}
	refused("start", map[string]any{"ours": true, "name": "bad"})
	if r := rows()["bad"]; r["running"] != true {
		t.Errorf("bad not running again: %v", r)
	}
	logged("disable", map[string]any{"ours": true, "name": "bad"})
	if r := rows()["bad"]; strings.Contains(pluginhost.Str(r["status"]), "自启") || r["running"] != true {
		t.Errorf("not at boot, running: %v", r)
	}
	logged("enable", map[string]any{"ours": true, "name": "bad"})
	if r := rows()["bad"]; !strings.Contains(pluginhost.Str(r["status"]), "自启") {
		t.Errorf("at boot again: %v", r)
	}
	logged("deleteTunnel", map[string]any{"name": "bad"})

	// The quick tunnel's logs, followed a few seconds; it runs on.
	var follow strings.Builder
	if _, err := in.Call(ctx, "logs", map[string]any{"ours": true, "name": "web", "lines": "100", "follow": "30"}, func(s string) { follow.WriteString(s) }); err != nil {
		t.Errorf("logs: %v", err)
	}
	if !strings.Contains(follow.String(), " INF ") || !strings.Contains(follow.String(), "30") {
		t.Errorf("logs of web: %q", follow.String())
	}
	if r := rows()["web"]; r["running"] != true {
		t.Errorf("web: %v", r)
	}

	// A service of the system, taken over.
	sysUnit := ""
	switch init {
	case "systemd":
		sysUnit = "cloudflared.service"
		host.sh(t, "printf '[Unit]\\nDescription=cloudflared\\n[Service]\\nExecStart=/usr/local/bin/cloudflared --no-autoupdate tunnel run --token "+fake+"\\nRestart=on-failure\\n[Install]\\nWantedBy=multi-user.target\\n' > /etc/systemd/system/cloudflared.service && systemctl daemon-reload && systemctl enable cloudflared")
	case "procd":
		// As OpenWrt's cloudflared package.
		sysUnit = "cloudflared"
		host.sh(t, "printf \"config cloudflared 'config'\\n\\toption enabled '1'\\n\\toption token '"+fake+"'\\n\" > /etc/config/cloudflared && "+
			"printf '#!/bin/sh /etc/rc.common\\nUSE_PROCD=1\\nSTART=99\\nstart_service() {\\n\\tprocd_open_instance\\n\\tprocd_set_param command /usr/local/bin/cloudflared --no-autoupdate tunnel run --token \"$(uci -q get cloudflared.config.token)\"\\n\\tprocd_set_param respawn\\n\\tprocd_close_instance\\n}\\n' > /etc/init.d/cloudflared && "+
			"chmod 755 /etc/init.d/cloudflared && /etc/init.d/cloudflared enable")
	}
	if sysUnit != "" {
		sys := rows()[sysUnit]
		if sys == nil || sys["adoptable"] != true || pluginhost.Str(sys["tid"]) != "11111111-2222-3333-4444-555555555555" || !strings.Contains(pluginhost.Str(sys["status"]), "自启") {
			t.Fatalf("system row: %v", sys)
		}
		logged("start", sys)
		logged("logs", map[string]any{"sys": true, "name": sysUnit, "unit": sysUnit, "lines": "100", "follow": "0"})
		logged("stop", sys)
		if _, err := in.Call(ctx, "adopt", map[string]any{"name": "main", "unit": sysUnit, "autostart": true}, nil); err == nil {
			t.Error("took over a service whose token cloudflared refuses")
		}
		if got := host.sh(t, "grep -c "+fake+" /etc/cftunnel/main.env"); !strings.Contains(got, "1") {
			t.Errorf("adopt: %s", got)
		}
		if r := rows()[sysUnit]; !strings.Contains(pluginhost.Str(r["status"]), "自启") {
			t.Errorf("a failed take over disabled the old service: %v", r)
		}
		logged("deleteTunnel", map[string]any{"name": "main"})
	}

	logged("diagnose", nil)
	if _, err := in.Call(ctx, "uninstall", nil, nil); err == nil {
		t.Error("uninstalled with a tunnel left")
	}
	logged("deleteTunnel", map[string]any{"name": "web"})
	if init == "none" {
		if got := host.sh(t, "cat /etc/rc.local 2>/dev/null; crontab -l 2>/dev/null"); strings.Contains(got, "finallyshell cftunnel") {
			t.Errorf("boot hook left: %q", got)
		}
	}
	if got := host.sh(t, "ls /etc/init.d/ | grep cftunnel; for d in /proc/[0-9]*; do tr '\\0' ' ' < $d/cmdline 2>/dev/null; echo; done | grep -c '[c]loudflared --no-autoupdate tunnel --metrics'"); strings.TrimSpace(got) != "0" {
		t.Errorf("left running or installed: %q", got)
	}
	logged("uninstall", nil)
	if got := host.sh(t, "ls /usr/local/bin/cloudflared /etc/cftunnel 2>&1"); strings.Count(got, "No such file") != 2 {
		t.Errorf("left: %s", got)
	}
	for _, s := range host.scripts {
		if strings.Contains(s, "set -x") {
			t.Error("a script traces its commands")
		}
	}
}

// fakeTunnelToken is a token of the shape Cloudflare's dashboard gives,
// for a tunnel that does not exist.
func fakeTunnelToken(tunnel string) string {
	return base64.StdEncoding.EncodeToString([]byte(`{"a":"0123456789abcdef0123456789abcdef","t":"` + tunnel + `","s":"c2VjcmV0LXNlY3JldC1zZWNyZXQtc2VjcmV0"}`))
}
