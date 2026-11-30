package monitor

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestNginxManagedSiteLive uses the disposable Debian testbox (or a clone)
// with nginx, python3, curl and openssl installed. No sudo is needed.
func TestNginxManagedSiteLive(t *testing.T) {
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" {
		t.Skip("requires FINALLYSHELL_TEST_MUTATE=1")
	}
	// Use the same separator as dialTestServer; never report the connection spec.
	_, endpoint, _ := strings.Cut(os.Getenv("FINALLYSHELL_TEST_SSH"), "@")
	address, err := netip.ParseAddrPort(endpoint)
	if err != nil || address.Addr() != netip.AddrFrom4([4]byte{127, 0, 0, 1}) || address.Port() == 0 {
		t.Skip("requires an explicit 127.0.0.1 testbox SSH endpoint")
	}
	box := newLiveSystem(t)
	if name := strings.TrimSpace(box.command(t, false, "hostname")); !regexp.MustCompile(`^fs-testbox(-[a-z0-9]{1,16})?$`).MatchString(name) {
		t.Fatal("SSH destination is not the disposable testbox")
	}
	box.run(t, false, nil, `set -eu
if [ ! -f /.dockerenv ]; then
    printf '%s\n' 'SSH destination is not inside the Docker testbox' >&2; exit 1
fi
if [ ! -x /usr/sbin/nginx ]; then
    printf '%s\n' 'testbox needs /usr/sbin/nginx with HTTP SSL support' >&2; exit 1
fi
for tool in python3 curl openssl; do
    if ! command -v "$tool" >/dev/null; then
        printf 'testbox needs %s\n' "$tool" >&2; exit 1
    fi
done`, nil)

	dir := strings.TrimSpace(box.command(t, false, "mktemp", "-d", "/tmp/fslive-nginx-managed-XXXXXXXX"))
	if !regexp.MustCompile(`^/tmp/fslive-nginx-managed-[a-zA-Z0-9]{8}$`).MatchString(dir) {
		t.Fatal("could not create a private Nginx fixture directory")
	}
	box.cleanup(t, false, SystemCommand("rm", "-rf", "--", dir))
	// Select distinct ephemeral loopback ports on the box, not the SSH client.
	// Nginx and the backend must bind these themselves; a collision fails startup.
	values := strings.Fields(box.command(t, false, "python3", "-I", "-c", `import socket
with socket.socket() as http, socket.socket() as tls, socket.socket() as backend:
    sockets = (http, tls, backend)
    for listener in sockets:
        listener.bind(('127.0.0.1', 0))
    print(*(listener.getsockname()[1] for listener in sockets))`))
	var ports [3]int
	if len(values) != len(ports) {
		t.Fatal("could not allocate three loopback ports")
	}
	for i, value := range values {
		port, err := strconv.ParseUint(value, 10, 16)
		if err != nil || port < 1024 {
			t.Fatal("expected unprivileged loopback ports")
		}
		ports[i] = int(port)
	}

	const domain = "managed-nginx.test"
	redirect := fmt.Sprintf("https://%s:%d/assets/fixture.txt", domain, ports[1])
	upstream := "http://127.0.0.1:" + values[2]
	site := NginxManagedSite{
		Names: []string{domain},
		Listeners: []NginxManagedListen{
			{Address: "127.0.0.1", Port: ports[0]},
			{Address: "127.0.0.1", Port: ports[1], TLS: true},
		},
		Certificate: dir + "/tls.crt", Key: dir + "/tls.key",
		Routes: []NginxManagedRoute{
			{Path: "/assets/", Kind: "static", Target: dir + "/www"},
			{Path: "/assets/", Exact: true, Kind: "redirect", Target: redirect},
			{Path: "/api/", Kind: "proxy", Target: upstream, Headers: []NginxManagedHeader{{Name: "X-Fixture", Value: "managed header"}}},
			{Path: "/ws", Exact: true, Kind: "proxy", Target: upstream, WebSocket: true},
		},
	}
	text, err := site.Render()
	if err != nil {
		t.Fatalf("render managed site: %v", err)
	}
	output := box.run(t, false, strings.NewReader(text), SystemCommand("python3", "-I", "-c", nginxManagedLiveTraffic, dir, domain, values[0], values[1], values[2]), nil)
	var responses map[string]string
	if err := json.Unmarshal([]byte(output), &responses); err != nil {
		t.Fatalf("decode testbox responses: %v", err)
	}
	response := func(t *testing.T, name string, status int) (http.Header, string) {
		t.Helper()
		res, err := http.ReadResponse(bufio.NewReader(strings.NewReader(responses[name])), nil)
		if err != nil {
			t.Fatalf("parse %s response: %v", name, err)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatalf("%s status = %d, want %d", name, res.StatusCode, status)
		}
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatalf("read %s response: %v", name, err)
		}
		return res.Header, string(body)
	}

	t.Run("log_sources", func(t *testing.T) {
		tree, err := ParseNginx(responses["dump"])
		if err != nil || tree.LogDirectivesIncomplete {
			t.Fatalf("could not read complete log declarations from nginx -T: %v", err)
		}
		main := dir + "/nginx.conf"
		want := []NginxLogDirective{
			{Directive: "error_log", Target: "stderr", File: main, Context: "main", Line: 6},
			{Directive: "access_log", Target: "off", File: main, Context: "http", Line: 9},
		}
		if !slices.Equal(tree.LogDirectives, want) {
			t.Errorf("log declarations = %+v, want %+v", tree.LogDirectives, want)
		}
	})
	t.Run("static", func(t *testing.T) {
		_, body := response(t, "static", http.StatusOK)
		if body != "managed static fixture" {
			t.Errorf("static body = %q", body)
		}
		response(t, "missing", http.StatusNotFound)
	})
	t.Run("exact_redirect", func(t *testing.T) {
		headers, _ := response(t, "redirect", http.StatusMovedPermanently)
		if got := headers.Get("Location"); got != redirect {
			t.Errorf("Location = %q, want %q", got, redirect)
		}
	})
	t.Run("proxy", func(t *testing.T) {
		_, body := response(t, "proxy", http.StatusOK)
		var got map[string]string
		if err := json.Unmarshal([]byte(body), &got); err != nil {
			t.Fatalf("decode upstream echo: %v", err)
		}
		want := map[string]string{
			"path": "/api/items?q=one%2Ftwo&n=2", "Host": domain,
			"X-Real-IP": "127.0.0.1", "X-Forwarded-For": "192.0.2.20, 127.0.0.1",
			"X-Forwarded-Proto": "http", "X-Fixture": "managed header",
		}
		if !maps.Equal(got, want) {
			t.Errorf("upstream echo = %v, want %v", got, want)
		}
	})
	t.Run("client_tls", func(t *testing.T) {
		_, body := response(t, "tls", http.StatusOK)
		if body != "managed static fixture" {
			t.Errorf("HTTPS body = %q", body)
		}
	})
	t.Run("websocket", func(t *testing.T) {
		headers, _ := response(t, "websocket", http.StatusSwitchingProtocols)
		if !strings.EqualFold(headers.Get("Upgrade"), "websocket") ||
			!strings.EqualFold(headers.Get("Connection"), "upgrade") ||
			headers.Get("Sec-WebSocket-Accept") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
			t.Errorf("invalid WebSocket upgrade: %v", headers)
		}
	})
}

// Keep the backend and foreground Nginx in one supervisor: cleanup only
// signals its own child, never a PID loaded from a file or a system service.
const nginxManagedLiveTraffic = `import base64
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import socket
import subprocess
import sys
import threading
import time

root, domain, http_port, tls_port, backend_port = sys.argv[1:]
prefix = Path(root)
os.umask(0o077)
(prefix / 'site.conf').write_bytes(sys.stdin.buffer.read())
(prefix / 'nginx.conf').write_text('''
daemon off;
master_process off;
pid nginx.pid;
lock_file nginx.lock;
error_log stderr;
events {}
http {
    access_log off;
    client_body_temp_path client-body;
    proxy_temp_path proxy;
    fastcgi_temp_path fastcgi;
    uwsgi_temp_path uwsgi;
    scgi_temp_path scgi;
    include site.conf;
}
''', encoding='ascii')
assets = prefix / 'www' / 'assets'
assets.mkdir(parents=True)
(assets / 'fixture.txt').write_text('managed static fixture', encoding='ascii')
(prefix / 'openssl.cnf').write_text(f'''[req]
prompt = no
distinguished_name = dn
x509_extensions = ext
[dn]
CN = {domain}
[ext]
subjectAltName = DNS:{domain}
''', encoding='ascii')
cert = subprocess.run(['openssl', 'req', '-config', 'openssl.cnf', '-x509', '-newkey', 'rsa:2048',
                       '-nodes', '-days', '1', '-keyout', 'tls.key', '-out', 'tls.crt'],
                      cwd=prefix, capture_output=True, timeout=10)
if cert.returncode:
    raise RuntimeError('could not generate the synthetic TLS certificate: ' + cert.stderr.decode(errors='replace'))

class Backend(BaseHTTPRequestHandler):
    protocol_version = 'HTTP/1.1'

    def log_message(self, *args):
        pass

    def do_GET(self):
        if self.path == '/ws':
            key = self.headers.get('Sec-WebSocket-Key', '')
            tokens = self.headers.get('Connection', '').lower().split(',')
            if (self.request_version != 'HTTP/1.1' or self.headers.get('Upgrade', '').lower() != 'websocket'
                    or 'upgrade' not in [token.strip() for token in tokens]
                    or self.headers.get('Sec-WebSocket-Version') != '13' or not key):
                print('fixture: invalid upstream WebSocket request', file=sys.stderr, flush=True)
                self.send_error(400, 'missing WebSocket upgrade')
                return
            digest = hashlib.sha1((key + '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').encode('ascii')).digest()
            self.send_response(101)
            self.send_header('Upgrade', 'websocket')
            self.send_header('Connection', 'Upgrade')
            self.send_header('Sec-WebSocket-Accept', base64.b64encode(digest).decode('ascii'))
            self.end_headers()
            # Keep the upgraded connection open until the client proves it can send data.
            self.connection.settimeout(3)
            if self.rfile.read(6)[:2] == b'\x89\x80':  # masked ping, no payload
                self.wfile.write(b'\x8a\x00')          # unmasked pong, no payload
                self.rfile.read(1)                    # wait for the client to close
            self.close_connection = True
            return
        echo = {'path': self.path}
        for name in ('Host', 'X-Real-IP', 'X-Forwarded-For', 'X-Forwarded-Proto', 'X-Fixture'):
            echo[name] = self.headers.get(name, '')
        data = json.dumps(echo).encode('ascii')
        self.send_response(200)
        self.send_header('Content-Length', str(len(data)))
        self.send_header('Connection', 'close')
        self.end_headers()
        self.wfile.write(data)

nginx = ['/usr/sbin/nginx', '-p', root + '/', '-c', str(prefix / 'nginx.conf'), '-e', 'stderr']
dump = subprocess.run(nginx + ['-T'], stdout=subprocess.PIPE, check=True, timeout=10).stdout.decode('ascii')

def ready(process):
    deadline = time.monotonic() + 5
    pidfile = prefix / 'nginx.pid'
    while time.monotonic() < deadline:
        if process.poll() is not None:
            raise RuntimeError('isolated nginx exited during startup')
        if pidfile.exists() and pidfile.read_text().strip() == str(process.pid):
            try:
                for port in (http_port, tls_port):
                    with socket.create_connection(('127.0.0.1', int(port)), timeout=0.2):
                        pass
            except OSError:
                pass
            else:
                return
        time.sleep(0.05)
    raise RuntimeError('isolated nginx listeners did not become ready')

def request(path, *headers, tls=False):
    scheme, port = ('https', tls_port) if tls else ('http', http_port)
    command = ['curl', '-q', '--noproxy', '*', '--http1.1', '--include', '--silent', '--show-error',
               '--connect-timeout', '1', '--max-time', '4', '--resolve', f'{domain}:{port}:127.0.0.1']
    if tls:
        command += ['--cacert', str(prefix / 'tls.crt')]
    for header in headers:
        command += ['-H', header]
    result = subprocess.run(command + [f'{scheme}://{domain}:{port}{path}'],
                            stdout=subprocess.PIPE, check=True, timeout=5)
    return result.stdout.decode('ascii')

def websocket():
    with socket.create_connection(('127.0.0.1', int(http_port)), timeout=2) as conn, conn.makefile('rb') as wire:
        payload = (f'GET /ws HTTP/1.1\r\nHost: {domain}\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n'
                   'Sec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n')
        conn.sendall(payload.encode('ascii'))
        headers = bytearray()
        for _ in range(32):
            line = wire.readline(4096)
            if not line:
                raise RuntimeError('nginx closed before completing the WebSocket upgrade')
            headers.extend(line)
            if line == b'\r\n':
                break
        else:
            raise RuntimeError('incomplete WebSocket response headers')
        if not headers.startswith(b'HTTP/1.1 101 '):
            raise RuntimeError('nginx did not accept the WebSocket upgrade')
        conn.sendall(b'\x89\x80' + os.urandom(4))
        if wire.read(2) != b'\x8a\x00':
            raise RuntimeError('WebSocket pong did not traverse nginx')
        return headers.decode('ascii')

with ThreadingHTTPServer(('127.0.0.1', int(backend_port)), Backend) as server:
    threading.Thread(target=server.serve_forever, daemon=True).start()
    try:
        process = subprocess.Popen(nginx, stdin=subprocess.DEVNULL, stdout=sys.stderr)
        try:
            ready(process)
            print(json.dumps({
                'dump': dump,
                'static': request('/assets/fixture.txt'),
                'missing': request('/assets/missing.txt'),
                'redirect': request('/assets/'),
                'proxy': request('/api/items?q=one%2Ftwo&n=2', 'X-Forwarded-For: 192.0.2.20', 'X-Fixture: client header'),
                'tls': request('/assets/fixture.txt', tls=True),
                'websocket': websocket(),
            }))
        finally:
            process.terminate()
            try:
                process.wait(timeout=3)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait(timeout=3)
    finally:
        server.shutdown()
`
