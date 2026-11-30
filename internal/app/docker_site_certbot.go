package app

import (
	"context"
	"io"
	"strings"

	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

// After the HTTP site is saved, the existing Certbot form issues against
// the new virtual host. Issuance has its own preview and confirmation.
func (a *App) dockerSiteCreateWithCertbot(s *Session, dialog *systemDialog, script, text string, domains []string) {
	// Legacy creation has no verified instance binding; refuse at dispatch too.
	if siteLegacyIntentReason(siteCreateIntent) != "" {
		return
	}
	page := &s.server.sites
	root := a.sitesRoot(s)
	run := func(ctx context.Context, script string, input io.Reader, progress func(string)) (string, string, error) {
		out, stderr, err := root(ctx, script, input, func(chunk string) { progress(siteClean(chunk)) })
		return siteClean(out), siteClean(stderr), err
	}
	a.systemWork(s, dialog, run, script, strings.NewReader(text), func(s *Session) {
		a.refreshServerSites(s)
		if page.dialog != dialog || dialog.failure != "" {
			return
		}
		dialog.done = false
		dialog.body = func(c *ui.Context, _ float32) {
			if ui.PrimaryButton(c, locales.DockerSiteNginxNext()).Disabled(page.reading).Tooltip(locales.DockerSiteCertbotHint()).Clicked() {
				a.certIssueWith(s, strings.Join(domains, " "))
			}
		}
	})
}
