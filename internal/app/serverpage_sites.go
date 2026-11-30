package app

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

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
	if page.reading || !sitesCanRead(s, client) {
		return
	}
	page.reading = true
	read, root := sitesReader(s), a.sitesRoot(s)
	go func() {
		ctx, cancel := context.WithTimeout(systemContext(s), 90*time.Second)
		defer cancel()
		status, statusErr := readSiteStatus(ctx, read)
		var inventory monitor.NginxInventory
		var readErr error
		if status.Installed && !status.Custom {
			inventory, readErr = monitor.ReadNginxInventoryFrom(ctx, func(ctx context.Context, script string) (string, string, error) {
				return root(ctx, script, nil, nil)
			}, status.Conf)
		}
		if statusErr != nil {
			readErr = statusErr
		}
		var result sitesCertificateData
		if !errors.Is(readErr, monitor.ErrPrivilegeCancelled) && !errors.Is(readErr, monitor.ErrPrivilegeDenied) && !errors.Is(readErr, monitor.ErrPrivilegeWrongPassword) {
			result = readSitesCertificates(ctx, root, status, inventory)
		}
		a.post(func() {
			if !systemReady(s, client) || page.client != client {
				return
			}
			page.loaded, page.reading = true, false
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
	obsolete bool
	pending  systemRunner // newest refresh to run after this one
}

func (a *App) noteSiteProcessesVisible(page *serverSitesPage) {
	// A frame spent away invalidates both results and queued requests.
	if run := page.processRead; run != nil && page.processSeenFrame+1 < a.frame {
		run.obsolete, run.pending = true, nil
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
	run := &siteProcessRead{client: client}
	page.processStarted, page.processRead = true, run
	go func() {
		ctx, cancel := context.WithTimeout(session, 8*time.Second)
		defer cancel()
		stdout, stderr, err := read(ctx, monitor.NginxProcessesCommand, nil, nil)
		scan := monitor.ParseNginxProcessScan(stdout, stderr)
		scan.Incomplete = scan.Incomplete || err != nil
		a.post(func() {
			if page.processRead != run {
				return
			}
			page.processRead = nil
			if !sitesCanRead(s, client) || page.client != client || session.Err() != nil ||
				page.processSeenFrame != a.frame || !a.sitesPageVisible(s) {
				return
			}
			if run.pending != nil {
				a.refreshSiteProcesses(s, run.pending)
				return
			}
			if run.obsolete {
				return
			}
			page.processScan = scan
			if !slices.Contains(scan.Processes, page.selectedProcess) {
				page.selectedProcess = monitor.NginxProcess{}
			}
		})
	}()
}

func readSiteStatus(ctx context.Context, read systemRunner) (monitor.NginxStatus, error) {
	out, _, err := read(ctx, monitor.NginxStatusCommand, nil, nil)
	status := monitor.ParseNginxStatus(out)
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
	page := &s.server.sites
	if page.client != s.client {
		if page.dialog != nil && page.dialog.cancel != nil {
			page.dialog.cancel()
		}
		a.stopPoll(&page.statusPoll)
		*page = serverSitesPage{client: s.client, tabs: page.tabs, read: page.read, localTLS: page.localTLS}
	}
	if a.sitesPageVisible(s) {
		a.noteSiteProcessesVisible(page)
		if !page.processStarted && sitesCanRead(s, page.client) {
			a.refreshSiteProcesses(s, sitesReader(s))
		}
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
