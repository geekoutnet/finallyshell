package app

import (
	"context"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/sshx"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

type siteManagedView struct {
	scope   siteScope
	surface *Session
	peer    sshx.PeerIdentity
	user    string
	ctx     context.Context
	cancel  context.CancelFunc
	frame   uint64
	busy    bool
	status  monitor.NginxDockerOverview
	pending *config.NginxDockerRecord
	confirm *monitor.NginxDockerRequest
	bind    string
	message string
	editor  *siteManagedForm
	log     *siteManagedLog
}

func (a *App) newSiteManagedView(s *Session) *siteManagedView {
	v := &siteManagedView{scope: siteScopeFor(s), surface: a.current(), peer: s.sshPeer}
	if !v.belongs(a) || v.scope.client == nil || v.scope.client.Conn == nil || v.peer.Endpoint == "" || v.peer.Fingerprint == "" {
		return nil
	}
	v.user = v.scope.client.User()
	if v.user == "" {
		return nil
	}
	a.clearSiteManagedView()
	v.ctx, v.cancel = context.WithCancel(v.scope.life)
	a.siteManaged = v
	return v
}

func (v *siteManagedView) belongs(a *App) bool {
	s := v.scope.owner
	return s != nil && !a.Locked() && a.current() == v.surface && a.sitesPageVisible(s) && s.server.sites.managed &&
		s.sshPeer == v.peer && siteSessionScopeCurrent(s, v.scope)
}

func (v *siteManagedView) current(a *App) bool {
	return a.siteManaged == v && v.ctx.Err() == nil && v.belongs(a)
}

func (a *App) clearSiteManagedView() {
	if v := a.siteManaged; v != nil {
		v.cancel()
		a.siteManaged = nil
	}
}

func (a *App) finishSiteManagedFrame() {
	if v := a.siteManaged; v != nil && (v.frame != a.frame || !v.current(a)) {
		a.clearSiteManagedView()
	}
}

func managedSiteOverview(ctx context.Context, ops siteManagedOps, overview monitor.NginxDockerOverview) monitor.NginxDockerOverview {
	if b := overview.Binding; b != nil && (ops.ledger == nil || ops.owns(ctx, b.EngineID, b.DeploymentID) != nil) {
		return monitor.NginxDockerOverview{Code: "unowned"}
	}
	return overview
}

func (v *siteManagedView) ops() siteManagedOps {
	client := v.scope.client
	return siteManagedOps{endpoint: v.peer.Endpoint, hostKey: v.peer.Fingerprint, user: v.user,
		run: func(ctx context.Context, script string) (string, string, error) {
			return monitor.RunScriptTracked(ctx, client, script)
		}}
}

func (a *App) refreshSiteManaged(v *siteManagedView) {
	if !v.current(a) || v.busy {
		return
	}
	v.busy, v.confirm, v.log = true, nil, nil
	ops, dir := v.ops(), config.Dir()
	go func() {
		ctx, cancel := context.WithTimeout(v.ctx, 30*time.Second)
		defer cancel()
		status, err := monitor.InspectNginxDocker(ctx, ops.run)
		var pending *config.NginxDockerRecord
		if err != nil {
			status.Code = "failed"
		} else if status.EngineID != "" {
			ops.ledger, _ = config.OpenNginxDockerLedger(ctx, dir)
			if ops.ledger != nil {
				records, readErr := ops.ledger.Pending(ctx)
				if readErr != nil {
					status = monitor.NginxDockerOverview{Code: "unowned"}
				}
				for _, record := range records {
					if record.Target.EngineID != status.EngineID {
						continue
					}
					if record.Target == ops.target(status.EngineID, record.Target.DeploymentID) {
						pending = &record
					}
					status = monitor.NginxDockerOverview{Code: "blocked"}
					break
				}
			}
			status = managedSiteOverview(ctx, ops, status)
		}
		a.post(func() {
			if v.current(a) {
				v.status, v.pending, v.busy = status, pending, false
			}
		})
	}()
}

func (a *App) siteManagedSection(c *ui.Context, s *Session) {
	view := a.siteManaged
	if view == nil || !view.current(a) {
		view = a.newSiteManagedView(s)
		if view != nil {
			a.refreshSiteManaged(view)
		}
	}
	if view != nil {
		view.frame = a.frame
	}
	ui.Column(c.Key("managed-nginx")).Fill().MinWidth(0).MinHeight(0).Background(theme.Background).Children(func() {
		ui.Row(c).FillWidth().Padding(10, 14).Gap(8).AlignItems(ui.Center).BorderWidth(0, 0, 1, 0).BorderColor(colors.line).Children(func() {
			ui.Button(c.Key("back"), locales.SiteReadonlyBack()).OnClick(func() { a.setSiteReadOnly(s, false) })
			ui.Text(c, locales.SiteManagedTitle()).Bold().TextColor(theme.Accent)
			ui.Spacer(c).Grow(1)
			ui.Button(c.Key("external"), locales.SiteReadonlyTitle()).OnClick(func() {
				a.clearSiteManagedView()
				s.server.sites.managed = false
			})
			ui.Button(c.Key("refresh"), locales.SiteReadonlyRefresh()).Disabled(view == nil || view.busy).OnClick(func() {
				if view != nil {
					a.refreshSiteManaged(view)
				}
			})
		})
		ui.Scroll(c).Grow(1).FillWidth().MinHeight(0).Children(func() {
			ui.Column(c).FillWidth().Padding(16).Gap(8).Children(func() {
				widgets.Muted(c, locales.SiteManagedScope()).FillWidth()
				if view != nil && view.message != "" {
					ui.Text(c, view.message).FillWidth()
				}
				if view == nil {
					widgets.Muted(c, locales.SiteManagedUnavailable()).FillWidth()
				} else if view.busy {
					widgets.Muted(c, locales.SiteReading()).FillWidth()
				} else {
					siteManagedStatus(c, view.status)
					a.siteManagedActions(c, view)
				}
			})
		})
	})
}

func siteManagedStatus(c *ui.Context, status monitor.NginxDockerOverview) {
	if binding := status.Binding; status.Code == "ok" && binding != nil {
		state := locales.SiteStopped()
		if binding.Running {
			state = locales.SiteRunning()
		}
		ui.Text(c, "Nginx "+status.Version+" · "+state).Bold().FillWidth()
		ui.Text(c, binding.Bind.String()).Font("monospace").FillWidth().Selectable()
		return
	}
	var message string
	switch status.Code {
	case "not_installed":
		message = locales.SiteManagedAbsent()
	case "blocked":
		message = locales.SiteManagedBlocked()
	case "drifted", "unowned":
		message = locales.SiteManagedUnowned()
	default:
		message = locales.SiteManagedUnavailable()
	}
	ui.Text(c, message).FillWidth().TextColor(colors.warningText)
}
