package app

import (
	"context"
	"errors"
	"time"

	"finallyshell/internal/monitor"
	"golang.org/x/crypto/ssh"
)

type siteReadOnlyQueryStatus uint8

const (
	siteReadOnlyQueryOK siteReadOnlyQueryStatus = iota
	siteReadOnlyQueryUnavailable
	siteReadOnlyQueryFailed
)

// siteReadOnlyQueries belongs to one session's view on the UI thread. Keep it
// across selection and mode changes so obsolete requests retain their SSH
// slot until they return. Each method accepts only an explicit user request.
type siteReadOnlyQueries struct {
	file, hint siteReadOnlyQuery[string]
	startup    siteReadOnlyQuery[siteStartupHistory]
	baota      siteReadOnlyQuery[bool]
	visible    func() bool // optional guard for the presenting window or tab
}

// readFile returns false without a callback if the request is no longer
// allowed. A successful callback contains only the explicitly requested
// file's text; it is never populated from a hint.
func (q *siteReadOnlyQueries) readFile(a *App, s *Session, scope siteScope, file string, publish func(siteReadOnlyQueryStatus, string)) bool {
	current := q.guard(s, scope, false)
	if file == "" || !current() {
		return false
	}
	read := siteReadOnlyQueryReader(s)
	q.file.latest = &siteReadOnlyRequest[string]{scope: scope, current: current, publish: publish, read: func(ctx context.Context) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return monitor.ReadNginxManualConfig(ctx, read, file)
	}}
	q.file.start(a)
	return true
}

// readHint requires an explicitly selected complete process identity. A
// successful callback returns a candidate path, not authority to open it.
func (q *siteReadOnlyQueries) readHint(a *App, s *Session, scope siteScope, publish func(siteReadOnlyQueryStatus, string)) bool {
	process := scope.process
	current := q.guard(s, scope, true)
	if process.PID <= 0 || process.StartTicks == 0 || process.Executable == "" || process.MountNamespace == "" || !current() {
		return false
	}
	read := siteReadOnlyQueryReader(s)
	q.hint.latest = &siteReadOnlyRequest[string]{scope: scope, current: current, publish: publish, read: func(ctx context.Context) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return monitor.ReadNginxSystemdConfigHint(ctx, read, process)
	}}
	q.hint.start(a)
	return true
}

func siteReadOnlyQueryReader(s *Session) func(context.Context, string) (string, string, error) {
	read := sitesReader(s)
	return func(ctx context.Context, script string) (string, string, error) {
		return read(ctx, script, nil, nil)
	}
}

func siteReadOnlyQueryCurrent(s *Session, scope siteScope) bool {
	return s.server.sites.readOnly && siteSessionScopeCurrent(s, scope) && sitesCanRead(s, scope.client)
}

func (q *siteReadOnlyQueries) guard(s *Session, scope siteScope, selected bool) func() bool {
	visible := q.visible
	return func() bool {
		return siteReadOnlyQueryCurrent(s, scope) && (!selected || siteScopeCurrent(s, scope)) && (visible == nil || visible())
	}
}

// invalidate discards outstanding results and queued work when the view is
// abandoned. It neither closes a connection nor frees a blocked channel slot.
func (q *siteReadOnlyQueries) invalidate() {
	q.file.invalidate()
	q.hint.invalidate()
	q.startup.invalidate()
	q.baota.invalidate()
}

func (q *siteReadOnlyQuery[T]) invalidate() {
	q.latest = nil
	for _, cancel := range q.running {
		cancel()
	}
}

type siteReadOnlyRequest[T any] struct {
	scope   siteScope
	current func() bool
	read    func(context.Context) (T, error)
	publish func(siteReadOnlyQueryStatus, T)
}

type siteReadOnlyQuery[T any] struct {
	latest  *siteReadOnlyRequest[T]
	running map[*ssh.Client]context.CancelFunc
}

func (q *siteReadOnlyQuery[T]) start(a *App) {
	req := q.latest
	if req == nil || q.running[req.scope.client] != nil {
		return
	}
	scope := req.scope
	if !req.current() {
		q.latest = nil
		return
	}
	ctx, cancel := context.WithCancel(scope.life)
	if q.running == nil {
		q.running = make(map[*ssh.Client]context.CancelFunc)
	}
	// NewSession need not observe ctx. Only an actual return frees this slot.
	q.running[scope.client] = cancel
	go func() {
		defer cancel()
		value, err := req.read(ctx)
		status := siteReadOnlyQueryOK
		if err != nil {
			var zero T
			value, status = zero, siteReadOnlyQueryFailed
			if errors.Is(err, monitor.ErrNginxManualPreviewUnavailable) || errors.Is(err, monitor.ErrNginxSystemdConfigHintUnavailable) {
				status = siteReadOnlyQueryUnavailable
			}
		}
		a.post(func() {
			delete(q.running, scope.client)
			if q.latest != req {
				q.start(a)
				return
			}
			q.latest = nil
			if req.current() {
				req.publish(status, value)
			}
		})
	}()
}
