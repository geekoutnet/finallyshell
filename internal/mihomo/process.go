package mihomo

import (
	"context"
	"time"
)

// The kernel's process: started with `-d <work dir> -f <config file>`,
// with no window on Windows, in a job object (Windows) or process group
// (Unix) so that it ends with the app even when the app crashes, as
// internal/aicli's processes do (proc_windows.go, proc_unix.go: copy, do
// not import). It is ready when its API answers GET /version.

// Process is a running kernel.
type Process struct{}

// Start starts exe with the configuration file in dir and waits until
// api answers, at most timeout: ErrStartTimeout, or an *ExitError when it
// ends before.
func Start(ctx context.Context, exe, dir, file string, api *API, timeout time.Duration) (*Process, error) {
	return nil, ErrNotImplemented
}

// Done is closed when the process has ended, by Stop or on its own.
func (p *Process) Done() <-chan struct{} { return nil }

// Err is why the process ended: nil while it runs or after Stop, else an
// *ExitError.
func (p *Process) Err() error { return nil }

// Stop ends the process and its children, and waits for it.
func (p *Process) Stop() {}

// Log is the end of what the process wrote, at most 16 KiB, with the
// secrets of this run (the API's, the listeners') masked.
func (p *Process) Log() string { return "" }

// ExitError is a process that ended on its own.
type ExitError struct {
	Code int
	Log  string
}

func (e *ExitError) Error() string { return ErrExited.Error() }
func (e *ExitError) Unwrap() error { return ErrExited }
