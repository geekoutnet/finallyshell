package app

// The built-in Remote Desktop client: a window of the app's own shows the
// remote desktop through internal/rdpnative (IronRDP), so that macOS, which
// has no Remote Desktop client, needs no other app. Which client opens a
// host is the app's choice (rdpBuiltin); launchRDP comes here after the
// passwords, the SSH tunnel or the proxy, as for the system's client.
//
// One goroutine a window connects, waits for the user to trust the
// server's certificate when it is new or changed, logs in, and then polls
// the session: it copies the picture into a buffer of its own and hands it
// to the window with PostWindow, which redraws that window alone. The UI
// thread queues input on the session, which is safe from any thread.

import (
	"encoding/hex"
	"errors"
	"image"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/rdp"
	"finallyshell/internal/rdpnative"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// rdpPhase is where a built-in client's window is.
type rdpPhase int

const (
	rdpConnecting rdpPhase = iota
	rdpTrusting            // the certificate waits for the user
	rdpLoggingIn
	rdpActive
	rdpEnded
)

// rdpWin is a window of the built-in client. Its fields are the UI
// thread's but those marked otherwise.
type rdpWin struct {
	a    *App
	host *config.Host // the saved host, as it was opened
	// req is what the client connects to: req.Host's address is the
	// local forward of an SSH tunnel or a proxy, if any, which stops,
	// with stopTunnel, as the window closes.
	req        rdp.Request
	stopTunnel func()
	kind       WindowKind
	install    *freeRDPHelp

	phase rdpPhase
	err   string // why it ended, "" for no error
	// cert is the server's certificate while it waits for the user, and
	// certOld the one trusted before when it differs; trust takes the
	// answer.
	cert    string
	certOld string
	trust   chan bool

	// sess is the session from login on, which the goroutine polls and
	// closes; stop closes as the window closes or reconnects.
	sess *rdpnative.Session
	stop chan struct{}

	// The picture: bitmap shows shown, of the desktop's size dw×dh; the
	// goroutine fills the buffers of free, and posted tells it one is on
	// its way to the window (both shared with the goroutine).
	bitmap *ui.Bitmap
	shown  *image.RGBA
	dw, dh int
	free   chan *image.RGBA
	posted atomic.Bool

	input rdpInput
	// The size the view would have the desktop, from when, and the last
	// asked of the server.
	want, asked [2]int
	wantAt      time.Time
	viewSize    [2]float32
	// remoteClip is text copied on the server, for the view to put on the
	// clipboard; localClip the text last offered to the server.
	remoteClip    string
	remoteClipNew bool
	localClip     string
	active        bool // the window had the keyboard in the last frame
}

// rdpWindowKind is the window of the built-in client of the host with id.
func rdpWindowKind(id string) WindowKind { return WindowKind("rdp/" + id) }

// rdpBarHeight is the height of the window's bar above the desktop.
const rdpBarHeight = 34

// openBuiltinRDP opens h, whose client connects as req says, in a window of
// the built-in client, or brings its window to the front: one window a host.
func (a *App) openBuiltinRDP(h *config.Host, req rdp.Request, stopTunnel func(), install *freeRDPHelp) {
	fail := func(err error) {
		if stopTunnel != nil {
			stopTunnel()
		}
		a.rdpFailed(h, err)
	}
	if w := a.rdpWins[h.ID]; w != nil {
		if stopTunnel != nil {
			stopTunnel()
		}
		if install != nil {
			w.install = install
			a.plat.PostWindow(w.kind, func() {})
		}
		a.plat.FocusWindow(w.kind)
		return
	}
	if err := rdpAvailable(); err != nil {
		fail(errors.New(locales.RdpBuiltinNoLibrary()))
		return
	}
	if strings.TrimSpace(h.User) == "" {
		fail(errors.New(locales.RdpBuiltinNeedUser()))
		return
	}
	if config.RDPOf(h).UsesGateway() && config.RDPOf(h).SSHHostID == "" {
		fail(errors.New(locales.RdpBuiltinNoGateway()))
		return
	}
	w := &rdpWin{a: a, host: h.Clone(), req: req, stopTunnel: stopTunnel, kind: rdpWindowKind(h.ID), install: install}
	a.rdpWins[h.ID] = w
	r := config.RDPOf(h)
	width, height := 1280, 800
	if r.Windowed && r.Width > 0 && r.Height > 0 {
		width, height = r.Width, r.Height
	}
	w.want = [2]int{width, height}
	a.openWindow(WindowSpec{
		Kind:      w.kind,
		Title:     func() string { return locales.RdpBuiltinTitle(w.host.Title()) },
		Width:     width,
		Height:    height + rdpBarHeight,
		MinWidth:  480,
		MinHeight: 320,
		// Escape, Cmd+W and the rest go to the remote desktop.
		OwnKeys: true,
		Closed:  w.closed,
	}, w.view)
	if !r.Windowed {
		a.plat.SetWindowFullScreen(w.kind, true)
	}
	a.notify(locales.RdpBuiltinOpening(h.Title()))
	w.connect()
}

// closed ends the session as the window closes.
func (w *rdpWin) closed() {
	if w.a.rdpWins[w.host.ID] == w {
		delete(w.a.rdpWins, w.host.ID)
	}
	w.end()
	if w.stopTunnel != nil {
		w.stopTunnel()
		w.stopTunnel = nil
	}
}

// end stops the goroutine of the connection, which closes its session.
func (w *rdpWin) end() {
	if w.stop != nil {
		close(w.stop)
		w.stop = nil
	}
	if w.trust != nil {
		w.trust <- false
		w.trust = nil
	}
	w.sess = nil
}

// connect connects, again after the session ended, on a goroutine.
func (w *rdpWin) connect() {
	w.end()
	w.phase, w.err, w.cert, w.certOld = rdpConnecting, "", "", ""
	w.asked = [2]int{}
	stop := make(chan struct{})
	free := make(chan *image.RGBA, 2)
	w.stop, w.free = stop, free
	w.posted.Store(false)
	r := config.RDPOf(w.host)
	h := w.req.Host
	name, _ := os.Hostname()
	opts := rdpnative.Options{
		Host:       h.Addr,
		Port:       h.PortOr22(),
		User:       strings.TrimSpace(w.host.User),
		Domain:     strings.TrimSpace(r.Domain),
		Password:   w.req.Password,
		Width:      w.want[0],
		Height:     w.want[1],
		ClientName: name,
		Clipboard:  !r.NoClipboard,
		NoNLA:      r.NoNLA,
		Timeout:    15 * time.Second,
		// Program and ProgramFolder, with the editor's names.
		Program:       strings.TrimSpace(r.Program),
		ProgramFolder: strings.TrimSpace(r.ProgramFolder),
	}
	post := w.a.post
	useOpenH264 := w.a.settings.RDPUseOpenH264
	go func() {
		if useOpenH264 {
			opts.OpenH264 = rdpnative.OpenH264Path()
		}
		s, err := rdpnative.Connect(opts)
		if err != nil {
			post(func() { w.failed(stop, err) })
			return
		}
		sum := s.CertSHA256()
		answer := make(chan bool, 1)
		post(func() { w.checkCert(stop, hex.EncodeToString(sum[:]), answer) })
		select {
		case ok := <-answer:
			if !ok {
				s.Close()
				return
			}
		case <-stop:
			s.Close()
			return
		}
		post(func() {
			if w.stop == stop {
				w.phase = rdpLoggingIn
			}
		})
		if err := s.Login(); err != nil {
			s.Close()
			post(func() { w.failed(stop, err) })
			return
		}
		post(func() { w.loggedIn(stop, s) })
		w.poll(s, stop, free)
	}()
}

// failed shows err, unless the window reconnected or closed since.
func (w *rdpWin) failed(stop chan struct{}, err error) {
	if w.stop != stop {
		return
	}
	w.phase, w.err = rdpEnded, err.Error()
}

// certAddr is the address a certificate is trusted for: the saved host's,
// not that of a tunnel to it.
func (w *rdpWin) certAddr() string { return hostPort(w.host.Addr, w.host.PortOr22()) }

// checkCert lets the session log in when the certificate is the one
// trusted for the host's address, and else asks the user.
func (w *rdpWin) checkCert(stop chan struct{}, sum string, answer chan bool) {
	if w.stop != stop {
		answer <- false
		return
	}
	r := config.RDPOf(w.savedHost())
	if r.CertAddr == w.certAddr() && strings.EqualFold(r.CertSHA256, sum) {
		answer <- true
		return
	}
	w.phase, w.cert, w.trust = rdpTrusting, sum, answer
	if r.CertAddr == w.certAddr() && r.CertSHA256 != "" {
		w.certOld = r.CertSHA256
	}
}

// savedHost is the host as saved now, or as it was opened when it is gone.
func (w *rdpWin) savedHost() *config.Host {
	if h := w.a.hosts.Host(w.host.ID); h != nil {
		return h
	}
	return w.host
}

// trusted keeps the certificate the user trusted and lets the session log
// in.
func (w *rdpWin) trusted() {
	if w.trust == nil {
		return
	}
	if h := w.a.hosts.Host(w.host.ID); h != nil {
		if h.RDP == nil {
			h.RDP = &config.RDPConfig{}
		}
		h.RDP.CertAddr, h.RDP.CertSHA256 = w.certAddr(), w.cert
		w.a.saveHosts(w.a.hosts)
	}
	w.trust <- true
	w.trust, w.phase = nil, rdpConnecting
}

// loggedIn shows the session that logged in.
func (w *rdpWin) loggedIn(stop chan struct{}, s *rdpnative.Session) {
	if w.stop != stop {
		return
	}
	w.sess, w.phase = s, rdpActive
	w.dw, w.dh = s.Size()
	w.asked = [2]int{w.dw, w.dh}
	w.a.loggedIn(w.host)
	w.a.noteConnected(w.host)
}

// poll runs the session until it ends or stop closes, on the goroutine.
func (w *rdpWin) poll(s *rdpnative.Session, stop chan struct{}, free chan *image.RGBA) {
	defer s.Close()
	dw, dh := s.Size()
	work := image.NewRGBA(image.Rect(0, 0, dw, dh))
	dirty := false
	for {
		select {
		case <-stop:
			return
		default:
		}
		ev, err := s.Poll(10 * time.Millisecond)
		if err != nil {
			w.a.post(func() { w.failed(stop, err) })
			return
		}
		if ev&rdpnative.Resized != 0 {
			dw, dh = s.Size()
			work = image.NewRGBA(image.Rect(0, 0, dw, dh))
			dirty = true
		}
		if ev&rdpnative.Updated != 0 {
			if _, err := s.Copy(work); err == nil {
				dirty = true
			}
		}
		if ev&rdpnative.Clipboard != 0 {
			if text, ok := s.RemoteClipboard(); ok {
				w.a.plat.PostWindow(w.kind, func() { w.remoteClip, w.remoteClipNew = text, true })
			}
		}
		if ev&rdpnative.Ended != 0 {
			reason := s.EndReason()
			w.a.post(func() { w.failed(stop, errors.New(reason)) })
			return
		}
		if dirty && !w.posted.Load() {
			buf := rdpBuffer(free, dw, dh)
			copy(buf.Pix, work.Pix)
			dirty = false
			w.posted.Store(true)
			w.a.plat.PostWindow(w.kind, func() { w.show(stop, buf) })
		}
	}
}

// rdpBuffer is a picture of width×height for the window, one of free, which
// the window is done with, when it has one.
func rdpBuffer(free chan *image.RGBA, width, height int) *image.RGBA {
	for {
		select {
		case b := <-free:
			if b.Rect.Dx() == width && b.Rect.Dy() == height {
				return b
			}
		default:
			return image.NewRGBA(image.Rect(0, 0, width, height))
		}
	}
}

// show makes buf the picture shown, and gives the one it replaces back to
// the goroutine.
func (w *rdpWin) show(stop chan struct{}, buf *image.RGBA) {
	defer w.posted.Store(false)
	if w.stop != stop {
		return
	}
	if w.bitmap == nil {
		w.bitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 1, 1)))
	}
	w.bitmap.Update(buf)
	prev := w.shown
	w.shown, w.dw, w.dh = buf, buf.Rect.Dx(), buf.Rect.Dy()
	if prev != nil {
		select {
		case w.free <- prev:
		default:
		}
	}
}

// resizeTo asks the server for a desktop of the size the view shows, once
// the window has kept it for a moment, as a drag resizes it many times.
func (w *rdpWin) resizeTo(width, height int) {
	if w.sess == nil || config.RDPOf(w.host).NoDynamicResolution || width < 200 || height < 200 {
		return
	}
	size := [2]int{width &^ 1, height}
	if size != w.want {
		w.want, w.wantAt = size, time.Now()
		kind := w.kind
		time.AfterFunc(400*time.Millisecond, func() { w.a.plat.PostWindow(kind, func() {}) })
		return
	}
	if size != w.asked && time.Since(w.wantAt) >= 350*time.Millisecond {
		w.asked = size
		w.sess.Resize(size[0], size[1])
	}
}

// fullScreen tells whether the window fills the screen.
func (w *rdpWin) fullScreen() bool { return w.a.plat.IsWindowFullScreen(w.kind) }

// ctrlAltDel sends Ctrl+Alt+Del, which the system here keeps.
func (w *rdpWin) ctrlAltDel() {
	s := w.sess
	if s == nil {
		return
	}
	s.Key(rdpnative.ScanControl, true)
	s.Key(rdpnative.ScanAlt, true)
	s.Key(rdpnative.ScanDelete, true)
	s.Key(rdpnative.ScanDelete, false)
	s.Key(rdpnative.ScanAlt, false)
	s.Key(rdpnative.ScanControl, false)
}

// rdpBuiltin tells whether h opens with the built-in client, as no one
// chooses: on macOS and Linux, unless h uses what only the system's client
// has (config.RDPConfig.NeedsSystemClient), and when the app has the
// library. Windows has mstsc, with everything; there, and when the system
// client is not installed elsewhere, the built-in client is its stand-in
// (launchRDP).
func rdpBuiltin(h *config.Host) bool {
	return rdpGOOS != "windows" && !config.RDPOf(h).NeedsSystemClient() && rdpAvailable() == nil
}

// rdpAvailable loads the built-in client's library; tests replace it.
var rdpAvailable = rdpnative.Available

// rdpMacShortcuts tells whether Cmd with a key is sent as Ctrl with it, as
// Windows App does on macOS.
var rdpMacShortcuts = runtime.GOOS == "darwin"
