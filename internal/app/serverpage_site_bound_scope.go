package app

import (
	"finallyshell/internal/monitor"
	"finallyshell/internal/sshx"
)

// siteBoundTrial is an application-scoped lifecycle experiment. It has no
// product caller and neither proves a binding nor provides a remote executor.
// Its state, view captures and callbacks (except execute) belong to the UI thread.
type siteBoundTrial struct {
	app               *App
	visibleGeneration uint64
	active            map[siteBoundTrialDomain]*siteBoundTrialRequest
}

// The fixture supplies the config domain. Session, client and endpoint guard
// the view, but don't separate slots for aliases of the same management host.
type siteBoundTrialDomain struct {
	peer    sshx.PeerIdentity
	config  string
	process monitor.NginxProcess
}

func (d siteBoundTrialDomain) overlaps(other siteBoundTrialDomain) bool {
	return d.peer.Fingerprint == other.peer.Fingerprint && (d.config == other.config || d.process == other.process)
}

type siteBoundTrialHooks struct {
	permit          func(done func(bool)) // must start without blocking the UI; done may run on any goroutine
	execute         func() error          // fake executor only; may block after the UI dispatches it
	record, publish func(error)           // original transaction ledger and current view, respectively
}

type siteBoundTrialRequest struct {
	scope                             siteScope
	domain                            siteBoundTrialDomain
	surface                           *Session
	visibleGeneration, lockGeneration uint64
	running                           bool
}

// invalidateView advances the experiment's visibility token on a leave or
// replacement event, including a round trip before the next posted check.
// No existing UI events are wired to the experiment.
func (trial *siteBoundTrial) invalidateView() {
	trial.visibleGeneration++
	for domain, req := range trial.active {
		if !req.running {
			delete(trial.active, domain)
		}
	}
}

func (trial *siteBoundTrial) current(req *siteBoundTrialRequest) bool {
	a, s := trial.app, req.scope.owner
	return req.visibleGeneration == trial.visibleGeneration && req.lockGeneration == a.lock.generation && !a.Locked() &&
		a.visibleSiteReadOnly == s && a.current() == req.surface && a.sitesPageVisible(s) && s.server.sites.readOnly &&
		req.scope.client != nil && s.sshPeer == req.domain.peer && siteScopeCurrent(s, req.scope)
}

func (trial *siteBoundTrial) reserve(req *siteBoundTrialRequest) bool {
	for domain, active := range trial.active {
		if !active.running && !trial.current(active) {
			delete(trial.active, domain)
			continue
		}
		if domain.overlaps(req.domain) {
			return false
		}
	}
	if trial.active == nil {
		trial.active = make(map[siteBoundTrialDomain]*siteBoundTrialRequest)
	}
	trial.active[req.domain] = req
	return true
}

// prepare captures the same selection and synthetic target that confirmation
// saw. Its returned confirmation and the asynchronous permission callback
// enter through post; neither can be replayed.
func (trial *siteBoundTrial) prepare(s *Session, config string, hooks siteBoundTrialHooks) func() {
	a, scope, peer := trial.app, siteScopeFor(s), s.sshPeer
	req := &siteBoundTrialRequest{
		scope: scope, domain: siteBoundTrialDomain{peer, config, scope.process}, surface: a.current(),
		visibleGeneration: trial.visibleGeneration, lockGeneration: a.lock.generation,
	}
	p := scope.process
	consumed := config == "" || peer.Endpoint == "" || peer.Fingerprint == "" ||
		p.PID <= 0 || p.StartTicks == 0 || p.Executable == "" || p.MountNamespace == "" ||
		hooks.permit == nil || hooks.execute == nil || hooks.record == nil || !trial.current(req)
	permissionAnswered := false
	return func() {
		a.post(func() {
			if consumed {
				return
			}
			consumed = true
			if !trial.current(req) || !trial.reserve(req) {
				return
			}
			hooks.permit(func(allowed bool) {
				a.post(func() {
					if permissionAnswered || trial.active[req.domain] != req {
						return
					}
					permissionAnswered = true
					if !allowed || !trial.current(req) {
						delete(trial.active, req.domain)
						return
					}
					a.post(func() { trial.dispatch(req, hooks) })
				})
			})
		})
	}
}

func (trial *siteBoundTrial) dispatch(req *siteBoundTrialRequest, hooks siteBoundTrialHooks) {
	if trial.active[req.domain] != req {
		return
	}
	if !trial.current(req) {
		delete(trial.active, req.domain)
		return
	}
	// This UI turn is the dispatch boundary. From here on, invalidation only
	// suppresses publication; it cannot prove the executor did not run.
	req.running = true
	go func() {
		result := hooks.execute()
		trial.app.post(func() {
			hooks.record(result)
			if trial.active[req.domain] == req {
				delete(trial.active, req.domain)
			}
			if hooks.publish != nil && trial.current(req) {
				hooks.publish(result)
			}
		})
	}()
}
