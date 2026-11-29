package app

import (
	"context"
	"time"

	"finallyshell/internal/rdpnative"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

var (
	rdpNeedsOpenH264 = rdpnative.NeedsOpenH264
	rdpFetchOpenH264 = rdpnative.FetchOpenH264
)

func (a *App) rdpCodecOptions(c *ui.Context) {
	if !rdpNeedsOpenH264() || rdpAvailable() != nil {
		return
	}
	ui.Column(c).Gap(8).Padding(8, 0, 0, 0).Children(func() {
		ui.Text(c, locales.RdpOpenH264Heading()).Bold()
		enabled := a.settings.RDPUseOpenH264 || a.rdpCodecDownloading
		if ui.Checkbox(c, &enabled, locales.RdpOpenH264Enable()).Disabled(a.rdpCodecDownloading).Changed() {
			if enabled {
				a.enableOpenH264()
			} else {
				a.changeSettings(func() { a.settings.RDPUseOpenH264 = false })
			}
		}
		widgets.Muted(c, locales.RdpOpenH264Note()).FontSize(12).Wrap()
		widgets.Muted(c, rdpnative.OpenH264Attribution).FontSize(12).Wrap()
		if a.rdpCodecDownloading {
			widgets.Muted(c, locales.RdpOpenH264Downloading())
		} else if a.rdpCodecErr != nil {
			ui.Text(c, locales.RdpOpenH264Failed())
			widgets.Muted(c, a.rdpCodecErr.Error()).FontSize(12).Selectable()
		}
	})
}

func (a *App) enableOpenH264() {
	a.rdpCodecDownloading, a.rdpCodecErr = true, nil
	fetch := rdpFetchOpenH264
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, err := fetch(ctx)
		a.post(func() {
			a.rdpCodecDownloading, a.rdpCodecErr = false, err
			if err == nil {
				a.changeSettings(func() { a.settings.RDPUseOpenH264 = true })
			}
			a.plat.PostWindow(WindowOptions, func() {})
		})
	}()
}
