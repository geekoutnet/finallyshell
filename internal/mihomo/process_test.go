package mihomo

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const fakeKernelEnv = "FINALLYSHELL_TEST_MIHOMO"

func TestMain(m *testing.M) {
	switch os.Getenv(fakeKernelEnv) {
	case "":
		os.Exit(m.Run())
	case "child":
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil || os.WriteFile(os.Args[1], []byte(ln.Addr().String()), 0o600) != nil {
			os.Exit(9)
		}
		_ = http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	case "owner":
		startFakeOwner()
	default:
		os.Exit(runFakeKernel())
	}
	os.Exit(9)
}

type fakeKernelConfig struct {
	Addr     string              `json:"external-controller"`
	Secret   string              `json:"secret"`
	Proxies  []map[string]string `json:"proxies,omitempty"`
	Child    string              `json:"childAddrFile,omitempty"`
	WaitFile string              `json:"waitFile,omitempty"`
}

func runFakeKernel() int {
	if os.Getenv("CLASH_OVERRIDE_EXTERNAL_CONTROLLER") != "" || os.Getenv("CLASH_CONFIG_STRING") != "" {
		return 6
	}
	scenario := os.Getenv(fakeKernelEnv)
	if len(os.Args) == 2 && os.Args[1] == "-v" {
		version := "v1.19.34"
		if scenario == "wrong-version" {
			version = "v1.19.340"
		}
		fmt.Printf("Mihomo Meta %s %s %s with go1.x\n", version, runtime.GOOS, runtime.GOARCH)
		return 0
	}
	checking := len(os.Args) == 6 && os.Args[1] == "-t"
	args := os.Args[1:]
	if checking {
		args = args[1:]
	}
	if len(args) != 4 || args[0] != "-d" || args[2] != "-f" {
		return 8
	}
	if cwd, err := os.Getwd(); err != nil || !strings.EqualFold(cwd, args[1]) {
		return 8
	}
	var cfg fakeKernelConfig
	data, err := os.ReadFile(args[3])
	if err != nil || json.Unmarshal(data, &cfg) != nil {
		return 8
	}
	if scenario == "crash" || scenario == "invalid" {
		if scenario == "crash" {
			fmt.Fprint(os.Stdout, strings.Repeat("old output\n", 3000))
		}
		fmt.Fprintln(os.Stderr, "configuration rejected", cfg.Secret, cfg.Proxies[0]["uuid"])
		return 7
	}
	if checking {
		return 0
	}
	if cfg.Child != "" {
		child := exec.Command(os.Args[0], cfg.Child)
		child.Env = append(os.Environ(), fakeKernelEnv+"=child")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if child.Start() != nil {
			return 9
		}
		go func() { _ = child.Wait() }()
	}
	if scenario == "unready" {
		time.Sleep(time.Minute)
		return 0
	}
	ln, err := net.Listen("tcp4", cfg.Addr)
	if err != nil {
		return 9
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/version" || r.Header.Get("Authorization") != "Bearer "+cfg.Secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"version":"v1.19.34","meta":true}`))
	})}
	if cfg.WaitFile != "" {
		go func() {
			for {
				if _, err := os.Stat(cfg.WaitFile); err == nil {
					fmt.Fprintln(os.Stderr, "kernel exited after successful start")
					_ = server.Close()
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
	}
	_ = server.Serve(ln)
	return 11
}

func startFakeOwner() {
	exe, dir, file := os.Args[0], os.Args[1], os.Args[2]
	_ = os.Setenv(fakeKernelEnv, "ready")
	var cfg fakeKernelConfig
	data, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(data, &cfg) != nil {
		os.Exit(9)
	}
	api := &API{Addr: cfg.Addr, Secret: cfg.Secret}
	if _, err := Start(context.Background(), exe, dir, file, api, 5*time.Second); err != nil {
		os.Exit(9)
	}
	// Keep the fake owner alive until the test kills it.
	time.Sleep(time.Minute)
}

func TestProcessStartStopKeepsKernelInUse(t *testing.T) {
	t.Setenv(fakeKernelEnv, "ready")
	t.Setenv("CLASH_OVERRIDE_EXTERNAL_CONTROLLER", "127.0.0.1:0")
	t.Setenv("CLASH_CONFIG_STRING", "ignored host configuration")
	k := NewKernel(t.TempDir())
	installed := filepath.Join(k.Dir, Version)
	if err := os.Mkdir(installed, 0o700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(installed, "mihomo")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	bin, err := os.ReadFile(testKernelExecutable(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, bin, 0o755); err != nil {
		t.Fatal(err)
	}
	writeKernelTestFile(t, filepath.Join(installed, "kernel.json"), []byte("{}"))
	dir, file, cfg := newFakeKernelConfig(t)
	cfg.Child = filepath.Join(dir, "child-addr")
	writeFakeKernelConfig(t, file, cfg)
	api := &API{Addr: cfg.Addr, Secret: cfg.Secret}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, err := Start(ctx, exe, dir, file, api, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	cancel()
	childAddr := waitKernelChild(t, cfg.Child)
	if _, err := api.Version(context.Background()); err != nil || p.Err() != nil {
		t.Fatal("cancelling the startup context stopped the ready process")
	}
	if err := NewKernel(k.Dir).Remove(); !errors.Is(err, ErrBusy) {
		t.Fatal("another handle removed a running kernel")
	}
	if err := k.Install(context.Background(), nil, nil); !errors.Is(err, ErrBusy) {
		t.Fatal("installation was allowed while the kernel ran")
	}
	p.Stop()
	p.Stop()
	<-p.Done()
	if p.Err() != nil {
		t.Fatal("requested stop was reported as a crash")
	}
	waitKernelPortClosed(t, childAddr)
	if err := k.Remove(); err != nil || k.Installed() {
		t.Fatal("stopped kernel stayed in use")
	}
}

func TestProcessExitTailMasksStartupCredentials(t *testing.T) {
	t.Setenv(fakeKernelEnv, "crash")
	dir, file, cfg := newFakeKernelConfig(t)
	api := &API{Addr: cfg.Addr, Secret: cfg.Secret}
	_, err := Start(context.Background(), testKernelExecutable(t), dir, file, api, 5*time.Second)
	var exited *ExitError
	if !errors.Is(err, ErrExited) || !errors.As(err, &exited) || exited.Code != 7 {
		t.Fatal("startup did not report the process exit code")
	}
	if len(exited.Log) > 16<<10 || !strings.Contains(exited.Log, "configuration rejected") {
		t.Fatal("exit error did not retain a bounded diagnostic tail")
	}
	if strings.Contains(exited.Log, cfg.Secret) || strings.Contains(exited.Log, cfg.Proxies[0]["uuid"]) {
		t.Fatal("startup error exposed sensitive data")
	}
}

func TestProcessUnexpectedExitAfterReady(t *testing.T) {
	t.Setenv(fakeKernelEnv, "ready")
	dir, file, cfg := newFakeKernelConfig(t)
	cfg.WaitFile = filepath.Join(dir, "quit")
	writeFakeKernelConfig(t, file, cfg)
	p, err := Start(context.Background(), testKernelExecutable(t), dir, file, &API{Addr: cfg.Addr, Secret: cfg.Secret}, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	p.Mask("after successful start")
	writeKernelTestFile(t, cfg.WaitFile, nil)
	select {
	case <-p.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("process did not signal spontaneous exit")
	}
	p.Stop()
	var exited *ExitError
	if !errors.As(p.Err(), &exited) || exited.Code != 11 || !strings.Contains(exited.Log, "kernel exited") ||
		strings.Contains(exited.Log, "after successful start") || strings.Contains(p.Log(), "after successful start") {
		t.Fatal("incorrect exit status or process tail after the kernel was ready")
	}
}

func TestProcessStartTimeoutCancelsReadiness(t *testing.T) {
	received := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case received <- struct{}{}:
		default:
		}
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	t.Setenv(fakeKernelEnv, "unready")
	dir, file, cfg := newFakeKernelConfig(t)
	api := &API{Addr: server.Listener.Addr().String(), Secret: cfg.Secret}
	p, err := Start(context.Background(), testKernelExecutable(t), dir, file, api, 250*time.Millisecond)
	if p != nil {
		p.Stop()
	}
	if p != nil || !errors.Is(err, ErrStartTimeout) {
		t.Fatal("start did not terminate an unready kernel")
	}
	select {
	case <-received:
	default:
		t.Fatal("controller did not receive a readiness request")
	}
}

func TestProcessTreeEndsWhenOwnerCrashes(t *testing.T) {
	t.Setenv(fakeKernelEnv, "owner")
	dir, file, cfg := newFakeKernelConfig(t)
	cfg.Child = filepath.Join(dir, "child-addr")
	writeFakeKernelConfig(t, file, cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	owner := exec.CommandContext(ctx, testKernelExecutable(t), dir, file)
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	defer owner.Wait()
	defer owner.Process.Kill()
	childAddr := waitKernelChild(t, cfg.Child)
	api := &API{Addr: cfg.Addr, Secret: cfg.Secret}
	for {
		if _, err := api.Version(ctx); err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("fake owner did not start its controller")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := owner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitKernelPortClosed(t, cfg.Addr)
	waitKernelPortClosed(t, childAddr)
}

func TestCheckVersionRequiresExactVersion(t *testing.T) {
	t.Setenv(fakeKernelEnv, "ready")
	exe := testKernelExecutable(t)
	if err := CheckVersion(context.Background(), exe); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeKernelEnv, "wrong-version")
	if err := CheckVersion(context.Background(), exe); !errors.Is(err, ErrWrongVersion) || !strings.Contains(err.Error(), "v1.19.340") {
		t.Fatal("wrong version token was accepted or omitted from diagnostic")
	}
}

func TestCheckMasksConfigurationErrors(t *testing.T) {
	dir, file, cfg := newFakeKernelConfig(t)
	t.Setenv(fakeKernelEnv, "ready")
	exe := testKernelExecutable(t)
	if err := Check(context.Background(), exe, dir, file); err != nil {
		t.Fatal(err)
	}
	t.Setenv(fakeKernelEnv, "invalid")
	err := Check(context.Background(), exe, dir, file)
	if err == nil || !strings.Contains(err.Error(), "configuration rejected") {
		t.Fatal("check did not return the validation diagnostic")
	}
	if strings.Contains(err.Error(), cfg.Secret) || strings.Contains(err.Error(), cfg.Proxies[0]["uuid"]) {
		t.Fatal("check exposed sensitive data")
	}
}

func newFakeKernelConfig(t *testing.T) (string, string, fakeKernelConfig) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "config.yaml")
	cfg := fakeKernelConfig{
		Addr:    freeKernelTestAddr(t),
		Secret:  rand.Text(),
		Proxies: []map[string]string{{"name": "test-node", "uuid": rand.Text()}},
	}
	writeFakeKernelConfig(t, file, cfg)
	return dir, file, cfg
}

func writeFakeKernelConfig(t *testing.T, file string, cfg fakeKernelConfig) {
	t.Helper()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	writeKernelTestFile(t, file, data)
}

func freeKernelTestAddr(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func testKernelExecutable(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func waitKernelChild(t *testing.T, file string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(file); err == nil && len(data) != 0 {
			if conn, err := net.DialTimeout("tcp4", string(data), 100*time.Millisecond); err == nil {
				_ = conn.Close()
				return string(data)
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("fake kernel did not start its child listener")
	return ""
}

func waitKernelPortClosed(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp4", addr, 100*time.Millisecond)
		if err != nil {
			return
		}
		_ = conn.Close()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("a listener survived process tree termination")
}
