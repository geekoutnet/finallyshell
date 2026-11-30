package mihomo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The kernel's process: started with `-d <work dir> -f <config file>`,
// with no window on Windows, in a job object (Windows) or process group
// (Unix) so that it ends with the app even when the app crashes, as
// internal/aicli's processes do (proc_windows.go, proc_unix.go: copy, do
// not import). It is ready when its API answers GET /version.

// Process is a running kernel.
type Process struct {
	child kernelChild
	done  chan struct{}
	tail  tailBuffer
	mask  *diagnosticMask

	mu       sync.Mutex
	stopping bool
	exited   bool
	exitCode int
}

// kernelChild owns the platform process tree. kill may be called while
// wait is blocked, and both take care of any remaining descendants.
type kernelChild struct {
	kill func()
	wait func() int
}

// Start starts exe with the configuration file in dir and waits until
// api answers, at most timeout: ErrStartTimeout, or an *ExitError when it
// ends before. The context only applies until the process is ready.
func Start(ctx context.Context, exe, dir, file string, api *API, timeout time.Duration) (*Process, error) {
	if err := api.validateAddress(); err != nil {
		return nil, err
	}
	if api.Secret == "" {
		return nil, errors.New("missing mihomo controller secret")
	}
	if timeout <= 0 {
		timeout = StartTimeout
	}
	startup, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dir, file, err := kernelConfigPaths(dir, file)
	if err != nil {
		return nil, err
	}
	secrets, usable := configDiagnosticSecrets(file)
	api.diagnostics.add(append(secrets, api.Secret), !usable)
	if err := startup.Err(); err != nil {
		return nil, startContextError(ctx)
	}
	p, err := launchKernel(exe, dir, &api.diagnostics, "-d", dir, "-f", file)
	if err != nil {
		return nil, err
	}
	ready := make(chan struct{})
	go pollKernel(startup, api, ready)
	select {
	case <-p.Done():
		return nil, p.Err()
	case <-ready:
		select {
		case <-p.Done():
			return nil, p.Err()
		default:
		}
		if startup.Err() == nil {
			return p, nil
		}
	case <-startup.Done():
	}
	p.Stop()
	return nil, startContextError(ctx)
}

func startContextError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrStartTimeout
}

func pollKernel(ctx context.Context, api *API, ready chan<- struct{}) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		probe, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		version, err := api.Version(probe)
		// A port released for this run may be taken by an unrelated controller.
		authenticated := err == nil && version == Version && api.requiresAuth(probe)
		cancel()
		if authenticated {
			close(ready)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func kernelConfigPaths(dir, file string) (string, string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", "", err
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(dir, file)
	}
	return dir, file, nil
}

func kernelEnvironment() []string {
	env := os.Environ()
	filtered := env[:0]
	for _, entry := range env {
		key, _, _ := strings.Cut(entry, "=")
		// Mihomo lets these override its config, controller and shell hooks.
		if !strings.HasPrefix(strings.ToUpper(key), "CLASH_") {
			filtered = append(filtered, entry)
		}
	}
	return filtered
}

func launchKernel(exe, dir string, mask *diagnosticMask, args ...string) (*Process, error) {
	exe, err := filepath.Abs(exe)
	if err != nil {
		return nil, err
	}
	end, err := acquire(exe)
	if err != nil {
		return nil, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		end()
		return nil, err
	}
	child, err := startKernelChild(exe, dir, writer, args)
	_ = writer.Close()
	if err != nil {
		_ = reader.Close()
		end()
		return nil, fmt.Errorf("start mihomo: %s", mask.clean(err.Error(), false))
	}
	p := &Process{child: child, done: make(chan struct{}), mask: mask}
	drained := make(chan struct{})
	go func() {
		_, _ = io.Copy(&p.tail, reader)
		_ = reader.Close()
		close(drained)
	}()
	go func() {
		code := child.wait()
		p.mu.Lock()
		p.exitCode, p.exited = code, true
		p.mu.Unlock()
		<-drained
		end()
		close(p.done)
	}()
	return p, nil
}

func runKernelCommand(ctx context.Context, exe, dir string, showOutput bool, secrets []string, args ...string) (int, string, error) {
	if err := ctx.Err(); err != nil {
		return 0, "", err
	}
	mask := &diagnosticMask{}
	mask.add(secrets, !showOutput)
	p, err := launchKernel(exe, dir, mask, args...)
	if err != nil {
		return 0, "", err
	}
	select {
	case <-p.Done():
		return p.exitCode, p.Log(), nil
	case <-ctx.Done():
		p.Stop()
		return 0, "", ctx.Err()
	}
}

// Done is closed when the process has ended, by Stop or on its own.
func (p *Process) Done() <-chan struct{} { return p.done }

// Err is why the process ended: nil while it runs or after Stop, else an
// *ExitError.
func (p *Process) Err() error {
	select {
	case <-p.done:
		if !p.stopping {
			return &ExitError{Code: p.exitCode, Log: p.Log()}
		}
	default:
	}
	return nil
}

// Stop ends the process and its children, and waits for it.
func (p *Process) Stop() {
	p.mu.Lock()
	if !p.exited && !p.stopping {
		p.stopping = true
		p.child.kill()
	}
	p.mu.Unlock()
	<-p.done
}

// Mask redacts additional values from logs and controller errors of the
// run, including output already captured. Call it before reading logs.
func (p *Process) Mask(secrets ...string) { p.mask.add(secrets, false) }

// Log is the end of what the process wrote, at most 16 KiB, with the
// secrets of this run (the API's, the listeners') masked.
func (p *Process) Log() string {
	output, cut := p.tail.snapshot()
	output = p.mask.clean(output, cut)
	if len(output) > tailSize {
		output = output[len(output)-tailSize:]
	}
	return output
}

const tailSize = 16 << 10

// tailBuffer keeps the last 16 KiB of combined output.
type tailBuffer struct {
	mu      sync.Mutex
	buf     [tailSize]byte
	next, n int
	cut     bool
}

func (b *tailBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(data)
	b.cut = b.cut || b.n+n > len(b.buf)
	if n >= len(b.buf) {
		copy(b.buf[:], data[n-len(b.buf):])
		b.next, b.n = 0, len(b.buf)
	} else {
		first := copy(b.buf[b.next:], data)
		copy(b.buf[:], data[first:])
		b.next = (b.next + n) % len(b.buf)
		b.n = min(b.n+n, len(b.buf))
	}
	return n, nil
}

func (b *tailBuffer) snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.n < len(b.buf) {
		return string(b.buf[:b.n]), false
	}
	return string(b.buf[b.next:]) + string(b.buf[:b.next]), b.cut
}

// ExitError is a process that ended on its own.
type ExitError struct {
	Code int
	Log  string
}

func (e *ExitError) Error() string { return ErrExited.Error() }
func (e *ExitError) Unwrap() error { return ErrExited }
