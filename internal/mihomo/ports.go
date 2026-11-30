package mihomo

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/sshx"
	"golang.org/x/net/proxy"
)

// Ports: each comes from the system, by listening on 127.0.0.1:0 and
// closing at once, which gives a free high port (49152-65535 on Windows)
// and steers clear of the ranges Hyper-V, WSL and Docker reserve. Another
// program may take it before the kernel does: after a reload, Handshake
// proves the listener on it is the kernel's.

const loopbackIP = "127.0.0.1"

func loopbackAddr(port int) string {
	return net.JoinHostPort(loopbackIP, strconv.Itoa(port))
}

// FreePort is a free loopback port, from the system.
func FreePort() (int, error) {
	ln, err := net.Listen("tcp4", loopbackAddr(0))
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	return port, ln.Close()
}

// Handshake connects to the SOCKS5 listener at 127.0.0.1:port and logs in
// with user and password (RFC 1929): nil only when it accepts them, which
// another program's listener on the port would not.
func Handshake(ctx context.Context, port int, user, password string, timeout time.Duration) (err error) {
	if len(user) == 0 || len(user) > 255 || len(password) == 0 || len(password) > 255 {
		return errors.New("invalid SOCKS5 credentials")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp4", loopbackAddr(port))
	if err != nil {
		return err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer func() {
		stop()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
	}()

	if _, err := conn.Write([]byte{5, 1, 2}); err != nil {
		return err
	}
	var reply [2]byte
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if reply != [2]byte{5, 2} {
		return errors.New("SOCKS5 listener refused username and password authentication")
	}
	auth := make([]byte, 0, len(user)+len(password)+3)
	auth = append(auth, 1, byte(len(user)))
	auth = append(auth, user...)
	auth = append(auth, byte(len(password)))
	auth = append(auth, password...)
	if _, err := conn.Write(auth); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, reply[:]); err != nil {
		return err
	}
	if reply != [2]byte{1, 0} {
		return errors.New("SOCKS5 listener rejected credentials")
	}
	return nil
}

// SOCKS5 from x/net offers both methods when given credentials. Refuse a
// no-auth reply on the actual dial, even if an earlier probe authenticated.
type authSOCKSDialer struct{ net.Dialer }

func (d *authSOCKSDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	conn, err := d.Dialer.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return &authSOCKSConn{Conn: conn}, nil
}

type authSOCKSConn struct {
	net.Conn
	greetingBytes int
}

func (c *authSOCKSConn) Read(data []byte) (int, error) {
	n, err := c.Conn.Read(data)
	greeting := [2]byte{5, 2}
	for _, b := range data[:min(n, len(greeting)-c.greetingBytes)] {
		if b != greeting[c.greetingBytes] {
			return 0, sshx.ErrProxyAuth
		}
		c.greetingBytes++
	}
	return n, err
}

func dialSOCKSListener(ctx context.Context, port int, addr string, cred Credentials) (net.Conn, error) {
	d, err := proxy.SOCKS5("tcp4", loopbackAddr(port), &proxy.Auth{User: cred.User, Password: cred.Password}, &authSOCKSDialer{})
	if err != nil {
		return nil, err
	}
	conn, err := d.(proxy.ContextDialer).DialContext(ctx, "tcp", addr)
	if err == nil {
		return conn, nil
	}
	var op *net.OpError
	if errors.As(err, &op) {
		err = op.Err
	}
	if reason, ok := strings.CutPrefix(err.Error(), "unknown error "); ok {
		return nil, &sshx.ProxyTargetError{Addr: addr, Reason: reason}
	}
	if strings.Contains(err.Error(), "authentication failed") {
		return nil, sshx.ErrProxyAuth
	}
	return nil, err
}
