package app

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

type serverSitesPage struct {
	client              *ssh.Client
	status              monitor.NginxStatus
	statusPoll          sessionPoll
	inventory           monitor.NginxInventory
	processScan         monitor.NginxProcessScan
	selectedProcess     monitor.NginxProcess
	readOnly            bool
	managed             bool
	readOnlyView        siteReadOnlyViewState
	processKnown        bool
	generation          uint64
	selectionGeneration uint64
	legacyInFlight      int
	legacyCancel        context.CancelFunc
	processStarted      bool // first scan was started for this client
	processRead         *siteProcessRead
	processSeenFrame    uint64
	certificates        []monitor.Certificate
	certbot             []monitor.CertbotCertificate
	certFailures        []string
	schedule, certError string
	certbotNginx        bool
	loaded, reading     bool
	readErr             string
	denied              bool
	tabs                int
	sites, certs        dockerResourceTable
	dialog              *systemDialog
	recovery            *monitor.NginxChange
	read                systemRunner
	localTLS            func(context.Context, string) (monitor.Certificate, error)
	// tuning is the Nginx settings tab's form (serverpage_site_settings.go).
	tuning nginxTuning
}

// siteScope identifies the UI context of a request, not a capability to read
// configuration or make changes. Capture it before starting async work.
type siteScope struct {
	owner               *Session
	client              *ssh.Client
	life                context.Context
	process             monitor.NginxProcess
	generation          uint64
	selectionGeneration uint64
}

func siteScopeFor(s *Session) siteScope {
	page := &s.server.sites
	scope := siteScope{owner: s, client: page.client, life: systemContext(s), generation: page.generation}
	if page.readOnly {
		scope.process, scope.selectionGeneration = page.selectedProcess, page.selectionGeneration
	}
	return scope
}

func siteScopeCurrent(s *Session, scope siteScope) bool {
	page := &s.server.sites
	return siteSessionScopeCurrent(s, scope) && (!page.readOnly ||
		page.selectedProcess == scope.process && page.selectionGeneration == scope.selectionGeneration)
}

// A manual file read belongs to the connection and mode, not an instance.
func siteSessionScopeCurrent(s *Session, scope siteScope) bool {
	page := &s.server.sites
	return scope.owner == s && page.client == scope.client && systemReady(s, scope.client) && scope.life.Err() == nil &&
		page.generation == scope.generation
}

// setSiteReadOnly is an explicit mode change, not a consequence of discovery
// or navigation. Do not abandon pending recovery, or switch while an old
// operation or settings read can still reach the legacy runner.
func (a *App) setSiteReadOnly(s *Session, readOnly bool) bool {
	a.syncSiteSession(s)
	page := &s.server.sites
	if page.readOnly == readOnly {
		return true
	}
	if readOnly && siteReadOnlyBlockReason(page) != "" {
		return false
	}
	s.server.siteQueries.invalidate()
	a.stopSiteLegacyReads(page)
	*page = serverSitesPage{
		client: page.client, readOnly: readOnly, generation: page.generation + 1,
		processScan: page.processScan, processRead: page.processRead, processKnown: page.processKnown,
		processStarted: page.processStarted, processSeenFrame: page.processSeenFrame,
		tabs: page.tabs, read: page.read, localTLS: page.localTLS,
	}
	return true
}

func siteReadOnlyBlockReason(page *serverSitesPage) string {
	switch {
	case page.recovery != nil:
		return locales.SiteRestoreFirst()
	case page.legacyInFlight > 0 || page.reading:
		return locales.SiteBusy()
	}
	return ""
}

// beginSiteLegacyOperation runs on the UI thread before dispatch. The returned
// function also runs there and cannot release a newer connection's operation.
func beginSiteLegacyOperation(s *Session, scope siteScope) func() {
	page := &s.server.sites
	page.legacyInFlight++
	return func() {
		if page.client == scope.client && page.generation == scope.generation {
			page.legacyInFlight--
		}
	}
}

func (a *App) selectSiteProcess(s *Session, scope siteScope, process monitor.NginxProcess) bool {
	page := &s.server.sites
	if !page.readOnly || !siteScopeCurrent(s, scope) || process.PID <= 0 || !slices.Contains(page.processScan.Processes, process) {
		return false
	}
	if page.selectedProcess != process {
		page.changeSiteProcess(process)
	}
	return true
}

func (page *serverSitesPage) changeSiteProcess(process monitor.NginxProcess) {
	if page.readOnly {
		page.selectionGeneration++
		page.dialog, page.recovery = nil, nil
	}
	page.selectedProcess = process
}

func (page *serverSitesPage) applySiteProcessScan(scan monitor.NginxProcessScan) {
	page.processScan, page.processKnown = scan, true
	if page.selectedProcess != (monitor.NginxProcess{}) && !slices.Contains(scan.Processes, page.selectedProcess) {
		page.changeSiteProcess(monitor.NginxProcess{})
	}
}

// Revocation is an event, not just a check of the current setting: restoring
// monitoring must not revive the old view's requests.
func (a *App) revokeSiteReadOnly(host *config.Host) {
	for _, s := range a.sessions {
		if s.Host == host && s.server.sites.readOnly {
			clearSiteReadOnlyView(s)
			page := &s.server.sites
			page.generation++
			page.processStarted, page.processKnown = false, false
			page.processScan, page.selectedProcess = monitor.NginxProcessScan{}, monitor.NginxProcess{}
		}
	}
}

func (a *App) stopSiteLegacyReads(page *serverSitesPage) {
	a.stopPoll(&page.statusPoll)
	if page.legacyCancel != nil {
		page.legacyCancel()
	}
}

func (a *App) syncSiteSession(s *Session) {
	page := &s.server.sites
	if page.client == s.client {
		return
	}
	if page.dialog != nil && page.dialog.cancel != nil {
		page.dialog.cancel()
	}
	s.server.siteQueries.invalidate()
	a.stopSiteLegacyReads(page)
	*page = serverSitesPage{client: s.client, readOnly: page.readOnly, managed: page.managed, generation: page.generation + 1,
		tabs: page.tabs, read: page.read, localTLS: page.localTLS}
}

func (a *App) sitesRoot(s *Session) systemRunner {
	priv := a.sessionPrivilege(s).runner
	return func(ctx context.Context, script string, input io.Reader, progress func(string)) (string, string, error) {
		return priv.Run(ctx, monitor.NginxToolPath+script, monitor.PrivilegeOptions{Stdin: input, Progress: progress, ScriptStdin: true, Interrupt: progress != nil})
	}
}

func sitesReader(s *Session) systemRunner {
	if read := s.server.sites.read; read != nil {
		return read
	}
	client := s.client
	return func(ctx context.Context, script string, _ io.Reader, progress func(string)) (string, string, error) {
		return monitor.RunScript(ctx, client, script)
	}
}

func sitesCanRead(s *Session, client *ssh.Client) bool {
	return systemReady(s, client) && (client != nil || s.server.sites.read != nil)
}

func (a *App) refreshServerSites(s *Session) {
	a.refreshLegacySiteData(s)
	page, client := &s.server.sites, s.client
	if page.client == client && sitesCanRead(s, client) && a.sitesPageVisible(s) {
		a.noteSiteProcessesVisible(page)
		a.refreshSiteProcesses(s, sitesReader(s))
	}
}

// refreshLegacySiteData also serves the status poll, without scanning processes.
func (a *App) refreshLegacySiteData(s *Session) {
	page := &s.server.sites
	client := s.client
	if page.readOnly || page.client != client || page.reading || !sitesCanRead(s, client) || systemContext(s).Err() != nil {
		return
	}
	scope := siteScopeFor(s)
	ctx, cancel := context.WithTimeout(scope.life, 90*time.Second)
	page.reading, page.legacyCancel = true, cancel
	read, root := sitesReader(s), a.sitesRoot(s)
	go func() {
		defer cancel()
		status, statusErr := readSiteStatus(ctx, read)
		var inventory monitor.NginxInventory
		var readErr error
		if ctx.Err() == nil && status.Installed && !status.Custom {
			inventory, readErr = monitor.ReadNginxInventoryFrom(ctx, func(ctx context.Context, script string) (string, string, error) {
				return root(ctx, script, nil, nil)
			}, status.Conf)
		}
		if statusErr != nil {
			readErr = statusErr
		}
		var result sitesCertificateData
		if ctx.Err() == nil && !errors.Is(readErr, monitor.ErrPrivilegeCancelled) && !errors.Is(readErr, monitor.ErrPrivilegeDenied) && !errors.Is(readErr, monitor.ErrPrivilegeWrongPassword) {
			result = readSitesCertificates(ctx, root, status, inventory)
		}
		a.post(func() {
			if !siteScopeCurrent(s, scope) {
				return
			}
			page.loaded, page.reading, page.legacyCancel = true, false, nil
			page.status = status
			if readErr == nil || page.inventory.Main == "" {
				page.inventory = inventory
			}
			page.readErr = siteError("", readErr)
			page.denied = siteRootDenied(readErr) || result.denied
			page.certificates, page.certFailures = result.certificates, result.filesFailed
			page.certbot, page.certbotNginx = result.certbot, result.plugin
			page.schedule, page.certError = result.schedule, result.failure
			page.sites.selected.Clear()
			page.certs.selected.Clear()
		})
	}()
}

func (a *App) sitesPageVisible(s *Session) bool {
	if a.connSession() != s {
		return false
	}
	current := a.current()
	if current.isDesktopRow() {
		return a.desktopToolsViewing(s, "srv-sites")
	}
	return *a.shownBottomTab() == tabSystem && s.server.section == serverSecSites &&
		(current.isPanelTab() || !a.bottomHidden && !a.fullScreen.on)
}

type siteProcessRead struct {
	client   *ssh.Client
	cancel   context.CancelFunc
	obsolete bool
	pending  systemRunner // newest refresh to run after this one
}

func (run *siteProcessRead) discard() {
	run.obsolete, run.pending = true, nil
	run.cancel()
}

func (a *App) noteSiteProcessesVisible(page *serverSitesPage) {
	// A frame spent away invalidates both results and queued requests.
	if run := page.processRead; run != nil && page.processSeenFrame+1 < a.frame {
		run.discard()
	}
	page.processSeenFrame = a.frame
}

// Candidate evidence neither waits for privileged reads nor delays them.
func (a *App) refreshSiteProcesses(s *Session, read systemRunner) {
	page, client, session := &s.server.sites, s.client, systemContext(s)
	if session.Err() != nil {
		return
	}
	// Channel creation does not observe the script context. Allow only one
	// in-flight scan per client and replace, rather than pile up, queued work.
	if run := page.processRead; run != nil && run.client == client {
		run.obsolete, run.pending = true, read
		return
	}
	ctx, cancel := context.WithTimeout(session, 8*time.Second)
	run := &siteProcessRead{client: client, cancel: cancel}
	page.processStarted, page.processRead = true, run
	go func() {
		defer cancel()
		var stdout, stderr string
		err := ctx.Err()
		if err == nil {
			stdout, stderr, err = read(ctx, monitor.NginxProcessesCommand, nil, nil)
		}
		scan := monitor.ParseNginxProcessScan(stdout, stderr)
		scan.Incomplete = scan.Incomplete || err != nil
		a.post(func() {
			if page.processRead != run {
				return
			}
			page.processRead = nil
			if !sitesCanRead(s, client) || page.client != client || session.Err() != nil ||
				page.processSeenFrame != a.frame || !a.sitesPageVisible(s) {
				page.processStarted = page.processKnown
				return
			}
			if run.pending != nil {
				a.refreshSiteProcesses(s, run.pending)
				return
			}
			if run.obsolete {
				page.processStarted = page.processKnown
				return
			}
			page.applySiteProcessScan(scan)
		})
	}()
}

func readSiteStatus(ctx context.Context, read systemRunner) (monitor.NginxStatus, error) {
	if err := ctx.Err(); err != nil {
		return monitor.NginxStatus{}, err
	}
	out, _, err := read(ctx, monitor.NginxStatusCommand, nil, nil)
	status := monitor.ParseNginxStatus(out)
	if err := ctx.Err(); err != nil {
		return status, err
	}
	// Looked for even when systemd knows no PID: an init script systemd
	// only wraps (the BaoTa panel's) leaves MainPID at 0.
	if err == nil && status.Installed {
		master, _, masterErr := read(ctx, monitor.NginxMasterCommand(status.PID), nil, nil)
		if masterErr == nil {
			monitor.ParseNginxMaster(&status, master)
		}
	}
	return status, err
}

type sitesCertificateData struct {
	certificates      []monitor.Certificate
	filesFailed       []string
	certbot           []monitor.CertbotCertificate
	schedule, failure string
	plugin, denied    bool
}

func readSitesCertificates(ctx context.Context, root systemRunner, status monitor.NginxStatus, inventory monitor.NginxInventory) (result sitesCertificateData) {
	discovery, stderr, err := root(ctx, monitor.CertificateDiscoveryCommand, nil, nil)
	if err != nil {
		result.failure = siteError(stderr, err)
		result.denied = siteRootDenied(err)
		return result
	}
	files := monitor.CertificateFiles(discovery, inventory.Certificates())
	for batch := range slices.Chunk(files, 25) {
		out, stderr, err := root(ctx, monitor.CertificateReadCommand(batch), nil, nil)
		if err != nil {
			result.failure = siteError(stderr, err)
			result.denied = siteRootDenied(err)
			break
		}
		certs, failed := monitor.ParseCertificateFiles(out, batch)
		result.certificates = append(result.certificates, certs...)
		result.filesFailed = append(result.filesFailed, failed...)
	}
	if status.Certbot {
		out, stderr, err := root(ctx, monitor.CertbotListCommand, nil, nil)
		if err != nil {
			result.failure = siteError(stderr, err)
			result.denied = result.denied || siteRootDenied(err)
		} else {
			result.certbot = monitor.ParseCertbot(out)
		}
		out, _, err = root(ctx, monitor.CertbotPluginsCommand, nil, nil)
		result.plugin = err == nil && monitor.CertbotHasNginx(out)
	}
	schedule, stderr, err := root(ctx, monitor.CertbotScheduleCommand, nil, nil)
	if err != nil {
		result.denied = result.denied || siteRootDenied(err)
		if result.failure == "" {
			result.failure = siteError(stderr, err)
		}
	}
	result.schedule = strings.TrimSpace(siteClean(schedule))
	return result
}

func (a *App) serverSitesSection(c *ui.Context, s *Session) {
	a.syncSiteSession(s)
	page := &s.server.sites
	if page.managed {
		a.siteManagedSection(c, s)
		return
	}
	if a.sitesPageVisible(s) {
		a.noteSiteProcessesVisible(page)
		if !page.processStarted && sitesCanRead(s, page.client) {
			a.refreshSiteProcesses(s, sitesReader(s))
		}
	}
	if page.readOnly {
		a.siteReadOnlySection(c, s)
		return
	}
	if !page.loaded && !page.reading {
		a.refreshLegacySiteData(s)
	}
	if page.loaded && s.client != nil {
		a.keepPolling(&page.statusPoll, s, 25*time.Second, func() pollRead {
			read := sitesReader(s)
			return func(ctx context.Context, _ *ssh.Client) func() {
				ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
				defer cancel()
				status, err := readSiteStatus(ctx, read)
				return func() {
					if !page.reading && err == nil {
						if page.status.Installed != status.Installed || page.status.Custom != status.Custom || page.status.Conf != status.Conf || page.status.Certbot != status.Certbot {
							a.refreshLegacySiteData(s)
						} else {
							page.status = status
						}
					}
				}
			}
		})
	}
	box := ui.Column(c.Key("sites-layout")).Grow(1).MinHeight(0).FillWidth()
	width := box.LayoutBounds().W
	box.Children(func() {
		a.sitesHeader(c, s)
		if page.readOnly {
			return
		}
		switch page.tabs {
		case 0:
			a.siteList(c.Key("site-list"), s, width > 0 && width < 825)
		case 1:
			a.certList(c.Key("cert-list"), s, width > 0 && width < 760)
		default:
			a.nginxSettingsView(c.Key("nginx-settings"), s)
		}
		if page.denied && page.dialog == nil {
			if ui.Button(c, locales.PrivNeedsRoot()).Margin(2, 8).AlignSelf(ui.Start).Clicked() {
				page.dialog = &systemDialog{client: s.client, title: locales.SiteAccess(), rootDenied: true}
			}
		}
		a.systemDialogView(c.Key("sites-dialog"), s, &page.dialog)
	})
}
