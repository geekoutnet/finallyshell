package monitor

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"finallyshell/internal/sshtest"
	"golang.org/x/crypto/ssh"
)

// Exercise the real ssh.Client.NewSession and ssh.Session.Start without
// relying on the scheduler to order cancellation and the exec request.
type runScriptTestConn struct {
	ssh.Conn
	open func() ssh.Channel
}

func (c runScriptTestConn) OpenChannel(_ string, _ []byte) (ssh.Channel, <-chan *ssh.Request, error) {
	requests := make(chan *ssh.Request)
	close(requests)
	return c.open(), requests, nil
}

type runScriptTestChannel struct {
	ssh.Channel
	closed atomic.Bool
	exec   bool
}

func (ch *runScriptTestChannel) Close() error {
	ch.closed.Store(true)
	return nil
}

func (ch *runScriptTestChannel) SendRequest(name string, _ bool, _ []byte) (bool, error) {
	ch.exec = name == "exec"
	return false, nil
}

func TestRunScriptCancelledDuringSessionOpen(t *testing.T) {
	for _, cancelBeforeOpen := range []bool{true, false} {
		name := "during open"
		if cancelBeforeOpen {
			name = "before open"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ch := &runScriptTestChannel{}
			opened := false
			conn := runScriptTestConn{open: func() ssh.Channel {
				opened = true
				cancel()
				return ch
			}}
			client := &ssh.Client{Conn: conn}
			if cancelBeforeOpen {
				cancel()
			}

			_, _, err := RunScript(ctx, client, ":")
			if !errors.Is(err, context.Canceled) {
				t.Errorf("RunScript error = %v, want context.Canceled", err)
			}
			if opened == cancelBeforeOpen || ch.closed.Load() != opened || ch.exec {
				t.Errorf("opened = %v, closed = %v, sent exec = %v", opened, ch.closed.Load(), ch.exec)
			}
		})
	}
}

// TestRunScriptHangs keeps polling when the stats script never ends, as
// on a server where df hangs on a stale mount: each read gives up after
// its timeout and the next one starts.
func TestRunScriptHangs(t *testing.T) {
	srv := sshtest.Start(t)
	srv.HangExec()
	client := srv.Dial(t)
	ctx, cancel := context.WithCancel(context.Background())
	var published atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		run(ctx, client, 10*time.Millisecond, 50*time.Millisecond, func(Stats) { published.Add(1) })
	}()
	deadline := time.Now().Add(3 * time.Second)
	for published.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("%d stats in 3 s with the script hanging", published.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not end with its context")
	}
}
