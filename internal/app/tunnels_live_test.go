package app

import (
	"net"
	"slices"
	"strconv"
	"testing"

	"finallyshell/internal/config"
	"finallyshell/internal/sshtest"
	"finallyshell/internal/sshx"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// saveTunnels opens the editor on h, changes its tunnels with edit and
// presses OK.
func saveTunnels(t *testing.T, a *App, h *config.Host, edit func(te *tunnelEditor)) {
	t.Helper()
	a.editTunnels(h)
	edit(&a.editor.tunnels)
	a.saveEditor()
	if a.windowOpen(WindowEditor) {
		t.Fatal("the editor did not save")
	}
}

// Tunnels added, changed, disabled and removed in the editor apply to the
// sessions already connected, without connecting again.
func TestTunnelEditsApplyLive(t *testing.T) {
	srv := sshtest.Start(t)
	echo := echoServer(t)
	a, p := testApp(t)
	t.Cleanup(a.CloseAll)
	h := &config.Host{ID: "live", Name: "live", Addr: srv.Host, Port: srv.Port, User: "tester", Auth: config.AuthPassword, NoMonitor: true}
	a.hosts.Add(h)
	s := connectFake(t, a, p, h)
	client := s.client
	local := func(port int) config.Tunnel {
		return config.Tunnel{Kind: config.TunnelLocal, ListenPort: port, TargetHost: "127.0.0.1", TargetPort: echo}
	}
	settled := func(n int) { t.Helper(); p.until(t, "the tunnels", func() bool { return tunnelsSettled(s, n) }) }

	// Added: listening at once, but the one that does not start by itself.
	ports := [4]int{freeLocalPort(t), freeLocalPort(t), freeLocalPort(t), freeLocalPort(t)}
	saveTunnels(t, a, h, func(te *tunnelEditor) {
		manual := local(ports[2])
		manual.Disabled = true
		te.list = append(te.list, local(ports[0]), config.Tunnel{Kind: config.TunnelRemote, ListenPort: ports[1], TargetHost: "127.0.0.1", TargetPort: echo}, manual)
	})
	settled(3)
	runs := slices.Clone(s.tunnels.runs)
	if runs[0].fwd == nil || runs[1].fwd == nil || runs[2].fwd != nil {
		t.Fatalf("listening %v %v %v; errors %v %v", runs[0].fwd, runs[1].fwd, runs[2].fwd, runs[0].err, runs[1].err)
	}
	echoes(t, ports[0], 0, "added -L")
	echoes(t, ports[1], 0, "added -R")

	// Renamed: not disturbed. Its port changed: moved. A remote one with
	// another target: its port on the server is taken again.
	kept, other := runs[0].fwd, echoServer(t)
	saveTunnels(t, a, h, func(te *tunnelEditor) { te.list[0].Name, te.list[1].TargetPort = "web", other })
	settled(3)
	if runs[0].fwd != kept || runs[0].spec.Name != "web" {
		t.Error("renaming a tunnel restarted it, or was not taken")
	}
	if runs[1].fwd == nil {
		t.Fatalf("the remote tunnel did not listen again: %v", runs[1].err)
	}
	echoes(t, ports[1], 0, "moved -R")
	saveTunnels(t, a, h, func(te *tunnelEditor) { te.list[0].ListenPort = ports[3] })
	settled(3)
	if !portFree(ports[0]) {
		t.Error("the old port was kept")
	}
	echoes(t, ports[3], 0, "moved -L")

	// Enabled starts, disabled stops, one stopped by hand stays stopped.
	saveTunnels(t, a, h, func(te *tunnelEditor) { te.list[0].Disabled, te.list[2].Disabled = true, false })
	settled(3)
	if runs[0].fwd != nil || !portFree(ports[3]) || runs[2].fwd == nil {
		t.Errorf("disabled listens %v, enabled listens %v", runs[0].fwd != nil, runs[2].fwd != nil)
	}
	runs[2].stop()
	saveTunnels(t, a, h, func(te *tunnelEditor) { te.list[2].TargetPort = other })
	settled(3)
	if runs[2].fwd != nil {
		t.Error("a tunnel stopped by hand started")
	}

	// One marked for the background keeps running in the session.
	h.Tunnels[1].Background = true
	remote := runs[1].fwd
	saveTunnels(t, a, h, func(*tunnelEditor) {})
	settled(3)
	if runs[1].fwd != remote {
		t.Error("saving without a change disturbed a tunnel marked for the background")
	}

	// A forward for Remote Desktop is not the host's: it stays. Removed
	// ones stop and leave the list.
	fwd, err := sshx.StartTunnel(client, local(0), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer fwd.Close()
	desktop := &tunnelRun{spec: config.Tunnel{ID: "desktop"}, fwd: fwd}
	s.tunnels.runs = append(s.tunnels.runs, desktop)
	saveTunnels(t, a, h, func(te *tunnelEditor) { te.list = nil })
	settled(1)
	if s.tunnels.runs[0] != desktop || desktop.fwd == nil {
		t.Error("the Remote Desktop forward was dropped")
	}
	p.until(t, "the server's port freed", func() bool { return srv.Forwards() == 0 })
	if s.client != client || srv.Logins() != 1 {
		t.Error("the session connected again")
	}
}

// A tunnel that could not listen tries again once its port is changed; a
// host moved to another server leaves its sessions as they are.
func TestTunnelEditsRetryAndMove(t *testing.T) {
	srv := sshtest.Start(t)
	echo := echoServer(t)
	a, p := testApp(t)
	t.Cleanup(a.CloseAll)
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	h := &config.Host{ID: "live", Name: "live", Addr: srv.Host, Port: srv.Port, User: "tester", Auth: config.AuthPassword, NoMonitor: true, Tunnels: []config.Tunnel{
		{Kind: config.TunnelLocal, ListenPort: taken.Addr().(*net.TCPAddr).Port, TargetHost: "127.0.0.1", TargetPort: echo},
	}}
	a.hosts.Add(h)
	s := connectFake(t, a, p, h)
	p.until(t, "the port in use", func() bool { return tunnelsSettled(s, 1) && s.tunnels.runs[0].err != nil })
	port := freeLocalPort(t)
	saveTunnels(t, a, h, func(te *tunnelEditor) { te.list[0].ListenPort = port })
	p.until(t, "the retry", func() bool { return tunnelsSettled(s, 1) })
	echoes(t, port, 0, "retried")

	a.editTunnels(h)
	a.editor.addr = "192.0.2.1"
	a.editor.tunnels.list = append(a.editor.tunnels.list, config.Tunnel{Kind: config.TunnelDynamic})
	a.saveEditor()
	if len(s.tunnels.runs) != 1 || s.tunnels.runs[0].fwd == nil {
		t.Error("tunnels of another server were applied to the old connection")
	}
}

// Editing a running background tunnel starts it again as changed.
func TestBackgroundTunnelEditApplies(t *testing.T) {
	server := sshtest.Start(t)
	a, p := testApp(t)
	t.Cleanup(a.CloseAll)
	host := tunnelManagerTestHost(a, server, echoServer(t))
	writeTunnelManagerHostKey(t, server, server)
	a.StartBackgroundTunnels()
	key := tunnelKey{host.ID, "first"}
	p.until(t, "the listener", func() bool { return a.tmgr.runs[key].handle != nil })
	port := freeLocalPort(t)
	saveTunnels(t, a, host, func(te *tunnelEditor) { te.list[0].ListenPort = port })
	a.tunnelManagerTick()
	p.until(t, "the listener moved", func() bool {
		run := a.tmgr.runs[key]
		return run != nil && run.handle != nil && run.handle.Addr().(*net.TCPAddr).Port == port
	})
	echoes(t, port, 0, "background")
	if server.Logins() != 1 {
		t.Errorf("%d logins", server.Logins())
	}
}

// The desktop's Tunnels window, at its smallest and the size it opens
// with, shows the button that stops a tunnel without scrolling.
func TestDesktopTunnelsStopInView(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			a, p, tt, s := desktopTestApp(t)
			p.SetLocale(lang)
			srv := sshtest.Start(t)
			s.client = srv.Dial(t)
			defer s.client.Close()
			defer s.stopTunnels()
			s.Host.Tunnels = []config.Tunnel{{Kind: config.TunnelLocal, Name: "web", TargetHost: "127.0.0.1", TargetPort: 80}}
			s.Host.EnsureTunnelIDs()
			a.startTunnels(s, s.Host.Tunnels)
			p.until(t, "the listener", func() bool { return tunnelsSettled(s, 1) })
			w := a.desktopOpen(s, "srv-tunnels", nil)
			w.x, w.y = 100, 22
			for _, width := range []float32{w.w, w.app.minSize.W, 960} {
				w.w = width
				tt.Frame()
				tt.Frame()
				saveShot(t, tt, "desktop-tunnels-stop-"+lang+"-"+formatSize(int64(width))+".png")
				manage, ok := tt.AccessByRole(ui.RoleButton, locales.TunnelNew())
				stop, found := tt.Access(locales.TunnelStop() + " web")
				if width == 960 { // as widened to read a long error
					a.settings.TunnelLayout = tunnelLayoutTable
					a.tunnelPage.table.Columns.Widths = map[string]float32{"status": 900}
					tt.Frame()
					stop, found = tt.Access(locales.TunnelStop() + " web")
				}
				if !ok || !found || stop.Bounds.X+stop.Bounds.W > manage.Bounds.X+manage.Bounds.W+8 {
					t.Fatalf("window %v wide: stop %v at %v, toolbar's end %v", width, found, stop.Bounds, manage.Bounds)
				}
			}
			clickNamed(t, tt, locales.TunnelStop()+" web")
			if s.tunnels.runs[0].fwd != nil {
				t.Fatal("the button did not stop the tunnel")
			}
		})
	}
}

// On a chosen row, whose background is the accent, an error is in the
// color of text there: the danger red is not readable on it.
func TestTunnelChosenRowReadable(t *testing.T) {
	a, p, tt, s := desktopTestApp(t)
	spec := config.Tunnel{ID: "t1", Name: "web", Kind: config.TunnelLocal, ListenPort: 12000, TargetHost: "127.0.0.1", TargetPort: 80}
	s.Host.Tunnels = []config.Tunnel{spec}
	s.tunnels.runs = []*tunnelRun{{spec: spec, err: &sshx.TunnelError{Addr: spec.ListenAddr(), Forbidden: true, Err: net.ErrClosed}}}
	w := a.desktopOpen(s, "srv-tunnels", nil)
	w.x, w.y = 100, 22
	red := func(view *ui.Tester) int {
		img, n := view.Image(), 0
		for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
			for x := img.Bounds().Min.X; x < img.Bounds().Max.X; x++ {
				r, g, b, _ := img.At(x, y).RGBA()
				if r>>8 > 200 && g>>8 < 70 && b>>8 < 70 {
					n++
				}
			}
		}
		return n
	}
	manager := ui.NewTester(func(c *ui.Context) { useTheme(c); a.tunnelManagerWindow(c) }, 1280, 700)
	a.tmgr.runs = map[tunnelKey]*tunnelBackground{{s.Host.ID, "t1"}: {spec: spec, blocked: true, err: s.tunnels.runs[0].err}}
	for _, lang := range []string{"en", "zh-Hans"} {
		p.SetLocale(lang)
		manager.SetLocale(lang)
		for _, chosen := range []bool{false, true} {
			a.settings.TunnelLayout, a.tunnelPage.selected = tunnelLayoutTable, ""
			a.tmgr.view.selection.Clear()
			if chosen {
				a.tunnelPage.selected = "session/t1"
				a.tmgr.view.selection.Add(tunnelKey{s.Host.ID, "t1"})
			}
			for name, view := range map[string]*ui.Tester{"desktop": tt, "manager": manager} {
				view.Frame()
				view.Frame()
				suffix := lang + "-plain"
				if chosen {
					suffix = lang + "-chosen"
				}
				saveShot(t, view, "tunnels-ink-"+name+"-"+suffix+".png")
				// The toolbar's dot of the failed ones stays red.
				if n := red(view); (n < 60) != chosen {
					t.Errorf("%s, %s: %d red pixels", name, suffix, n)
				}
			}
		}
	}
}

// The page adds, changes and removes tunnels by itself, without the
// connection editor or the manager's window, in every layout; what it
// saves is the host's, which they show.
func TestTunnelPageManages(t *testing.T) {
	srv := sshtest.Start(t)
	echo := echoServer(t)
	a, p := testApp(t)
	t.Cleanup(a.CloseAll)
	saves := 0
	a.saveHosts = func(*config.Store) error { saves++; return nil }
	h := &config.Host{ID: "live", Name: "live", Addr: srv.Host, Port: srv.Port, User: "tester", Auth: config.AuthPassword, NoMonitor: true}
	a.hosts.Add(h)
	s := connectFake(t, a, p, h)
	a.openPanelTab(s, tabTunnels)
	tt := ui.NewTester(a.View, 1280, 820)
	p.tt = tt
	tt.Frame()
	tt.Frame()
	if !tt.HasText(locales.TunnelsNone()) {
		t.Fatalf("no empty state: %q", tt.Texts())
	}
	saves = 0

	// Cancel adds nothing; OK adds, saves and starts.
	port := freeLocalPort(t)
	clickButton(t, tt, locales.TunnelNew())
	tt.Frame()
	clickButton(t, tt, locales.Cancel())
	tt.Frame()
	if a.tunnelPage.draft != nil || len(h.Tunnels) != 0 || saves != 0 {
		t.Fatal("cancel saved a tunnel")
	}
	clickButton(t, tt, locales.TunnelNew())
	tt.Frame()
	typeInto(t, tt, locales.FieldName(), "Reports")
	typeInto(t, tt, locales.TunDescription(), "for finance")
	typeInto(t, tt, locales.FieldListenPort(), strconv.Itoa(port))
	typeInto(t, tt, locales.FieldTargetPort(), strconv.Itoa(echo))
	clickButton(t, tt, locales.Ok())
	p.until(t, "the new tunnel", func() bool { return tunnelsSettled(s, 1) && s.tunnels.runs[0].fwd != nil })
	echoes(t, port, 0, "added on the page")
	if saves != 1 || a.windowOpen(WindowEditor) || a.windowOpen(windowTunnelManager) || h.Tunnels[0].Name != "Reports" {
		t.Fatalf("%d saves; tunnels %+v", saves, h.Tunnels)
	}
	if rows := a.tunnelManagerRows(); len(rows) != 1 || rows[0].state != tunnelViewListening {
		t.Fatalf("the manager does not show it: %+v", rows)
	}

	// Every layout, for this server and for all, shows it and its switch.
	for _, all := range []bool{false, true} {
		a.tunnelPage.all = all
		for _, layout := range []string{locales.TunLayoutTable(), locales.TunLayoutDetail(), locales.TunLayoutCards()} {
			clickNamed(t, tt, layout)
			tt.Frame()
			wantTexts(t, tt, layout, "Reports", "127.0.0.1:"+strconv.Itoa(port), locales.TunnelListening())
			clickNamed(t, tt, locales.TunnelStop()+" Reports")
			if s.tunnels.runs[0].fwd != nil || !portFree(port) {
				t.Fatalf("%s, all %v: the switch did not stop it", layout, all)
			}
			clickNamed(t, tt, locales.TunnelStart()+" Reports")
			p.until(t, "it started again", func() bool { return s.tunnels.runs[0].fwd != nil })
		}
	}
	if a.settings.TunnelLayout != tunnelLayoutCards {
		t.Errorf("layout %q", a.settings.TunnelLayout)
	}
	a.tunnelPage.all = false
	tt.Frame()

	// The open editor is not written over, and what changed meanwhile is
	// not lost.
	a.editTunnels(h)
	rowMenu(t, tt, "Reports", locales.TunnelEdit())
	if a.tunnelPage.draft != nil {
		t.Fatal("two editors of the same tunnels")
	}
	a.closeWindow(WindowEditor)
	rowMenu(t, tt, "Reports", locales.TunnelEdit())
	h.Tunnels[0].MaxConns = 7 // as a sync would
	clickButton(t, tt, locales.Ok())
	tt.Frame()
	if h.Tunnels[0].MaxConns != 7 {
		t.Error("the dialog saved over a change made meanwhile")
	}

	// Removing asks, stops it and saves.
	rowMenu(t, tt, "Reports", locales.TunnelRemove())
	if len(h.Tunnels) != 1 {
		t.Fatal("removed without asking")
	}
	tt.Frame()
	clickButton(t, tt, locales.TunnelRemove())
	tt.Frame()
	if len(h.Tunnels) != 0 || len(s.tunnels.runs) != 0 || !portFree(port) {
		t.Errorf("not removed: %+v, %d runs", h.Tunnels, len(s.tunnels.runs))
	}
	if srv.Logins() != 1 {
		t.Errorf("%d logins", srv.Logins())
	}
}
