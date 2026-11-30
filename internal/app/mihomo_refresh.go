package app

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math/rand/v2"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/internal/subscription"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

var refreshNodes = subscription.Refresh

const (
	mihomoRefreshTick = 30 * time.Second
	mihomoJitterLimit = 3 * time.Minute

	mihomoRefreshDownload    = "download"
	mihomoRefreshTimeout     = "timeout"
	mihomoRefreshRoute       = "route"
	mihomoRefreshNoKernel    = "kernel"
	mihomoRefreshSystemProxy = "system-proxy"
	mihomoRefreshCredentials = "credentials"
	mihomoRefreshProviders   = "providers"
	mihomoRefreshProviderGet = "provider-download"
	mihomoRefreshNoEntries   = "no-nodes"
	mihomoRefreshCheck       = "check"
	mihomoRefreshSave        = "save"
)

type mihomoRefreshState struct {
	next     time.Time
	failures int
	job      *mihomoRefreshJob
}

type mihomoRefreshJob struct {
	id        string
	ctx       context.Context
	cancel    context.CancelFunc
	client    *http.Client
	result    *subscription.Result
	providers []string
}

func mihomoRefreshErrorText(problem string) string {
	switch problem {
	case mihomoRefreshTimeout:
		return locales.ErrTimeout()
	case mihomoRefreshRoute:
		return locales.MihomoRouteFailed()
	case mihomoRefreshNoKernel:
		return locales.MihomoKernelNeeded()
	case mihomoRefreshSystemProxy:
		return locales.MihomoSystemProxyFailed()
	case mihomoRefreshCredentials:
		return locales.MihomoCredentialFailed()
	case mihomoRefreshProviders:
		return locales.MihomoProvidersPending()
	case mihomoRefreshProviderGet:
		return locales.MihomoProviderFailed()
	case mihomoRefreshNoEntries:
		return locales.MihomoNoEntries()
	case mihomoRefreshCheck:
		return locales.MihomoValidationFailed()
	case mihomoRefreshSave:
		return locales.MihomoSaveFailed()
	default:
		return locales.MihomoDownloadFailed()
	}
}

func mihomoDownloadProblem(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return mihomoRefreshTimeout
	case errors.Is(err, mihomo.ErrNotInstalled), errors.Is(err, mihomo.ErrWrongVersion):
		return mihomoRefreshNoKernel
	case errors.Is(err, errMihomoSystemProxy):
		return mihomoRefreshSystemProxy
	case errors.Is(err, mihomo.ErrNodeMissing), errors.Is(err, mihomo.ErrNodeGone):
		return mihomoRefreshRoute
	default:
		return mihomoRefreshDownload
	}
}

func mihomoRefreshInterval(src *config.MihomoSource) time.Duration {
	if src.Interval <= 0 {
		return mihomoDefaultHours * time.Hour
	}
	return time.Duration(min(src.Interval, mihomoMaxHours*60)) * time.Minute
}

func mihomoRefreshRetry(failures int, interval time.Duration) time.Duration {
	steps := [...]time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour}
	return min(interval, steps[min(max(failures-1, 0), len(steps)-1)])
}

func (a *App) mihomoRefreshState(id string) *mihomoRefreshState {
	m := &a.mihomo.mgr
	if m.refresh == nil {
		m.refresh = make(map[string]*mihomoRefreshState)
	}
	state := m.refresh[id]
	if state == nil {
		state = &mihomoRefreshState{}
		m.refresh[id] = state
	}
	return state
}

func (a *App) mihomoNextRefresh(src *config.MihomoSource) time.Time {
	m := &a.mihomo.mgr
	state := a.mihomoRefreshState(src.ID)
	if state.next.IsZero() {
		interval := mihomoRefreshInterval(src)
		base := src.UpdatedAt
		if src.Error != "" && !src.TriedAt.IsZero() {
			state.failures = max(state.failures, 1)
			base, interval = src.TriedAt, mihomoRefreshRetry(state.failures, interval)
		}
		due := base.Add(interval)
		if due.Before(m.time()) {
			due = m.time()
		}
		if src.Error == "" {
			delay := time.Duration(rand.Int64N(int64(mihomoJitterLimit)))
			if m.jitter != nil {
				delay = m.jitter()
			}
			due = due.Add(delay)
		}
		state.next = due
	}
	return state.next
}

// Only enabled subscriptions need a timer. It keeps ticking after the
// window closes and its callback never reads UI state on its own goroutine.
func (a *App) scheduleMihomoRefresh() {
	m := &a.mihomo.mgr
	if m.life.Err() != nil || m.refreshTicker != nil {
		return
	}
	if !slices.ContainsFunc(a.mihomo.store.Sources, func(src *config.MihomoSource) bool {
		return src.Kind == config.MihomoURL && src.AutoRefresh
	}) {
		return
	}
	life := m.life
	ticker := time.NewTicker(mihomoRefreshTick)
	m.refreshTicker = ticker
	go func() {
		var pending atomic.Bool
		for {
			select {
			case <-life.Done():
				return
			case <-ticker.C:
				if pending.CompareAndSwap(false, true) {
					a.post(func() {
						pending.Store(false)
						a.tickMihomoRefresh()
					})
				}
			}
		}
	}()
}

func (a *App) tickMihomoRefresh() {
	m := &a.mihomo.mgr
	if m.life.Err() != nil {
		return
	}
	now := m.time()
	for _, source := range a.mihomo.store.Sources {
		if source.AutoRefresh && a.canRefreshMihomo(source) && !now.Before(a.mihomoNextRefresh(source)) {
			a.startMihomoRefresh(source, true)
		}
	}
}

func (a *App) canRefreshMihomo(source *config.MihomoSource) bool {
	m := &a.mihomo.mgr
	if source == nil || source.Kind != config.MihomoURL || m.deleting != nil && m.deleting.busy ||
		m.importing != nil && m.importing.sourceID == source.ID {
		return false
	}
	state := m.refresh[source.ID]
	return state == nil || state.job == nil
}

func (a *App) startMihomoRefresh(source *config.MihomoSource, automatic bool) {
	if !a.canRefreshMihomo(source) {
		return
	}
	m := &a.mihomo.mgr
	state := a.mihomoRefreshState(source.ID)
	ctx, cancel := context.WithCancel(m.life)
	job := &mihomoRefreshJob{id: source.ID, ctx: ctx, cancel: cancel}
	state.job = job
	if source.Via == config.MihomoViaNode && !a.mihomoKernelAvailable() {
		if !automatic {
			m.kernelNotice = true
		}
		a.finishMihomoRefresh(job, mihomoRefreshNoKernel)
		return
	}
	client, err := a.mihomoHTTPClient(source.Via, source.ViaNode)
	if err != nil {
		a.finishMihomoRefresh(job, mihomoDownloadProblem(err))
		return
	}
	job.client = client
	a.secrets.queue.do(func() {
		if ctx.Err() != nil {
			return
		}
		address, found, err := a.plat.SecretGet(mihomoSourceSecret(job.id))
		if err != nil || !found || mihomoHTTPURL(address) == nil {
			a.post(func() { a.finishMihomoRefresh(job, mihomoRefreshCredentials) })
			return
		}
		approved, _, _ := a.plat.SecretGet(mihomoProvidersSecret(job.id))
		go func() {
			result, err := subscriptionFetch(ctx, client, address)
			a.post(func() {
				if !a.mihomoRefreshCurrent(job) {
					return
				}
				if err != nil || result == nil {
					a.finishMihomoRefresh(job, mihomoDownloadProblem(err))
					return
				}
				job.result = result
				if len(result.Providers) == 0 {
					a.checkMihomoRefresh(job)
					return
				}
				job.providers = slices.Clone(result.Providers)
				if mihomoProvidersApproved(job.providers, approved) {
					a.fetchMihomoRefreshProviders(job, false)
				} else if !automatic && a.windowOpen(windowMihomo) && !a.Locked() &&
					m.refreshConsent == nil && m.importing == nil && m.settings == nil && m.deleting == nil && !m.showLog {
					m.refreshConsent = job
				} else {
					a.finishMihomoRefresh(job, mihomoRefreshProviders)
				}
			})
		}()
	})
}

func mihomoProvidersApproved(addresses []string, approved string) bool {
	var hosts []string
	if json.Unmarshal([]byte(approved), &hosts) != nil {
		return false
	}
	for host := range mihomoProviderOrigins(addresses) {
		if !slices.Contains(hosts, host) {
			return false
		}
	}
	return len(hosts) > 0
}

func (a *App) mihomoRefreshConsentView(c *ui.Context) {
	job := a.mihomo.mgr.refreshConsent
	if job == nil {
		return
	}
	open := true
	ui.Modal(c.Key("mihomo-refresh-providers"), &open, func() {
		a.mihomoProviderQuestion(c, job.providers, "", nil,
			func() { a.answerMihomoRefreshConsent(false) }, func() { a.answerMihomoRefreshConsent(true) })
	})
	if !open {
		a.answerMihomoRefreshConsent(false)
	}
}

func (a *App) answerMihomoRefreshConsent(accept bool) {
	if job := a.mihomo.mgr.refreshConsent; job != nil {
		a.mihomo.mgr.refreshConsent = nil
		if accept {
			a.fetchMihomoRefreshProviders(job, true)
			return
		}
		a.finishMihomoRefresh(job, mihomoRefreshProviders)
	}
}

func (a *App) fetchMihomoRefreshProviders(job *mihomoRefreshJob, remember bool) {
	result, addresses := job.result, job.providers
	go func() {
		err := fetchMihomoProviders(job.ctx, job.client, result, addresses)
		a.post(func() {
			if !a.mihomoRefreshCurrent(job) {
				return
			}
			if err != nil {
				a.finishMihomoRefresh(job, mihomoRefreshProviderGet)
				return
			}
			if remember {
				a.secrets.queue.do(func() {
					if job.ctx.Err() != nil {
						return
					}
					err := a.rememberMihomoProviders(job.id, slices.Sorted(maps.Keys(mihomoProviderOrigins(addresses))))
					a.post(func() {
						if !a.mihomoRefreshCurrent(job) {
							return
						}
						if err != nil {
							a.finishMihomoRefresh(job, mihomoRefreshCredentials)
							return
						}
						a.checkMihomoRefresh(job)
					})
				})
				return
			}
			a.checkMihomoRefresh(job)
		})
	}()
}

func (a *App) checkMihomoRefresh(job *mihomoRefreshJob) {
	if len(job.result.Entries) != 0 && !mihomoHasEntries(job.result) {
		a.finishMihomoRefresh(job, mihomoRefreshNoEntries)
		return
	}
	if len(job.result.Entries) == 0 {
		a.finishMihomoRefresh(job, "")
		return
	}
	path, err := mihomoKernelPath(a.mihomo.kernel)
	if err != nil {
		// Downloading and refreshing the library don't start the runtime.
		a.finishMihomoRefresh(job, "")
		return
	}
	checkLocal := a.mihomo.checkLocal
	go func() {
		problem := ""
		if mihomoCheckSelectedKernel(checkLocal) != nil || checkMihomoEntries(job.ctx, path, job.result) != nil {
			problem = mihomoRefreshCheck
		} else if !mihomoHasEntries(job.result) {
			problem = mihomoRefreshNoEntries
		}
		a.post(func() { a.finishMihomoRefresh(job, problem) })
	}()
}

func (a *App) mihomoRefreshCurrent(job *mihomoRefreshJob) bool {
	state := a.mihomo.mgr.refresh[job.id]
	return job.ctx.Err() == nil && state != nil && state.job == job
}

func (a *App) finishMihomoRefresh(job *mihomoRefreshJob, problem string) {
	if !a.mihomoRefreshCurrent(job) {
		return
	}
	m := &a.mihomo.mgr
	state := m.refresh[job.id]
	state.job, state.next = nil, time.Time{}
	job.stop()
	at := m.time()
	if problem == "" {
		next := cloneMihomoStore(a.mihomo.store)
		if src := next.Source(job.id); src != nil {
			merged := refreshNodes(next, src, job.result, at)
			if a.saveMihomoStore(next) == nil {
				state.failures = 0
				for _, node := range slices.Concat(merged.Updated, merged.Gone) {
					a.forgetMihomoDelay(node.ID)
				}
				return
			}
			problem = mihomoRefreshSave
		}
	}
	if src := a.mihomo.store.Source(job.id); src != nil {
		state.failures++
		src.TriedAt, src.Error = at, problem
		state.next = at.Add(mihomoRefreshRetry(state.failures, mihomoRefreshInterval(src)))
		if a.mihomo.saveStore(a.mihomo.store) != nil {
			m.message = locales.MihomoSaveFailed()
		}
	}
}

func (a *App) cancelMihomoRefresh(id string) {
	m := &a.mihomo.mgr
	if state := m.refresh[id]; state != nil && state.job != nil {
		state.job.stop()
		if m.refreshConsent == state.job {
			m.refreshConsent = nil
		}
	}
	delete(m.refresh, id)
}

func (job *mihomoRefreshJob) stop() {
	job.cancel()
	if job.client != nil {
		job.client.CloseIdleConnections()
	}
}
