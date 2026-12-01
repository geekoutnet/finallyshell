package app

import (
	"context"
	"errors"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/internal/sshtest"
	"finallyshell/internal/sshx"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func nodeProxyFixtures(a *App) {
	a.mihomo.store.Sources = []*config.MihomoSource{
		{ID: "office", Name: "Office"}, {ID: "travel", Name: "Travel"},
	}
	a.mihomo.store.Nodes = []*config.MihomoNode{
		{ID: "n-office", Source: "office", Name: "Tokyo"},
		{ID: "n-travel", Source: "travel", Name: "Tokyo"},
		{ID: "n-osaka", Source: "travel", Name: "Osaka"},
		{ID: "n-gone", Source: "travel", Name: "Retired", Gone: true},
	}
}

func nodeProxyHost(a *App, nodeID string) *config.Host {
	h := &config.Host{ID: "ssh-node", Name: "Build server", Addr: "ssh.example.test", Port: 22, User: "deploy",
		Auth: config.AuthPassword, NoMonitor: true, Proxy: &config.ProxyConfig{Kind: config.ProxyMihomo, NodeID: nodeID}}
	a.hosts.Add(h)
	return h
}

func TestMihomoEditorSelectAndSave(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			a, p := testApp(t)
			p.SetLocale(lang)
			nodeProxyFixtures(a)
			h := proxyEditorHosts(a)
			h.Proxy = &config.ProxyConfig{Kind: config.ProxySOCKS5, Addr: "proxy.example.test", Port: 1080, User: "proxy-user"}
			a.editConnection(h)
			tt := editorWindow(t, a, p)
			if err := tt.Click(locales.EditorPageProxy()); err != nil {
				t.Fatal(err)
			}
			kind, source, node := "Mihomo node", "Source", "Node"
			if lang == "zh-Hans" {
				kind, source, node = "Mihomo 内核", "来源", "节点"
			}
			choose(t, tt, locales.FieldProxyType(), kind)
			choose(t, tt, source, "Travel")
			combo, ok := tt.AccessByRole(ui.RoleComboBox, node)
			if !ok {
				t.Fatal("the editor did not expose the node chooser")
			}
			b := combo.Bounds
			tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
			tt.Frame()
			if !tt.HasText("Osaka · Travel") || !tt.HasText("Tokyo · Travel") || tt.HasText("Tokyo · Office") || tt.HasText("Retired · Travel") {
				t.Fatalf("the chooser did not filter by source and availability: %q", tt.Texts())
			}
			tt.Type("tok")
			if !tt.HasText("Tokyo · Travel") || tt.HasText("Osaka · Travel") {
				t.Fatal("the chooser did not filter by name")
			}
			tt.Key(0, ui.KeyEnter)
			if a.editor == nil || !a.windowOpen(WindowEditor) {
				t.Fatal("choosing a node with Enter closed the editor")
			}
			if _, ok := tt.AccessByRole(ui.RoleTextField, locales.FieldPassword()); ok {
				t.Fatal("the node proxy asks for a proxy credential")
			}
			saveShot(t, tt, "mihomo-editor-"+lang+".png")
			if err := tt.Click(locales.Ok()); err != nil {
				t.Fatal(err)
			}
			want := &config.ProxyConfig{Kind: config.ProxyMihomo, NodeID: "n-travel"}
			if !reflect.DeepEqual(h.Proxy, want) || a.windowOpen(WindowEditor) {
				t.Fatal("the host did not save the chosen node ID as its only proxy setting")
			}
			a.editConnection(h)
			tt = editorWindow(t, a, p)
			if err := tt.Click(locales.EditorPageProxy()); err != nil {
				t.Fatal(err)
			}
			sel, ok := tt.AccessByRole(ui.RolePopUpButton, source)
			if !ok || sel.Value != "Travel" {
				t.Fatalf("reopening did not restore the node source: got %q, want Travel", sel.Value)
			}
			combo, ok = tt.AccessByRole(ui.RoleComboBox, node)
			if !ok || !strings.Contains(combo.Value, "Tokyo · Travel") {
				t.Fatalf("reopening did not restore the chosen node: got %q", combo.Value)
			}
			saveShot(t, tt, "mihomo-editor-reopen-"+lang+".png")
			b = combo.Bounds
			tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
			tt.Frame()
			if !tt.HasText("Osaka · Travel") || tt.HasText("Tokyo · Office") {
				t.Fatalf("the reopened chooser did not filter by the restored source: %q", tt.Texts())
			}
			tt.Key(0, ui.KeyEscape)
			choose(t, tt, locales.FieldProxyType(), "HTTP")
			typeInto(t, tt, locales.FieldHost(), "http.example.test")
			tt.Click(locales.Ok())
			if h.Proxy == nil || h.Proxy.Kind != config.ProxyHTTP || h.Proxy.NodeID != "" {
				t.Fatal("switching away kept the old node ID")
			}
		})
	}
}

func TestMihomoEditorRejectsUnavailableNode(t *testing.T) {
	for _, nodeID := range []string{"n-gone", "n-missing", ""} {
		t.Run(nodeID, func(t *testing.T) {
			a, p := testApp(t)
			nodeProxyFixtures(a)
			h := nodeProxyHost(a, nodeID)
			a.editConnection(h)
			tt := editorWindow(t, a, p)
			if err := tt.Click(locales.Ok()); err != nil {
				t.Fatal(err)
			}
			if !a.windowOpen(WindowEditor) || a.editor.nav.Page != editorProxy || !tt.HasText("Node no longer available") {
				t.Fatal("the editor did not require replacing the unavailable node")
			}
			if nodeID == "n-gone" {
				saveShot(t, tt, "mihomo-editor-unavailable-en.png")
				p.SetLocale("zh-Hans")
				tt.Frame()
				saveShot(t, tt, "mihomo-editor-unavailable-zh-Hans.png")
			}
		})
	}
}

func TestMihomoEditorShowsEmptyLibrary(t *testing.T) {
	a, p := testApp(t)
	a.editConnection(proxyEditorHosts(a))
	tt := editorWindow(t, a, p)
	tt.Click(locales.EditorPageProxy())
	choose(t, tt, locales.FieldProxyType(), "Mihomo node")
	if !tt.HasText("No available nodes. Import a node to use it here.") || !tt.HasText("Manage nodes…") || tt.HasText("Test SSH reachability") {
		t.Fatal("the empty library did not offer its management entry")
	}
}

func TestMihomoProxyOnlyOfferedForSSH(t *testing.T) {
	ssh, _ := proxyKinds(true)
	rdp, _ := proxyKinds(false)
	if !slices.Contains(ssh, config.ProxyMihomo) || slices.Contains(rdp, config.ProxyMihomo) {
		t.Fatal("Mihomo must be an SSH proxy kind only")
	}
}

func TestMihomoConnectThroughNode(t *testing.T) {
	server := sshtest.Start(t)
	a, p := testApp(t)
	t.Cleanup(a.CloseAll)
	nodeProxyFixtures(a)
	h := nodeProxyHost(a, "n-office")
	a.passwords[h.ID] = sshtest.Password
	var nodeCalls atomic.Int32
	a.mihomo.dial = func(ctx context.Context, nodeID, addr string, timeout time.Duration) (net.Conn, error) {
		nodeCalls.Add(1)
		if nodeID != "n-office" || addr != "ssh.example.test:22" {
			t.Error("the node dialer received the wrong node or destination")
		}
		return (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", server.Addr())
	}
	a.openSession(h)
	s := a.current()
	if s == nil || a.pwOpen {
		t.Fatal("the app did not start an SSH session with its known login")
	}
	answerHostKeys(t, p, s)
	if s.status != statusConnected || server.Logins() != 1 || nodeCalls.Load() != 1 || a.pwOpen {
		t.Fatal("the session did not connect through its node")
	}
	if s.client.RemoteAddr().String() != "ssh.example.test:22" || s.ip != h.Addr {
		t.Fatal("SSH reported the loopback dialer address instead of the node's destination")
	}
	a.reconnect(s)
	if asked := answerHostKeys(t, p, s); s.status != statusConnected || len(asked) != 0 || nodeCalls.Load() != 2 {
		t.Fatal("reconnect did not reuse the destination's trusted host key through its node")
	}
}

func TestMihomoConnectRejectsUnavailableRouteBeforePromptOrDial(t *testing.T) {
	for _, where := range []string{"host", "jump"} {
		for _, nodeID := range []string{"n-missing", "n-gone"} {
			t.Run(where+"/"+nodeID, func(t *testing.T) {
				a, _ := testApp(t)
				nodeProxyFixtures(a)
				h := nodeProxyHost(a, nodeID)
				if where == "jump" {
					h = &config.Host{ID: "target", Addr: "target.example.test", User: "deploy", Proxy: jumpTo(h.ID)}
					a.hosts.Add(h)
				}
				var called atomic.Bool
				a.mihomo.dial = func(context.Context, string, string, time.Duration) (net.Conn, error) {
					called.Store(true)
					return nil, mihomo.ErrNotImplemented
				}
				a.openSession(h)
				s := a.current()
				if s == nil || s.status != statusFailed || a.pwOpen || called.Load() {
					t.Fatal("an unavailable node must fail before credentials or dialing")
				}
				want := "The Mihomo node of this host is not on this computer"
				if nodeID == "n-gone" {
					want = "removed by its subscription"
				}
				if !strings.Contains(describeError(s.err), want) {
					t.Fatal("the connection error did not explain why the node is unavailable")
				}
			})
		}
	}
}

func TestMihomoConnectOffersKernelDownload(t *testing.T) {
	a, p := testApp(t)
	nodeProxyFixtures(a)
	h := nodeProxyHost(a, "n-office")
	a.passwords[h.ID] = sshtest.Password
	a.mihomo.dial = func(context.Context, string, string, time.Duration) (net.Conn, error) {
		return nil, mihomo.ErrNotInstalled
	}
	a.openSession(h)
	s := a.current()
	p.until(t, "the missing kernel error", func() bool { return s.status == statusFailed })
	tt := ui.NewTester(func(c *ui.Context) { a.statusBanner(c, s) }, 880, 100)
	if !tt.HasText("Mihomo node Tokyo · Office: The Mihomo kernel is not installed.") || !tt.HasText("Open Mihomo to download…") || a.pwOpen {
		t.Fatal("the failure did not name the node and offer the download")
	}
	p.tt = ui.NewTester(a.View, 1080, 720)
	saveShot(t, p.tt, "mihomo-connect-kernel-en.png")
	p.SetLocale("zh-Hans")
	p.tt.Frame()
	if !p.tt.HasText("Mihomo 节点 Tokyo · Office：尚未安装 Mihomo 内核。") || !p.tt.HasText("打开 Mihomo 下载…") {
		t.Fatal("the connection banner did not translate the failure and action")
	}
	saveShot(t, p.tt, "mihomo-connect-kernel-zh-Hans.png")
}

func TestMihomoBulkDoesNotReuseConnectionOpenedBeforeNodeBinding(t *testing.T) {
	server := sshtest.Start(t)
	a, p := testApp(t)
	nodeProxyFixtures(a)
	h := nodeProxyHost(a, "n-office")
	h.Addr, h.Port, h.User = server.Host, server.Port, "tester"
	h.NoMonitor = false
	proxy := h.Proxy
	h.Proxy = nil
	s := newSession(h)
	s.status, s.client = statusConnected, server.Dial(t)
	a.sessions = append(a.sessions, s)
	h.Proxy = proxy
	a.passwords[h.ID] = sshtest.Password
	a.mihomo.dial = func(ctx context.Context, nodeID, addr string, timeout time.Duration) (net.Conn, error) {
		if nodeID != "n-office" || addr != server.Addr() {
			return nil, errors.New("wrong bulk node or destination")
		}
		return (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", server.Addr())
	}
	result := make(chan error, 1)
	go func() {
		plan, err := a.bulkConnectPlan(t.Context(), bulkTarget{id: h.ID, address: h.Addr, user: h.User, port: h.Port})
		if err != nil {
			result <- err
			return
		}
		if plan.client != nil || plan.opts.DialNode == nil {
			result <- errors.New("bulk execution would bypass the node binding")
			return
		}
		conn, err := plan.opts.DialNode(t.Context(), plan.host.Proxy.NodeID, server.Addr(), time.Second)
		if conn != nil {
			conn.Close()
		}
		result <- err
	}()
	p.until(t, "the bulk connection plan", func() bool { return len(result) != 0 })
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	s.proxyNodeID = "n-office"
	go func() {
		plan, err := a.bulkConnectPlan(t.Context(), bulkTarget{id: h.ID, address: h.Addr, user: h.User, port: h.Port})
		if err == nil && plan.client != s.client {
			err = errors.New("bulk execution did not reuse a connection through the same node")
		}
		result <- err
	}()
	p.until(t, "the matching bulk connection plan", func() bool { return len(result) != 0 })
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestMihomoKernelFailureDoesNotKeepRawDetails(t *testing.T) {
	a, p := testApp(t)
	nodeProxyFixtures(a)
	h := nodeProxyHost(a, "n-office")
	a.passwords[h.ID] = sshtest.Password
	const detail = "private-runtime-detail"
	a.mihomo.dial = func(context.Context, string, string, time.Duration) (net.Conn, error) {
		return nil, &sshx.HopError{Proxy: detail, Err: &mihomo.ExitError{Log: detail}}
	}
	a.openSession(h)
	s := a.current()
	p.until(t, "the kernel exit error", func() bool { return s.status == statusFailed })
	var exit *mihomo.ExitError
	if errors.As(s.err, &exit) || strings.Contains(s.err.Error()+describeError(s.err), detail) ||
		!errors.Is(s.err, mihomo.ErrExited) || !strings.Contains(describeError(s.err), "Tokyo · Office") {
		t.Fatal("the error lost the node label or retained private runtime details")
	}
}

func TestMihomoConnInfoShowsNodeLabel(t *testing.T) {
	a, _ := testApp(t)
	nodeProxyFixtures(a)
	h := nodeProxyHost(a, "n-office")
	for _, want := range []string{"Mihomo · Tokyo · Office", "Mihomo · Node no longer available"} {
		if !slices.ContainsFunc(a.connInfoFields(h, false), func(f connField) bool {
			return f.label == locales.ConnInfoProxyType() && f.value == want
		}) {
			t.Fatal("connection info did not show the current Mihomo node status")
		}
		a.mihomo.store.Node("n-office").Gone = true
	}
}

func TestMihomoEditorTestsSSHBanner(t *testing.T) {
	server := sshtest.Start(t)
	a, p := testApp(t)
	nodeProxyFixtures(a)
	h := nodeProxyHost(a, "n-office")
	h.Port = server.Port
	a.mihomo.dial = func(ctx context.Context, nodeID, addr string, timeout time.Duration) (net.Conn, error) {
		if nodeID != "n-office" || addr != net.JoinHostPort(h.Addr, strconv.Itoa(server.Port)) || timeout != 15*time.Second {
			t.Error("the probe did not use the edited SSH destination, node and timeout")
		}
		return (&net.Dialer{Timeout: timeout}).DialContext(ctx, "tcp", server.Addr())
	}
	a.editConnection(h)
	tt := editorWindow(t, a, p)
	tt.Click(locales.EditorPageProxy())
	if err := tt.Click("Test SSH reachability"); err != nil {
		t.Fatal(err)
	}
	p.until(t, "the SSH banner", func() bool {
		tt.Frame()
		return slices.ContainsFunc(tt.Texts(), func(text string) bool {
			return strings.Contains(text, "SSH port reachable") && strings.Contains(text, "Go")
		})
	})
	if server.Logins() != 0 {
		t.Fatal("the probe tried to authenticate")
	}
}

func TestMihomoEditorSeparatesReachabilityFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"startup", mihomo.ErrStartTimeout, "Kernel startup failed. The Mihomo kernel did not start in time."},
		{"listener", mihomo.ErrNoPort, "Node proxy failed. Mihomo could not open a local port for this node."},
		{"target", &sshx.HopError{Proxy: "loopback", Err: &net.OpError{Op: "socks connect", Err: errors.New("unknown error connection refused")}},
			"SSH port test failed. Cannot connect to ssh.example.test:22: The target port refused the connection."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, p := testApp(t)
			nodeProxyFixtures(a)
			h := nodeProxyHost(a, "n-office")
			a.mihomo.dial = func(context.Context, string, string, time.Duration) (net.Conn, error) { return nil, tc.err }
			a.editConnection(h)
			tt := editorWindow(t, a, p)
			tt.Click(locales.EditorPageProxy())
			if err := tt.Click("Test SSH reachability"); err != nil {
				t.Fatal(err)
			}
			p.until(t, "the probe failure", func() bool {
				tt.Frame()
				return a.editor.proxy.nodeProbe.cancel == nil
			})
			if !tt.HasText(tc.want) {
				t.Fatal("the editor did not show the failure stage and reason")
			}
		})
	}
}

func TestMihomoEditorCancelsProbeWhenLeavingPage(t *testing.T) {
	a, p := testApp(t)
	nodeProxyFixtures(a)
	h := nodeProxyHost(a, "n-office")
	started, closed := make(chan struct{}), make(chan struct{})
	a.mihomo.dial = func(ctx context.Context, _ string, _ string, _ time.Duration) (net.Conn, error) {
		conn, peer := net.Pipe()
		go func() {
			defer peer.Close()
			defer close(closed)
			close(started)
			var unused [1]byte
			peer.Read(unused[:])
		}()
		return conn, nil
	}
	a.editConnection(h)
	tt := editorWindow(t, a, p)
	tt.Click(locales.EditorPageProxy())
	if err := tt.Click("Test SSH reachability"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("the probe did not start")
	}
	if err := tt.Click(locales.EditorPageSSH()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("leaving the Proxy page did not close the probe connection")
	}
	tt.Click(locales.EditorPageProxy())
	if tt.HasText("Testing the SSH port…") || a.editor.proxy.nodeProbe != nil {
		t.Fatal("the cancelled probe remained visible after returning to the page")
	}
}

func TestMihomoProxyOnlyAppliesToSSHConnections(t *testing.T) {
	a, _ := testApp(t)
	nodeProxyFixtures(a)
	var called atomic.Bool
	a.telnetDial = func(context.Context, string, string) (net.Conn, error) {
		called.Store(true)
		return nil, errors.New("unexpected Telnet dial")
	}
	for _, kind := range []config.HostKind{config.KindTelnet, config.KindSerial, config.KindRDP} {
		h := nodeProxyHost(a, "n-office")
		h.Kind = kind
		a.openSession(h)
		if kind == config.KindRDP {
			if a.rdpErr == nil || !errors.Is(a.rdpErr.err, errNodeProxySSHOnly) {
				t.Fatal("RDP did not reject the unsupported saved proxy")
			}
			continue
		}
		s := a.current()
		if s == nil || s.status != statusFailed || !errors.Is(s.err, errNodeProxySSHOnly) {
			t.Fatal("the device connection did not reject the unsupported saved proxy")
		}
	}
	if called.Load() {
		t.Fatal("the device connection bypassed its saved proxy")
	}
}

// TestMihomoEditorShowsDelays labels each node choice with its last delay
// test, and tests the listed nodes from the editor.
func TestMihomoEditorShowsDelays(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			fakeMihomoValidation(t)
			replaceMihomoTestFunc(t, &mihomoRuntimeDelay, func(_ *mihomo.Runtime, _ context.Context, id string) (time.Duration, error) {
				if id == "n-osaka" {
					return 0, context.DeadlineExceeded
				}
				return 62 * time.Millisecond, nil
			})
			a, p := testApp(t)
			t.Cleanup(a.closeMihomo)
			p.SetLocale(lang)
			nodeProxyFixtures(a)
			h := nodeProxyHost(a, "n-travel")
			a.editConnection(h)
			tt := editorWindow(t, a, p)
			p.tt = tt
			if err := tt.Click(locales.EditorPageProxy()); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if !tt.HasText(locales.MihomoNotTested()) {
				t.Fatalf("an untested node does not say so: %q", tt.Texts())
			}
			if err := tt.Click(locales.MihomoTestDelay()); err != nil {
				t.Fatal(err)
			}
			p.until(t, "delay tests", func() bool {
				d := a.mihomo.mgr.delays
				return d["n-osaka"] != nil && !d["n-osaka"].running && d["n-travel"] != nil && !d["n-travel"].running
			})
			node := "Node"
			if lang == "zh-Hans" {
				node = "节点"
			}
			combo, ok := tt.AccessByRole(ui.RoleComboBox, node)
			if !ok {
				t.Fatal("no node chooser")
			}
			b := combo.Bounds
			tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
			tt.Frame()
			if !tt.HasText("Tokyo · Travel · 62 ms") || !tt.HasText("Osaka · Travel · "+locales.MihomoDelayTimeout()) {
				t.Fatalf("the choices do not show their delays: %q", tt.Texts())
			}
			saveShot(t, tt, "mihomo-editor-delays-"+lang+".png")
		})
	}
}
