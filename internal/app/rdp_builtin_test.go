package app

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/rdp"
	"finallyshell/internal/rdpnative"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// useRDPGOOS has the app choose the Remote Desktop client as on goos.
func useRDPGOOS(t *testing.T, goos string) {
	old := rdpGOOS
	rdpGOOS = goos
	t.Cleanup(func() { rdpGOOS = old })
}

// useRDPLibrary has the built-in client's library be there or not.
func useRDPLibrary(t *testing.T, err error) {
	old := rdpAvailable
	rdpAvailable = func() error { return err }
	t.Cleanup(func() { rdpAvailable = old })
}

// The app chooses the client, as no one does: mstsc on Windows; the
// built-in one elsewhere, but for a host that uses what only the system's
// client has, or without the library; and the built-in one in place of a
// system client that is not installed, but for a gateway.
func TestBuiltinRDPChoosesClient(t *testing.T) {
	a, p := testApp(t)
	fake := fakeRDPClient(a)
	h := &config.Host{ID: config.NewHostID(), Kind: config.KindRDP, Name: "win", Addr: "192.0.2.10", User: "alice"}
	a.hosts.Add(h)
	a.passwords[h.ID] = "pw"
	kind := rdpWindowKind(h.ID)
	opened := func(what string, system int, builtin bool) {
		t.Helper()
		if n := len(fake.requests()); n != system || (p.windows[kind] != nil) != builtin {
			t.Errorf("%s: the system client opened %d times, want %d; built-in window %v, want %v",
				what, n, system, p.windows[kind] != nil, builtin)
		}
		a.closeWindow(kind)
		a.rdpErr = nil
	}
	useRDPLibrary(t, nil)

	useRDPGOOS(t, "windows")
	a.openRDP(h)
	opened("Windows", 1, false)

	for _, goos := range []string{"darwin", "linux"} {
		useRDPGOOS(t, goos)
		a.openRDP(h)
		opened(goos, 1, true)
	}

	// Drives are the system client's.
	h.RDP = &config.RDPConfig{Drives: "*"}
	a.openRDP(h)
	opened("linux, drives", 2, false)

	// Not installed: the built-in client stands in, and says so.
	fake.err = fmt.Errorf("%w: freerdp", rdp.ErrNoClient)
	a.openRDP(h)
	if !slices.Contains(a.notices, locales.RdpBuiltinFallback(rdpClientName())) {
		t.Errorf("no notice of the fallback: %q", a.notices)
	}
	opened("linux, drives, no FreeRDP", 2, true)

	// A gateway it cannot go through: the error stays.
	h.RDP = &config.RDPConfig{GatewayUsage: config.GatewayAlways, GatewayHost: "gw.example.com"}
	a.openRDP(h)
	if a.rdpErr == nil || !errors.Is(a.rdpErr.err, rdp.ErrNoClient) {
		t.Errorf("linux, gateway, no FreeRDP: error %v", a.rdpErr)
	}
	opened("linux, gateway, no FreeRDP", 2, false)

	// Without the library, the system client.
	fake.err = nil
	h.RDP = nil
	useRDPLibrary(t, rdpnative.ErrNoLibrary)
	a.openRDP(h)
	opened("linux, no library", 3, false)
}

// The editor says which client opens the host, with no choice to make.
func TestEditorRDPHints(t *testing.T) {
	a, p := testApp(t)
	useRDPGOOS(t, "darwin")
	a.newConnection()
	tt := editorWindow(t, a, p)
	choose(t, tt, locales.FieldHostKind(), locales.KindRDP())
	if !tt.HasText(locales.RdpBuiltinHint(rdpClientName())) || !tt.HasText(locales.RdpBuiltinNeedUser()) {
		t.Fatalf("macOS: no built-in client's hints; texts %q", tt.Texts())
	}
	saveShot(t, tt, "rdp-editor-builtin.png")
	if err := tt.Click(locales.EditorPageRDPResources()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(locales.RdpSystemFeaturesNote(rdpClientName())) {
		t.Errorf("Local resources: no note of the system client's options; texts %q", tt.Texts())
	}
	saveShot(t, tt, "rdp-editor-resources.png")

	useRDPGOOS(t, "windows")
	tt.Frame()
	if tt.HasText(locales.RdpSystemFeaturesNote(rdpClientName())) {
		t.Error("Windows: the note of the system client's options shows")
	}
	if err := tt.Click(locales.EditorPageRDP()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText(locales.KindRDPHint(rdpClientName())) {
		t.Errorf("Windows: no mstsc hint; texts %q", tt.Texts())
	}
}

// A native resize may produce only one frame. Bounds become usable on
// the next one even when the server is not sending any new pictures.
func TestBuiltinRDPResizeRequestsLayoutFrame(t *testing.T) {
	a, _ := testApp(t)
	w := rdpWin{a: a, host: &config.Host{Name: "resize"}, phase: rdpActive}
	frames := 0
	tt := ui.NewTester(func(c *ui.Context) {
		frames++
		w.view(c)
	}, 800, 600)
	frames = 0
	tt.SetSize(1000, 700)
	if frames != 2 || tt.FramePending() {
		t.Fatalf("resize built %d frames, pending %v; want two settled frames", frames, tt.FramePending())
	}
	frames = 0
	tt.Frame()
	if frames != 1 || tt.FramePending() {
		t.Fatalf("stable viewport built %d frames, pending %v; want one settled frame", frames, tt.FramePending())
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
