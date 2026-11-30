package app

import (
	"cmp"
	"context"
	"errors"
	"io"
	"slices"
	"strings"

	"finallyshell/internal/monitor"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

func siteClean(text string) string {
	text = systemRedact(strings.ToValidUTF8(text, "�"))
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		if !monitor.NginxOutputSafe(line) {
			lines[index] = "[redacted]"
		}
	}
	return strings.Join(lines, "\n")
}

func siteError(stderr string, err error) string { return siteClean(systemError(stderr, err)) }

func siteRootDenied(err error) bool {
	return errors.Is(err, monitor.ErrPrivilegeDenied) || errors.Is(err, monitor.ErrPrivilegeWrongPassword)
}

func siteGeneralReason(page *serverSitesPage) string {
	if page.reading || page.dialog != nil && page.dialog.busy {
		return locales.SiteBusy()
	}
	if !page.loaded || !page.status.Installed {
		return locales.SiteNotInstalled()
	}
	if page.status.Custom {
		return locales.SiteCustom()
	}
	return ""
}

type siteOperationIntent uint8

const (
	siteReadLogIntent siteOperationIntent = iota + 1
	siteWriteIntent
	siteCreateIntent
	siteToggleIntent
	siteRestoreIntent
	siteTuneIntent
	siteLifecycleIntent
	siteValidateIntent
	siteCertIssueIntent
	siteCertRenewIntent
	siteCertDryRunIntent
)

// Legacy inventory and a selected process are not write bindings. nginx -t
// can open or create files, and Certbot dry runs can invoke hooks and reload.
// Only the known read intent is admitted here; zero and unknown values fail closed.
func siteLegacyIntentReason(intent siteOperationIntent) string {
	if intent == siteReadLogIntent {
		return ""
	}
	return locales.SiteReadonlyBadge()
}

func siteNewReason(_ *serverSitesPage) string { return siteLegacyIntentReason(siteCreateIntent) }

func (a *App) siteServiceMenu(menu *ui.Menu, s *Session, narrow bool) {
	page := &s.server.sites
	for _, item := range []struct {
		action, title, warning string
		danger                 bool
	}{
		{"test", locales.SiteTest(), "", false},
		{"start", locales.SiteStart(), "", false},
		{"stop", locales.SiteStop(), locales.SiteStopWarning(), true},
		{"reload", locales.SiteReload(), locales.SiteReloadWarning(), false},
		{"restart", locales.SiteRestart(), locales.SiteRestartWarning(), true},
	} {
		if resourceMenuItem(menu, item.title, siteLegacyIntentReason(siteServiceIntent(item.action)), item.danger) {
			a.siteServiceAction(s, item.action, item.title, item.warning)
		}
	}
	if narrow && resourceMenuItem(menu, locales.SiteNew(), siteNewReason(page), false) {
		a.siteNew(s)
	}
	if recovery := page.recovery; recovery != nil && resourceMenuItem(menu, locales.SiteRestore(), siteLegacyIntentReason(siteRestoreIntent), false) {
		dialog := &systemDialog{client: s.client, target: recovery.File, output: locales.SiteBackup(recovery.Backup)}
		page.dialog = dialog
		a.siteOfferRestore(s, dialog, *recovery)
	}
}

func siteServiceIntent(action string) siteOperationIntent {
	if action == "test" {
		return siteValidateIntent
	}
	return siteLifecycleIntent
}

func (a *App) siteServiceAction(s *Session, action, title, consequence string) {
	intent := siteServiceIntent(action)
	if siteLegacyIntentReason(intent) != "" {
		return
	}
	page := &s.server.sites
	script, err := monitor.NginxActionCommand(action, page.status.Unit, cmp.Or(page.inventory.Main, monitor.NginxMain))
	if err == nil {
		a.siteCommand(s, intent, title, "nginx", consequence, script, nil, action != "test")
	}
}

func siteToggleReason(page *serverSitesPage, rows []siteRow, before string) ([]string, string) {
	if reason := siteLegacyIntentReason(siteToggleIntent); reason != "" {
		return nil, reason
	}
	if len(rows) == 0 {
		return nil, locales.SiteSelect()
	}
	var links []string
	for _, row := range rows {
		if row.link == "" {
			return nil, locales.SiteLayout()
		}
		if row.state != before {
			return nil, locales.SiteSelectionState()
		}
		if !slices.Contains(links, row.link) {
			links = append(links, row.link)
		}
	}
	if _, err := page.inventory.ToggleCommand(links, before == "disabled", false, page.status.Unit); err != nil {
		return nil, locales.SiteLayout()
	}
	return links, ""
}

func (a *App) siteRowMenu(menu *ui.Menu, s *Session, rows []siteRow) {
	page := &s.server.sites
	var row siteRow
	single := ""
	if len(rows) == 1 {
		row = rows[0]
	} else {
		single = locales.SiteSelectOne()
	}
	if resourceMenuItem(menu, locales.SiteDetails(), single, false) {
		a.siteDetails(s, row)
	}
	var visits []monitor.NginxVisit
	if single == "" {
		visits = siteVisits(page, row)
	}
	menu.Submenu(locales.SiteOpenBrowser(), func(sub *ui.Menu) {
		for _, visit := range visits {
			item := sub.Item(visit.URL)
			if visit.Backend {
				item.Subtitle(locales.SiteVisitBackend())
			} else if visit.Host != "" {
				item.Subtitle(locales.SiteVisitServer(visit.Addr))
			}
			if item.Chosen() {
				a.desktopOpen(s, appBrowser, desktopBrowserVisit{visit.URL, visit.Host, visit.Addr})
			}
		}
	}).Disabled(len(visits) == 0)
	preview := single
	if !page.inventory.Editable(row.file) {
		preview = cmp.Or(preview, locales.SiteUnsupportedFile())
	}
	if resourceMenuItem(menu, locales.SiteReadonlyPreview(), preview, false) {
		a.siteEditor(s, row.file)
	}
	for _, toggle := range []struct{ state, label string }{{"disabled", locales.SiteEnable()}, {"enabled", locales.SiteDisable()}} {
		names, reason := siteToggleReason(page, rows, toggle.state)
		if resourceMenuItem(menu, toggle.label, reason, toggle.state == "enabled") {
			a.siteToggle(s, names, toggle.state == "disabled")
		}
	}
	for _, log := range []struct{ label, file string }{{locales.SiteAccessLog(), row.AccessLog}, {locales.SiteErrorLog(), row.ErrorLog}} {
		reason := single
		if !monitor.ValidLogPath(log.file) && monitor.NginxLogsCommand(log.file) == "" {
			reason = cmp.Or(reason, locales.SiteNoLogFile())
		}
		if resourceMenuItem(menu, log.label, reason, false) {
			a.siteOpenLog(s, log.label, log.file)
		}
	}
}

// siteVisits are the addresses to open row at in the desktop browser:
// through nginx for a site it serves, and what it forwards to.
func siteVisits(page *serverSitesPage, row siteRow) []monitor.NginxVisit {
	visits := page.inventory.Visits(row.NginxSite)
	if row.state == "disabled" {
		visits = slices.DeleteFunc(visits, func(visit monitor.NginxVisit) bool { return !visit.Backend })
	}
	return visits
}

func (a *App) siteToggle(s *Session, names []string, enable bool) {
	if siteLegacyIntentReason(siteToggleIntent) != "" {
		return
	}
	page := &s.server.sites
	reload := page.status.State == "active"
	script, err := page.inventory.ToggleCommand(names, enable, reload, page.status.Unit)
	if err != nil {
		return
	}
	title, consequence := locales.SiteDisable(), locales.SiteDisableWarning()
	if enable {
		title, consequence = locales.SiteEnable(), locales.SiteEnableWarning()
	}
	var links []string
	for _, name := range names {
		links = append(links, monitor.NginxEnabled+name+" → "+monitor.NginxAvailable+name)
	}
	a.siteCommand(s, siteToggleIntent, title, strings.Join(links, "\n"), consequence+" "+siteApplyHint(reload), script, nil, true)
}

func siteApplyHint(reload bool) string {
	if reload {
		return locales.SiteValidateReload()
	}
	return locales.SiteValidateOnly()
}

func (a *App) siteDetails(s *Session, row siteRow) {
	page := &s.server.sites
	details := []string{
		locales.SitePorts() + ": " + orDash(row.listeners()),
		locales.SiteState() + ": " + row.stateText(),
		locales.SiteTarget() + ": " + orDash(row.destination()),
		locales.SiteFile() + ": " + row.location(),
		locales.SiteAccessLog() + ": " + orDash(row.AccessLog),
		locales.SiteErrorLog() + ": " + orDash(row.ErrorLog),
		locales.CertTitle() + ": " + orDash(strings.Join(row.Certificates, ", ")),
	}
	page.dialog = &systemDialog{client: s.client, title: locales.SiteDetails(), target: siteClean(row.displayName()), output: siteClean(strings.Join(details, "\n"))}
}

func siteLegacyCurrent(s *Session, scope siteScope) bool {
	return !s.server.sites.readOnly && siteScopeCurrent(s, scope)
}

func siteLegacyDialogCurrent(s *Session, scope siteScope, dialog *systemDialog) bool {
	return dialog != nil && dialog == s.server.sites.dialog && dialog.client == scope.client && siteLegacyCurrent(s, scope)
}

func siteLegacyConfirm(s *Session, dialog *systemDialog, intent siteOperationIntent, run func()) func() {
	scope := siteScopeFor(s)
	return func() {
		if siteLegacyIntentReason(intent) == "" && siteLegacyDialogCurrent(s, scope, dialog) {
			run()
		}
	}
}

func (a *App) siteCommand(s *Session, intent siteOperationIntent, title, target, warning, script string, input io.Reader, refresh bool) {
	if siteLegacyIntentReason(intent) != "" || !siteLegacyCurrent(s, siteScopeFor(s)) {
		return
	}
	page := &s.server.sites
	dialog := &systemDialog{client: s.client, title: title, target: siteClean(target), consequence: warning}
	page.dialog = dialog
	run := func() { a.siteWork(s, dialog, intent, script, input, refresh) }
	if warning != "" {
		dialog.confirm = siteLegacyConfirm(s, dialog, intent, run)
	} else {
		run()
	}
}

func (a *App) siteWork(s *Session, dialog *systemDialog, intent siteOperationIntent, script string, input io.Reader, refresh bool) {
	scope := siteScopeFor(s)
	if siteLegacyIntentReason(intent) != "" || !siteLegacyDialogCurrent(s, scope, dialog) {
		return
	}
	root := a.sitesRoot(s)
	finish := beginSiteLegacyOperation(s, scope)
	run := func(ctx context.Context, script string, input io.Reader, progress func(string)) (string, string, error) {
		defer a.post(finish)
		pending := newSystemChunks(256)
		forward := func(chunk string) {
			pending.add(chunk)
			if lines := pending.take(false); len(lines) > 0 {
				progress(siteClean(strings.Join(lines, "\n")) + "\n")
			}
		}
		out, stderr, err := root(ctx, script, input, forward)
		if last := pending.take(true); len(last) > 0 {
			progress(siteClean(strings.Join(last, "\n")) + "\n")
		}
		return siteClean(out), siteClean(stderr), err
	}
	var reread func(*Session)
	if refresh {
		reread = func(s *Session) {
			if siteLegacyCurrent(s, scope) {
				a.refreshServerSites(s)
			}
		}
	}
	a.systemWork(s, dialog, run, script, input, reread)
}
