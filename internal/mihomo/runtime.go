package mihomo

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"time"

	"finallyshell/internal/config"
)

// Runtime runs the kernel for the whole app. One goroutine owns the
// process, listeners, and configuration. Dial and Delay do their network
// requests concurrently after obtaining a reference from that goroutine.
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
	PortRetries          = 3
	listenerProbeTimeout = time.Second
)

// Options are what a Runtime needs.
type Options struct {
	Kernel *Kernel
	// WorkDir is the process's folder: config.MihomoDir()/run.
	WorkDir string
	// Nodes is a snapshot of the node library, kept until the next Update.
	Nodes []*config.MihomoNode
	// TestURL and TestTimeout are delay tests'.
	TestURL     string
	TestTimeout time.Duration
	// OnExit is called, on the Runtime's goroutine, when the process ends
	// on its own, with the error (an *ExitError). It must not call Runtime.
	OnExit func(error)
}

// Runtime is the app's kernel.
type Runtime struct {
	backend    backend
	configPath string
	timing     runtimeTiming
	ctx        context.Context
	cancel     context.CancelCauseFunc
	requests   chan func(*runtimeState)
	closed     chan struct{}
}

// backend starts a kernel and returns only the operations the scheduler uses.
type backend interface {
	start(ctx context.Context, dir, file string, apiPort int, secret string) (running, error)
}

type running interface {
	reload(ctx context.Context, path string) error
	delay(ctx context.Context, name, url string, timeout time.Duration) (time.Duration, error)
	done() <-chan struct{}
	err() error
	stop()
}

type runtimeTiming struct {
	reloadDelay, listenerLinger, idleStop, startTimeout time.Duration
}

// New is a Runtime that has not started the process yet.
func New(opts Options) *Runtime {
	kernel := &kernelBackend{selection: opts.Kernel}
	kernel.kernel = kernel.snapshot()
	return newRuntime(opts, kernel, runtimeTiming{
		reloadDelay: ReloadDelay, listenerLinger: ListenerLinger,
		idleStop: IdleStop, startTimeout: StartTimeout,
	})
}

func newRuntime(opts Options, backend backend, timing runtimeTiming) *Runtime {
	ctx, cancel := context.WithCancelCause(context.Background())
	r := &Runtime{
		backend: backend, timing: timing, ctx: ctx, cancel: cancel,
		requests: make(chan func(*runtimeState)), closed: make(chan struct{}),
	}
	if opts.WorkDir != "" {
		path := filepath.Join(opts.WorkDir, "config.yaml")
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		r.configPath = path
	}
	s := &runtimeState{
		r: r, nodes: nodeSnapshot(opts.Nodes), forgotten: make(map[string]bool),
		listeners: make(map[string]*nodeListener), onExit: opts.OnExit,
	}
	s.setDelaySettings(opts.TestURL, opts.TestTimeout)
	go s.run()
	return r
}

// Dial opens a connection to addr (host:port) through the node with the
// ID: it starts the process and opens the node's listener as needed,
// then dials the listener with SOCKS5 and this run's credentials.
// Closing the connection releases the node. ErrNodeMissing or ErrNodeGone
// for a node the library does not offer; never a direct connection.
func (r *Runtime) Dial(ctx context.Context, nodeID, addr string, timeout time.Duration) (net.Conn, error) {
	if r.closed == nil {
		return nil, ErrClosed
	}
	ctx, stop := withRuntimeLifetime(ctx, r.ctx)
	defer stop()
	lease, ok := queryRuntime(r, ctx, func(s *runtimeState) listenerReservation {
		listener, err := s.acquireListener(ctx, nodeID)
		return listenerReservation{listener, s.cred, err}
	})
	if !ok {
		return nil, r.requestError(ctx)
	}
	if lease.err != nil {
		return nil, lease.err
	}

	ctx, stopListener := withRuntimeLifetime(ctx, lease.listener.ctx)
	defer stopListener()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	raw, err := dialSOCKSListener(ctx, lease.listener.port, addr, lease.cred)
	conn := &nodeConn{Conn: raw, runtime: r, listener: lease.listener}
	result, ok := queryRuntime(r, context.Background(), func(s *runtimeState) error {
		if r.ctx.Err() != nil {
			return ErrClosed
		}
		if ctx.Err() != nil {
			return s.completeDial(conn, context.Cause(ctx))
		}
		return s.completeDial(conn, err)
	})
	if !ok {
		result = ErrClosed
	}
	if result != nil {
		if raw != nil {
			raw.Close()
		}
		return nil, result
	}
	return conn, nil
}

// Delay tests the node with the ID through the API, without a listener,
// starting the process as needed.
func (r *Runtime) Delay(ctx context.Context, nodeID string) (time.Duration, error) {
	test, ok := queryRuntime(r, ctx, func(s *runtimeState) delayRequest {
		return s.acquireDelay(ctx, nodeID)
	})
	if !ok {
		return 0, r.requestError(ctx)
	}
	if test.err != nil {
		return 0, test.err
	}
	return r.measureDelay(ctx, nodeID, test)
}

// Update replaces the node library, and the test settings, and reloads
// the running process if anything it runs changed. Nodes that are no
// longer in nodes but have connections open stay in the process until
// those close, unless Forget removed them.
func (r *Runtime) Update(nodes []*config.MihomoNode, testURL string, testTimeout time.Duration) {
	next := nodeSnapshot(nodes)
	backend, real := r.backend.(*kernelBackend)
	var kernel *Kernel
	if real {
		kernel = backend.snapshot()
	}
	queryRuntime(r, context.Background(), func(s *runtimeState) struct{} {
		if real {
			backend.kernel = kernel
		}
		s.updateNodes(next)
		s.setDelaySettings(testURL, testTimeout)
		return struct{}{}
	})
}

// Forget is deleting the nodes with the IDs: it closes every connection
// open through them now, refuses new ones (ErrNodeMissing), and removes
// them from the process, unlike a node a refresh no longer has. It
// returns when the connections are closed.
func (r *Runtime) Forget(ids ...string) {
	queryRuntime(r, context.Background(), func(s *runtimeState) struct{} {
		changed := false
		for _, id := range ids {
			s.forgotten[id] = true
			listener := s.listeners[id]
			changed = changed || s.nodes[id] != nil || listener != nil
			delete(s.nodes, id)
			if listener != nil {
				s.dropListener(listener, ErrNodeMissing)
			}
		}
		if changed {
			s.scheduleReload()
			s.scheduleIdle()
		}
		return struct{}{}
	})
}

// InUse are the IDs of the nodes with connections open now.
func (r *Runtime) InUse() []string {
	ids, _ := queryRuntime(r, context.Background(), func(s *runtimeState) []string {
		var ids []string
		for id, listener := range s.listeners {
			if len(listener.connections) != 0 {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		return ids
	})
	return ids
}

// Running reports whether the process runs.
func (r *Runtime) Running() bool {
	ok, _ := queryRuntime(r, context.Background(), func(s *runtimeState) bool { return s.process != nil })
	return ok
}

// Close stops the process, closes its connections and removes its config.
func (r *Runtime) Close() {
	if r.closed == nil {
		return
	}
	r.cancel(ErrClosed)
	<-r.closed
}

func queryRuntime[T any](r *Runtime, ctx context.Context, f func(*runtimeState) T) (T, bool) {
	var zero T
	if r.closed == nil || ctx.Err() != nil || r.ctx.Err() != nil {
		return zero, false
	}
	reply := make(chan T, 1)
	select {
	case <-ctx.Done():
	case <-r.ctx.Done():
	case r.requests <- func(s *runtimeState) { reply <- f(s) }:
		// An accepted request always returns a reply, including a dial reservation.
		return <-reply, true
	}
	return zero, false
}

func (r *Runtime) requestError(ctx context.Context) error {
	if r.closed == nil || r.ctx.Err() != nil {
		return ErrClosed
	}
	return context.Cause(ctx)
}

func withRuntimeLifetime(ctx, lifetime context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(lifetime, func() { cancel(context.Cause(lifetime)) })
	if lifetime.Err() != nil {
		cancel(context.Cause(lifetime))
	}
	return ctx, func() {
		stop()
		cancel(nil)
	}
}

type runtimeState struct {
	r             *Runtime
	onExit        func(error)
	nodes         map[string]*config.MihomoNode
	forgotten     map[string]bool
	listeners     map[string]*nodeListener
	process       *runtimeProcess
	apiPort       int
	cred          Credentials
	written       []byte
	applied       bool
	configPresent bool
	reload        *pendingReload
	idleAt        time.Time
	delays        int
	testURL       string
	testWait      time.Duration
}

type runtimeProcess struct {
	running
	ctx    context.Context
	cancel context.CancelCauseFunc
}

type nodeListener struct {
	id          string
	port        int
	refs        int
	expires     time.Time
	node        *config.MihomoNode // last snapshot with a usable proxy
	connections map[*nodeConn]struct{}
	ctx         context.Context
	cancel      context.CancelCauseFunc
}

type listenerReservation struct {
	listener *nodeListener
	cred     Credentials
	err      error
}

type pendingReload struct {
	at   time.Time
	done chan struct{}
	err  error // published by closing done
}

func (s *runtimeState) run() {
	defer close(s.r.closed)
	wake := time.NewTimer(0)
	wake.Stop()
	defer wake.Stop()
	for s.r.ctx.Err() == nil {
		s.reapProcess()
		s.expire(time.Now())
		if s.reapProcess() {
			continue
		}
		var wakeup <-chan time.Time
		if next, ok := s.nextWake(); ok {
			wake.Reset(time.Until(next))
			wakeup = wake.C
		}
		var exited <-chan struct{}
		if s.process != nil {
			exited = s.process.done()
		}
		select {
		case request := <-s.r.requests:
			s.reapProcess()
			request(s)
		case <-wakeup:
		case <-exited:
		case <-s.r.ctx.Done():
		}
		wake.Stop()
	}
	s.stopProcess(ErrClosed)
}

func (s *runtimeState) nextWake() (time.Time, bool) {
	next := s.idleAt
	if s.reload != nil && (next.IsZero() || s.reload.at.Before(next)) {
		next = s.reload.at
	}
	for _, listener := range s.listeners {
		if !listener.expires.IsZero() && (next.IsZero() || listener.expires.Before(next)) {
			next = listener.expires
		}
	}
	return next, !next.IsZero()
}

func (s *runtimeState) expire(now time.Time) {
	if !s.idleAt.IsZero() && !now.Before(s.idleAt) {
		s.stopProcess(ErrExited)
		return
	}
	removed := false
	for _, listener := range s.listeners {
		if !listener.expires.IsZero() && !now.Before(listener.expires) {
			s.dropListener(listener, ErrNodeMissing)
			removed = true
		}
	}
	if removed {
		s.scheduleReload()
		s.scheduleIdle()
	}
	if s.reload != nil && !now.Before(s.reload.at) {
		err := s.applyConfig(s.r.ctx)
		s.finishReload(err)
		if err != nil && s.process != nil && s.r.ctx.Err() == nil {
			// Background reloads have no caller to retry a transient failure.
			// Back off before trying to bring the process in sync again.
			s.scheduleReload()
			s.reload.at = time.Now().Add(max(s.r.timing.reloadDelay, time.Second))
		}
	}
}

func (s *runtimeState) scheduleIdle() {
	if s.process != nil && len(s.listeners) == 0 && s.delays == 0 && s.idleAt.IsZero() {
		s.idleAt = time.Now().Add(s.r.timing.idleStop)
	}
}

func nodeSnapshot(nodes []*config.MihomoNode) map[string]*config.MihomoNode {
	snapshot := make(map[string]*config.MihomoNode, len(nodes))
	for _, node := range nodes {
		if node != nil {
			snapshot[node.ID] = node.Clone()
		}
	}
	return snapshot
}

func (s *runtimeState) updateNodes(next map[string]*config.MihomoNode) {
	for id := range s.forgotten {
		delete(next, id)
	}
	s.nodes = next
	for id, listener := range s.listeners {
		if node := next[id]; node != nil && !node.Gone {
			listener.node = node
		} else if listener.refs == 0 {
			s.dropListener(listener, ErrNodeMissing)
		}
	}
	s.scheduleReload()
	s.scheduleIdle()
}

func (s *runtimeState) acquireListener(ctx context.Context, id string) (*nodeListener, error) {
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	node := s.nodes[id]
	if node == nil {
		return nil, ErrNodeMissing
	}
	listener := s.listeners[id]
	if node.Gone && (listener == nil || listener.refs == 0) {
		return nil, ErrNodeGone
	}
	if err := s.startProcess(ctx); err != nil {
		return nil, err
	}
	if listener == nil {
		var err error
		listener, err = s.openListener(ctx, node)
		if err != nil {
			s.scheduleIdle()
			return nil, err
		}
	}
	s.idleAt = time.Time{}
	listener.expires = time.Time{}
	listener.refs++
	return listener, nil
}

func (s *runtimeState) openListener(ctx context.Context, node *config.MihomoNode) (*nodeListener, error) {
	ctx, stop := withRuntimeLifetime(ctx, s.process.ctx)
	defer stop()
	lifetime, cancel := context.WithCancelCause(s.process.ctx)
	listener := &nodeListener{
		id: node.ID, node: node, ctx: lifetime, cancel: cancel,
		connections: make(map[*nodeConn]struct{}),
	}
	used := map[int]bool{s.apiPort: true}
	for _, existing := range s.listeners {
		used[existing.port] = true
	}
	// A released port can be returned by the OS on a later allocation.
	for attempts, allocations := 0, 0; attempts < PortRetries && allocations < 2*PortRetries && ctx.Err() == nil; allocations++ {
		port, err := FreePort()
		if err != nil {
			break
		}
		if used[port] {
			continue
		}
		used[port] = true
		attempts++
		listener.port = port
		s.listeners[node.ID] = listener
		reloadErr := s.applyConfig(ctx)
		if reloadErr == nil {
			if err := Handshake(ctx, port, s.cred.User, s.cred.Password, listenerProbeTimeout); err == nil {
				s.finishReload(nil)
				return listener, nil
			}
		}
		if s.reapProcess() {
			return nil, ErrExited
		}
	}
	delete(s.listeners, node.ID)
	listener.cancel(ErrNoPort)
	if listener.port != 0 {
		// A candidate may have reached the kernel even if reload timed out.
		// Roll it back independently of the caller's canceled dial.
		err := s.applyConfig(s.r.ctx)
		s.finishReload(err)
		if err != nil && s.r.ctx.Err() == nil {
			s.scheduleReload()
		}
	}
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	return nil, ErrNoPort
}

func (s *runtimeState) completeDial(conn *nodeConn, err error) error {
	listener := conn.listener
	if s.listeners[listener.id] != listener {
		return context.Cause(listener.ctx)
	}
	if err != nil {
		s.releaseListener(listener)
		return err
	}
	listener.connections[conn] = struct{}{}
	return nil
}

func (s *runtimeState) releaseListener(listener *nodeListener) {
	listener.refs--
	if listener.refs != 0 {
		return
	}
	if node := s.nodes[listener.id]; node == nil || node.Gone {
		s.dropListener(listener, ErrNodeMissing)
		s.scheduleReload()
		s.scheduleIdle()
		return
	}
	listener.expires = time.Now().Add(s.r.timing.listenerLinger)
}

func (s *runtimeState) dropListener(listener *nodeListener, cause error) {
	listener.cancel(cause)
	for conn := range listener.connections {
		conn.Conn.Close()
	}
	clear(listener.connections)
	delete(s.listeners, listener.id)
}

type nodeConn struct {
	net.Conn
	runtime  *Runtime
	listener *nodeListener
}

func (c *nodeConn) Close() error {
	err, ok := queryRuntime(c.runtime, context.Background(), func(s *runtimeState) error {
		if _, ok := c.listener.connections[c]; !ok {
			return nil
		}
		err := c.Conn.Close()
		delete(c.listener.connections, c)
		s.releaseListener(c.listener)
		return err
	})
	if !ok {
		<-c.runtime.closed
	}
	return err
}

func (s *runtimeState) startProcess(ctx context.Context) error {
	if s.process != nil {
		return nil
	}
	if s.r.configPath == "" {
		return errors.New("missing mihomo work directory")
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	port, err := FreePort()
	if err != nil {
		return err
	}
	s.apiPort, s.cred = port, NewCredentials()
	data, err := s.render()
	if err != nil {
		return err
	}
	if err := writeRuntimeConfig(s.r.configPath, data); err != nil {
		return err
	}
	s.configPresent = true
	ctx, cancelLifetime := withRuntimeLifetime(ctx, s.r.ctx)
	defer cancelLifetime()
	ctx, cancel := context.WithTimeoutCause(ctx, s.r.timing.startTimeout, ErrStartTimeout)
	defer cancel()
	p, err := s.r.backend.start(ctx, filepath.Dir(s.r.configPath), s.r.configPath, port, s.cred.Secret)
	if err != nil {
		s.stopProcess(err)
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
		}
		return err
	}
	lifetime, end := context.WithCancelCause(s.r.ctx)
	s.process = &runtimeProcess{running: p, ctx: lifetime, cancel: end}
	s.written, s.applied = data, true
	return nil
}

func (s *runtimeState) reapProcess() bool {
	if s.process == nil {
		return false
	}
	select {
	case <-s.process.done():
		err := s.process.err()
		if err == nil {
			err = ErrExited
		}
		s.stopProcess(ErrExited)
		if s.onExit != nil {
			s.onExit(err)
		}
		return true
	default:
		return false
	}
}

func (s *runtimeState) stopProcess(cause error) {
	if s.process != nil {
		s.process.cancel(cause)
		for _, listener := range s.listeners {
			s.dropListener(listener, cause)
		}
		s.process.stop()
		s.process = nil
	}
	s.finishReload(cause)
	s.apiPort, s.cred, s.written, s.applied = 0, Credentials{}, nil, false
	s.delays, s.idleAt = 0, time.Time{}
	if s.configPresent {
		s.configPresent = !removeRuntimeConfig(s.r.configPath)
	}
}

func (s *runtimeState) scheduleReload() {
	if s.process != nil && s.reload == nil {
		s.reload = &pendingReload{at: time.Now().Add(s.r.timing.reloadDelay), done: make(chan struct{})}
	}
}

func (s *runtimeState) finishReload(err error) {
	if s.reload != nil {
		s.reload.err = err
		close(s.reload.done)
		s.reload = nil
	}
}

type delayRequest struct {
	process *runtimeProcess
	reload  *pendingReload
	url     string
	timeout time.Duration
	err     error
}

func (s *runtimeState) setDelaySettings(url string, timeout time.Duration) {
	if url == "" {
		url = config.DefaultMihomoTestURL
	}
	if timeout <= 0 {
		timeout = (config.MihomoSettings{}).TestTimeoutOrDefault()
	}
	s.testURL, s.testWait = url, timeout
}

func (s *runtimeState) acquireDelay(ctx context.Context, id string) delayRequest {
	if ctx.Err() != nil {
		return delayRequest{err: ctx.Err()}
	}
	if err := s.delayNodeError(id); err != nil {
		return delayRequest{err: err}
	}
	if err := s.startProcess(ctx); err != nil {
		return delayRequest{err: err}
	}
	s.delays++
	s.idleAt = time.Time{}
	return delayRequest{process: s.process, reload: s.reload, url: s.testURL, timeout: s.testWait}
}

func (s *runtimeState) delayNodeError(id string) error {
	node := s.nodes[id]
	if node == nil {
		return ErrNodeMissing
	}
	if node.Gone {
		return ErrNodeGone
	}
	return nil
}

func (r *Runtime) measureDelay(ctx context.Context, id string, test delayRequest) (time.Duration, error) {
	defer func() {
		queryRuntime(r, context.Background(), func(s *runtimeState) struct{} {
			if s.process == test.process {
				s.delays--
				s.scheduleIdle()
			}
			return struct{}{}
		})
	}()
	ctx, end := withRuntimeLifetime(ctx, test.process.ctx)
	defer end()
	if test.reload != nil {
		select {
		case <-test.reload.done:
			if test.reload.err != nil {
				return 0, test.reload.err
			}
		case <-ctx.Done():
			return 0, context.Cause(ctx)
		}
		available, ok := queryRuntime(r, ctx, func(s *runtimeState) error {
			if s.process != test.process {
				return context.Cause(test.process.ctx)
			}
			return s.delayNodeError(id)
		})
		if !ok {
			return 0, context.Cause(ctx)
		}
		if available != nil {
			return 0, available
		}
	}
	ctx, cancel := context.WithTimeout(ctx, test.timeout)
	defer cancel()
	measured, err := test.process.delay(ctx, id, test.url, test.timeout)
	if ctx.Err() != nil {
		return 0, context.Cause(ctx)
	}
	return measured, err
}

type kernelBackend struct {
	selection *Kernel // the caller owns Local; copy it on New and Update
	kernel    *Kernel // the scheduler's copy of the selection
}

func (b *kernelBackend) snapshot() *Kernel {
	k := b.selection
	if k == nil {
		return nil
	}
	return &Kernel{Dir: k.Dir, GOOS: k.GOOS, GOARCH: k.GOARCH, Local: k.Local}
}

func (b *kernelBackend) start(ctx context.Context, dir, file string, apiPort int, secret string) (running, error) {
	if b.kernel == nil {
		return nil, ErrNotInstalled
	}
	exe, err := b.kernel.Path()
	if err != nil {
		return nil, safeKernelError(ctx, err, errFindExecutable)
	}
	if b.kernel.Local != "" {
		if err := CheckVersion(ctx, exe); err != nil {
			return nil, safeKernelError(ctx, err, ErrWrongVersion)
		}
	}
	api := &API{Addr: loopbackAddr(apiPort), Secret: secret}
	process, err := Start(ctx, exe, dir, file, api, StartTimeout)
	if err != nil {
		return nil, safeKernelError(ctx, err, errStartKernel)
	}
	// The process's log is masked: Start and every Reload register the
	// credentials of the config file they read (API.diagnostics), listeners'
	// and nodes' included, in the mask the log goes through.
	return &kernelProcess{process: process, api: api}, nil
}

type kernelProcess struct {
	process *Process
	api     *API
}

var (
	errFindExecutable = errors.New("cannot find mihomo executable")
	errStartKernel    = errors.New("cannot start mihomo")
	errApplyConfig    = errors.New("cannot reload mihomo configuration")
	errMeasureDelay   = errors.New("mihomo delay test failed")
)

func (p *kernelProcess) reload(ctx context.Context, path string) error {
	return safeKernelError(ctx, p.api.Reload(ctx, path), errApplyConfig)
}

func (p *kernelProcess) delay(ctx context.Context, name, url string, timeout time.Duration) (time.Duration, error) {
	d, err := p.api.Delay(ctx, name, url, timeout)
	return d, safeKernelError(ctx, err, errMeasureDelay)
}

func (p *kernelProcess) done() <-chan struct{} { return p.process.Done() }
func (p *kernelProcess) stop()                 { p.process.Stop() }
func (p *kernelProcess) err() error {
	return safeKernelError(context.Background(), p.process.Err(), ErrExited)
}

func safeKernelError(ctx context.Context, err, fallback error) error {
	if err == nil {
		return nil
	}
	var exit *ExitError
	if errors.As(err, &exit) {
		// Process.Log is already masked with the run's credentials.
		return &ExitError{Code: exit.Code, Log: exit.Log}
	}
	for _, known := range []error{
		ErrNotInstalled, ErrWrongVersion, ErrBusy, ErrStartTimeout, ErrExited,
	} {
		if errors.Is(err, known) {
			return known
		}
	}
	if errors.Is(err, ErrDelayTimeout) {
		// The kernel's own timeout of a delay test: shown as a timeout.
		return context.DeadlineExceeded
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return context.DeadlineExceeded
	}
	return fallback
}
