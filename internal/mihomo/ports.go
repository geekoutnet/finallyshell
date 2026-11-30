package mihomo

import (
	"context"
	"time"
)

// Ports: each comes from the system, by listening on 127.0.0.1:0 and
// closing at once, which gives a free high port (49152-65535 on Windows)
// and steers clear of the ranges Hyper-V, WSL and Docker reserve. Another
// program may take it before the kernel does: after a reload, Handshake
// proves the listener on it is the kernel's.

// FreePort is a free loopback port, from the system.
func FreePort() (int, error) {
	return 0, ErrNotImplemented
}

// Handshake connects to the SOCKS5 listener at 127.0.0.1:port and logs in
// with user and password (RFC 1929): nil only when it accepts them, which
// another program's listener on the port would not.
func Handshake(ctx context.Context, port int, user, password string, timeout time.Duration) error {
	return ErrNotImplemented
}
