package app

// Remote Desktop through a proxy: a SOCKS or HTTP proxy of the host's
// (the editor's Proxy page), as FinalShell has. The system's client
// cannot use one, so the app listens on a port of this computer and
// carries each connection the client makes there through the proxy to
// the host; the client is given that port, as for an SSH tunnel
// (rdp_ssh.go). The forward stops once the client exits.

import (
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/rdp"
	"finallyshell/internal/sshx"
	"finallyshell/locales"
)

// rdpProxyTimeout is how long reaching the host through the proxy takes
// at most, for each connection the client makes.
const rdpProxyTimeout = 15 * time.Second

// usesRDPProxy says whether h, a Remote Desktop host, connects through a
// proxy of its own: a SOCKS or HTTP one. Its SSH tunnel, when it has
// one, goes first; a jump host is the SSH tunnel's to do.
func usesRDPProxy(h *config.Host) bool {
	p := config.ProxyOf(h)
	return h.IsRDP() && p != nil && p.Kind != config.ProxyJump && p.Kind != config.ProxyMihomo && config.RDPOf(h).SSHHostID == ""
}

// openRDPThroughProxy opens h, a Remote Desktop host with a proxy, once
// its passwords are known: it reaches the host through the proxy once,
// to say what is wrong before the client starts, then forwards a port of
// this computer through the proxy and starts the client on it. A proxy
// refusing its password asks for it again.
func (a *App) openRDPThroughProxy(h *config.Host) {
	if config.RDPOf(h).UsesGateway() {
		a.rdpFailed(h, errors.New(locales.RdpProxyNoGateway()))
		return
	}
	p := *config.ProxyOf(h)
	password := ""
	if usesProxyPassword(h) {
		password = a.proxySecrets()[proxySecretKey(h.ID)]
	}
	target := hostPort(strings.TrimSpace(h.Addr), h.PortOr22())
	dial := func() (net.Conn, error) { return sshx.DialProxy(&p, password, target, rdpProxyTimeout) }
	req := rdp.Request{Host: h.Clone(), Password: a.passwords[h.ID]}
	a.notify(locales.RdpProxyConnecting(sshx.ProxyAddr(&p)))
	go func() {
		probe, err := dial()
		var forward *rdpForward
		if err == nil {
			probe.Close()
			forward, err = startRDPForward(dial)
		}
		a.post(func() {
			if err == nil {
				a.launchRDP(h, rdp.WithLocalForward(req, forward.port()), forward.stop)
				return
			}
			if errors.Is(err, sshx.ErrProxyAuth) && usesProxyPassword(h) && !a.pwOpen {
				need := proxyNeed(h, h)
				delete(a.secrets.untried, need.key)
				a.forgetSecret(need)
				a.secrets.markRead(need.store)
				a.askSecret(need, func() { a.openRDP(h) })
				a.pwErr = err
				return
			}
			a.rdpFailed(h, errors.New(locales.RdpProxyFailed(describeError(err))))
		})
	}()
}

// rdpForward listens on a port of this computer and carries each
// connection made there to what dial connects to.
type rdpForward struct {
	listener net.Listener
	mu       sync.Mutex
	conns    map[net.Conn]bool // open, both ends; nil once stopped
}

// startRDPForward starts a forward to what dial connects to, on a port
// of the loopback address.
func startRDPForward(dial func() (net.Conn, error)) (*rdpForward, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort(config.LoopbackHost, "0"))
	if err != nil {
		return nil, err
	}
	f := &rdpForward{listener: listener, conns: map[net.Conn]bool{}}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go f.carry(conn, dial)
		}
	}()
	return f, nil
}

// port is the port the forward listens on.
func (f *rdpForward) port() int { return f.listener.Addr().(*net.TCPAddr).Port }

// keep notes conn as open, closing it instead once the forward stopped.
func (f *rdpForward) keep(conn net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conns == nil {
		conn.Close()
		return false
	}
	f.conns[conn] = true
	return true
}

// drop closes conn, which is no longer open.
func (f *rdpForward) drop(conn net.Conn) {
	f.mu.Lock()
	if f.conns != nil {
		delete(f.conns, conn)
	}
	f.mu.Unlock()
	conn.Close()
}

// carry copies between local, a connection of the client's, and the host
// dial reaches, until either end closes.
func (f *rdpForward) carry(local net.Conn, dial func() (net.Conn, error)) {
	if !f.keep(local) {
		return
	}
	defer f.drop(local)
	remote, err := dial()
	if err != nil || !f.keep(remote) {
		return
	}
	defer f.drop(remote)
	done := make(chan struct{}, 2)
	copyTo := func(dst, src net.Conn) {
		io.Copy(dst, src)
		done <- struct{}{}
	}
	go copyTo(remote, local)
	go copyTo(local, remote)
	<-done
}

// stop stops listening and closes the connections open.
func (f *rdpForward) stop() {
	f.listener.Close()
	f.mu.Lock()
	conns := f.conns
	f.conns = nil
	f.mu.Unlock()
	for conn := range conns {
		conn.Close()
	}
}
