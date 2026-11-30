package mihomo

import (
	"context"
	"net"
	"time"

	"finallyshell/internal/config"
)

// Runtime runs the kernel for the whole app. One goroutine does all its
// work in order: starting and stopping the process, opening and closing
// listeners, reloads (changes within ReloadDelay are one reload), delay
// tests. Callers on the UI thread never wait for it: they get results by
// callback or from Dial, which runs on a connecting goroutine.
//
// Lifecycle: the process starts when a node is first dialed or tested.
// A node's listener opens when it is first dialed and stays while a
// connection through it is open, and for ListenerLinger after the last
// closes. With no listener and no test for IdleStop, the process stops
// and its configuration file is deleted. A process that ends on its own
// is not restarted: the connections through it end, and the next dial
// starts it again.

const (
	ReloadDelay    = 200 * time.Millisecond
	ListenerLinger = 60 * time.Second
	IdleStop       = 5 * time.Minute
	StartTimeout   = 10 * time.Second
	// PortRetries is how many ports a listener tries before ErrNoPort.
	PortRetries = 3
)

// Options are what a Runtime needs.
type Options struct {
	Kernel *Kernel
	// WorkDir is the process's folder: config.MihomoDir()/run.
	WorkDir string
	// Nodes is the node library as it is now: a copy the Runtime keeps
	// until Update gives another. Called on the Runtime's goroutine, so
	// it must not touch app state: the app passes a snapshot.
	Nodes []*config.MihomoNode
	// TestURL and TestTimeout are delay tests'.
	TestURL     string
	TestTimeout time.Duration
	// OnExit is called, on the Runtime's goroutine, when the process ends
	// on its own, with the error (an *ExitError).
	OnExit func(error)
}

// Runtime is the app's kernel.
type Runtime struct {
	opts Options
}

// New is a Runtime that has not started the process yet.
func New(opts Options) *Runtime {
	return &Runtime{opts: opts}
}

// Dial opens a connection to addr (host:port) through the node with the
// ID: it starts the process and opens the node's listener as needed,
// then dials the listener with SOCKS5 and this run's credentials.
// Closing the connection releases the node. ErrNodeMissing or ErrNodeGone
// for a node the library does not offer; never a direct connection.
func (r *Runtime) Dial(ctx context.Context, nodeID, addr string, timeout time.Duration) (net.Conn, error) {
	return nil, ErrNotImplemented
}

// Delay tests the node with the ID through the API, without a listener,
// starting the process as needed.
func (r *Runtime) Delay(ctx context.Context, nodeID string) (time.Duration, error) {
	return 0, ErrNotImplemented
}

// Update replaces the node library, and the test settings, and reloads
// the running process if anything it runs changed. Nodes that are no
// longer in nodes but have connections open stay in the process until
// those close, unless Forget removed them.
func (r *Runtime) Update(nodes []*config.MihomoNode, testURL string, testTimeout time.Duration) {}

// Forget is deleting the nodes with the IDs: it closes every connection
// open through them now, refuses new ones (ErrNodeMissing), and removes
// them from the process, unlike a node a refresh no longer has. It
// returns when the connections are closed.
func (r *Runtime) Forget(ids ...string) {}

// InUse are the IDs of the nodes with connections open now.
func (r *Runtime) InUse() []string { return nil }

// Running reports whether the process runs.
func (r *Runtime) Running() bool { return false }

// Close stops the process and closes every connection through it.
func (r *Runtime) Close() {}
