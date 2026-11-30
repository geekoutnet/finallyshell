package mihomo

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/sshtest"

	"golang.org/x/crypto/ssh"
)

// TestEndToEndSSHThroughNodes runs the production Runtime (New, the real
// kernel backend) with the pinned kernel: two SSH sessions to an sshtest
// server, each through its own node (a local SOCKS5 server standing in for
// a proxy server), on two listeners of one process. Forgetting one node
// closes its session only. Set FINALLYSHELL_MIHOMO_TEST_EXE to the pinned
// executable to run it.
func TestEndToEndSSHThroughNodes(t *testing.T) {
	exe := os.Getenv("FINALLYSHELL_MIHOMO_TEST_EXE")
	if exe == "" {
		t.Skip("set FINALLYSHELL_MIHOMO_TEST_EXE to run with the pinned binary")
	}
	srv := sshtest.Start(t)
	target := net.JoinHostPort(srv.Host, strconv.Itoa(srv.Port))
	a, aSeen := startCountingSOCKS(t)
	b, bSeen := startCountingSOCKS(t)
	nodes := []*config.MihomoNode{
		{ID: "n-a", Name: "A", Type: "socks5", Proxy: a},
		{ID: "n-b", Name: "B", Type: "socks5", Proxy: b},
	}
	work := t.TempDir()
	r := New(Options{
		Kernel:  &Kernel{Dir: filepath.Join(work, "kernel"), GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Local: exe},
		WorkDir: filepath.Join(work, "run"),
		Nodes:   nodes,
		TestURL: "http://" + target, TestTimeout: 3 * time.Second,
	})
	t.Cleanup(r.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ca := sshThrough(t, ctx, r, "n-a", target)
	cb := sshThrough(t, ctx, r, "n-b", target)
	if aSeen.Load() != 1 || bSeen.Load() != 1 {
		t.Fatalf("each node should carry one connection: a %d, b %d", aSeen.Load(), bSeen.Load())
	}
	if got := r.InUse(); len(got) != 2 {
		t.Fatalf("in use: %v", got)
	}
	cfg, err := os.ReadFile(filepath.Join(work, "run", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("config: %d bytes, process running %v", len(cfg), r.Running())

	// Deleting node A ends its session and only its session.
	r.Forget("n-a")
	waitClosed(t, ca)
	if _, _, err := cb.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatalf("session through B ended with A: %v", err)
	}
	if _, err := r.Dial(ctx, "n-a", target, 5*time.Second); err == nil {
		t.Fatal("a forgotten node dialed")
	}
	cb.Close()
}

func sshThrough(t *testing.T, ctx context.Context, r *Runtime, node, target string) *ssh.Client {
	t.Helper()
	conn, err := r.Dial(ctx, node, target, 10*time.Second)
	if err != nil {
		t.Fatalf("dial through %s: %v", node, err)
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, target, &ssh.ClientConfig{
		User: "test", Auth: []ssh.AuthMethod{ssh.Password(sshtest.Password)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 10 * time.Second,
	})
	if err != nil {
		conn.Close()
		t.Fatalf("ssh through %s: %v", node, err)
	}
	client := ssh.NewClient(c, chans, reqs)
	if _, _, err := client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
		t.Fatalf("keepalive through %s: %v", node, err)
	}
	return client
}

func waitClosed(t *testing.T, c *ssh.Client) {
	t.Helper()
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("session through the forgotten node is still open")
	}
}

// startCountingSOCKS is a no-auth SOCKS5 server for CONNECT, counting the
// connections it carries, as a node's proxy server.
func startCountingSOCKS(t *testing.T) (map[string]any, *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var seen atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				var h [4]byte
				if _, err := io.ReadFull(c, h[:2]); err != nil || h[0] != 5 {
					return
				}
				io.CopyN(io.Discard, c, int64(h[1]))
				c.Write([]byte{5, 0})
				if _, err := io.ReadFull(c, h[:]); err != nil || h[1] != 1 {
					return
				}
				var host string
				switch h[3] {
				case 1:
					ip := make(net.IP, 4)
					io.ReadFull(c, ip)
					host = ip.String()
				case 3:
					io.ReadFull(c, h[:1])
					name := make([]byte, h[0])
					io.ReadFull(c, name)
					host = string(name)
				default:
					return
				}
				io.ReadFull(c, h[:2])
				up, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(int(h[0])<<8|int(h[1]))), 5*time.Second)
				if err != nil {
					c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
					return
				}
				defer up.Close()
				seen.Add(1)
				c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
				go io.Copy(up, c)
				io.Copy(c, up)
			}()
		}
	}()
	return map[string]any{"type": "socks5", "server": "127.0.0.1", "port": ln.Addr().(*net.TCPAddr).Port}, &seen
}
