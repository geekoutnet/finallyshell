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
	"sync"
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
	// Dialers may outlive a frame or the runtime they first saw. The
	// kernel selection and the current route guard are shared with them.
	mu         sync.Mutex
	checkLocal func() error
	kernelUse  sync.RWMutex // dials share it; changing the executable takes it exclusively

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
	m.mgr.life, m.mgr.stop = context.WithCancel(context.Background())
	m.checkLocal = mihomoLocalKernelCheck(m.mgr.life, m.kernel.Local)
	a.scheduleMihomoRefresh()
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
		runtime := mihomo.New(mihomo.Options{
			Kernel:      m.kernel,
			WorkDir:     filepath.Join(config.MihomoDir(), "run"),
			Nodes:       a.mihomoNodes(),
			TestURL:     s.TestURLOrDefault(),
			TestTimeout: s.TestTimeoutOrDefault(),
			OnExit:      func(err error) { a.post(func() { a.mihomoExited(err) }) },
		})
		m.mu.Lock()
		m.runtime = runtime
		m.mu.Unlock()
	}
	return m.runtime
}

// mihomoDialer is what sshx.Options.DialNode calls, for the connecting
// goroutine: the runtime is made here, on the UI thread, so the
// goroutine only calls it.
func (a *App) mihomoDialer() func(ctx context.Context, nodeID, addr string, timeout time.Duration) (net.Conn, error) {
	m := &a.mihomo
	dial := m.dial
	if dial == nil {
		a.mihomoRuntime()
	}
	return func(ctx context.Context, nodeID, addr string, timeout time.Duration) (net.Conn, error) {
		if !m.kernelUse.TryRLock() {
			return nil, mihomo.ErrBusy
		}
		defer m.kernelUse.RUnlock()
		m.mu.Lock()
		_, deleting := m.mgr.blocked[nodeID]
		check, runtime := m.checkLocal, m.runtime
		m.mu.Unlock()
		if deleting {
			return nil, mihomo.ErrNodeMissing
		}
		if dial != nil {
			return dial(ctx, nodeID, addr, timeout)
		}
		if err := mihomoCheckSelectedKernel(check); err != nil {
			return nil, err
		}
		return runtime.Dial(ctx, nodeID, addr, timeout)
	}
}

// saveMihomo writes the library and gives the runtime the nodes as they
// are now. UI thread.
func (a *App) saveMihomo() error {
	m := &a.mihomo
	if err := m.saveStore(m.store); err != nil {
		return err
	}
	if path := m.store.Settings.LocalKernel; path != m.kernel.Local {
		m.mu.Lock()
		// A runtime keeps its Kernel pointer, including during startup.
		// Changing the selected executable creates a fresh immutable kernel.
		m.kernel = mihomo.NewKernel(m.kernel.Dir)
		m.kernel.Local = path
		m.checkLocal = mihomoLocalKernelCheck(m.mgr.life, path)
		m.runtime = nil
		m.mu.Unlock()
		a.mihomoRuntime()
	}
	if m.runtime != nil {
		s := m.store.Settings
		mihomoRuntimeUpdate(m.runtime, a.mihomoNodes(), s.TestURLOrDefault(), s.TestTimeoutOrDefault())
	}
	return nil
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
	m := &a.mihomo
	if m.mgr.life.Err() != nil {
		return
	}
	m.mgr.stop()
	if e := m.mgr.importing; e != nil {
		a.stopMihomoPreviewTests(e)
	}
	if m.mgr.refreshTicker != nil {
		m.mgr.refreshTicker.Stop()
		m.mgr.refreshTicker = nil
	}
	for id := range m.mgr.refresh {
		a.cancelMihomoRefresh(id)
	}
	if m.runtime != nil {
		mihomoRuntimeClose(m.runtime)
	}
}
