package app

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/rdpnative"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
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
	a, p := testApp(t)
	useRDPGOOS(t, "darwin")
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
	a, p := testApp(t)
	useRDPGOOS(t, "darwin")
	h := &config.Host{ID: config.NewHostID(), Kind: config.KindRDP, Name: "rdp-test", Addr: host, Port: n, User: f[1],
		RDP: &config.RDPConfig{Windowed: true, Width: 1024, Height: 768}}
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
	if box := os.Getenv("FINALLYSHELL_TEST_RDP_XRDP"); box != "" {
		testRDPInput(t, p, tt, w, box)
	}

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

// keyLog keeps the keys sent, as "1d+" for Ctrl down.
type keyLog []string

func (k *keyLog) Key(sc uint16, down bool) {
	*k = append(*k, fmt.Sprintf("%x%s", sc, map[bool]string{true: "+", false: "-"}[down]))
}

// On macOS Cmd with a key is Ctrl with it, and Cmd alone the Windows key;
// the keys pressed with Cmd, whose releases macOS keeps from the window,
// go up with Cmd. Elsewhere keys go as they are.
func TestRDPMacShortcuts(t *testing.T) {
	old := rdpMacShortcuts
	t.Cleanup(func() { rdpMacShortcuts = old })
	ev := func(down bool, code ui.KeyCode) ui.InputEvent {
		if down {
			return ui.InputEvent{Kind: ui.InputKeyDown, Code: code}
		}
		return ui.InputEvent{Kind: ui.InputKeyUp, Code: code}
	}
	for _, c := range []struct {
		mac    bool
		events []ui.InputEvent
		want   string
	}{
		{true, []ui.InputEvent{ev(true, ui.CodeSuperLeft), ev(true, ui.CodeKeyC), ev(false, ui.CodeSuperLeft)}, "1d+ 2e+ 2e- 1d-"},
		{true, []ui.InputEvent{ev(true, ui.CodeSuperRight), ev(false, ui.CodeSuperRight)}, "e05b+ e05b-"},
		{true, []ui.InputEvent{ev(true, ui.CodeShiftLeft), ev(true, ui.CodeKeyA), ev(false, ui.CodeKeyA), ev(false, ui.CodeShiftLeft)}, "2a+ 1e+ 1e- 2a-"},
		{false, []ui.InputEvent{ev(true, ui.CodeSuperLeft), ev(true, ui.CodeKeyR), ev(false, ui.CodeKeyR), ev(false, ui.CodeSuperLeft)}, "e05b+ 13+ 13- e05b-"},
	} {
		rdpMacShortcuts = c.mac
		w := &rdpWin{}
		var k keyLog
		for _, e := range c.events {
			w.key(&k, e)
		}
		if got := strings.Join(k, " "); got != c.want {
			t.Errorf("mac %v: sent %q, want %q", c.mac, got, c.want)
		}
	}
}

// rdpTypeCodes are the keys that type a character on a US layout, with
// Shift or not.
func rdpTypeCodes(r rune) (ui.KeyCode, bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return ui.KeyCode(0x04 + r - 'a'), false
	case r >= '1' && r <= '9':
		return ui.KeyCode(0x1E + r - '1'), false
	}
	switch r {
	case '0':
		return ui.CodeDigit0, false
	case ' ':
		return ui.CodeSpace, false
	case '-':
		return ui.CodeMinus, false
	case '_':
		return ui.CodeMinus, true
	case '.':
		return ui.CodePeriod, false
	case '>':
		return ui.CodePeriod, true
	case '/':
		return ui.CodeSlash, false
	case '|':
		return ui.CodeBackslash, true
	case '\n':
		return ui.CodeEnter, false
	}
	panic("no key types " + string(r))
}

// testRDPInput types into the xterm of the xrdp test server (container box,
// native/rdpcore/xrdp) by key positions, as a keyboard does, and passes
// text through the clipboard both ways, checking what the server got with
// docker exec. A box of "-" leaves that check to whoever runs the server,
// as when the test runs on another machine: /tmp/typed and /tmp/pasted of
// the session's user should hold "typed-by-builtin" and "local-clip".
func testRDPInput(t *testing.T, p *fakePlatform, tt *ui.Tester, w *rdpWin, box string) {
	settle := func(d time.Duration) {
		end := time.Now().Add(d)
		p.until(t, "the server", func() bool { tt.Frame(); return time.Now().After(end) })
	}
	server := func(want string, args ...string) {
		t.Helper()
		if box == "-" {
			return
		}
		out, err := exec.Command("docker", append([]string{"exec", box}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker exec %v: %v\n%s", args, err, out)
		}
		if got := strings.TrimSpace(string(out)); want != "" && got != want {
			t.Errorf("%v: %q, want %q", args, got, want)
		}
	}
	type_ := func(s string) {
		for _, r := range s {
			code, shift := rdpTypeCodes(r)
			if shift {
				tt.CodeDown(ui.Shift, ui.CodeShiftLeft)
			}
			tt.CodeDown(0, code)
			tt.CodeUp(0, code)
			if shift {
				tt.CodeUp(0, ui.CodeShiftLeft)
			}
			tt.Frame()
		}
	}
	server("", "rm", "-f", "/tmp/typed", "/tmp/pasted")
	// Click into the xterm the server starts at (40, 40) of the desktop.
	spec := p.windows[w.kind].spec
	width, height := spec.Width, spec.Height
	ox, oy, scale := w.fit(ui.Rect{W: float32(width), H: float32(height - rdpBarHeight)})
	tt.ClickAt(ox+200*scale, rdpBarHeight+oy+150*scale)
	settle(500 * time.Millisecond)

	type_("echo typed-by-builtin > /tmp/typed\n")
	settle(time.Second)
	server("typed-by-builtin", "cat", "/tmp/typed")

	// The server's clipboard comes here.
	type_("printf remote-clip | xclip -selection clipboard\n")
	p.until(t, "the server's clipboard", func() bool { tt.Frame(); return tt.Clipboard() == "remote-clip" })

	// Here's goes to the server as the window gets the keyboard back.
	tt.SetClipboard("local-clip")
	tt.SetFocused(false)
	tt.Frame()
	tt.SetFocused(true)
	tt.Frame()
	settle(500 * time.Millisecond)
	type_("xclip -o -selection clipboard > /tmp/pasted\n")
	settle(1500 * time.Millisecond)
	server("local-clip", "cat", "/tmp/pasted")

	// The wheel, and a smaller window: the session goes on.
	tt.Wheel(ox+300*scale, rdpBarHeight+oy+200*scale, 0, 120)
	tt.SetSize(800, 600+rdpBarHeight)
	settle(1500 * time.Millisecond)
	if w.phase != rdpActive {
		t.Fatalf("the session ended: %s", w.err)
	}
	t.Logf("desktop %dx%d after the window became 800x%d", w.dw, w.dh, 600)
	saveShot(t, tt, "rdp-window-typed.png")
}
