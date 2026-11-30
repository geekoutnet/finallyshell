// Package mihomo runs the app's own mihomo process, the proxy kernel
// hosts connect through when their proxy is a Mihomo node
// (config.ProxyMihomo). See docs/superpowers/specs/2026-11-30-mihomo-design.md.
//
// The kernel is a pinned release (release.go), downloaded on first use and
// checked against its SHA256, or a local executable of the same version
// (install.go). One process serves every host (process.go), controlled by
// its HTTP API on loopback with a secret of this run (api.go). Each node in
// use has a SOCKS5 listener of its own on a loopback port the system gives
// out, with a user and password of this run, bound to that node alone; the
// nodes not in use are outbounds only, with no port (config.go, ports.go).
// Runtime (runtime.go) starts the process when a node is first needed,
// opens and closes listeners as hosts take and release nodes, reloads the
// configuration when the library changes, and stops the process when it
// has been idle for a while.
//
// The package never imports mihomo's own code (GPL-3.0): the kernel is a
// separate process. It never turns on TUN, the system proxy, DNS or rules
// other than MATCH,REJECT, and listens on 127.0.0.1 only.
package mihomo

import "errors"

// Errors of the kernel, shown to the user by internal/app.
var (
	// ErrUnsupported is a system with no pinned build.
	ErrUnsupported = errors.New("no mihomo build for this system")
	// ErrNotInstalled is no kernel downloaded and no local one set.
	ErrNotInstalled = errors.New("mihomo kernel not installed")
	// ErrChecksum is a download that does not match its pinned SHA256.
	ErrChecksum = errors.New("mihomo download does not match its checksum")
	// ErrWrongVersion is a local executable that is not the pinned version.
	ErrWrongVersion = errors.New("mihomo kernel is not the pinned version")
	// ErrBusy is installing while the kernel runs, or installing twice.
	ErrBusy = errors.New("mihomo kernel is busy")
	// ErrStartTimeout is a process whose API did not answer in time.
	ErrStartTimeout = errors.New("mihomo did not start in time")
	// ErrExited is a process that ended on its own; ExitError has its log.
	ErrExited = errors.New("mihomo exited")
	// ErrNodeMissing is a node the library does not have (deleted, or on
	// another computer: mihomo.json is not synced).
	ErrNodeMissing = errors.New("mihomo node not found")
	// ErrNodeGone is a node its subscription no longer has.
	ErrNodeGone = errors.New("mihomo node removed by its subscription")
	// ErrNoPort is no free loopback port after the retries.
	ErrNoPort = errors.New("no free local port for the mihomo listener")
	// ErrClosed is a Runtime used after Close.
	ErrClosed = errors.New("mihomo runtime closed")
	// ErrNotImplemented marks the skeleton's stubs; none is left once the
	// package is done.
	ErrNotImplemented = errors.New("not implemented")
)
