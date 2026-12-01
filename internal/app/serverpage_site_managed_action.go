package app

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func siteManagedAllows(v monitor.NginxDockerOverview, action monitor.NginxDockerAction) bool {
	if v.EngineID == "" || v.Generation == 0 || v.Pending != "" {
		return false
	}
	if action == monitor.NginxDockerInstall {
		return v.Code == "not_installed" && v.Binding == nil
	}
	if v.Code != "ok" || v.Binding == nil {
		return false
	}
	switch action {
	case monitor.NginxDockerStart:
		return !v.Binding.Running
	case monitor.NginxDockerStop, monitor.NginxDockerRestart:
		return v.Binding.Running
	case monitor.NginxDockerUpdate:
		return v.Version != monitor.NginxDockerStableVersion
	case monitor.NginxDockerRollback:
		return v.CanRollback
	case monitor.NginxDockerSites:
		return true
	}
	return false
}

const siteManagedConfirmationTTL = 120 * time.Second

func siteManagedDeadline(v monitor.NginxDockerOverview) int64 {
	if v.ServerTime <= 0 || v.SampledAt.IsZero() || time.Since(v.SampledAt) >= siteManagedConfirmationTTL-time.Second {
		return 0
	}
	return v.ServerTime + int64(siteManagedConfirmationTTL/time.Second)
}

func siteManagedMatches(v monitor.NginxDockerOverview, r monitor.NginxDockerRequest) bool {
	deadline := siteManagedDeadline(v)
	if deadline == 0 || !siteManagedAllows(v, r.Action) || v.EngineID != r.EngineID || v.Generation != r.Generation || r.NotAfter != deadline {
		return false
	}
	b := v.Binding
	return b == nil || b.DeploymentID == r.DeploymentID && b.ContainerID == r.ContainerID && b.ImageID == r.ImageID &&
		b.Revision == r.Revision && b.Running == r.Running
}

func newSiteManagedRequest(v monitor.NginxDockerOverview, action monitor.NginxDockerAction, bind string, sites []monitor.NginxDockerSite) (monitor.NginxDockerRequest, error) {
	var r monitor.NginxDockerRequest
	if !siteManagedAllows(v, action) || siteManagedDeadline(v) == 0 {
		return r, errSiteManagedTarget
	}
	var id config.NginxDockerOperationID
	if _, err := rand.Read(id[:]); err != nil {
		return r, err
	}
	r.ID, r.EngineID, r.Generation, r.Action, r.Sites = id.String(), v.EngineID, v.Generation, action, sites
	r.NotAfter = siteManagedDeadline(v)
	if b := v.Binding; b != nil {
		r.DeploymentID, r.ContainerID, r.ImageID, r.Revision, r.Running = b.DeploymentID, b.ContainerID, b.ImageID, b.Revision, b.Running
	}
	if action == monitor.NginxDockerInstall {
		var err error
		r.Bind, err = monitor.NginxDockerBind(bind, nil, nil)
		if err != nil {
			return monitor.NginxDockerRequest{}, err
		}
		r.DeploymentID = r.ID
	}
	if action == monitor.NginxDockerInstall || action == monitor.NginxDockerUpdate {
		r.Architecture, r.Version = v.Architecture, monitor.NginxDockerStableVersion
	}
	_, err := monitor.NginxDockerRequestDigest(r)
	return r, err
}

func (a *App) stageSiteManaged(v *siteManagedView, action monitor.NginxDockerAction, sites []monitor.NginxDockerSite) {
	if !v.current(a) || v.busy || v.confirm != nil {
		return
	}
	if siteManagedDeadline(v.status) == 0 {
		v.message = locales.SiteManagedExpired()
		return
	}
	req, err := newSiteManagedRequest(v.status, action, v.bind, sites)
	if err != nil {
		v.message = locales.SiteManagedInvalid()
		return
	}
	v.confirm, v.message = &req, ""
}

func (a *App) applySiteManaged(v *siteManagedView, req *monitor.NginxDockerRequest) {
	if !v.current(a) || v.busy || v.confirm != req {
		return
	}
	if !siteManagedMatches(v.status, *req) {
		v.confirm, v.message = nil, locales.SiteManagedExpired()
		return
	}
	v.busy, v.message = true, ""
	op, dir := v.ops(), config.Dir()
	go func() {
		ctx, cancel := context.WithTimeout(v.ctx, 4*time.Minute)
		defer cancel()
		var err error
		op.ledger, err = config.OpenNginxDockerLedger(ctx, dir)
		if err != nil && req.Action == monitor.NginxDockerInstall && ctx.Err() == nil {
			// Local provisioning can reserve a marker before writing the
			// ledger. Finish that short local step even if the view closes;
			// the remote write still requires the view's live authorization.
			initCtx, cancelInit := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			op.ledger, err = config.InitializeNginxDockerLedger(initCtx, dir)
			cancelInit()
		}
		if err != nil {
			a.finishSiteManagedOperation(v, "ledger")
			return
		}
		r, err := op.execute(ctx, *req, func() bool {
			answer := make(chan bool, 1)
			a.post(func() { answer <- v.current(a) && v.confirm == req && siteManagedMatches(v.status, *req) })
			select {
			case allowed := <-answer:
				return allowed
			case <-ctx.Done():
				return false
			}
		})
		a.finishSiteManagedOperation(v, siteManagedResult(r, err))
	}()
}

func (a *App) reconcileSiteManaged(v *siteManagedView, record config.NginxDockerRecord) {
	if !v.current(a) || v.busy || v.pending == nil || *v.pending != record {
		return
	}
	v.busy, v.message = true, ""
	op, dir := v.ops(), config.Dir()
	go func() {
		ctx, cancel := context.WithTimeout(v.ctx, 30*time.Second)
		defer cancel()
		var err error
		op.ledger, err = config.OpenNginxDockerLedger(ctx, dir)
		if err != nil {
			a.finishSiteManagedOperation(v, "ledger")
			return
		}
		r, err := op.reconcile(ctx, record)
		if err == nil && record.State == config.NginxDockerPending {
			a.finishSiteManagedOperation(v, "not_dispatched")
			return
		}
		a.finishSiteManagedOperation(v, siteManagedResult(r, err))
	}()
}

func siteManagedResult(r monitor.NginxDockerReceipt, err error) string {
	if errors.Is(err, monitor.ErrScriptNotDispatched) {
		return "not_dispatched"
	}
	if err != nil || r.State == "pending" {
		return "unknown"
	}
	return r.Code
}

func (a *App) finishSiteManagedOperation(v *siteManagedView, outcome string) {
	a.post(func() {
		if !v.current(a) {
			return
		}
		v.busy, v.confirm = false, nil
		switch outcome {
		case "ok":
			v.message = locales.SiteManagedSucceeded()
		case "restored":
			v.message = locales.SiteManagedRestored()
		case "unknown":
			v.message = locales.SiteManagedBlocked()
		case "not_dispatched":
			v.message = locales.SiteManagedNotDispatched()
		case "conflict":
			v.message = locales.SiteManagedConflict()
		case "ledger":
			v.message = locales.SiteManagedLedger()
		default:
			v.message = locales.SiteManagedRejected()
		}
		a.refreshSiteManaged(v)
	})
}

func siteManagedActionTitle(action monitor.NginxDockerAction) string {
	switch action {
	case monitor.NginxDockerInstall:
		return locales.SiteManagedInstall()
	case monitor.NginxDockerStart:
		return locales.SiteManagedStart()
	case monitor.NginxDockerStop:
		return locales.SiteManagedStop()
	case monitor.NginxDockerRestart:
		return locales.SiteManagedRestart()
	case monitor.NginxDockerUpdate:
		return locales.SiteManagedUpdate()
	case monitor.NginxDockerRollback:
		return locales.SiteManagedRollback()
	default:
		return locales.SiteManagedApplySites()
	}
}

func (a *App) siteManagedActions(c *ui.Context, v *siteManagedView) {
	if record := v.pending; record != nil {
		ui.Text(c, record.ID.String()).Font("monospace").Selectable().FillWidth()
		ui.Button(c.Key("receipt"), locales.SiteManagedReceipt()).AlignSelf(ui.Start).OnClick(func() { a.reconcileSiteManaged(v, *record) })
		return
	}
	if req := v.confirm; req != nil {
		a.siteManagedConfirmation(c, v, req)
		return
	}
	if f := v.editor; f != nil {
		a.siteManagedEdit(c, v, f)
		return
	}
	if siteManagedAllows(v.status, monitor.NginxDockerInstall) {
		label := locales.SiteManagedBind()
		bind := v.bind
		ui.TextInput(c.Key("bind"), &bind).Label(label).Placeholder(monitor.NginxDockerDefaultBind).OnChange(func() {
			if v.current(a) && !v.busy && v.confirm == nil && len(bind) <= 64 {
				v.bind = bind
			}
		})
		widgets.Muted(c, locales.SiteManagedBindNote()).FillWidth()
		ui.Button(c.Key("install"), siteManagedActionTitle(monitor.NginxDockerInstall)).AlignSelf(ui.Start).OnClick(func() {
			a.stageSiteManaged(v, monitor.NginxDockerInstall, nil)
		})
		return
	}
	ui.Row(c).FillWidth().Gap(8).Children(func() {
		for _, action := range []monitor.NginxDockerAction{monitor.NginxDockerStart, monitor.NginxDockerStop, monitor.NginxDockerRestart,
			monitor.NginxDockerUpdate, monitor.NginxDockerRollback} {
			if siteManagedAllows(v.status, action) {
				ui.Button(c.Key(action), siteManagedActionTitle(action)).OnClick(func() { a.stageSiteManaged(v, action, nil) })
			}
		}
		if v.status.Code == "ok" && v.status.Binding != nil {
			ui.Button(c.Key("load-logs"), locales.SiteManagedLogs()).OnClick(func() { a.readSiteManagedLog(v) })
		}
	})
	a.siteManagedLogView(c, v)
	a.siteManagedSiteTable(c, v)
}

func (a *App) siteManagedConfirmation(c *ui.Context, v *siteManagedView, req *monitor.NginxDockerRequest) {
	ui.Column(c.Key("confirm")).Padding(10, 12).Gap(6).FillWidth().Radius(6).Border(1, theme.Border).Children(func() {
		ui.Text(c, siteManagedActionTitle(req.Action)).Bold()
		ui.Text(c, v.peer.Endpoint).Font("monospace").FillWidth().Selectable()
		bind, version := req.Bind, req.Version
		if b := v.status.Binding; b != nil {
			bind = b.Bind
			if version == "" {
				version = v.status.Version
			}
			if req.Action == monitor.NginxDockerRollback {
				version = ""
			}
		}
		ui.Text(c, bind.String()).Font("monospace").FillWidth()
		if version != "" {
			ui.Text(c, "Nginx "+version).FillWidth()
		}
		if req.Action == monitor.NginxDockerInstall && !bind.Addr().IsLoopback() {
			ui.Text(c, locales.SiteManagedPublished()).TextColor(colors.warningText).FillWidth()
		}
		widgets.Muted(c, locales.SiteManagedConfirmNote()).FillWidth()
		if req.Action == monitor.NginxDockerSites {
			box := ui.Column(c.Key(req.ID)).FillWidth().Clip().Gap(4)
			preview := ui.Local(box, "config", func() editor.State {
				text, _, _, _ := monitor.RenderNginxDockerConfig(req.Sites)
				return editor.State{Buffer: editor.NewBuffer(text), ReadOnly: true, SoftWrap: true,
					LineNumbers: editor.LineNumbersOff, NoFolding: true, NoActiveLine: true}
			})
			preview.Label = locales.SiteManagedConfigPreview()
			box.Children(func() {
				ui.Text(c, preview.Label).Bold()
				editor.View(c, preview).FillWidth().Height(144)
			})
		}
		ui.Row(c).Gap(8).Children(func() {
			ui.Button(c.Key("cancel"), locales.Cancel()).OnClick(func() {
				if v.current(a) && v.confirm == req && !v.busy {
					v.confirm = nil
				}
			})
			ui.Button(c.Key("apply"), siteManagedActionTitle(req.Action)).OnClick(func() { a.applySiteManaged(v, req) })
		})
	})
}
