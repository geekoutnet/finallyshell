package app

import (
	"context"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

type siteManagedLog struct {
	text   string
	failed bool
}

func (a *App) readSiteManagedLog(v *siteManagedView) {
	if !v.current(a) || v.busy || v.confirm != nil || v.editor != nil || v.status.Code != "ok" || v.status.Binding == nil {
		return
	}
	v.busy, v.log = true, nil
	binding, generation, ops, dir := *v.status.Binding, v.status.Generation, v.ops(), config.Dir()
	go func() {
		ctx, cancel := context.WithTimeout(v.ctx, 30*time.Second)
		defer cancel()
		var text string
		ledger, err := config.OpenNginxDockerLedger(ctx, dir)
		if err == nil {
			ops.ledger = ledger
			err = ops.owns(ctx, binding.EngineID, binding.DeploymentID)
		}
		if err == nil {
			text, err = monitor.ReadNginxDockerLogs(ctx, ops.run, binding, generation)
		}
		result := siteManagedLog{text: strings.TrimSpace(siteClean(text)), failed: err != nil}
		a.post(func() {
			if v.current(a) {
				v.log, v.busy = &result, false
			}
		})
	}()
}

func (a *App) siteManagedLogView(c *ui.Context, v *siteManagedView) {
	if log := v.log; log != nil {
		switch {
		case log.failed:
			widgets.Muted(c, locales.SiteManagedLogFailed()).FillWidth()
		case log.text == "":
			widgets.Muted(c, locales.SiteManagedLogEmpty()).FillWidth()
		default:
			ui.Scroll(c.Key("logs")).FillWidth().Height(160).Children(func() {
				ui.Text(c, log.text).FillWidth().Font("monospace").Selectable()
			})
		}
	}
}
