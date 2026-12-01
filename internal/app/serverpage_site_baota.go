package app

import (
	"context"
	"strings"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

func siteBaoTaURL(raw string) (string, error) {
	if !strings.Contains(raw, "://") {
		return "", errDesktopBrowserURL
	}
	return desktopBrowserURL(raw)
}

func (q *siteReadOnlyQueries) checkBaoTa(a *App, s *Session, scope siteScope, publish func(bool)) bool {
	current := q.guard(s, scope, true)
	if scope.process.PID <= 0 || !current() {
		return false
	}
	run := siteReadOnlyQueryReader(s)
	q.baota.latest = &siteReadOnlyRequest[bool]{scope: scope, current: current,
		publish: func(status siteReadOnlyQueryStatus, verified bool) {
			publish(status == siteReadOnlyQueryOK && verified)
		},
		read: func(ctx context.Context) (bool, error) {
			ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
			defer cancel()
			return monitor.ProbeBaoTaNginx(ctx, run, scope.process)
		}}
	q.baota.start(a)
	return true
}

func (a *App) setSiteReadonlyBaoTaModel(s *Session, scope siteScope, model *siteReadonlyModel, current func() bool) {
	if !current() || scope.process.PID <= 0 || !siteScopeCurrent(s, scope) {
		return
	}
	view, q := &s.server.sites.readOnlyView, &s.server.siteQueries
	peer := s.sshPeer
	if peer.Endpoint == "" || peer.Fingerprint == "" {
		return
	}
	valid := func() bool { return current() && siteScopeCurrent(s, scope) && s.sshPeer == peer && !a.Locked() }
	verified := func() bool {
		return valid() && view.baotaFor == scope.process && view.baotaChecked && view.baotaConfirmed && !view.baotaPending
	}
	model.BaoTaFor, model.BaoTaAddress = view.baotaFor, view.baotaAddress
	model.BaoTaChecked, model.BaoTaPending, model.BaoTaConfirmed = view.baotaChecked, view.baotaPending, view.baotaConfirmed
	check := func(publish func(bool)) {
		if !valid() || view.baotaPending {
			return
		}
		view.baotaFor, view.baotaConfirmed = scope.process, false
		view.baotaPending = q.checkBaoTa(a, s, scope, func(ok bool) {
			if valid() {
				view.baotaChecked, view.baotaPending, view.baotaConfirmed = true, false, ok
				if publish != nil {
					publish(ok)
				}
			}
		})
	}
	model.OnCheckBaoTa = func() { check(nil) }
	model.OnBaoTaAddress = func(raw string) {
		if verified() && len(raw) <= 4096 {
			view.baotaAddress = raw
		}
	}
	model.OnOpenBaoTa = func(raw string) {
		address, err := siteBaoTaURL(raw)
		if err != nil || !verified() || raw != view.baotaAddress {
			return
		}
		check(func(ok bool) {
			if ok && verified() && raw == view.baotaAddress {
				a.desktopOpen(s, appBrowser, desktopBrowserVisit{url: address})
			}
		})
	}
}

func siteReadonlyBaoTa(c *ui.Context, model siteReadonlyModel) {
	matches := model.BaoTaFor == model.Selected
	if model.OnCheckBaoTa == nil && !matches {
		return
	}
	ui.Column(c.Key("baota")).FillWidth().Padding(9, 11).Gap(6).Radius(6).Border(1, theme.Border).Children(func() {
		if model.OnCheckBaoTa != nil {
			ui.Button(c.Key("check-baota"), locales.SiteBaoTaCheck()).Shrink(0).
				Disabled(matches && model.BaoTaPending).OnClick(model.OnCheckBaoTa)
		}
		switch {
		case !matches:
			return
		case model.BaoTaPending:
			widgets.Muted(c, locales.SiteBaoTaChecking()).FillWidth()
		case model.BaoTaChecked && model.BaoTaConfirmed:
			ui.Text(c, locales.SiteBaoTaVerified()).Bold().FillWidth()
			widgets.Muted(c, locales.SiteBaoTaBrowserNote()).FillWidth()
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				address, label := model.BaoTaAddress, locales.SiteBaoTaAddress()
				ui.TextInput(c.Key("panel-address"), &address).Grow(1).MinWidth(0).Label(label).Placeholder(label).
					Disabled(model.OnBaoTaAddress == nil).OnChange(func() { model.OnBaoTaAddress(address) })
				_, err := siteBaoTaURL(model.BaoTaAddress)
				ui.Button(c.Key("open-baota"), locales.SiteBaoTaOpen()).Shrink(0).
					Disabled(model.OnOpenBaoTa == nil || err != nil).OnClick(func() { model.OnOpenBaoTa(model.BaoTaAddress) })
			})
		case model.BaoTaChecked:
			widgets.Muted(c, locales.SiteBaoTaUnknown()).FillWidth()
		}
	})
}
