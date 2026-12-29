package app

import (
	"context"
	"net"
	"syscall"
	"testing"

	"finallyshell/internal/config"
	"finallyshell/internal/sshtest"
	"finallyshell/internal/sshx"
	"finallyshell/locales"
)

// A port Windows refuses, error 10013 as for the ranges it reserves, is
// said so in the language shown rather than in Windows' words.
func TestTunnelPortForbidden(t *testing.T) {
	const exclusive = ^syscall.SO_REUSEADDR // SO_EXCLUSIVEADDRUSE
	held := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) (err error) {
		c.Control(func(fd uintptr) {
			err = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, exclusive, 1)
		})
		return err
	}}
	ln, err := held.Listen(context.Background(), "tcp4", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	client := sshtest.Start(t).Dial(t)
	defer client.Close()
	spec := config.Tunnel{Kind: config.TunnelLocal, ListenPort: ln.Addr().(*net.TCPAddr).Port, TargetHost: "127.0.0.1", TargetPort: 80}
	_, err = sshx.StartTunnel(client, spec, nil)
	if got := describeTunnelError(err); got != locales.ErrTunnelForbidden(spec.ListenAddr()) {
		t.Fatalf("%q for %v", got, err)
	}
	if got := describeTunnelError(tunnelForwardError(err, []string{"0"})); got == "" || got == describeTunnelError(sshx.ErrConnectionClosed) {
		t.Fatalf("scrubbed: %q", got)
	}
}
