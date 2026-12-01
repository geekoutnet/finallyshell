package app

import (
	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

type siteReadOnlyViewState struct {
	frame, selectionGeneration uint64
	surface                    *Session
	candidateFor               monitor.NginxProcess
	candidatePath              string
	candidatePending           bool
	candidateChecked           bool
	history                    siteStartupHistory
	historyPending             bool
	historyFailed              bool
	manualPath                 string
	preview                    *siteReadonlyPreview
	previewPending             bool
	previewFailed              bool
	baotaFor                   monitor.NginxProcess
	baotaChecked, baotaPending bool
	baotaConfirmed             bool
	baotaAddress               string
}

func clearSiteReadOnlyView(s *Session) {
	s.server.siteQueries.invalidate()
	s.server.sites.readOnlyView = siteReadOnlyViewState{}
	if run := s.server.sites.processRead; run != nil && s.server.sites.readOnly {
		run.discard()
	}
}

func (a *App) clearVisibleSiteReadOnly() {
	if s := a.visibleSiteReadOnly; s != nil {
		clearSiteReadOnlyView(s)
		a.visibleSiteReadOnly = nil
	}
}

// Any frame away from the view drops its preview and queued requests, even if
// the underlying connection and selected process are unchanged.
func (a *App) finishSiteReadOnlyFrame() {
	s := a.visibleSiteReadOnly
	if s != nil && (!s.server.sites.readOnly || s.server.sites.readOnlyView.frame != a.frame || !a.sitesPageVisible(s)) {
		a.clearVisibleSiteReadOnly()
	}
}

func (a *App) siteReadOnlySection(c *ui.Context, s *Session) {
	page := &s.server.sites
	view, q := &page.readOnlyView, &s.server.siteQueries
	scope, surface := siteScopeFor(s), a.current()
	canPresent := func() bool { return a.current() == surface && a.sitesPageVisible(s) }
	visible := func() bool { return a.visibleSiteReadOnly == s && view.surface == surface && canPresent() }
	current := func() bool { return visible() && siteReadOnlyQueryCurrent(s, scope) }
	if canPresent() && siteReadOnlyQueryCurrent(s, scope) {
		if previous := a.visibleSiteReadOnly; previous != nil && previous != s {
			clearSiteReadOnlyView(previous)
		}
		if view.surface != nil && view.surface != surface {
			clearSiteReadOnlyView(s)
		}
		a.visibleSiteReadOnly, view.surface, view.frame = s, surface, a.frame
		q.visible = visible
	}
	if view.selectionGeneration != scope.selectionGeneration {
		q.hint.invalidate()
		q.startup.invalidate()
		q.baota.invalidate()
		view.changeSelection(scope.selectionGeneration)
	}
	model := siteReadonlyModel{
		Scan: page.siteReadOnlyScanState(), Processes: page.processScan.Processes, Selected: scope.process,
		CandidateFor: view.candidateFor, CandidatePath: view.candidatePath, CandidatePending: view.candidatePending, CandidateChecked: view.candidateChecked,
		HistoricalFor: scope.process, HistoricalPath: view.history.path, HistoricalTime: view.history.observed, HistoricalSigner: view.history.signer,
		HistoricalPending: view.historyPending, HistoricalFailed: view.historyFailed,
		ManualPath: view.manualPath, Preview: view.preview, PreviewPending: view.previewPending, PreviewFailed: view.previewFailed,
	}
	if current() {
		a.setSiteReadonlyBaoTaModel(s, scope, &model, current)
		model.OnBack = func() {
			if current() {
				a.setSiteReadOnly(s, false)
			}
		}
		model.OnRefresh = func() {
			if current() {
				a.refreshSiteProcesses(s, sitesReader(s))
			}
		}
		model.OnSelect = func(process monitor.NginxProcess) {
			if !current() || !a.selectSiteProcess(s, scope, process) {
				return
			}
			selected := siteScopeFor(s)
			if selected.selectionGeneration != scope.selectionGeneration {
				q.hint.invalidate()
				q.startup.invalidate()
				q.baota.invalidate()
				view.changeSelection(selected.selectionGeneration)
			}
			view.candidateFor, view.candidatePath, view.candidateChecked = selected.process, "", false
			view.candidatePending = q.readHint(a, s, selected, func(status siteReadOnlyQueryStatus, path string) {
				if a.sitesPageVisible(s) {
					view.candidatePending, view.candidateChecked = false, true
					if status == siteReadOnlyQueryOK {
						view.candidatePath = path
					}
				}
			})
		}
		if scope.process.PID > 0 && s.sshPeer.Endpoint != "" && s.sshPeer.Fingerprint != "" {
			model.OnImportHistory = func() {
				if !current() || !siteScopeCurrent(s, scope) || view.historyPending {
					return
				}
				view.history, view.historyFailed = siteStartupHistory{}, false
				title := locales.SiteReadonlyHistoryImport()
				view.historyPending = q.readStartup(a, s, scope, func() (string, error) {
					return a.plat.OpenFile(WindowMain, title, "")
				}, func(status siteReadOnlyQueryStatus, history siteStartupHistory) {
					view.historyPending, view.historyFailed = false, status != siteReadOnlyQueryOK
					view.history = history
				})
			}
		}
		model.OnManualPathChange = func(path string) {
			if current() && view.manualPath != path {
				q.file.invalidate()
				view.manualPath, view.preview, view.previewPending, view.previewFailed = path, nil, false, false
			}
		}
		model.OnPreview = func(path string) {
			if !current() || path == "" || path != view.manualPath {
				return
			}
			view.preview, view.previewFailed = nil, false
			view.previewPending = q.readFile(a, s, scope, path, func(status siteReadOnlyQueryStatus, text string) {
				if a.sitesPageVisible(s) {
					view.previewPending, view.previewFailed = false, status != siteReadOnlyQueryOK
					if status == siteReadOnlyQueryOK {
						view.preview = &siteReadonlyPreview{Path: path, Text: text}
					}
				}
			})
		}
	}
	siteReadonlyView(c, model)
}

func (view *siteReadOnlyViewState) changeSelection(generation uint64) {
	view.selectionGeneration = generation
	view.candidateFor = monitor.NginxProcess{}
	view.candidatePath, view.candidatePending, view.candidateChecked = "", false, false
	view.history, view.historyPending, view.historyFailed = siteStartupHistory{}, false, false
	view.baotaFor = monitor.NginxProcess{}
	view.baotaChecked, view.baotaPending, view.baotaConfirmed, view.baotaAddress = false, false, false, ""
}

func (page *serverSitesPage) siteReadOnlyScanState() siteReadonlyScanState {
	switch {
	case page.processRead != nil:
		return siteReadonlyScanning
	case !page.processKnown:
		return siteReadonlyUnscanned
	case page.processScan.Incomplete:
		return siteReadonlyIncomplete
	default:
		return siteReadonlyComplete
	}
}
