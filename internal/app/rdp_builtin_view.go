package app

import (
	"math"
	"strconv"

	"finallyshell/internal/rdpnative"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// rdpInput is the state of the keyboard and the pointer in a built-in
// client's window.
type rdpInput struct {
	// cmd is Cmd held on macOS and not sent yet: alone it is the Windows
	// key, with another key Ctrl (cmdUsed). withCmd are the keys pressed
	// with it, whose releases macOS keeps from the window while Cmd is
	// down: they go up with Cmd.
	cmd, cmdUsed bool
	withCmd      []uint16
	// wheel is the scrolling not sent yet, in 120ths of a notch.
	wheelX, wheelY float32
	// held tells that keys or buttons may be down on the server.
	held bool
	// focus asks the desktop's area for the keyboard, as after a click.
	focus bool
}

// rdpDesk is the dark around the remote desktop and behind its states.
var rdpDesk = ui.Hex("#1f2937")

// view is the window: its bar, and the desktop or what the session waits
// for.
func (w *rdpWin) view(c *ui.Context) {
	// Element bounds belong to the previous frame. A native resize can
	// otherwise paint only once, leaving the desktop at its old size.
	width, height := c.Size()
	if size := [2]float32{width, height}; size != w.viewSize {
		w.viewSize = size
		c.AnimationFrame()
	}
	if w.remoteClipNew {
		c.WriteClipboard(w.remoteClip)
		w.localClip, w.remoteClipNew = w.remoteClip, false
	}
	ui.Column(c).Fill().Background(rdpDesk).Children(func() {
		w.bar(c)
		if w.install != nil {
			ui.Column(c).Gap(4).Padding(6, 10).Background(c.Theme().Surface).Children(func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
					widgets.Muted(c, locales.RdpBuiltinFallback(rdpClientName())).Wrap().Grow(1)
					if ui.Button(c, locales.Close()).Clicked() {
						w.install = nil
					}
				})
				if w.install != nil {
					w.install.view(c)
				}
			})
		}
		area := ui.Box(c).Grow(1).MinHeight(0).Center().Focusable().AutoFocus()
		if w.input.focus {
			area.Focus()
			w.input.focus = false
		}
		b := area.Bounds()
		w.keyboard(c, area.Focused() && c.WindowActive())
		if w.phase == rdpActive {
			w.resizeTo(int(b.W), int(b.H))
			area.HandleInput(func(ev ui.InputEvent) bool { return w.handle(ev, b) })
		}
		area.Children(func() {
			switch w.phase {
			case rdpActive:
				if w.bitmap != nil && w.dw > 0 && w.dh > 0 {
					_, _, scale := w.fit(b)
					ui.Image(c, w.bitmap).Size(float32(w.dw)*scale, float32(w.dh)*scale)
				}
			case rdpConnecting, rdpLoggingIn:
				w.waiting(c)
			case rdpTrusting:
				w.certQuestion(c)
			case rdpEnded:
				w.endedView(c)
			}
		})
	})
}

// keyboard follows the window's keyboard: what is held goes up as it
// leaves, and the clipboard is offered to the server as it comes back, as
// text copied in another app may be pasted there.
func (w *rdpWin) keyboard(c *ui.Context, active bool) {
	defer func() { w.active = active }()
	s := w.sess
	if s == nil || active == w.active {
		return
	}
	if !active {
		if w.input.held || w.input.cmdUsed {
			s.ReleaseAll()
		}
		w.input = rdpInput{}
		return
	}
	if text := c.ReadClipboard(); text != "" && text != w.localClip {
		w.localClip = text
		s.SetClipboard(text)
	}
}

// bar is the strip above the desktop: the state, and what to send or do.
func (w *rdpWin) bar(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Height(rdpBarHeight).Padding(0, 10).Gap(8).AlignItems(ui.Center).Background(t.Surface).Children(func() {
		color, text := t.TextMuted, ""
		switch w.phase {
		case rdpActive:
			color, text = t.Success, locales.RdpBuiltinConnected()+" · "+w.certAddr()
			if w.dw > 0 {
				text += " · " + strconv.Itoa(w.dw) + "×" + strconv.Itoa(w.dh)
			}
		case rdpEnded:
			color, text = t.Danger, locales.RdpBuiltinEnded()
		default:
			text = locales.RdpBuiltinConnecting(w.certAddr())
		}
		ui.Box(c).Size(8, 8).Radius(4).Background(color)
		widgets.Muted(c, text).SingleLine().Shrink(1)
		ui.Box(c).Grow(1)
		if w.phase == rdpActive {
			if ui.Button(c, locales.RdpBuiltinCtrlAltDel()).Clicked() {
				w.ctrlAltDel()
				w.input.focus = true
			}
		}
		full := w.fullScreen()
		label := locales.RdpBuiltinFullScreen()
		if full {
			label = locales.RdpBuiltinExitFullScreen()
		}
		if ui.Button(c, label).Clicked() {
			w.a.plat.SetWindowFullScreen(w.kind, !full)
			w.input.focus = true
		}
		if w.phase == rdpActive {
			if ui.Button(c, locales.RdpBuiltinDisconnect()).Clicked() {
				w.a.closeWindow(w.kind)
			}
		}
	})
}

// waiting is the window while the session connects and logs in.
func (w *rdpWin) waiting(c *ui.Context) {
	ui.Column(c).Gap(12).AlignItems(ui.Center).Children(func() {
		ui.Spinner(c)
		text := locales.RdpBuiltinConnecting(w.certAddr())
		if w.phase == rdpLoggingIn {
			text = locales.RdpBuiltinLoggingIn(w.certAddr())
		}
		ui.Text(c, text).TextColor(ui.Hex("#e5e7eb"))
		if ui.Button(c, locales.Cancel()).Clicked() {
			w.a.closeWindow(w.kind)
		}
	})
}

// card is the box of a question or a message over the dark.
func rdpCard(c *ui.Context, children func()) {
	t := c.Theme()
	ui.Column(c).Width(420).Gap(10).Padding(18).Radius(10).Background(t.Background).Children(children)
}

// certQuestion asks whether to trust the server's certificate, which is new
// or not the one trusted before.
func (w *rdpWin) certQuestion(c *ui.Context) {
	rdpCard(c, func() {
		t := c.Theme()
		if w.certOld == "" {
			ui.Text(c, locales.RdpBuiltinCertFirst(w.certAddr())).Bold()
			widgets.Muted(c, locales.RdpBuiltinCertFirstBody()).Wrap()
		} else {
			ui.Text(c, locales.RdpBuiltinCertChanged(w.certAddr())).TextColor(t.Warning).Wrap()
			widgets.Muted(c, locales.RdpBuiltinCertTrusted(fingerprint(w.certOld))).Wrap().Selectable()
		}
		ui.Text(c, "SHA256:"+fingerprint(w.cert)).Wrap().Selectable().Padding(6, 8).Radius(4).Background(t.Surface)
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if ui.Button(c, locales.Cancel()).Clicked() {
				w.a.closeWindow(w.kind)
			}
			label := locales.RdpBuiltinTrustConnect()
			if w.certOld != "" {
				label = locales.RdpBuiltinTrustNew()
			}
			if w.certOld == "" {
				if ui.PrimaryButton(c, label).Clicked() {
					w.trusted()
				}
			} else if ui.Button(c, label).Clicked() {
				w.trusted()
			}
		})
	})
}

// fingerprint is a SHA-256 in hex, in groups of eight for reading.
func fingerprint(sum string) string {
	out := make([]byte, 0, len(sum)+len(sum)/8)
	for i := 0; i < len(sum); i++ {
		if i > 0 && i%8 == 0 {
			out = append(out, ' ')
		}
		out = append(out, sum[i])
	}
	return string(out)
}

// endedView says that the session ended, and why.
func (w *rdpWin) endedView(c *ui.Context) {
	rdpCard(c, func() {
		if w.err == "" {
			ui.Text(c, locales.RdpBuiltinEnded()).Bold()
		} else {
			ui.Text(c, locales.RdpBuiltinFailed(w.certAddr())).Bold()
			widgets.Muted(c, w.err).Wrap().Selectable()
		}
		ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
			if ui.Button(c, locales.Close()).Clicked() {
				w.a.closeWindow(w.kind)
			}
			if ui.PrimaryButton(c, locales.RdpBuiltinReconnect()).Clicked() {
				w.connect()
			}
		})
	})
}

// fit places the desktop in the area b: its offset and scale, the
// largest at which all of it shows, centered.
func (w *rdpWin) fit(b ui.Rect) (ox, oy, scale float32) {
	if w.dw <= 0 || w.dh <= 0 || b.W <= 0 || b.H <= 0 {
		return 0, 0, 1
	}
	scale = min(b.W/float32(w.dw), b.H/float32(w.dh))
	return (b.W - float32(w.dw)*scale) / 2, (b.H - float32(w.dh)*scale) / 2, scale
}

// handle sends the input of the desktop's area, b, to the server.
func (w *rdpWin) handle(ev ui.InputEvent, b ui.Rect) bool {
	s := w.sess
	if s == nil {
		return false
	}
	switch ev.Kind {
	case ui.InputKeyDown, ui.InputKeyUp:
		return w.key(s, ev)
	case ui.InputPointerDown, ui.InputPointerUp, ui.InputPointerMove:
		ox, oy, scale := w.fit(b)
		x := int(math.Round(float64((ev.X - ox) / scale)))
		y := int(math.Round(float64((ev.Y - oy) / scale)))
		x, y = max(min(x, w.dw-1), 0), max(min(y, w.dh-1), 0)
		s.MouseMove(x, y)
		switch ev.Kind {
		case ui.InputPointerDown:
			s.MouseButton(rdpButton(ev.Button), true)
			w.input.held, w.input.focus = true, true
		case ui.InputPointerUp:
			s.MouseButton(rdpButton(ev.Button), false)
		}
		return true
	case ui.InputScroll:
		w.wheel(s, ev)
		return true
	}
	return false
}

// rdpButton is the server's button of MyGo's: 0 the primary, 1 the
// secondary, 2 the middle, then the side buttons.
func rdpButton(b int) int {
	switch b {
	case 1:
		return rdpnative.ButtonRight
	case 2:
		return rdpnative.ButtonMiddle
	case 3:
		return rdpnative.ButtonBack
	case 4:
		return rdpnative.ButtonForward
	}
	return rdpnative.ButtonLeft
}

// rdpKeys sends keys by scancode, as a session does.
type rdpKeys interface {
	Key(scancode uint16, down bool)
}

// rdpWheelDIPs is the scrolling, in DIPs, that turns the wheel a notch.
const rdpWheelDIPs = 40

// wheel turns the server's wheel: a notch for each of a mouse's, and as
// far as a touchpad scrolls. Down, toward the user, turns it back.
func (w *rdpWin) wheel(s *rdpnative.Session, ev ui.InputEvent) {
	if !ev.Precise {
		if ev.DY != 0 {
			s.Wheel(true, -int(math.Copysign(120, float64(ev.DY))))
		}
		if ev.DX != 0 {
			s.Wheel(false, int(math.Copysign(120, float64(ev.DX))))
		}
		return
	}
	w.input.wheelY -= ev.DY * 120 / rdpWheelDIPs
	w.input.wheelX += ev.DX * 120 / rdpWheelDIPs
	if n := int(w.input.wheelY); n != 0 {
		s.Wheel(true, n)
		w.input.wheelY -= float32(n)
	}
	if n := int(w.input.wheelX); n != 0 {
		s.Wheel(false, n)
		w.input.wheelX -= float32(n)
	}
}

// key sends a key by its position, whatever this computer's layout: the
// server types as its own says. On macOS Cmd with a key is Ctrl with it,
// as Windows App has it, so Cmd+C copies there too, and Cmd alone the
// Windows key.
func (w *rdpWin) key(s rdpKeys, ev ui.InputEvent) bool {
	down := ev.Kind == ui.InputKeyDown
	in := &w.input
	if rdpMacShortcuts && (ev.Code == ui.CodeSuperLeft || ev.Code == ui.CodeSuperRight) {
		if down {
			if !ev.Repeat {
				in.cmd, in.cmdUsed, in.withCmd = true, false, nil
			}
			return true
		}
		if in.cmdUsed {
			for _, sc := range in.withCmd {
				s.Key(sc, false)
			}
			s.Key(rdpnative.ScanControl, false)
		} else if in.cmd {
			s.Key(rdpnative.ScanWindows, true)
			s.Key(rdpnative.ScanWindows, false)
		}
		in.cmd, in.cmdUsed, in.withCmd = false, false, nil
		return true
	}
	sc, ok := rdpnative.Scancode(uint16(ev.Code))
	if !ok {
		return false
	}
	if in.cmd && down {
		if !in.cmdUsed {
			s.Key(rdpnative.ScanControl, true)
			in.cmdUsed = true
		}
		in.withCmd = append(in.withCmd, sc)
	}
	s.Key(sc, down)
	in.held = true
	return true
}
