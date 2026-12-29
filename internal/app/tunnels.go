package app

import (
	"errors"
	"slices"
	"strings"

	"finallyshell/internal/config"
	"finallyshell/internal/sshx"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// tunnelState is a session's tunnels, as the "Tunnels" tab shows them:
// those of its host when it connected, or as the editor saved them since.
type tunnelState struct {
	runs []*tunnelRun
}

// tunnelRun is one of a session's tunnels. The tunnel itself counts its
// connections and bytes, which the view reads as it draws.
type tunnelRun struct {
	spec     config.Tunnel
	fwd      *sshx.Tunnel // while it listens
	last     *sshx.Tunnel
	starting bool
	err      error // why it did not start, or stopped by itself
	// gen counts the starts and stops, so that a start that ends after
	// a stop, or another start, is undone.
	gen int
}

// startTunnels starts the enabled tunnels of tunnels on s's connection,
// which has just opened; the others are listed, stopped.
func (a *App) startTunnels(s *Session, tunnels []config.Tunnel) {
	s.stopTunnels()
	s.tunnels.runs = nil
	for _, t := range tunnels {
		if t.ID == "" {
			t.ID = config.NewTunnelID()
		}
		run := &tunnelRun{spec: t}
		s.tunnels.runs = append(s.tunnels.runs, run)
		if t.Enabled() && !t.ServerRelay {
			a.startTunnel(s, run)
		}
	}
}

// applyTunnelEdits takes the tunnels the editor saved into h, which had
// previous, to what runs already: h's connected sessions, and its
// background tunnels. secrets are the passwords that changed.
func (a *App) applyTunnelEdits(h *config.Host, previous []config.Tunnel, secrets map[string]tunnelSecretEdit) {
	newSecret := func(id string) bool { return secrets[id].proxy != "" || secrets[id].upstream != "" }
	for _, s := range a.sessions {
		_, desktopOnly := s.ctx.(rdpSSHContext)
		if desktopOnly || s.isPanelTab() || s.Host == nil || s.Host.ID != h.ID || s.client == nil || s.status != statusConnected {
			continue
		}
		a.applySessionTunnels(s, h, previous, newSecret)
	}
	// A background tunnel that is gone, or whose host is reached another
	// way now, stops at the manager's next tick.
	if state := a.tmgr.hosts[h.ID]; state != nil && a.tunnelRouteMatches(h.ID, state.route) {
		for _, spec := range h.Tunnels {
			key := tunnelKey{h.ID, spec.ID}
			if run := a.tmgr.runs[key]; run != nil && !spec.ServerRelay && (newSecret(spec.ID) || !sameBackgroundTunnel(run.spec, spec)) {
				run.spec = spec
				a.restartBackgroundTunnel(key)
			}
		}
	}
	a.scheduleTunnelManagerTick()
}

// applySessionTunnels makes s's tunnels those of h: it stops the ones
// removed or disabled, starts the ones added or enabled, and starts again
// the running ones that changed. A tunnel stopped by hand stays stopped.
func (a *App) applySessionTunnels(s *Session, h *config.Host, previous []config.Tunnel, newSecret func(id string) bool) {
	ts := &s.tunnels
	var stopped []*sshx.Tunnel
	stop := func(run *tunnelRun) {
		if run.fwd != nil {
			stopped = append(stopped, run.fwd)
		}
		run.stop()
	}
	var runs, start []*tunnelRun
	for _, spec := range h.Tunnels {
		background := spec.Background || a.tmgr.runs[tunnelKey{h.ID, spec.ID}] != nil
		run := s.tunnelByID(spec.ID)
		if run == nil {
			if !background {
				run = &tunnelRun{spec: spec}
				runs = append(runs, run)
				if spec.Enabled() && !spec.ServerRelay {
					start = append(start, run)
				}
			}
			continue
		}
		runs = append(runs, run)
		active := run.starting || run.fwd != nil
		changed := newSecret(spec.ID) || !sameTunnelDefinition(run.spec, spec)
		wanted := active
		if run.spec.Enabled() != spec.Enabled() || changed && run.err != nil {
			wanted = spec.Enabled()
		}
		run.spec = spec
		if active && (changed || !wanted) {
			stop(run)
			active = false
		}
		if wanted && !active && !background && !spec.ServerRelay {
			start = append(start, run)
		}
	}
	for _, run := range ts.runs {
		if slices.Contains(runs, run) {
			continue
		}
		if slices.ContainsFunc(previous, func(spec config.Tunnel) bool { return spec.ID == run.spec.ID }) {
			stop(run)
		} else { // not the host's: a forward for Remote Desktop
			runs = append(runs, run)
		}
	}
	ts.runs = runs
	if len(stopped) == 0 {
		for _, run := range start {
			a.startTunnel(s, run)
		}
		return
	}
	// The server frees the port of a tunnel that listened there a round
	// trip later: one that takes it waits.
	client, gens := s.client, make([]int, len(start))
	for i, run := range start {
		run.starting, run.err, gens[i] = true, nil, run.gen
	}
	go func() {
		for _, fwd := range stopped {
			fwd.Wait()
		}
		a.post(func() {
			for i, run := range start {
				if run.gen == gens[i] && s.client == client {
					run.starting = false
					a.startTunnel(s, run)
				}
			}
		})
	}()
}

// sessionTunnelRuns returns the session's tunnel definitions and live state on the UI thread.
func (s *Session) sessionTunnelRuns() []*tunnelRun { return s.tunnels.runs }

func (s *Session) tunnelByID(id string) *tunnelRun {
	for _, run := range s.sessionTunnelRuns() {
		if run.spec.ID == id {
			return run
		}
	}
	return nil
}

// startSessionTunnel starts a known stopped tunnel on the UI thread.
func (a *App) startSessionTunnel(s *Session, id string) bool {
	run := s.tunnelByID(id)
	if s.status != statusConnected || s.client == nil || run == nil || run.starting || run.fwd != nil {
		return false
	}
	a.startTunnel(s, run)
	return true
}

// stopSessionTunnel stops a known running or starting tunnel on the UI thread.
func (a *App) stopSessionTunnel(s *Session, id string) bool {
	run := s.tunnelByID(id)
	if run == nil || !run.starting && run.fwd == nil {
		return false
	}
	run.stop()
	return true
}

// startTunnel starts run on s's connection, on a goroutine: asking the
// server to listen takes a round trip.
func (a *App) startTunnel(s *Session, run *tunnelRun) {
	client := s.client
	if client == nil || run.fwd != nil || run.starting {
		return
	}
	if run.spec.ServerRelay {
		a.openTunnelExposure(s.Host, run.spec, s, run, nil, WindowMain)
		return
	}
	run.gen++
	gen, spec := run.gen, run.spec
	run.starting, run.err = true, nil
	// The tunnel tells of changes to its stats, and of stopping, from its
	// goroutines: posted, the windows draw them.
	notify := func() { a.post(run.refresh) }
	hostID := ""
	if s.Host != nil {
		hostID = s.Host.ID
	}
	a.tunnelOptions(hostID, spec, notify, func(opts sshx.TunnelOptions) {
		if run.gen != gen || s.client != client {
			return
		}
		go func() {
			fwd, err := sshx.StartTunnelWithOptions(client, spec, opts)
			a.post(func() {
				if run.gen != gen || s.client != client { // stopped meanwhile
					if fwd != nil {
						fwd.Stop()
					}
					return
				}
				run.starting, run.fwd, run.err = false, fwd, err
				if fwd != nil {
					run.last = fwd
					a.systemProxyTunnelStarted(s.Host, spec, fwd)
				}
			})
		}()
	})
}

// stop stops run, keeping it in the list.
func (run *tunnelRun) stop() {
	run.gen++
	run.starting, run.err = false, nil
	if run.fwd != nil {
		run.fwd.Stop()
		run.fwd = nil
	}
}

// refresh notes that run's tunnel stopped by itself, as when the server
// is gone.
func (run *tunnelRun) refresh() {
	if run.fwd == nil {
		return
	}
	select {
	case <-run.fwd.Done():
		run.err = run.fwd.Err()
		run.fwd = nil
	default:
	}
}

// stopTunnels stops s's tunnels, as it disconnects.
func (s *Session) stopTunnels() {
	for _, run := range s.tunnels.runs {
		run.stop()
	}
}

// listening is how many of s's tunnels listen.
func (s *Session) listening() int {
	n := 0
	for _, run := range s.tunnels.runs {
		if run.fwd != nil {
			n++
		}
	}
	return n
}

// describeTunnelError says why a tunnel is not listening, in the
// language shown.
func describeTunnelError(err error) string {
	var te *sshx.TunnelError
	switch {
	case errors.Is(err, sshx.ErrUnknownTunnel):
		return locales.ErrTunnelUnknown()
	case errors.Is(err, sshx.ErrConnectionClosed):
		return locales.ErrTunnelLost()
	case errors.Is(err, sshx.ErrTunnelCredential):
		return locales.TunSecretMissing()
	case errors.Is(err, sshx.ErrTunnelAllowList):
		return locales.TunAllowError()
	case errors.Is(err, sshx.ErrTunnelSocket):
		return locales.TunSocketError()
	case errors.Is(err, sshx.ErrTunnelUpstream):
		return locales.TunUpstreamError()
	case errors.Is(err, sshx.ErrTunnelLimit):
		return locales.TunLimitError()
	case errors.Is(err, sshx.ErrTunnelTarget):
		return locales.TunInvalidTarget()
	case errors.As(err, &te):
		switch {
		case te.InUse:
			return locales.ErrTunnelInUse(te.Addr)
		case te.Forbidden:
			return locales.ErrTunnelForbidden(te.Addr)
		case errors.Is(te.Err, sshx.ErrRemoteListenHost):
			return locales.ErrTunnelRemoteHostName(te.Addr)
		case te.Remote && strings.Contains(te.Err.Error(), "denied"):
			return locales.ErrTunnelRemoteDenied(te.Addr)
		}
		return locales.ErrTunnelListen(te.Addr, te.Err.Error())
	}
	return locales.ErrTunnelStopped(err.Error())
}

// rowInk is color, or on a chosen row, whose background is the accent or
// gray, the color of text there: the muted and status colors are not
// readable on it.
func rowInk(chosen bool, color ui.Color) ui.Color {
	if chosen {
		return theme.AccentText
	}
	return color
}

func tunnelAddressCell(c *ui.Context, spec *config.Tunnel, fwd *sshx.Tunnel, target string, chosen bool) {
	addr := spec.ListenAddr()
	automatic := fwd == nil && spec.ListenPort == 0
	if fwd != nil {
		addr = fwd.Addr().String()
	} else if automatic {
		addr = spec.ListenHostOrLoopback()
	}
	ui.Column(c).Gap(2).MinWidth(0).Shrink(1).Children(func() {
		ui.Text(c, addr).SingleLine().Tooltip(addr)
		if automatic {
			widgets.Muted(c, locales.TunAutomatic()).TextColor(rowInk(chosen, theme.TextMuted)).FontSize(11).SingleLine().Tooltip(locales.TunAutomatic())
		}
		if target != "" {
			widgets.Muted(c, target).TextColor(rowInk(chosen, theme.TextMuted)).FontSize(11).SingleLine().Tooltip(target)
		}
	})
}

// editTunnels opens the connection editor on h's Tunnels page, or
// brings the open editor to the front as it is.
func (a *App) editTunnels(h *config.Host) {
	opening := !a.windowOpen(WindowEditor)
	a.editConnection(h)
	if opening && a.editor != nil {
		a.editor.nav.Page = editorTunnels
	}
}
