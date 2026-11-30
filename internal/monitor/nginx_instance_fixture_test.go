package monitor

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
)

type nginxInstanceFixture struct {
	Prefix, Executable, Config, Site, PIDFile, Marker string
	Port                                              int
	Process                                           NginxProcess
}

func newNginxInstanceFixture(root, name string, port int) nginxInstanceFixture {
	prefix := root + "/" + name + "/"
	return nginxInstanceFixture{
		Prefix: prefix, Executable: prefix + "nginx", Config: prefix + "nginx.conf", Site: prefix + "site.conf",
		PIDFile: prefix + "nginx.pid", Marker: "nginx-fixture-" + name, Port: port,
	}
}

func (f nginxInstanceFixture) configText() (main, site string) {
	main = fmt.Sprintf(`daemon off;
worker_processes 1;
pid %s;
lock_file nginx.lock;
error_log %serror.log;
events {}
http {
    client_body_temp_path client-body;
    proxy_temp_path proxy;
    fastcgi_temp_path fastcgi;
    uwsgi_temp_path uwsgi;
    scgi_temp_path scgi;
    include %s;
}
`, f.PIDFile, f.Prefix, f.Site)
	site = fmt.Sprintf(`server {
    listen 127.0.0.1:%d;
    server_name %s.test;
    access_log %saccess.log;
    return 200 %s;
}
`, f.Port, f.Marker, f.Prefix, f.Marker)
	return main, site
}

// Prepend the selected fixture binary for this command only. Use the peer's
// withPath for a deliberately mismatched PATH, or omit it for the login PATH.
func (f nginxInstanceFixture) withPath(script string) string {
	return "export PATH=" + privilegeQuote(strings.TrimSuffix(f.Prefix, "/")) + `:"$PATH"` + "\n" + script
}

func newNginxInstanceFixtureBox(t *testing.T) liveSystem {
	t.Helper()
	return newNginxInstanceFixtureBoxWithLifetime(t, 75*time.Second)
}

func newNginxInstanceFixtureBoxWithLifetime(t *testing.T, lifetime time.Duration) liveSystem {
	t.Helper()
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" {
		t.Skip("FINALLYSHELL_TEST_MUTATE not set")
	}
	name := os.Getenv("TESTBOX_NAME")
	if !regexp.MustCompile(`^fs-testbox-[a-z0-9]{1,16}$`).MatchString(name) {
		t.Skip("set TESTBOX_NAME to a dedicated testbox clone")
	}
	spec := os.Getenv("FINALLYSHELL_TEST_SSH")
	if spec == "" {
		t.Skip("FINALLYSHELL_TEST_SSH not set")
	}
	credential, endpoint, _ := strings.Cut(spec, "@")
	user, secret, _ := strings.Cut(credential, ":")
	addr, err := netip.ParseAddrPort(endpoint)
	if user != "tester" || secret == "" || err != nil || addr.Addr() != netip.AddrFrom4([4]byte{127, 0, 0, 1}) || addr.Port() == 0 {
		t.Fatal("requires the clone's explicit loopback SSH endpoint and tester login")
	}
	client, err := dialNginxFixtureSSH(addr.String(), &ssh.ClientConfig{
		User: user, Auth: []ssh.AuthMethod{ssh.Password(secret)}, HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	}, 5*time.Second, lifetime)
	if err != nil {
		// The server may supply error text. Do not log it or the login spec.
		t.Fatal("could not establish the dedicated testbox SSH connection")
	}
	t.Cleanup(func() { client.Close() })
	box := liveSystem{client: client} // This fixture has no elevated runner.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, _, err = readNginxFixtureSSH(ctx, box.read, "dedicated testbox identity or prerequisites check failed", `set -eu
test -f /.dockerenv
test "$(hostname)" = `+privilegeQuote(name)+`
test "$(id -u)" -ne 0
test -x /usr/sbin/nginx
command -v python3 >/dev/null`)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

// Unlike liveSystem.run/command, this fixture's callers must not echo any
// diagnostic text from SSH: the disposable peer's host key is not pinned.
func readNginxFixtureSSH(ctx context.Context, read SystemRead, stage, script string) (string, string, error) {
	stdout, stderr, err := read(ctx, script)
	if err != nil {
		return "", "", errors.New(stage)
	}
	if stderr != "" {
		stderr = "fixture remote diagnostics omitted"
	}
	return stdout, stderr, nil
}

func runNginxFixtureSSH(t *testing.T, box liveSystem, stage, script string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	out, _, err := readNginxFixtureSSH(ctx, box.read, stage, script)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func nginxFixtureCommand(t *testing.T, box liveSystem, stage string, args ...string) string {
	t.Helper()
	return runNginxFixtureSSH(t, box, stage, SystemCommand(args...))
}

func TestNginxInstanceFixtureSSHDiagnostics(t *testing.T) {
	const stage = "could not read fixture configuration"
	const stdout = "synthetic peer output"
	const stderr = "synthetic peer stderr"
	peerErr := errors.New("synthetic SSH protocol error")
	t.Run("failed_command", func(t *testing.T) {
		out, diagnostic, err := readNginxFixtureSSH(t.Context(), func(context.Context, string) (string, string, error) {
			return stdout, stderr, peerErr
		}, stage, "unused")
		if out != "" || diagnostic != "" || err == nil || err.Error() != stage || errors.Is(err, peerErr) {
			t.Fatal("failed command retained peer output or underlying error instead of the fixed stage")
		}
	})
	t.Run("stderr_only", func(t *testing.T) {
		out, diagnostic, err := readNginxFixtureSSH(t.Context(), func(context.Context, string) (string, string, error) {
			return stdout, stderr, nil
		}, stage, "unused")
		if out != stdout || diagnostic == "" || strings.Contains(diagnostic, stderr) || err != nil {
			t.Fatal("expected successful output and only a fixed indicator that stderr was present")
		}
	})
}

func dialNginxFixtureSSH(endpoint string, config *ssh.ClientConfig, connectTimeout, lifetime time.Duration) (client *ssh.Client, err error) {
	started := time.Now()
	connectTimeout = min(connectTimeout, lifetime)
	conn, err := net.DialTimeout("tcp", endpoint, connectTimeout)
	if err != nil {
		return nil, err
	}
	defer func() {
		if client == nil {
			conn.Close()
		}
	}()
	if err := conn.SetDeadline(started.Add(connectTimeout)); err != nil {
		return nil, err
	}
	transport, channels, requests, err := ssh.NewClientConn(conn, endpoint, config)
	if err != nil {
		return nil, err
	}
	// All fixture sessions share this absolute deadline, including cleanup.
	if err := conn.SetDeadline(started.Add(lifetime)); err != nil {
		return nil, err
	}
	return ssh.NewClient(transport, channels, requests), nil
}

func nginxFixtureLoopbackPeer(t *testing.T, serve func(net.Conn)) (string, <-chan struct{}) {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	finished, forced := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(finished)
		peer, err := listener.Accept()
		if err != nil {
			return
		}
		defer peer.Close()
		// Keep the red test bounded independently of the client under test.
		watchdog := time.AfterFunc(3*time.Second, func() {
			close(forced)
			peer.Close()
		})
		defer watchdog.Stop()
		serve(peer)
	}()
	t.Cleanup(func() {
		listener.Close()
		<-finished
	})
	return listener.Addr().String(), forced
}

func TestNginxInstanceFixtureSSHDeadlines(t *testing.T) {
	config := &ssh.ClientConfig{User: "tester", HostKeyCallback: ssh.InsecureIgnoreHostKey()}
	t.Run("no_banner", func(t *testing.T) {
		accepted := make(chan struct{})
		addr, forced := nginxFixtureLoopbackPeer(t, func(peer net.Conn) {
			close(accepted)
			// Consume the client's banner, but never transmit ours.
			io.Copy(io.Discard, peer)
		})
		client, err := dialNginxFixtureSSH(addr, config, 250*time.Millisecond, time.Second)
		if client != nil {
			client.Close()
		}
		select {
		case <-accepted:
		default:
			t.Fatal("fake peer did not accept TCP")
		}
		select {
		case <-forced:
			t.Fatal("handshake hung until the fake peer's watchdog")
		default:
		}
		var netErr net.Error
		if !errors.As(err, &netErr) || !netErr.Timeout() {
			t.Fatal("expected a handshake timeout")
		}
	})
	t.Run("no_session_reply", func(t *testing.T) {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(key)
		if err != nil {
			t.Fatal(err)
		}
		serverConfig := &ssh.ServerConfig{NoClientAuth: true}
		serverConfig.AddHostKey(signer)
		channelType := make(chan string, 1)
		addr, forced := nginxFixtureLoopbackPeer(t, func(peer net.Conn) {
			server, channels, _, err := ssh.NewServerConn(peer, serverConfig)
			if err != nil {
				return
			}
			defer server.Close()
			first, ok := <-channels
			if !ok {
				return
			}
			// The successful reply arrives after the original 500ms
			// handshake budget, so retaining that deadline cannot pass.
			time.Sleep(650 * time.Millisecond)
			channel, _, err := first.Accept()
			if err != nil {
				return
			}
			defer channel.Close()
			if second, ok := <-channels; ok {
				channelType <- second.ChannelType()
				// Never accept or reject the second session.
				server.Wait()
			}
		})
		client, err := dialNginxFixtureSSH(addr, config, 500*time.Millisecond, 1500*time.Millisecond)
		if err != nil {
			t.Fatal("expected the local SSH handshake to succeed")
		}
		defer client.Close()
		confirmed, err := client.NewSession()
		if err != nil {
			t.Fatal("expected a session after the handshake deadline and before connection expiry")
		}
		defer confirmed.Close()
		if session, err := client.NewSession(); err == nil {
			session.Close()
			t.Fatal("unexpected session from an unresponsive peer")
		}
		select {
		case <-forced:
			t.Fatal("session open hung until the fake peer's watchdog")
		default:
		}
		select {
		case got := <-channelType:
			if got != "session" {
				t.Fatal("fake peer received an unexpected channel type")
			}
		default:
			t.Fatal("fake peer did not receive the session request")
		}
	})
}

// startNginxInstanceFixture uses the checked ordinary SSH login for the life
// of t. Process is observed fixture ground truth, not a product trust source.
func startNginxInstanceFixture(t *testing.T, box liveSystem) [2]nginxInstanceFixture {
	t.Helper()
	return startNginxInstanceFixtureSession(t, box, false)
}

func startNginxInstanceFixtureSession(t *testing.T, box liveSystem, expectDisconnect bool) [2]nginxInstanceFixture {
	t.Helper()
	root := "/tmp/fs-nginx-instance." + rand.Text()
	// Hold both loopback reservations until both ports have been selected.
	// Nginx binds its own sockets; a collision in the interim fails startup.
	ports := strings.Fields(nginxFixtureCommand(t, box, "could not select fixture loopback ports", "python3", "-I", "-c", `import socket
with socket.socket() as first, socket.socket() as second:
    for listener in (first, second):
        listener.bind(('127.0.0.1', 0))
    print(first.getsockname()[1], second.getsockname()[1])`))
	if len(ports) != 2 || ports[0] == ports[1] {
		t.Fatal("expected two distinct testbox loopback ports")
	}
	var fixtures [2]nginxInstanceFixture
	args := []string{"python3", "-I", "-c", nginxInstanceFixtureSupervisor, root}
	for i, name := range [2]string{"first", "second"} {
		port, err := strconv.ParseUint(ports[i], 10, 16)
		if err != nil || port < 1024 {
			t.Fatal("invalid loopback fixture port")
		}
		f := newNginxInstanceFixture(root, name, int(port))
		fixtures[i] = f
		main, site := f.configText()
		args = append(args, f.Prefix, f.Executable, f.Config, f.Site, f.PIDFile, main, site)
	}

	// EOF (local close or transport expiry) tears down the supervisor's
	// children and then its private root, without a second SSH command.
	ctx, cancel := context.WithCancel(context.Background())
	input, writer := io.Pipe()
	ready := make(chan string, 1)
	done := make(chan struct{})
	var supervisorFailed bool
	go func() {
		defer close(done)
		defer input.Close()
		var line strings.Builder
		_, _, err := RunSystemInput(ctx, box.client, "exec "+SystemCommand(args...), input, func(chunk string) {
			line.WriteString(chunk)
			if text, _, found := strings.Cut(line.String(), "\n"); found {
				ready <- text // the supervisor publishes exactly one line
				line.Reset()
			}
		})
		supervisorFailed = err != nil
	}()
	t.Cleanup(func() {
		defer cancel()
		writer.Close()
		select {
		case <-done:
			if supervisorFailed && !expectDisconnect {
				t.Error("Nginx fixture supervisor failed")
			}
		case <-time.After(10 * time.Second):
			t.Error("Nginx fixture supervisor did not exit after stdin closed")
		}
	})
	var evidence []NginxProcess
	select {
	case text := <-ready:
		if err := json.Unmarshal([]byte(text), &evidence); err != nil || len(evidence) != len(fixtures) {
			t.Fatal("invalid fixture startup evidence")
		}
	case <-done:
		t.Fatal("Nginx fixture exited before publishing startup evidence")
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for fixture startup evidence")
	}
	for i, proc := range evidence {
		if proc.PID < 2 || proc.StartTicks == 0 || proc.Executable != fixtures[i].Executable || proc.MountNamespace == "" {
			t.Fatalf("invalid startup identity for %s", fixtures[i].Marker)
		}
		fixtures[i].Process = proc
	}
	if evidence[0].PID == evidence[1].PID {
		t.Fatal("fixture masters must have distinct PIDs")
	}
	return fixtures
}

// Keep the real foreground masters under the supervisor for the whole Go
// test. Never use the PID file as a signal target, even on partial startup.
const nginxInstanceFixtureSupervisor = `from contextlib import ExitStack
import json
import os
from pathlib import Path
import select
import shutil
import signal
import subprocess
import sys
import time


def exited(pid):
    # Popen.poll(), send_signal(), and wait() can reap the group leader.
    # Keep it waitable until cleanup is done so its PID/PGID cannot be reused.
    return os.waitid(os.P_PID, pid, os.WEXITED | os.WNOHANG | os.WNOWAIT) is not None


def stop(process):
    pid = process.pid
    if not exited(pid):
        os.kill(pid, signal.SIGQUIT)
        deadline = time.monotonic() + 3
        while time.monotonic() < deadline and not exited(pid):
            time.sleep(0.05)
    # start_new_session made this child's PID the private PGID. Even an
    # exited master may have live workers; signal before reaping the leader.
    try:
        os.killpg(pid, signal.SIGKILL)
    except ProcessLookupError:
        pass
    process.wait(timeout=3)


def identify(process, executable, pidfile):
    proc = Path('/proc') / str(process.pid)
    deadline = time.monotonic() + 4
    while time.monotonic() < deadline and not exited(process.pid):
        try:
            if (Path(pidfile).read_text().strip() == str(process.pid)
                    and (proc / 'cmdline').read_bytes().startswith(b'nginx: master process ')
                    and os.readlink(proc / 'exe') == executable):
                ticks = int((proc / 'stat').read_text().rsplit(') ', 1)[1].split()[19])
                return dict(PID=process.pid, StartTicks=ticks, Executable=executable,
                            MountNamespace=os.readlink(proc / 'ns/mnt'))
        except FileNotFoundError:
            pass
        time.sleep(0.05)
    raise RuntimeError('fixture master did not become ready: ' + executable)


def remove_root(root, created):
    try:
        current = root.lstat()
    except FileNotFoundError:
        return
    if not os.path.samestat(created, current):
        raise RuntimeError('fixture root identity changed; refusing cleanup')
    shutil.rmtree(root)


os.umask(0o077)
evidence = []
with ExitStack() as running:
    root = Path(sys.argv[1])
    # Register directory cleanup only after our exclusive creation succeeds.
    # The master callbacks run first because they are registered later.
    root.mkdir(mode=0o700)
    running.callback(remove_root, root, root.lstat())
    for i in (2, 9):
        prefix, executable, conf, site, pidfile, main_text, site_text = sys.argv[i:i+7]
        Path(prefix).mkdir()
        shutil.copy('/usr/sbin/nginx', executable)
        Path(conf).write_text(main_text, encoding='ascii')
        Path(site).write_text(site_text, encoding='ascii')
        process = subprocess.Popen([executable, '-p', prefix, '-c', conf, '-e', 'stderr'],
                                   stdin=subprocess.DEVNULL, stdout=sys.stderr, start_new_session=True)
        running.callback(stop, process)
        evidence.append(identify(process, executable, pidfile))
    print(json.dumps(evidence), flush=True)
    if not select.select([sys.stdin], [], [], 180)[0]:
        raise RuntimeError('timed out waiting for fixture SSH session to close stdin')
    sys.stdin.buffer.read(1)
`

// TestNginxInstanceFixtureLive exercises only the fixture, not product
// instance binding, configuration writes, reloads, or systemd services.
func TestNginxInstanceFixtureLive(t *testing.T) {
	box := newNginxInstanceFixtureBox(t)
	var fixtures [2]nginxInstanceFixture
	if !t.Run("running", func(t *testing.T) {
		fixtures = startNginxInstanceFixture(t, box)
		scanCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		out, detail, err := readNginxFixtureSSH(scanCtx, box.read, "fixture process scan failed", NginxProcessesCommand)
		if err != nil {
			t.Fatal(err)
		}
		scan := ParseNginxProcessScan(out, detail)
		for i, f := range fixtures {
			if !slices.Contains(scan.Processes, f.Process) {
				t.Error("fixture process scan did not match its startup identity")
			}
			main, site := f.configText()
			if nginxFixtureCommand(t, box, "could not read fixture main configuration", "cat", f.Config) != main ||
				nginxFixtureCommand(t, box, "could not read fixture site configuration", "cat", f.Site) != site {
				t.Error("fixture configuration readback did not match")
			}
			if got := nginxFixtureCommand(t, box, "fixture HTTP request failed", "curl", "-q", "--noproxy", "*", "-fsS", "--max-time", "3", fmt.Sprintf("http://127.0.0.1:%d/", f.Port)); got != f.Marker {
				t.Error("fixture HTTP response did not match")
			}
			for _, pathFixture := range []nginxInstanceFixture{f, fixtures[1-i]} {
				if got := runNginxFixtureSSH(t, box, "could not resolve fixture PATH", pathFixture.withPath("command -v nginx")); strings.TrimSpace(got) != pathFixture.Executable {
					t.Error("fixture PATH did not resolve the expected executable")
				}
			}
		}
	}) {
		return
	}
	for _, f := range fixtures {
		box.checkNginxFixtureExit(t, f.Process)
		nginxFixtureCommand(t, box, "fixture instance directory cleanup could not be confirmed", "test", "!", "-e", f.Prefix)
	}
}

func TestNginxInstanceFixtureLiveCleanupAfterSSHDeadline(t *testing.T) {
	observer := newNginxInstanceFixtureBox(t)
	var root string
	var fixtures [2]nginxInstanceFixture
	t.Run("expired_owner_connection", func(t *testing.T) {
		box := newNginxInstanceFixtureBoxWithLifetime(t, 3*time.Second)
		fixtures = startNginxInstanceFixtureSession(t, box, true)
		root = path.Dir(strings.TrimSuffix(fixtures[0].Prefix, "/"))
		nginxFixtureCommand(t, observer, "fixture root was not verified before owner expiry", "test", "-d", root)
		var timeout net.Error
		if err := box.client.Wait(); !errors.As(err, &timeout) || !timeout.Timeout() {
			t.Fatal("owner connection did not expire at its absolute deadline")
		}
	})
	if root == "" {
		return // setup already reported the failure
	}
	// This connection only observes. It must not perform the owner's cleanup.
	nginxFixtureCommand(t, observer, "fixture root cleanup could not be confirmed after owner expiry", "python3", "-I", "-c", `import os, sys, time
root = sys.argv[1]
deadline = time.monotonic() + 5
while os.path.lexists(root):
    if time.monotonic() >= deadline:
        sys.exit('fixture root survived owner transport expiry')
    time.sleep(0.05)`, root)
	for _, f := range fixtures {
		observer.checkNginxFixtureExit(t, f.Process)
	}
}

func TestNginxInstanceFixtureLiveRejectsExistingRoot(t *testing.T) {
	box := newNginxInstanceFixtureBox(t)
	root := "/tmp/fs-nginx-instance." + rand.Text()
	nginxFixtureCommand(t, box, "could not prepare a pre-existing fixture root", "mkdir", "-m", "700", "--", root)
	t.Cleanup(func() {
		nginxFixtureCommand(t, box, "could not remove the pre-existing test root", "rmdir", "--", root)
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, _, err := box.read(ctx, SystemCommand("python3", "-I", "-c", nginxInstanceFixtureSupervisor, root))
	var exit *ssh.ExitError
	if !errors.As(err, &exit) || exit.ExitStatus() == 0 {
		t.Fatal("supervisor did not reject the existing root")
	}
	nginxFixtureCommand(t, box, "pre-existing root was not preserved", "test", "-d", root)
}

func TestNginxInstanceFixtureLiveCleanupAfterMasterExit(t *testing.T) {
	box := newNginxInstanceFixtureBox(t)
	var fixtures, workers [2]NginxProcess
	var root string
	t.Run("orphan_worker", func(t *testing.T) {
		instances := startNginxInstanceFixture(t, box)
		root = path.Dir(strings.TrimSuffix(instances[0].Prefix, "/"))
		for i, f := range instances {
			fixtures[i] = f.Process
			// A request confirms the worker forked; the PID file alone does not.
			request := []string{"curl", "-q", "--noproxy", "*", "-fsS", "--max-time", "3", fmt.Sprintf("http://127.0.0.1:%d/", f.Port)}
			if got := nginxFixtureCommand(t, box, "fixture HTTP probe failed before master exit", request...); got != f.Marker {
				t.Fatal("unexpected fixture response before master exit")
			}
			out := nginxFixtureCommand(t, box, "fixture worker identity probe failed", "python3", "-I", "-c", nginxInstanceFixtureWorker,
				strconv.Itoa(f.Process.PID), strconv.FormatUint(f.Process.StartTicks, 10), f.Executable, strconv.FormatBool(i == 0))
			if err := json.Unmarshal([]byte(out), &workers[i]); err != nil || workers[i].PID < 2 || workers[i].StartTicks == 0 {
				t.Fatal("invalid fixture worker identity")
			}
			if i == 0 {
				// The diagnostic script waited for the master to exit. A fresh
				// request now proves the orphan worker is still alive before cleanup.
				if got := nginxFixtureCommand(t, box, "orphan worker HTTP probe failed", request...); got != f.Marker {
					t.Fatal("unexpected response from the orphan fixture worker")
				}
			}
		}
	})
	for _, group := range [][2]NginxProcess{fixtures, workers} {
		for _, proc := range group {
			if proc.PID == 0 {
				continue // setup already reported the failure
			}
			box.checkNginxFixtureExit(t, proc)
		}
	}
	if root != "" {
		nginxFixtureCommand(t, box, "fixture root cleanup could not be confirmed", "test", "!", "-e", root)
	}
}

// Bind the signal to a verified master identity, not a numeric PID lookup
// after the check. This separate SSH command leaves the worker untouched.
const nginxInstanceFixtureWorker = `import json
import os
from pathlib import Path
import select
import signal
import sys


def stat(proc):
    return (proc / 'stat').read_text().rsplit(') ', 1)[1].split()


pid, start, executable, crash = sys.argv[1:]
master = Path('/proc') / pid
fd = os.pidfd_open(int(pid))
try:
    info = stat(master)
    if info[0] == 'Z' or info[2] != pid or info[19] != start or os.readlink(master / 'exe') != executable:
        raise RuntimeError('unexpected fixture master identity')
    child, = (master / 'task' / pid / 'children').read_text().split()
    worker = Path('/proc') / child
    info = stat(worker)
    if info[0] == 'Z' or info[1:3] != [pid, pid] or os.readlink(worker / 'exe') != executable:
        raise RuntimeError('unexpected fixture worker identity')
    if crash == 'true':
        signal.pidfd_send_signal(fd, signal.SIGKILL)
        if not select.select([fd], [], [], 3)[0]:
            raise RuntimeError('fixture master did not exit')
    print(json.dumps(dict(PID=int(child), StartTicks=int(info[19]))))
finally:
    os.close(fd)
`

func (box liveSystem) checkNginxFixtureExit(t *testing.T, proc NginxProcess) {
	t.Helper()
	// The poll has its own budget; the dedicated transport deadline is the
	// outer guard if opening an SSH session stalls.
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := waitNginxFixtureExit(ctx, proc, func(ctx context.Context, pid int, start uint64) (bool, error) {
		return ProcessRunning(ctx, box.client, pid, start)
	}); err != nil {
		t.Error(err)
	}
}

// The supervisor reaps the master, but the kernel may not have delivered the
// signal to every worker yet. A zombie has exited; do not wait for PID 1.
func waitNginxFixtureExit(ctx context.Context, proc NginxProcess, probe func(context.Context, int, uint64) (bool, error)) error {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	status := "exit not confirmed"
	for ctx.Err() == nil {
		running, err := probe(ctx, proc.PID, proc.StartTicks)
		if err == nil && !running && ctx.Err() == nil {
			return nil
		}
		if err != nil {
			status = "exit probe failed"
		} else if running {
			status = "still running"
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
		}
	}
	return fmt.Errorf("fixture process exit verification: %s: %w", status, ctx.Err())
}

func TestNginxInstanceFixtureExitPolling(t *testing.T) {
	type observation struct {
		running bool
		err     error
	}
	unavailable := errors.New("probe unavailable")
	for _, tc := range []struct {
		name       string
		outcomes   []observation
		wantExpiry bool
	}{
		{"live_then_exited", []observation{{running: true}, {}}, false},
		{"still_live_at_deadline", []observation{{running: true}}, true},
		{"unavailable_then_exited", []observation{{err: unavailable}, {}}, false},
		{"unavailable_at_deadline", []observation{{err: unavailable}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				proc := NginxProcess{PID: 123, StartTicks: 456}
				calls := 0
				err := waitNginxFixtureExit(ctx, proc, func(ctx context.Context, pid int, start uint64) (bool, error) {
					if pid != proc.PID || start != proc.StartTicks {
						t.Fatalf("probed PID %d at %d, want %d at %d", pid, start, proc.PID, proc.StartTicks)
					}
					result := tc.outcomes[min(calls, len(tc.outcomes)-1)]
					calls++
					return result.running, result.err
				})
				if tc.wantExpiry {
					if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != context.DeadlineExceeded {
						t.Fatal("expected a failure at the deadline")
					}
					if strings.Contains(err.Error(), unavailable.Error()) {
						t.Fatal("exit diagnostic included the peer's underlying error text")
					}
				} else if err != nil {
					t.Fatalf("got %v, want confirmed exit", err)
				}
				if calls < 2 {
					t.Fatalf("only %d probe(s); expected to retry", calls)
				}
			})
		})
	}
}

func TestNginxInstanceFixtureConfig(t *testing.T) {
	const root = "/tmp/fs-nginx-instance.TEST0001"
	first := newNginxInstanceFixture(root, "first", 18081)
	second := newNginxInstanceFixture(root, "second", 18082)
	if first.Prefix == second.Prefix || first.Executable == second.Executable || first.Config == second.Config || first.Site == second.Site || first.PIDFile == second.PIDFile {
		t.Fatal("fixtures share a path")
	}
	for _, pair := range [][2]nginxInstanceFixture{{first, second}, {second, first}} {
		f, other := pair[0], pair[1]
		t.Run(f.Marker, func(t *testing.T) {
			main, site := f.configText()
			if !strings.Contains(main, "include "+f.Site+";") || !strings.Contains(main, "pid "+f.PIDFile+";") {
				t.Errorf("main must refer to its own absolute site and PID paths; got %q", main)
			}
			if !strings.Contains(site, fmt.Sprintf("listen 127.0.0.1:%d;", f.Port)) || !strings.Contains(site, "return 200 "+f.Marker+";") {
				t.Errorf("site must expose its own loopback port and response; got %q", site)
			}
			if strings.Contains(main+site, other.Prefix) || strings.Contains(main+site, other.Marker) {
				t.Error("configuration references the other instance")
			}
		})
	}
}
