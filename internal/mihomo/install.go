package mihomo

import (
	"context"
	"net/http"
	"runtime"
)

// Installing the kernel: Dir/<Version>/mihomo[.exe], unpacked from the
// pinned Asset into a temporary folder next to it and moved in whole, so
// it is complete or absent, with kernel.json beside it. Only the pinned
// version is ever installed or run. Model: internal/browserkernel.

// Progress is a download's: Done of Total bytes, Total 0 when unknown.
type Progress struct {
	Done, Total int64
}

// Kernel finds, downloads and checks the kernel.
type Kernel struct {
	// Dir is the kernels' folder: config.MihomoDir()/kernel.
	Dir          string
	GOOS, GOARCH string
	// Local is an executable of the user's own, used instead of the
	// download when set (config.MihomoSettings.LocalKernel).
	Local string
}

// NewKernel is a Kernel for dir, for this system.
func NewKernel(dir string) *Kernel {
	return &Kernel{Dir: dir, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH}
}

// Path is the executable to run: Local when set, else the installed
// download; ErrNotInstalled for none. It does not run it.
func (k *Kernel) Path() (string, error) {
	return "", ErrNotImplemented
}

// Installed reports whether the pinned download is installed.
func (k *Kernel) Installed() bool { return false }

// Install downloads the pinned Asset with c, checks its SHA256
// (ErrChecksum), unpacks it and swaps it in, calling progress as it goes.
// It resumes or retries a transient failure, as browserkernel does, and
// gives up when ctx ends. ErrBusy while another Install runs.
func (k *Kernel) Install(ctx context.Context, c *http.Client, progress func(Progress)) error {
	return ErrNotImplemented
}

// Remove deletes the installed download; ErrBusy while it runs.
func (k *Kernel) Remove() error { return ErrNotImplemented }

// CheckVersion runs `exe -v` and fails with ErrWrongVersion unless it
// says Version.
func CheckVersion(ctx context.Context, exe string) error {
	return ErrNotImplemented
}

// Check runs `exe -t -d dir -f file`, mihomo's test of a configuration,
// and returns what it says when it fails.
func Check(ctx context.Context, exe, dir, file string) error {
	return ErrNotImplemented
}
