package app

import (
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/rdpnative"
	"finallyshell/locales"
)

// useRDPGOOS has the default client be that of goos for the test.
func useRDPGOOS(t *testing.T, goos string) {
	old := rdpGOOS
	rdpGOOS = goos
	t.Cleanup(func() { rdpGOOS = old })
}

// The default client is the built-in one on macOS and the system's
// elsewhere; a host's choice wins. Without the library the built-in client
// says so rather than opening a window.
func TestBuiltinRDPChoosesClient(t *testing.T) {
	a, p := testApp(t)
	fake := fakeRDPClient(a)
	old := rdpAvailable
	rdpAvailable = func() error { return rdpnative.ErrNoLibrary }
	t.Cleanup(func() { rdpAvailable = old })
	h := &config.Host{ID: config.NewHostID(), Kind: config.KindRDP, Name: "win", Addr: "192.0.2.10", User: "alice"}
	a.hosts.Add(h)
	a.passwords[h.ID] = "pw"

	useRDPGOOS(t, "linux")
	a.openRDP(h)
	if n := len(fake.requests()); n != 1 {
		t.Fatalf("linux: the system client opened %d times", n)
	}

	useRDPGOOS(t, "darwin")
	a.openRDP(h)
	if n := len(fake.requests()); n != 1 || a.rdpErr == nil || !strings.Contains(describeRDPError(a.rdpErr.err), locales.RdpBuiltinNoLibrary()) {
		t.Fatalf("macOS without the library: %d opened, error %v", n, a.rdpErr)
	}
	if len(p.windows) != 0 {
		t.Errorf("windows %v", p.windows)
	}
	a.rdpErr = nil

	h.RDP = &config.RDPConfig{Client: config.RDPClientSystem}
	a.openRDP(h)
	if n := len(fake.requests()); n != 2 {
		t.Errorf("macOS, system client chosen: opened %d times", n)
	}
}

// The editor offers the client, and greys out what the built-in one lacks.
func TestEditorRDPClient(t *testing.T) {
	useRDPGOOS(t, "darwin")
	a, p := testApp(t)
	a.newConnection()
	tt := editorWindow(t, a, p)
	choose(t, tt, locales.FieldHostKind(), locales.KindRDP())
	if !tt.HasText(locales.RdpClient()) || !tt.HasText(locales.RdpClientBuiltinHint()) {
		t.Fatalf("no client field or hint; texts %q", tt.Texts())
	}
	saveShot(t, tt, "rdp-editor-client.png")
	if err := tt.Click(locales.EditorPageRDPResources()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(locales.RdpSystemOnly()) {
		t.Errorf("Local resources: nothing marked as the system client's; texts %q", tt.Texts())
	}
	saveShot(t, tt, "rdp-editor-resources.png")
	if err := tt.Click(locales.EditorPageRDP()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	choose(t, tt, locales.RdpClient(), locales.RdpClientSystem(rdpClientName()))
	if err := tt.Click(locales.EditorPageRDPResources()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.editor.rdp.cfg.Client != config.RDPClientSystem || tt.HasText(locales.RdpSystemOnly()) {
		t.Errorf("client %q, system only shown %v", a.editor.rdp.cfg.Client, tt.HasText(locales.RdpSystemOnly()))
	}
}

// TestBuiltinRDPLive opens the server $FINALLYSHELL_TEST_RDP names
// ("host:port user", password in $FINALLYSHELL_TEST_RDP_PASSWORD) in the
// built-in client's window, with the library $FINALLYSHELL_RDP_LIB: it
// trusts the certificate as a user would, logs in and shows the desktop,
// which SHOT_DIR keeps (rdp-window.png). It sends no input.
func TestBuiltinRDPLive(t *testing.T) {
	spec, lib := os.Getenv("FINALLYSHELL_TEST_RDP"), os.Getenv("FINALLYSHELL_RDP_LIB")
	if spec == "" || lib == "" {
		t.Skip("FINALLYSHELL_TEST_RDP and FINALLYSHELL_RDP_LIB name no server and library")
	}
	f := strings.Fields(spec)
	if len(f) != 2 {
		t.Fatalf("FINALLYSHELL_TEST_RDP %q: want host:port user", spec)
	}
	host, port, _ := strings.Cut(f[0], ":")
	n, _ := strconv.Atoi(port)
	useRDPGOOS(t, "darwin")
	a, p := testApp(t)
	h := &config.Host{ID: config.NewHostID(), Kind: config.KindRDP, Name: "rdp-test", Addr: host, Port: n, User: f[1],
		RDP: &config.RDPConfig{Windowed: true, Width: 1024, Height: 700}}
	a.hosts.Add(h)
	a.passwords[h.ID] = os.Getenv("FINALLYSHELL_TEST_RDP_PASSWORD")

	a.openRDP(h)
	kind := rdpWindowKind(h.ID)
	if a.rdpErr != nil {
		t.Fatal(describeRDPError(a.rdpErr.err))
	}
	tt := p.show(t, kind)
	w := a.rdpWins[h.ID]
	step := func(what string, cond func() bool) {
		t.Helper()
		p.until(t, what, func() bool {
			tt.Frame()
			if w.phase == rdpEnded {
				t.Fatalf("waiting for %s: %s", what, w.err)
			}
			return cond()
		})
	}
	step("the certificate question", func() bool { return tt.HasText(locales.RdpBuiltinTrustConnect()) })
	saveShot(t, tt, "rdp-window-cert.png")
	if err := tt.Click(locales.RdpBuiltinTrustConnect()); err != nil {
		t.Fatal(err)
	}
	step("the desktop", func() bool { return w.phase == rdpActive && w.shown != nil })
	if r := config.RDPOf(a.hosts.Host(h.ID)); r.CertSHA256 == "" || r.CertAddr != hostPort(host, n) {
		t.Errorf("the certificate was not kept: %q for %q", r.CertSHA256, r.CertAddr)
	}
	// A few more frames of the desktop.
	end := time.Now().Add(2 * time.Second)
	p.until(t, "a moment", func() bool { tt.Frame(); return time.Now().After(end) })
	if !tt.HasText(locales.RdpBuiltinConnected() + " · " + hostPort(host, n) + " · " + strconv.Itoa(w.dw) + "×" + strconv.Itoa(w.dh)) {
		t.Errorf("the bar shows no connection; texts %q", tt.Texts())
	}
	saveShot(t, tt, "rdp-window.png")

	a.closeWindow(kind)
	if a.rdpWins[h.ID] != nil {
		t.Error("the window's state outlived it")
	}
	// A second time, the certificate is known: no question.
	a.openRDP(h)
	tt = p.show(t, kind)
	w = a.rdpWins[h.ID]
	step("the desktop again", func() bool {
		if tt.HasText(locales.RdpBuiltinTrustConnect()) {
			t.Fatal("asked about the certificate again")
		}
		return w.phase == rdpActive
	})
	a.closeWindow(kind)
}
