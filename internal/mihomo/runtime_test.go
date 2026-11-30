package mihomo

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/sshx"
)

const echoAddr = "echo.invalid:22"

func TestRuntimeRejectsUnavailableNodes(t *testing.T) {
	fake := &fakeKernel{}
	r := testRuntime(t, fake, testTiming(), testNode("gone", true), testNode("forgotten", false))
	r.Forget("forgotten")
	// A snapshot taken before the deletion cannot make the node usable again.
	r.Update([]*config.MihomoNode{testNode("gone", true), testNode("forgotten", false)}, "", time.Second)
	for id, want := range map[string]error{"missing": ErrNodeMissing, "gone": ErrNodeGone, "forgotten": ErrNodeMissing} {
		if _, err := r.Dial(t.Context(), id, echoAddr, time.Second); !errors.Is(err, want) {
			t.Fatalf("dial %s: got %v, want %v", id, err, want)
		}
	}
	if r.Running() || fake.current.Load() != nil {
		t.Fatal("an unavailable node started the kernel")
	}
}

func TestRuntimeSharesListeners(t *testing.T) {
	r := testRuntime(t, &fakeKernel{}, testTiming(), testNode("a", false), testNode("b", false))
	type dialResult struct {
		conn net.Conn
		err  error
	}
	dial := func(id string) <-chan dialResult {
		result := make(chan dialResult, 1)
		go func() {
			conn, err := r.Dial(t.Context(), id, echoAddr, 2*time.Second)
			result <- dialResult{conn, err}
		}()
		return result
	}
	a1, b1, a2 := dial("a"), dial("b"), dial("a")
	get := func(result <-chan dialResult, id string) net.Conn {
		t.Helper()
		dialed := <-result
		if dialed.err != nil {
			t.Fatal(dialed.err)
		}
		t.Cleanup(func() { dialed.conn.Close() })
		assertSocksEcho(t, dialed.conn, id)
		return dialed.conn
	}
	ca1, cb1, ca2 := get(a1, "a"), get(b1, "b"), get(a2, "a")
	if ca1.RemoteAddr().String() == cb1.RemoteAddr().String() || ca1.RemoteAddr().String() != ca2.RemoteAddr().String() {
		t.Fatal("listener ports do not match node ownership")
	}
	if err := ca1.Close(); err != nil || ca1.Close() != nil {
		t.Fatal("connection close is not idempotent")
	}
	if got := r.InUse(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("in use after one release: %v", got)
	}
	assertSocksEcho(t, ca2, "a")
}

func TestRuntimeLingerAndIdle(t *testing.T) {
	timing := testTiming()
	timing.listenerLinger, timing.idleStop = 120*time.Millisecond, 150*time.Millisecond
	r := testRuntime(t, &fakeKernel{}, timing, testNode("a", false))
	conn := dialRuntimeNode(t, r, "a")
	firstAddr := conn.RemoteAddr().String()
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	conn = dialRuntimeNode(t, r, "a")
	if conn.RemoteAddr().String() != firstAddr {
		t.Fatal("reconnect during linger did not reuse the listener")
	}
	conn.Close()
	if len(r.InUse()) != 0 || !r.Running() {
		t.Fatal("runtime did not release the connection and keep running")
	}
	awaitRuntime(t, "expired listener to disappear", func() bool {
		cfg, err := readFakeConfig(r.configPath)
		return err == nil && len(cfg.Listeners) == 0
	})
	awaitRuntime(t, "expired listener socket to close", func() bool {
		probe, err := net.DialTimeout("tcp", firstAddr, 100*time.Millisecond)
		if err != nil {
			return true
		}
		probe.Close()
		return false
	})
	awaitRuntime(t, "idle kernel to stop and delete the config", func() bool {
		_, err := os.Stat(r.configPath)
		return !r.Running() && errors.Is(err, os.ErrNotExist)
	})
}

func TestRuntimeRetriesListenerPorts(t *testing.T) {
	var retries, failures []int // only the scheduler calls reject
	fake := &fakeKernel{reject: func(in fakeInbound) bool {
		switch in.Proxy {
		case "retry":
			retries = append(retries, in.Port)
			return len(retries) == 1
		case "failure":
			failures = append(failures, in.Port)
			return true
		}
		return false
	}}
	r := testRuntime(t, fake, testTiming(), testNode("good", false), testNode("retry", false), testNode("failure", false))
	good := dialRuntimeNode(t, r, "good")
	retry := dialRuntimeNode(t, r, "retry")
	if len(retries) != 2 || retries[0] == retries[1] {
		t.Fatalf("listener did not retry on a different port: %v", retries)
	}
	assertSocksEcho(t, retry, "retry")
	if _, err := r.Dial(t.Context(), "failure", echoAddr, time.Second); !errors.Is(err, ErrNoPort) {
		t.Fatalf("dial with occupied ports: %v", err)
	}
	if len(failures) != PortRetries || len(slices.Compact(slices.Sorted(slices.Values(failures)))) != PortRetries {
		t.Fatalf("listener did not try %d different ports: %v", PortRetries, failures)
	}
	assertRuntimeConfig(t, r, []string{"failure", "good", "retry"}, []string{"good", "retry"})
	assertSocksEcho(t, good, "good")
	assertSocksEcho(t, retry, "retry")
}

func TestRuntimeForgetClosesOnlyAffectedConnections(t *testing.T) {
	r := testRuntime(t, &fakeKernel{}, testTiming(), testNode("a", false), testNode("b", false))
	a1 := dialRuntimeNode(t, r, "a")
	a2 := dialRuntimeNode(t, r, "a")
	b := dialRuntimeNode(t, r, "b")
	r.Forget("a")
	assertConnClosed(t, a1)
	assertConnClosed(t, a2)
	assertSocksEcho(t, b, "b")
	if got := r.InUse(); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("in use after Forget: %v", got)
	}
	if _, err := r.Dial(t.Context(), "a", echoAddr, time.Second); !errors.Is(err, ErrNodeMissing) {
		t.Fatalf("forgotten node dial: %v", err)
	}
	awaitRuntime(t, "forgotten node to disappear", func() bool {
		cfg, err := readFakeConfig(r.configPath)
		return err == nil && slices.Equal(cfg.names(), []string{"b"}) && slices.Equal(cfg.listenerIDs(), []string{"b"})
	})
}

func TestRuntimeUpdateKeepsRemovedNodeUntilRelease(t *testing.T) {
	r := testRuntime(t, &fakeKernel{}, testTiming(), testNode("active", false), testNode("old", false))
	conn := dialRuntimeNode(t, r, "active")
	r.Update([]*config.MihomoNode{testNode("new", false)}, "", time.Second)
	awaitRuntime(t, "refreshed config to keep the active node", func() bool {
		cfg, err := readFakeConfig(r.configPath)
		return err == nil && slices.Equal(cfg.names(), []string{"active", "new"})
	})
	assertSocksEcho(t, conn, "active")
	if _, err := r.Dial(t.Context(), "active", echoAddr, time.Second); !errors.Is(err, ErrNodeMissing) {
		t.Fatalf("removed node dial: %v", err)
	}
	conn.Close()
	awaitRuntime(t, "released node to disappear", func() bool {
		cfg, err := readFakeConfig(r.configPath)
		return err == nil && slices.Equal(cfg.names(), []string{"new"}) && len(cfg.Listeners) == 0
	})
}

func TestRuntimeReloadsBatchedChanges(t *testing.T) {
	fake := &fakeKernel{}
	timing := testTiming()
	timing.reloadDelay = 140 * time.Millisecond
	r := testRuntime(t, fake, timing, testNode("a", false))
	conn := dialRuntimeNode(t, r, "a")
	p := fake.current.Load()
	before := p.reloads.Load()
	r.Update([]*config.MihomoNode{testNode("a", false), testNode("b", false)}, "", time.Second)
	r.Update([]*config.MihomoNode{testNode("a", false), testNode("c", false)}, "", time.Second)
	awaitRuntime(t, "batched reload", func() bool { return p.reloads.Load() != before })
	assertRuntimeConfig(t, r, []string{"a", "c"}, []string{"a"})
	if got := p.reloads.Load(); got != before+1 {
		t.Fatalf("got %d reloads for two updates", got-before)
	}
	assertSocksEcho(t, conn, "a")
}

func TestRuntimeRetriesFailedBackgroundReload(t *testing.T) {
	var failed atomic.Bool
	fake := &fakeKernel{beforeReload: func(cfg fakeConfig) error {
		if slices.Equal(cfg.names(), []string{"a"}) && !failed.Swap(true) {
			return errors.New("temporary reload failure")
		}
		return nil
	}}
	r := testRuntime(t, fake, testTiming(), testNode("a", false), testNode("b", false))
	a := dialRuntimeNode(t, r, "a")
	b := dialRuntimeNode(t, r, "b")
	p := fake.current.Load()
	before := p.reloads.Load()
	r.Forget("b")
	assertConnClosed(t, b)
	awaitRuntime(t, "failed config reload to be retried", func() bool { return p.reloads.Load() > before })
	if !failed.Load() || fake.current.Load() != p {
		t.Fatal("background reload did not recover in the original process")
	}
	assertSocksEcho(t, a, "a")
}

func TestRuntimeProcessExitAndClose(t *testing.T) {
	fake := &fakeKernel{}
	exits := make(chan error, 2)
	r := testRuntimeWithExit(t, fake, testTiming(), func(err error) { exits <- err }, testNode("a", false))
	conn := dialRuntimeNode(t, r, "a")
	first := fake.current.Load()
	first.exit(&ExitError{Code: 3})
	select {
	case err := <-exits:
		var exit *ExitError
		if !errors.As(err, &exit) || exit.Code != 3 {
			t.Fatal("incorrect crash callback")
		}
	case <-time.After(time.Second):
		t.Fatal("missing crash callback")
	}
	assertConnClosed(t, conn)
	if r.Running() || len(r.InUse()) != 0 {
		t.Fatal("the crashed process still owns connections")
	}
	conn = dialRuntimeNode(t, r, "a")
	if second := fake.current.Load(); second == first || second.initial.Secret == first.initial.Secret {
		t.Fatal("dial did not start a new instance with fresh credentials")
	}
	r.Close()
	r.Close()
	assertConnClosed(t, conn)
	if r.Running() || len(r.InUse()) != 0 {
		t.Fatal("closed runtime still owns connections")
	}
	if _, err := os.Stat(r.configPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("Close did not delete config")
	}
	if _, err := r.Dial(t.Context(), "a", echoAddr, time.Second); !errors.Is(err, ErrClosed) {
		t.Fatalf("dial after Close: %v", err)
	}
	select {
	case <-exits:
		t.Fatal("intentional close triggered a crash callback")
	default:
	}
}

func TestRuntimeCloseWithoutStartingLeavesExistingConfig(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(file, []byte("existing config"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := New(Options{WorkDir: dir})
	r.Close()
	if _, err := os.Stat(file); err != nil {
		t.Fatal("a runtime that never started removed an existing config")
	}
}

func TestRuntimeDelayRunsConcurrentlyAndKeepsKernelBusy(t *testing.T) {
	entered := make(chan string, 2)
	finish := make(chan struct{})
	fake := &fakeKernel{measure: func(ctx context.Context, name, url string, timeout time.Duration) (time.Duration, error) {
		if url != "https://example.invalid/latency" || timeout != time.Second {
			return 0, errors.New("unexpected delay settings")
		}
		entered <- name
		select {
		case <-finish:
			return 12 * time.Millisecond, nil
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}}
	timing := testTiming()
	timing.idleStop = 40 * time.Millisecond
	r := testRuntime(t, fake, timing, testNode("a", false))
	r.Update([]*config.MihomoNode{testNode("a", false), testNode("b", false)}, "https://example.invalid/latency", time.Second)
	results := make(chan error, 2)
	for _, id := range []string{"a", "b"} {
		go func() {
			d, err := r.Delay(t.Context(), id)
			if err == nil && d != 12*time.Millisecond {
				err = errors.New("incorrect delay value")
			}
			results <- err
		}()
	}
	var names []string
	for range 2 {
		select {
		case name := <-entered:
			names = append(names, name)
		case <-time.After(time.Second):
			t.Fatal("delay requests did not run concurrently")
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"a", "b"}) {
		t.Fatalf("wrong delay targets: %v", names)
	}
	assertRuntimeConfig(t, r, []string{"a", "b"}, nil)
	select {
	case <-fake.current.Load().done():
		t.Fatal("kernel stopped while delay requests were running")
	case <-time.After(2 * timing.idleStop):
	}
	close(finish)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	awaitRuntime(t, "idle after delay", func() bool { return !r.Running() })
}

func TestRuntimeDialFailureReleasesListener(t *testing.T) {
	r := testRuntime(t, &fakeKernel{}, testTiming(), testNode("a", false))
	_, err := r.Dial(t.Context(), "a", "refused.invalid:22", time.Second)
	var target *sshx.ProxyTargetError
	if !errors.As(err, &target) || target.Addr != "refused.invalid:22" {
		t.Fatalf("SOCKS5 target failure: %v", err)
	}
	awaitRuntime(t, "listener after failed dial to expire", func() bool {
		cfg, err := readFakeConfig(r.configPath)
		return err == nil && len(cfg.Listeners) == 0
	})
}

func TestRuntimeDelayWaitsForReloadWithoutGoingIdle(t *testing.T) {
	fake := &fakeKernel{measure: func(_ context.Context, name, _ string, _ time.Duration) (time.Duration, error) {
		if name != "new" {
			return 0, errors.New("incorrect delay target")
		}
		return time.Millisecond, nil
	}}
	timing := testTiming()
	timing.idleStop = 100 * time.Millisecond
	timing.reloadDelay = 200 * time.Millisecond
	r := testRuntime(t, fake, timing, testNode("new", false))
	if _, err := r.Delay(t.Context(), "new"); err != nil {
		t.Fatal(err)
	}
	p := fake.current.Load()
	// The tests should wait for the pending reload without restarting.
	r.Update([]*config.MihomoNode{testNode("new", false), testNode("b", false)}, "", time.Second)
	if _, err := r.Delay(t.Context(), "new"); err != nil {
		t.Fatal(err)
	}
	assertRuntimeConfig(t, r, []string{"b", "new"}, nil)
	if fake.current.Load() != p {
		t.Fatal("kernel restarted while delay was waiting on reload")
	}
}

func TestRuntimeStartTimeoutCleansConfig(t *testing.T) {
	fake := &fakeKernel{beforeStart: func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	timing := testTiming()
	timing.startTimeout = 40 * time.Millisecond
	r := testRuntime(t, fake, timing, testNode("a", false))
	if _, err := r.Dial(t.Context(), "a", echoAddr, time.Second); !errors.Is(err, ErrStartTimeout) {
		t.Fatalf("dial before kernel readiness: %v", err)
	}
	if _, err := os.Stat(r.configPath); !errors.Is(err, os.ErrNotExist) || r.Running() {
		t.Fatal("startup failure left kernel state or a config file")
	}
}

func TestRuntimeForgetCancelsPendingDial(t *testing.T) {
	entered := make(chan struct{})
	fake := &fakeKernel{holdConnect: func(conn net.Conn) {
		close(entered)
		var b [1]byte
		conn.Read(b[:])
	}}
	r := testRuntime(t, fake, testTiming(), testNode("a", false))
	result := make(chan error, 1)
	go func() {
		conn, err := r.Dial(t.Context(), "a", echoAddr, 2*time.Second)
		if conn != nil {
			conn.Close()
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("dial did not reach SOCKS5 CONNECT")
	}
	r.Forget("a")
	select {
	case err := <-result:
		if !errors.Is(err, ErrNodeMissing) {
			t.Fatalf("pending dial returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Forget did not cancel the pending dial")
	}
}

func TestRuntimeGoneSnapshotLingersOnlyWhileReferenced(t *testing.T) {
	r := testRuntime(t, &fakeKernel{}, testTiming(), testNode("a", false), testNode("old", false))
	first := dialRuntimeNode(t, r, "a")
	// The active node might arrive as a tombstone without proxy data.
	gone := &config.MihomoNode{ID: "a", Gone: true}
	r.Update([]*config.MihomoNode{gone}, "", time.Second)
	second := dialRuntimeNode(t, r, "a")
	awaitRuntime(t, "active gone node to be rendered", func() bool {
		cfg, err := readFakeConfig(r.configPath)
		return err == nil && slices.Equal(cfg.names(), []string{"a"}) && cfg.Proxies[0].Type == "socks5"
	})
	first.Close()
	assertSocksEcho(t, second, "a")
	second.Close()
	if _, err := r.Dial(t.Context(), "a", echoAddr, time.Second); !errors.Is(err, ErrNodeGone) {
		t.Fatalf("unused gone node dial: %v", err)
	}
	awaitRuntime(t, "gone proxy and listener to disappear", func() bool {
		cfg, err := readFakeConfig(r.configPath)
		return err == nil && len(cfg.Proxies) == 0 && len(cfg.Listeners) == 0
	})
}

func TestDialSOCKSListenerRequiresAuthentication(t *testing.T) {
	port, result := testSOCKSPeer(t, func(conn net.Conn) error {
		var header [2]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil || header[0] != 5 {
			return errors.New("invalid SOCKS5 greeting")
		}
		methods := make([]byte, int(header[1]))
		if _, err := io.ReadFull(conn, methods); err != nil {
			return err
		}
		if _, err := conn.Write([]byte{5, 0}); err != nil {
			return err
		}
		var next [1]byte
		if n, err := conn.Read(next[:]); n != 0 || !errors.Is(err, io.EOF) {
			return errors.New("client sent data to a listener without authentication")
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	conn, err := dialSOCKSListener(ctx, port, echoAddr, NewCredentials())
	if conn != nil {
		conn.Close()
	}
	if !errors.Is(err, sshx.ErrProxyAuth) {
		t.Fatal("client accepted the unauthenticated SOCKS5 method")
	}
	waitSOCKSPeer(t, result)
}

func testTiming() runtimeTiming {
	return runtimeTiming{
		reloadDelay: 20 * time.Millisecond, listenerLinger: 50 * time.Millisecond,
		idleStop: time.Second, startTimeout: time.Second,
	}
}

func testRuntime(t *testing.T, backend backend, timing runtimeTiming, nodes ...*config.MihomoNode) *Runtime {
	t.Helper()
	return testRuntimeWithExit(t, backend, timing, nil, nodes...)
}

func testRuntimeWithExit(t *testing.T, backend backend, timing runtimeTiming, onExit func(error), nodes ...*config.MihomoNode) *Runtime {
	t.Helper()
	r := newRuntime(Options{WorkDir: filepath.Join(t.TempDir(), "run"), Nodes: nodes, OnExit: onExit}, backend, timing)
	t.Cleanup(r.Close)
	return r
}

func testNode(id string, gone bool) *config.MihomoNode {
	return &config.MihomoNode{ID: id, Gone: gone, Proxy: map[string]any{"type": "socks5", "server": "example.invalid", "port": 22}}
}

func dialRuntimeNode(t *testing.T, r *Runtime, id string) net.Conn {
	t.Helper()
	conn, err := r.Dial(t.Context(), id, echoAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial node %s: %v", id, err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func assertSocksEcho(t *testing.T, conn net.Conn, id string) {
	t.Helper()
	conn.SetDeadline(time.Now().Add(time.Second))
	defer conn.SetDeadline(time.Time{})
	if _, err := io.WriteString(conn, "ping"); err != nil {
		t.Fatal(err)
	}
	want := id + ":ping"
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != want {
		t.Fatalf("node %s did not echo through its listener: %v", id, err)
	}
}

func assertConnClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	conn.SetReadDeadline(time.Now().Add(time.Second))
	var b [1]byte
	if _, err := conn.Read(b[:]); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("runtime did not close the socket: %v", err)
	}
}

func assertRuntimeConfig(t *testing.T, r *Runtime, proxies, listeners []string) {
	t.Helper()
	cfg, err := readFakeConfig(r.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.names(), proxies) || !slices.Equal(cfg.listenerIDs(), listeners) {
		t.Fatalf("configured proxies %v, configured listeners %v", cfg.names(), cfg.listenerIDs())
	}
}

func awaitRuntime(t *testing.T, what string, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for !ready() {
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

type fakeConfig struct {
	Controller string `json:"external-controller"`
	Secret     string `json:"secret"`
	Proxies    []struct {
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"proxies"`
	Listeners []fakeInbound `json:"listeners"`
}

type fakeInbound struct {
	Proxy  string `json:"proxy"`
	Listen string `json:"listen"`
	Port   int    `json:"port"`
	Users  []struct {
		User string `json:"username"`
		Pass string `json:"password"`
	} `json:"users"`
}

func (c fakeConfig) names() (ids []string) {
	for _, proxy := range c.Proxies {
		ids = append(ids, proxy.Name)
	}
	return ids
}

func (c fakeConfig) listenerIDs() (ids []string) {
	for _, listener := range c.Listeners {
		ids = append(ids, listener.Proxy)
	}
	return ids
}

func readFakeConfig(path string) (fakeConfig, error) {
	var cfg fakeConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, errors.New("invalid fake kernel config")
	}
	return cfg, nil
}

type fakeKernel struct {
	current      atomic.Pointer[fakeProcess]
	reject       func(fakeInbound) bool
	measure      func(context.Context, string, string, time.Duration) (time.Duration, error)
	holdConnect  func(net.Conn)
	beforeStart  func(context.Context) error
	beforeReload func(fakeConfig) error
}

func (k *fakeKernel) start(ctx context.Context, _, file string, port int, secret string) (running, error) {
	cfg, err := readFakeConfig(file)
	if err != nil {
		return nil, err
	}
	if cfg.Controller != net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) || cfg.Secret != secret || len(cfg.Listeners) != 0 {
		return nil, errors.New("unexpected startup config")
	}
	if k.beforeStart != nil {
		if err := k.beforeStart(ctx); err != nil {
			return nil, err
		}
	}
	p := &fakeProcess{kernel: k, initial: cfg, ended: make(chan struct{}), listeners: make(map[int]net.Listener)}
	k.current.Store(p)
	return p, nil
}

type fakeProcess struct {
	kernel    *fakeKernel
	initial   fakeConfig
	reloads   atomic.Int32
	mu        sync.Mutex
	ended     chan struct{}
	exitErr   error
	listeners map[int]net.Listener
}

func (p *fakeProcess) reload(_ context.Context, file string) error {
	cfg, err := readFakeConfig(file)
	if err != nil {
		return err
	}
	if p.kernel.beforeReload != nil {
		if err := p.kernel.beforeReload(cfg); err != nil {
			return err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.ended:
		return ErrExited
	default:
	}
	keep := make(map[int]bool, len(cfg.Listeners))
	for _, in := range cfg.Listeners {
		keep[in.Port] = true
		if _, ok := p.listeners[in.Port]; ok {
			continue
		}
		if in.Listen != "127.0.0.1" || len(in.Users) != 1 {
			return errors.New("invalid listener settings")
		}
		ln, err := net.Listen("tcp", net.JoinHostPort(in.Listen, strconv.Itoa(in.Port)))
		if err != nil {
			// Mihomo can return success from Reload even if an inbound fails to bind.
			continue
		}
		p.listeners[in.Port] = ln
		refuse := p.kernel.reject != nil && p.kernel.reject(in)
		go serveFakeInbound(ln, in, refuse, p.kernel.holdConnect)
	}
	for port, ln := range p.listeners {
		if !keep[port] {
			ln.Close()
			delete(p.listeners, port)
		}
	}
	p.reloads.Add(1)
	return nil
}

func (p *fakeProcess) delay(ctx context.Context, name, url string, timeout time.Duration) (time.Duration, error) {
	if p.kernel.measure == nil {
		return 0, errors.New("unexpected delay call")
	}
	return p.kernel.measure(ctx, name, url, timeout)
}

func (p *fakeProcess) done() <-chan struct{} { return p.ended }

func (p *fakeProcess) err() error {
	<-p.ended
	return p.exitErr
}

func (p *fakeProcess) stop() { p.exit(nil) }

func (p *fakeProcess) exit(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.ended:
		return
	default:
	}
	for _, ln := range p.listeners {
		ln.Close()
	}
	p.exitErr = err
	close(p.ended)
}

func serveFakeInbound(ln net.Listener, in fakeInbound, refuse bool, holdConnect func(net.Conn)) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		go fakeSOCKSConn(conn, in, refuse, holdConnect)
	}
}

func fakeSOCKSConn(conn net.Conn, in fakeInbound, refuse bool, holdConnect func(net.Conn)) {
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(4 * time.Second))
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:2]); err != nil || hdr[0] != 5 {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	if refuse || !slices.Contains(methods, 2) {
		conn.Write([]byte{5, 0xff})
		return
	}
	if _, err := conn.Write([]byte{5, 2}); err != nil {
		return
	}
	if !testSOCKSReadAuth(conn, in.Users[0].User, in.Users[0].Pass) {
		conn.Write([]byte{1, 1})
		return
	}
	if _, err := conn.Write([]byte{1, 0}); err != nil {
		return
	}
	if _, err := io.ReadFull(conn, hdr[:]); err != nil || hdr != [4]byte{5, 1, 0, 3} {
		return
	}
	if _, err := io.ReadFull(conn, hdr[:1]); err != nil {
		return
	}
	dst := make([]byte, int(hdr[0])+2)
	if _, err := io.ReadFull(conn, dst); err != nil {
		return
	}
	if holdConnect != nil {
		holdConnect(conn)
		return
	}
	status := byte(5)
	if string(dst) == "echo.invalid\x00\x16" {
		status = 0
	}
	if _, err := conn.Write([]byte{5, status, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil || status != 0 {
		return
	}
	conn.SetDeadline(time.Time{})
	var ping [4]byte
	for {
		if _, err := io.ReadFull(conn, ping[:]); err != nil {
			return
		}
		if _, err := io.WriteString(conn, in.Proxy+":"+string(ping[:])); err != nil {
			return
		}
	}
}
