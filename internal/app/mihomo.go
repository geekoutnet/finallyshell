package app

// The Mihomo node library and kernel in the app: state shared by the
// Mihomo window (mihomo_mgr.go, mihomo_import.go: subscriptions, import
// preview, refresh, delay tests, deleting) and the connection editor's
// node choice and connecting (editor_proxy.go, mihomo_connect.go). The
// library is config.MihomoStore, in mihomo.json, not synced; the kernel
// is a mihomo.Runtime, started on first use. See
// docs/superpowers/specs/2026-11-30-mihomo-design.md.

import (
	"context"
	"net"
	"path/filepath"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
)

// mihomoState is the app's Mihomo library and kernel.
type mihomoState struct {
	// store is the library, as loaded and saved on the UI thread; loadErr
	// why loading failed.
	store   *config.MihomoStore
	loadErr error
	// kernel finds and installs the kernel; runtime runs it, nil until
	// first needed (mihomoRuntime).
	kernel  *mihomo.Kernel
	runtime *mihomo.Runtime
	// dial replaces the runtime's Dial in tests.
	dial func(ctx context.Context, nodeID, addr string, timeout time.Duration) (net.Conn, error)
	// saveStore writes the library: config.SaveMihomo, replaced in tests.
	saveStore func(*config.MihomoStore) error

	// mgr is the Mihomo window's state (mihomo_mgr.go).
	mgr mihomoMgrState
}

// initMihomo loads the library. The kernel does not start.
func (a *App) initMihomo() {
	m := &a.mihomo
	m.store, m.loadErr = config.LoadMihomo()
	if m.store == nil {
		m.store = config.NewMihomoStore()
	}
	if m.saveStore == nil {
		m.saveStore = config.SaveMihomo
	}
	m.kernel = mihomo.NewKernel(filepath.Join(config.MihomoDir(), "kernel"))
	m.kernel.Local = m.store.Settings.LocalKernel
}

// mihomoNodes is a copy of the library's nodes for the runtime, which
// reads it on its own goroutine.
func (a *App) mihomoNodes() []*config.MihomoNode {
	nodes := make([]*config.MihomoNode, len(a.mihomo.store.Nodes))
	for i, n := range a.mihomo.store.Nodes {
		nodes[i] = n.Clone()
	}
	return nodes
}

// mihomoRuntime is the kernel's runtime, made on first use. UI thread.
func (a *App) mihomoRuntime() *mihomo.Runtime {
	m := &a.mihomo
	if m.runtime == nil {
		s := m.store.Settings
		m.runtime = mihomo.New(mihomo.Options{
			Kernel:      m.kernel,
			WorkDir:     filepath.Join(config.MihomoDir(), "run"),
			Nodes:       a.mihomoNodes(),
			TestURL:     s.TestURLOrDefault(),
			TestTimeout: s.TestTimeoutOrDefault(),
			OnExit:      func(err error) { a.post(func() { a.mihomoExited(err) }) },
		})
	}
	return m.runtime
}

// mihomoDialer is what sshx.Options.DialNode calls, for the connecting
// goroutine: the runtime is made here, on the UI thread, so the
// goroutine only calls it.
func (a *App) mihomoDialer() func(ctx context.Context, nodeID, addr string, timeout time.Duration) (net.Conn, error) {
	if a.mihomo.dial != nil {
		return a.mihomo.dial
	}
	return a.mihomoRuntime().Dial
}

// saveMihomo writes the library and gives the runtime the nodes as they
// are now. UI thread.
func (a *App) saveMihomo() error {
	m := &a.mihomo
	m.kernel.Local = m.store.Settings.LocalKernel
	if m.runtime != nil {
		s := m.store.Settings
		m.runtime.Update(a.mihomoNodes(), s.TestURLOrDefault(), s.TestTimeoutOrDefault())
	}
	return m.saveStore(m.store)
}

// mihomoExited is the kernel ending on its own: the sessions through it
// end as their connections close; the next connection starts it again.
// The Mihomo window shows err and the process's log (mihomo_mgr.go).
func (a *App) mihomoExited(err error) {
	a.mihomo.mgr.exitErr = err
	a.redraw()
}

// mihomoNodeLabel is how a node is shown in lists: "name · source".
func (a *App) mihomoNodeLabel(n *config.MihomoNode) string {
	if s := a.mihomo.store.Source(n.Source); s != nil && s.Name != "" {
		return n.Name + " · " + s.Name
	}
	return n.Name
}

// closeMihomo stops the kernel as the app quits.
func (a *App) closeMihomo() {
	if a.mihomo.runtime != nil {
		a.mihomo.runtime.Close()
	}
}
