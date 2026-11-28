package app

import (
	"bufio"
	"encoding/binary"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/rdp"
	"finallyshell/locales"
)

// socksProxy is a SOCKS5 proxy in the test, asking for a user and
// password. It resolves the name desktop.internal, which only it knows,
// to 127.0.0.1, and notes the addresses it was asked for.
type socksProxy struct {
	port     int
	user, pw string
	mu       sync.Mutex
	asked    []string
}

func startSOCKSProxy(t *testing.T, user, pw string) *socksProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s := &socksProxy{port: ln.Addr().(*net.TCPAddr).Port, user: user, pw: pw}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

func (s *socksProxy) addresses() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.asked)
}

func (s *socksProxy) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(r, hdr); err != nil || hdr[0] != 5 {
		return
	}
	methods := make([]byte, hdr[1])
	io.ReadFull(r, methods)
	if !slices.Contains(methods, 2) {
		c.Write([]byte{5, 0xff})
		return
	}
	c.Write([]byte{5, 2})
	b := make([]byte, 2)
	io.ReadFull(r, b)
	user := make([]byte, b[1])
	io.ReadFull(r, user)
	n, _ := r.ReadByte()
	pw := make([]byte, n)
	io.ReadFull(r, pw)
	if string(user) != s.user || string(pw) != s.pw {
		c.Write([]byte{1, 1})
		return
	}
	c.Write([]byte{1, 0})
	req := make([]byte, 4)
	if _, err := io.ReadFull(r, req); err != nil || req[1] != 1 || req[3] != 3 {
		return
	}
	n, _ = r.ReadByte()
	name := make([]byte, n)
	io.ReadFull(r, name)
	pb := make([]byte, 2)
	io.ReadFull(r, pb)
	port := strconv.Itoa(int(binary.BigEndian.Uint16(pb)))
	s.mu.Lock()
	s.asked = append(s.asked, net.JoinHostPort(string(name), port))
	s.mu.Unlock()
	if string(name) != "desktop.internal" {
		c.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0}) // host unreachable
		return
	}
	out, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0}) // connection refused
		return
	}
	defer out.Close()
	c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	go io.Copy(out, r)
	io.Copy(c, out)
}

// startDesktop is a Remote Desktop server in the test: it says "rdp" to
// each connection. It returns its port.
func startDesktop(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			c.Write([]byte("rdp"))
			c.Close()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// proxiedDesktop is a Remote Desktop host reached through the SOCKS5
// proxy on proxyPort, as alice, at desktop.internal:port.
func proxiedDesktop(a *App, proxyPort, port int) *config.Host {
	h := &config.Host{ID: "desk", Name: "desk", Kind: config.KindRDP, Addr: "desktop.internal", Port: port, User: "Administrator",
		Auth: config.AuthPassword, RDP: &config.RDPConfig{},
		Proxy: &config.ProxyConfig{Kind: config.ProxySOCKS5, Addr: "127.0.0.1", Port: proxyPort, User: "alice"}}
	a.hosts.Add(h)
	return h
}

// Opening a Remote Desktop host with a proxy starts the client on a port
// of this computer that reaches the host through the proxy, which
// resolves its name; the forward stops once the client exits.
func TestRDPThroughProxy(t *testing.T) {
	a, p := testApp(t)
	proxy := startSOCKSProxy(t, "alice", "pa55")
	port := startDesktop(t)
	h := proxiedDesktop(a, proxy.port, port)
	a.passwords[h.ID] = "pw"
	a.proxySecrets()[proxySecretKey(h.ID)] = "pa55"
	finished := make(chan struct{})
	var launched, password, file string
	a.rdpStart = func(req rdp.Request) (func() error, error) {
		launched = net.JoinHostPort(req.Host.Addr, strconv.Itoa(req.Host.Port))
		password, file = req.Password, rdp.File(req.Host)
		return func() error { <-finished; return nil }, nil
	}
	a.openRDP(h)
	p.until(t, "the client started", func() bool { return launched != "" })
	if !strings.HasPrefix(launched, "127.0.0.1:") || password != "pw" || !strings.Contains(file, "full address:s:"+launched+"\r\n") {
		t.Fatalf("launched %q with %q: %q", launched, password, file)
	}
	for range 2 { // each connection of the client's
		conn, err := net.DialTimeout("tcp", launched, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		got, err := io.ReadAll(conn)
		conn.Close()
		if err != nil || string(got) != "rdp" {
			t.Fatalf("read %q, %v", got, err)
		}
	}
	// The check before starting, then the two connections.
	want := net.JoinHostPort("desktop.internal", strconv.Itoa(port))
	if got := proxy.addresses(); len(got) != 3 || got[0] != want || got[2] != want {
		t.Errorf("the proxy was asked for %q", got)
	}
	close(finished)
	p.until(t, "the forward stopped", func() bool {
		conn, err := net.DialTimeout("tcp", launched, 200*time.Millisecond)
		if err == nil {
			conn.Close()
		}
		return err != nil
	})
	if a.rdpErr != nil {
		t.Errorf("error %v", a.rdpErr.err)
	}
}

// A proxy refusing its password asks for it again, before the client
// starts; the one entered then opens the host.
func TestRDPThroughProxyAsksPassword(t *testing.T) {
	a, p := testApp(t)
	proxy := startSOCKSProxy(t, "alice", "pa55")
	h := proxiedDesktop(a, proxy.port, startDesktop(t))
	a.passwords[h.ID] = "pw"
	a.proxySecrets()[proxySecretKey(h.ID)] = "wrong"
	started := false
	a.rdpStart = func(req rdp.Request) (func() error, error) {
		started = true
		return func() error { return nil }, nil
	}
	a.openRDP(h)
	p.until(t, "the proxy's password asked for", func() bool { return a.pwOpen })
	if !a.pwNeed.proxy || started || a.rdpErr != nil {
		t.Fatalf("need %+v, started %v", a.pwNeed, started)
	}
	if _, known := a.proxySecrets()[proxySecretKey(h.ID)]; known {
		t.Error("the refused password kept")
	}
	a.pwText = "pa55"
	a.passwordEntered()
	p.until(t, "the client started", func() bool { return started })
}

// A proxy that cannot be reached says so, and starts no client.
func TestRDPThroughProxyFails(t *testing.T) {
	a, p := testApp(t)
	h := proxiedDesktop(a, closedTCPPort(t), 3389)
	h.Proxy.User = ""
	a.passwords[h.ID] = "pw"
	a.rdpStart = func(req rdp.Request) (func() error, error) {
		t.Error("the client started")
		return func() error { return nil }, nil
	}
	a.openRDP(h)
	p.until(t, "the error", func() bool { return a.rdpErr != nil })
	if prefix, _, _ := strings.Cut(locales.RdpProxyFailed("|"), "|"); !strings.HasPrefix(a.rdpErr.err.Error(), prefix) {
		t.Errorf("error %q", a.rdpErr.err)
	}
}

// The editor's Proxy page of a Remote Desktop host: no jump host, which
// is its SSH tunnel's; saved with its password, shown in the connection
// info, and refused with an SSH tunnel or a gateway.
func TestEditorRDPProxy(t *testing.T) {
	a, p := testApp(t)
	h := rdpHost(a)
	a.hosts.Add(&config.Host{ID: "s1", Name: "web-1", Addr: "45.56.78.90", User: "root", Auth: config.AuthPassword})
	if kinds, labels := proxyKinds(false); slices.Contains(kinds, config.ProxyJump) || slices.Contains(labels, locales.ProxyJumpHost()) {
		t.Errorf("a jump host offered: %q", labels)
	}
	a.editConnection(h)
	tt := editorWindow(t, a, p)
	mustClick(t, tt, locales.EditorPageProxy())
	if !tt.HasText(locales.RdpProxyHint()) {
		t.Fatalf("texts %q", tt.Texts())
	}
	choose(t, tt, locales.FieldProxyType(), "SOCKS5")
	typeInto(t, tt, locales.FieldHost(), "198.51.100.7")
	typeInto(t, tt, locales.FieldUser(), "alice")
	tt.Frame()
	typeInto(t, tt, locales.FieldPassword(), "pa55")

	// With an SSH tunnel, OK shows the Proxy page with what is wrong.
	a.editor.rdp.cfg.SSHHostID = "s1"
	mustClick(t, tt, locales.EditorPageRDPConnection())
	if err := tt.Click(locales.Ok()); err != nil {
		t.Fatal(err)
	}
	if a.editor.nav.Page != editorProxy || !tt.HasText(locales.RdpProxyNoSSH()) {
		t.Fatalf("page %q; texts %q", a.editor.nav.Page, tt.Texts())
	}
	a.editor.rdp.cfg.SSHHostID = ""
	a.editor.rdp.cfg.GatewayUsage, a.editor.rdp.cfg.GatewayHost = config.GatewayAlways, "gw.example.com"
	tt.Frame()
	if !tt.HasText(locales.RdpProxyNoGateway()) {
		t.Fatalf("texts %q", tt.Texts())
	}
	a.editor.rdp.cfg.GatewayUsage = config.GatewayOff
	if err := tt.Click(locales.Ok()); err != nil {
		t.Fatal(err)
	}
	if a.windowOpen(WindowEditor) {
		t.Fatalf("the editor stayed open; texts %q", tt.Texts())
	}
	if px := h.Proxy; px == nil || px.Kind != config.ProxySOCKS5 || px.Addr != "198.51.100.7" || px.Port != 1080 || px.User != "alice" {
		t.Fatalf("proxy %+v", px)
	}
	if a.proxySecrets()[proxySecretKey(h.ID)] != "pa55" || !usesRDPProxy(h) {
		t.Error("the proxy's password")
	}
	if needs := rdpSecrets(h); len(needs) != 2 || !needs[1].proxy {
		t.Errorf("needs %+v", needs)
	}
	text := connInfoText(a.connInfoFields(h, false))
	for _, want := range []string{"Proxy type: SOCKS5\n", "Proxy address: 198.51.100.7:1080\n", "Proxy user: alice\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}

	// Edited again, it shows the proxy; with none it has none.
	a.editConnection(h)
	tt = editorWindow(t, a, p)
	mustClick(t, tt, locales.EditorPageProxy())
	if a.editor.proxy.kind != config.ProxySOCKS5 || fieldValue(t, tt, locales.FieldHost()) != "198.51.100.7" {
		t.Fatalf("proxy %+v", a.editor.proxy)
	}
	choose(t, tt, locales.FieldProxyType(), locales.ProxyNone())
	if err := tt.Click(locales.Ok()); err != nil {
		t.Fatal(err)
	}
	if h.Proxy != nil || usesRDPProxy(h) {
		t.Errorf("proxy %+v", h.Proxy)
	}
}

// An SSH host's jump host is not a Remote Desktop host's proxy: switched
// to Remote Desktop, the Proxy page shows none, and none is saved.
func TestEditorRDPProxyNoJump(t *testing.T) {
	a, p := testApp(t)
	h := proxyEditorHosts(a)
	h.Proxy = &config.ProxyConfig{Kind: config.ProxyJump, JumpHost: "bastion"}
	a.editConnection(h)
	tt := editorWindow(t, a, p)
	choose(t, tt, locales.FieldHostKind(), locales.KindRDP())
	mustClick(t, tt, locales.EditorPageProxy())
	if !tt.HasText(locales.ProxyNoneHint()) || tt.HasText(locales.FieldJumpHost()) || tt.HasText(locales.ProxyJumpHint()) {
		t.Fatalf("texts %q", tt.Texts())
	}
	if err := tt.Click(locales.Ok()); err != nil {
		t.Fatal(err)
	}
	if a.windowOpen(WindowEditor) || !h.IsRDP() || h.Proxy != nil {
		t.Errorf("open %v, host %+v", a.windowOpen(WindowEditor), h)
	}
}
