package app

import (
	"errors"

	"finallyshell/internal/sshx"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// terminalArea shows the active session's terminal, its panes, or what
// keeps it from showing.
func (a *App) terminalArea(c *ui.Context) {
	s := a.current()
	if s == nil || s.isNewTab() {
		a.startPage(c, s)
		return
	}
	colors := a.termColors()
	termText := colors.Foreground
	area := ui.Column(c.Key(s.ID)).Fill().Background(colors.Background)
	a.reconnectShortcut(area, s)
	area.Children(func() {
		if s.status != statusConnected {
			a.statusBanner(c, s)
		} else if len(s.forwardWarnings) != 0 {
			a.forwardingStatus(c, s)
		}
		if s.term() != nil {
			a.paneArea(c, s)
			if a.commandBarOn() && !s.isDeviceSession() {
				a.commandBar(c, s)
			}
			return
		}
		connecting := s.status == statusConnecting
		msg := ui.Column(c.Key(connecting)).Grow(1).Center().Gap(12)
		if !connecting {
			// For the key that connects again.
			msg.Focusable().FocusRing(false).AutoFocus()
		}
		msg.Children(func() {
			if s.status == statusConnecting {
				ui.Spinner(c).TextColor(termText).FontSize(22)
				ui.Text(c, locales.ConnectingTo(s.target())).TextColor(termText)
			} else {
				ui.Text(c, s.statusText()).TextColor(termText).FontSize(15)
			}
		})
		if a.commandBarOn() && !s.isDeviceSession() {
			a.commandBar(c, s) // disabled, until the shell is there
		}
	})
}

// statusBanner is the bar over the terminal of a session that is not
// connected, with what went wrong and a button to connect again.
func (a *App) statusBanner(c *ui.Context, s *Session) {
	if s.status == statusConnecting && s.term() == nil {
		return
	}
	bg := ui.Hex("#7f1d1d")
	if s.status == statusConnecting {
		bg = ui.Hex("#713f12")
	}
	ui.Row(c).Background(bg).Padding(6, 10).Gap(10).Children(func() {
		msg := s.statusText()
		if s.err != nil {
			msg = describeError(s.err)
		}
		ui.Text(c, msg).TextColor(ui.Hex("#fef2f2")).Grow(1).MinWidth(0)
		if s.status != statusConnecting && isAgentError(s.err) && ui.Button(c, locales.AgentSettings()).Clicked() {
			a.openAgentSettings()
		}
		if s.status != statusConnecting {
			a.nodeProxyDownloadButton(c, s.err)
		}
		var changed *sshx.HostKeyChangedError
		if s.status != statusConnecting && errors.As(s.err, &changed) && changed.Line != "" && ui.Button(c, locales.HostKeyTrustNew()).Clicked() {
			a.trustNewHostKey(s, changed)
		}
		if s.status != statusConnecting && ui.Button(c, locales.Reconnect()).Clicked() {
			a.reconnect(s)
		}
	})
}

// trustNewHostKey asks whether to trust the key a host now has, its
// fingerprint shown, as after the server was reinstalled; if so it
// replaces the host's old keys in known_hosts and connects again.
func (a *App) trustNewHostKey(s *Session, changed *sshx.HostKeyChangedError) {
	question := Confirmation{Title: locales.HostKeyTrustTitle(), Message: locales.HostKeyTrustMessage(changed.Host),
		Detail: locales.HostKeyTrustDetail(changed.Fingerprint), OK: locales.HostKeyTrustOK(), Cancel: locales.Cancel(), RequireExplicit: true}
	go func() {
		if !a.plat.Confirm(question) {
			return
		}
		err := sshx.TrustHostKey(changed)
		a.post(func() {
			if err != nil {
				s.err = err
				return
			}
			if s.status != statusConnecting && s.status != statusConnected {
				a.reconnect(s)
			}
		})
	}()
}
