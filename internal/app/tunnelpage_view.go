package app

import (
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/config"
	"finallyshell/internal/icons"
	"finallyshell/internal/sshx"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// The layouts of the Tunnels page, as Settings.TunnelLayout names them.
const (
	tunnelLayoutCards  = "" // the default
	tunnelLayoutTable  = "table"
	tunnelLayoutDetail = "detail"
)

// Widths under which the page leaves things out: the cards their tags and
// the arrow's room, the table its columns for each end, and the detail
// layout, which shows cards instead.
const (
	tunnelNarrow       = 560
	tunnelTableNarrow  = 700
	tunnelDetailNarrow = 640
)

// tunnelPanel is the Tunnels page: the active session's tunnels, or all
// servers', to start, stop, add, change and remove, in one of three
// layouts.
func (a *App) tunnelPanel(c *ui.Context) {
	s := a.connSession()
	if s == nil || s.isNewTab() {
		return
	}
	if s.isLocal() {
		localUnavailable(c)
		return
	}
	items := a.tunnelItems(s)
	// As wide as the page was drawn: a desktop window, or the panel beside
	// the side panel, is narrower than the app's window.
	panel := ui.Column(c.Key(s.ID)).Grow(1).MinHeight(0)
	width := panel.Bounds().W
	if width <= 0 { // not drawn yet
		if width, _ = c.Size(); a.current().isDesktopRow() || a.panelOnRight() {
			width = tunnelNarrow
		}
	}
	panel.Children(func() {
		a.tunnelToolbar(c, s, items)
		layout := a.settings.TunnelLayout
		switch {
		case len(items) == 0:
			a.tunnelsEmpty(c)
		case layout == tunnelLayoutTable:
			a.tunnelTable(c, items, width < tunnelTableNarrow)
		case layout == tunnelLayoutDetail && width >= tunnelDetailNarrow:
			a.tunnelDetail(c, items, width)
		default:
			a.tunnelCards(c, items, width < tunnelNarrow)
		}
		a.tunnelPageDialogs(c)
	})
}

func (a *App) tunnelToolbar(c *ui.Context, s *Session, items []tunnelItem) {
	page := &a.tunnelPage
	running, failed := 0, 0
	for i := range items {
		switch items[i].state {
		case tunnelViewListening:
			running++
		case tunnelViewError, tunnelViewRetry:
			failed++
		}
	}
	ui.Row(c).Shrink(0).Padding(7, 10).Gap(8).AlignItems(ui.Center).Wrap().BorderWidth(0, 0, 1, 0).BorderColor(colors.line).Children(func() {
		scope := 0
		if page.all {
			scope = 1
		}
		ui.Segmented(c, &scope, locales.TunScopeHost(), locales.TunScopeAll()).Label(locales.TmgrHost()).Shrink(0)
		if page.all != (scope == 1) {
			page.all = scope == 1
			a.redraw()
		}
		count := func(color ui.Color, text string) {
			ui.Row(c.Key(text)).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				widgets.StatusDot(c, color)
				widgets.Muted(c, text).FontSize(12).SingleLine()
			})
		}
		if running > 0 {
			count(theme.Success, locales.TunRunningCount(strconv.Itoa(running)))
		}
		if failed > 0 {
			count(theme.Danger, locales.TunFailedCount(strconv.Itoa(failed)))
		}
		switch {
		case page.all:
			ui.SearchField(c, &page.query).Placeholder(locales.TmgrSearch()).Label(locales.TmgrSearch()).Width(110).Grow(1).MinWidth(90)
		case s.status != statusConnected || s.client == nil:
			widgets.Muted(c, locales.TunnelsOffline()).FontSize(12).Grow(1).MinWidth(0)
		default:
			ui.Spacer(c)
		}
		ui.Row(c).Gap(2).Shrink(0).Role(ui.RoleGroup).Label(locales.TunLayout()).Children(func() {
			for _, layout := range []struct{ id, icon, label string }{
				{tunnelLayoutCards, "layout-list", locales.TunLayoutCards()},
				{tunnelLayoutTable, "rows-3", locales.TunLayoutTable()},
				{tunnelLayoutDetail, "columns-2", locales.TunLayoutDetail()},
			} {
				if widgets.ToggleIconButton(c, layout.icon, layout.label, a.settings.TunnelLayout == layout.id).Clicked() {
					a.changeSettings(func() { a.settings.TunnelLayout = layout.id })
				}
			}
		})
		if page.all {
			widgets.IconButton(c, "ellipsis", locales.TunActions()).PopoverMenuButton(a.tunnelAllMenu)
			ui.PrimaryButton(c, locales.TunnelNew()).Shrink(0).PopoverMenuButton(func(menu *ui.Menu) {
				for _, h := range a.hosts.Live() {
					if tunnelManagerHost(h) && menu.Item(tunnelHostLabel(h)).Chosen() {
						a.openTunnelDraft(h, "")
					}
				}
			})
			return
		}
		ok := s.Host != nil && tunnelManagerHost(a.hosts.Host(s.Host.ID))
		if ui.PrimaryButton(c, locales.TunnelNew()).Shrink(0).Disabled(!ok).Clicked() && ok {
			a.openTunnelDraft(s.Host, "")
		}
	})
}

// tunnelAllMenu acts on every server's tunnels.
func (a *App) tunnelAllMenu(menu *ui.Menu) {
	rows := a.tunnelManagerRows()
	idle := slices.DeleteFunc(slices.Clone(rows), func(row tunnelManagerRow) bool {
		return !row.spec.Background || row.available(tunnelActionStart) != ""
	})
	live := slices.DeleteFunc(slices.Clone(rows), func(row tunnelManagerRow) bool { return row.available(tunnelActionStop) != "" })
	if menu.Item(locales.TmgrStartAll()).Disabled(len(idle) == 0).Chosen() {
		for _, row := range idle {
			a.startManagerRow(row, false)
		}
	}
	if menu.Item(locales.TmgrStopAll()).Disabled(len(live) == 0).Chosen() {
		a.tunnelPage.ask = &tunnelAsk{locales.TunStopAllQuestion(strconv.Itoa(len(live))), locales.TmgrStopAll(), func() {
			for _, row := range live {
				a.stopManagerRow(row)
			}
			a.redraw()
		}}
	}
	menu.Separator()
	on := a.settings.TunnelManager.Autostart()
	if menu.Item(locales.TmgrAutostart()).Checked(on).Chosen() {
		a.setTunnelAutostart(!on)
	}
}

func (a *App) tunnelsEmpty(c *ui.Context) {
	page := &a.tunnelPage
	ui.Column(c).Grow(1).Center().Gap(8).Padding(20).Children(func() {
		if page.all && strings.TrimSpace(page.query) != "" {
			widgets.Muted(c, locales.TmgrEmpty())
			return
		}
		ui.Icon(c, icons.Get("cable")).FontSize(34).TextColor(theme.TextMuted)
		ui.Text(c, locales.TunnelsNone()).Bold()
		widgets.Muted(c, locales.TunEmptyNote()).FontSize(12)
	})
}

// tunnelItemMenu is what can be done with it.
func (a *App) tunnelItemMenu(c *ui.Context, menu *ui.Menu, it tunnelItem) {
	reason := ""
	if it.on() {
		if resourceMenuItem(menu, locales.TunnelStop(), "", false) {
			a.toggleTunnel(it, false)
		}
	} else {
		if it.offline() {
			reason = locales.TunnelsOffline()
		}
		if resourceMenuItem(menu, locales.TunnelStart(), reason, false) {
			a.toggleTunnel(it, true)
		}
	}
	addr, command := tunnelCopyAddress(&it.spec, it.addr), tunnelCommand(&it.spec, it.addr)
	if reason = ""; addr == "" {
		reason = locales.TunNotRunning()
	}
	if resourceMenuItem(menu, locales.TunCopyAddress(), reason, false) {
		c.WriteClipboard(addr)
	}
	if reason == "" && command == "" {
		reason = locales.TunNoCommand()
	}
	if resourceMenuItem(menu, locales.TunCopyCommand(), reason, false) {
		c.WriteClipboard(command)
	}
	if reason = ""; it.conns == nil {
		reason = locales.TunNoLog()
	}
	if resourceMenuItem(menu, locales.TunConnectionLog(), reason, false) {
		a.tunnelPage.log = &tunnelLog{name: it.name(), conns: it.conns}
	}
	if it.run != nil {
		a.exposeRunMenu(menu, it.session, it.run)
	}
	if !it.saved {
		return
	}
	menu.Separator()
	if menu.Item(locales.TunnelEdit()).Chosen() {
		a.openTunnelDraft(it.host, it.spec.ID)
	}
	if host, spec := a.tunnelSpec(tunnelKey{it.host.ID, it.spec.ID}); spec != nil && !spec.ServerRelay {
		if menu.Item(locales.TunBackgroundStart()).Checked(spec.Background).Chosen() {
			a.setTunnelBackground(host, spec, !spec.Background)
			switch err := a.tmgr.view.err; {
			case err == errBulkTargetChanged:
				a.notify(locales.TmgrEditorOpen())
			case err != nil:
				a.notify(locales.ErrSaveFailed(err.Error()))
			}
			a.tmgr.view.err = nil
		}
	}
	if resourceMenuItem(menu, locales.TunnelRemove(), "", true) {
		a.removeTunnel(it)
	}
}

// tunnelMenuButton opens its menu; chosen is whether it is on a chosen row.
func (a *App) tunnelMenuButton(c *ui.Context, it tunnelItem, chosen bool) {
	ink := rowInk(chosen, theme.TextMuted)
	button := ui.ButtonBase(c).Size(24, 24).Center().Radius(5).Shrink(0).Label(locales.TunActions()).Tooltip(locales.TunActions())
	if button.Hovered() {
		button.Background(ink.Alpha(0.15))
	}
	button.Children(func() { ui.Icon(c, icons.Get("ellipsis")).FontSize(15).TextColor(ink) })
	button.PopoverMenuButton(func(menu *ui.Menu) { a.tunnelItemMenu(c, menu, it) })
}

func (a *App) tunnelSwitch(c *ui.Context, it tunnelItem) {
	on := it.on()
	label := locales.TunnelStart()
	if on {
		label = locales.TunnelStop()
	}
	disabled, tooltip := !on && it.offline(), label
	if disabled {
		tooltip = locales.TunnelsOffline()
	}
	if ui.Switch(c, &on).Label(label + " " + it.name()).Tooltip(tooltip).Disabled(disabled).Shrink(0).Changed() {
		a.toggleTunnel(it, on)
	}
}

func tunnelItemColor(it *tunnelItem) ui.Color {
	switch it.state {
	case tunnelViewListening:
		return theme.Success
	case tunnelViewConnecting, tunnelViewRetry:
		return theme.Warning
	case tunnelViewError:
		return theme.Danger
	}
	return theme.TextMuted
}

func tunnelTag(c *ui.Context, text string, color ui.Color) ui.Element {
	return ui.Text(c, text).FontSize(11).TextColor(color).Background(color.Alpha(0.12)).Padding(1, 7).Radius(8).SingleLine().Shrink(0)
}

func tunnelTags(c *ui.Context, it *tunnelItem) {
	tunnelTag(c, tunnelKindLabel(it.spec.Kind), theme.TextMuted)
	if !config.IsLoopback(it.spec.ListenHost) {
		tunnelTag(c, locales.TunPublicTag(), theme.Warning).Tooltip(publicWarning(it.spec.Kind))
	}
	if it.spec.Background {
		tunnelTag(c, locales.TmgrBackground(), theme.Accent).Tooltip(locales.TunBackgroundStart())
	}
}

func (a *App) tunnelCards(c *ui.Context, items []tunnelItem, narrow bool) {
	ui.Scroll(c.Key("tunnel-cards")).Grow(1).MinHeight(0).Background(theme.Surface).Padding(10, 12).Gap(9).Children(func() {
		host := ""
		for _, it := range items {
			if a.tunnelPage.all && it.host != nil && it.host.ID != host {
				host = it.host.ID
				ui.Row(c.Key("host|" + host)).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Icon(c, icons.Get("server")).FontSize(14).TextColor(theme.TextMuted)
					ui.Text(c, tunnelHostLabel(it.host)).FontWeight(600).FontSize(12).TextColor(theme.TextMuted).SingleLine().MinWidth(0)
				})
			}
			a.tunnelCard(c, it, narrow)
		}
	})
}

func (a *App) tunnelCard(c *ui.Context, it tunnelItem, narrow bool) {
	line := theme.Border
	if it.state == tunnelViewError {
		line = theme.Danger.Alpha(0.5)
	}
	card := ui.Column(c.Key("tunnel|"+it.key)).Shrink(0).Gap(8).Padding(9, 12).Radius(9).Border(1, line).Background(theme.Background).
		Role(ui.RoleGroup).Label(it.name() + " " + it.listen())
	card.ContextMenu(func(menu *ui.Menu) { a.tunnelItemMenu(c, menu, it) })
	card.Children(func() {
		ui.Row(c).Gap(7).AlignItems(ui.Center).Children(func() {
			widgets.StatusDot(c, tunnelItemColor(&it))
			ui.Text(c, it.name()).Bold().FontSize(14).SingleLine().Ellipsis("…").Tooltip(it.name()).MinWidth(40)
			if !narrow {
				tunnelTags(c, &it)
			}
			widgets.Muted(c, it.note()).FontSize(12).SingleLine().Ellipsis("…").Tooltip(it.note()).Grow(1).Basis(0).MinWidth(0)
			ui.Text(c, tunnelStateLabel(it.state)).FontSize(12).TextColor(tunnelItemColor(&it)).SingleLine().Shrink(0)
			a.tunnelSwitch(c, it)
			a.tunnelMenuButton(c, it, false)
		})
		tunnelFlow(c, &it, narrow)
		a.tunnelItemInfo(c, it, true)
	})
}

// tunnelFlow is the way through it: this computer, the server, and an
// arrow from the end that listens.
func tunnelFlow(c *ui.Context, it *tunnelItem, narrow bool) {
	remote := it.spec.Kind.IsRemote()
	local, server := it.ends()
	arrow := float32(88)
	if narrow {
		arrow = 30
	}
	copied := tunnelCopyAddress(&it.spec, it.addr)
	ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
		tunnelEnd(c.Key("local"), "monitor", locales.TunSideLocal(), local, !remote, copied, narrow)
		tunnelArrow(c, arrow, remote, it.state == tunnelViewListening, !narrow)
		tunnelEnd(c.Key("server"), "server", locales.TunSideServer(), server, remote, copied, narrow)
	})
}

func tunnelEnd(c *ui.Context, icon, title, text string, listens bool, copied string, narrow bool) {
	line, tint, back := theme.Border, theme.TextMuted, theme.Surface
	if listens {
		line, tint, back = theme.Accent.Alpha(0.45), theme.Accent, theme.Accent.Alpha(0.06)
	}
	ui.Row(c).Grow(1).Basis(0).MinWidth(0).Gap(8).AlignItems(ui.Center).Padding(5, 9).Radius(7).Border(1, line).Background(back).Children(func() {
		if !narrow {
			ui.Icon(c, icons.Get(icon)).FontSize(16).TextColor(tint).Shrink(0)
		}
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			widgets.Muted(c, title).FontSize(11).SingleLine()
			ui.Text(c, text).SingleLine().Ellipsis("…").Tooltip(text)
		})
		if listens && copied != "" && !narrow {
			if widgets.IconButton(c, "copy", locales.TunCopyAddress()).Clicked() {
				c.WriteClipboard(copied)
			}
		}
	})
}

// tunnelArrow points from the end that listens to the other: solid while
// the tunnel runs, dashed while not.
func tunnelArrow(c *ui.Context, width float32, left, live, label bool) {
	color := theme.TextMuted.Alpha(0.55)
	if live {
		color = theme.Success
	}
	ui.Column(c).Width(width).Shrink(0).AlignItems(ui.Center).Children(func() {
		if label {
			ui.Text(c, "SSH").FontSize(10).FontWeight(600).TextColor(theme.TextMuted)
		}
		ui.Box(c).FillWidth().Height(11).Draw(func(p *ui.Painter, r ui.Rect) {
			y, from, to := r.Y+r.H/2, r.X, r.X+r.W-8
			tip, base := r.X+r.W, to
			if left {
				from, to = r.X+8, r.X+r.W
				tip, base = r.X, from
			}
			if live {
				p.Fill(ui.Rect{X: from, Y: y - 1, W: to - from, H: 2}, color, 0)
			} else {
				for x := from; x < to; x += 9 {
					p.Fill(ui.Rect{X: x, Y: y - 1, W: min(5, to-x), H: 2}, color, 0)
				}
			}
			var head ui.Path
			head.MoveTo(tip, y).LineTo(base, y-5).LineTo(base, y+5).Close()
			p.FillPath(&head, color)
		})
	})
}

// tunnelItemInfo is how it goes: what it carries, why it does not run, or
// how to start it.
func (a *App) tunnelItemInfo(c *ui.Context, it tunnelItem, chart bool) {
	ui.Row(c).Gap(10).AlignItems(ui.Center).MinHeight(20).Shrink(0).Children(func() {
		switch it.state {
		case tunnelViewListening:
			if it.total == 0 {
				widgets.Muted(c, locales.TunNoConnections()).FontSize(12)
				return
			}
			ui.Text(c, locales.TunnelConnectionsCount(int(it.active), int(it.total))).FontSize(12).SingleLine().Shrink(0)
			widgets.Muted(c, locales.TunnelTraffic(formatSize(it.up), formatSize(it.down))).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			if chart {
				tunnelChart(c, it.history).Width(110).Height(20).Shrink(0)
			}
		case tunnelViewError, tunnelViewRetry:
			ui.Icon(c, icons.Get("triangle-alert")).FontSize(14).TextColor(tunnelItemColor(&it)).Shrink(0)
			ui.Text(c, it.err).FontSize(12).TextColor(tunnelItemColor(&it)).MaxLines(3).Tooltip(it.err).Grow(1).MinWidth(0)
			// Opens the dialog where what is wrong can be put right.
			label := locales.Edit()
			if it.badPort {
				label = locales.TunChangePort()
			}
			if it.saved && ui.Button(c, label).Shrink(0).Clicked() {
				a.openTunnelDraft(it.host, it.spec.ID)
			}
		case tunnelViewStopped:
			widgets.Muted(c, locales.TunStartHint()).FontSize(12)
		}
	})
}

// tunnelChart draws the traffic of the last seconds as a line over its
// area; the caller sizes it.
func tunnelChart(c *ui.Context, samples []float64) ui.Element {
	peak := 0.0
	for _, v := range samples {
		peak = max(peak, v)
	}
	color := theme.Accent
	return ui.Box(c).Tooltip(locales.TmgrRate(formatSize(int64(peak)))).Draw(func(p *ui.Painter, r ui.Rect) {
		base := r.Y + r.H - 1
		if len(samples) < 2 || peak == 0 {
			p.Fill(ui.Rect{X: r.X, Y: base, W: r.W, H: 1}, color.Alpha(0.3), 0)
			return
		}
		points := make([][2]float32, len(samples))
		var area ui.Path
		area.MoveTo(r.X, base)
		for i, v := range samples {
			points[i] = [2]float32{r.X + r.W*float32(i)/float32(len(samples)-1), base - float32(v/peak)*(r.H-3)}
			area.LineTo(points[i][0], points[i][1])
		}
		area.LineTo(r.X+r.W, base).Close()
		p.FillPath(&area, color.Alpha(0.13))
		p.StrokePolyline(points, 1.5, color)
	})
}

func (a *App) tunnelTable(c *ui.Context, items []tunnelItem, narrow bool) {
	page := &a.tunnelPage
	cols := []ui.TableColumn{
		// First, where columns the user widened cannot push it out of view.
		{ID: "switch", Width: 58, Align: ui.Center, Fixed: true},
		{ID: "name", Title: locales.FieldName(), MinWidth: 130},
		{ID: "local", Title: locales.TunSideLocal(), MinWidth: 140},
		{ID: "arrow", Width: 40, Align: ui.Center, Fixed: true},
		{ID: "server", Title: locales.TunSideServer(), MinWidth: 140},
		{ID: "status", Title: locales.ColTunnelStatus(), MinWidth: 140},
		{ID: "more", Width: 44, Align: ui.Center, Fixed: true},
	}
	if narrow {
		cols = []ui.TableColumn{cols[0], {ID: "name", Title: locales.FieldName(), MinWidth: 90},
			{ID: "way", Title: locales.TunWay(), MinWidth: 110}, {ID: "status", Title: locales.ColTunnelStatus(), MinWidth: 100}, cols[6]}
	}
	page.row = slices.IndexFunc(items, func(it tunnelItem) bool { return it.key == page.selected })
	page.table.Selected = &page.row
	page.table.Key = func(i int) any { return items[i].key }
	page.table.Label = func(i int) string { return items[i].name() + " " + items[i].listen() }
	page.table.CellMenu = func(menu *ui.Menu, row, _ int) { a.tunnelItemMenu(c, menu, items[row]) }
	table := ui.Table(c, &page.table, cols, len(items), func(row, col int) { a.tunnelTableCell(c, items[row], cols[col].ID, row == page.row, narrow) }).Grow(1).MinHeight(0)
	if page.row < 0 || page.row >= len(items) {
		return
	}
	page.selected = items[page.row].key
	if table.Submitted() && items[page.row].saved {
		a.openTunnelDraft(items[page.row].host, items[page.row].spec.ID)
	}
}

func (a *App) tunnelTableCell(c *ui.Context, it tunnelItem, col string, chosen, narrow bool) {
	local, server := it.ends()
	muted := func(text string) {
		widgets.Muted(c, text).TextColor(rowInk(chosen, theme.TextMuted)).FontSize(11).SingleLine().Ellipsis("…").Tooltip(text)
	}
	switch col {
	case "switch":
		a.tunnelSwitch(c, it)
	case "name":
		sub := []string{tunnelKindLabel(it.spec.Kind)}
		if a.tunnelPage.all && it.host != nil {
			sub = []string{it.host.Title()}
		}
		if note := it.note(); note != "" {
			sub = append(sub, note)
		}
		ui.Column(c).MinWidth(0).Grow(1).Children(func() {
			ui.Text(c, it.name()).FontWeight(600).SingleLine().Ellipsis("…").Tooltip(it.name())
			muted(strings.Join(sub, " · "))
		})
	case "local":
		ui.Text(c, local).SingleLine().Ellipsis("…").Tooltip(local)
	case "arrow":
		icon, color := "arrow-right", theme.TextMuted
		if it.spec.Kind.IsRemote() {
			icon = "arrow-left"
		}
		if it.state == tunnelViewListening {
			color = theme.Success
		}
		ui.Icon(c, icons.Get(icon)).FontSize(16).TextColor(rowInk(chosen, color))
	case "server":
		ui.Text(c, server).SingleLine().Ellipsis("…").Tooltip(server)
	case "way":
		ui.Column(c).MinWidth(0).Grow(1).Children(func() {
			ui.Text(c, it.listen()).SingleLine().Ellipsis("…").Tooltip(it.listen())
			muted("→ " + tunnelTarget(&it.spec))
		})
	case "status":
		ui.Column(c).MinWidth(0).Grow(1).Gap(2).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				widgets.StatusDot(c, rowInk(chosen, tunnelItemColor(&it)))
				ui.Text(c, tunnelStateLabel(it.state)).SingleLine().Shrink(0)
				if it.state == tunnelViewListening && it.total > 0 && !narrow {
					muted(locales.TunnelConnectionsCount(int(it.active), int(it.total)))
				}
			})
			switch {
			case it.err != "":
				ui.Text(c, it.err).FontSize(11).TextColor(rowInk(chosen, tunnelItemColor(&it))).MaxLines(3).Tooltip(it.err)
			case it.state == tunnelViewListening && it.total > 0:
				muted(locales.TunnelTraffic(formatSize(it.up), formatSize(it.down)))
			}
		})
	case "more":
		a.tunnelMenuButton(c, it, chosen)
	}
}

func (a *App) tunnelDetail(c *ui.Context, items []tunnelItem, width float32) {
	page := &a.tunnelPage
	at := max(0, slices.IndexFunc(items, func(it tunnelItem) bool { return it.key == page.selected }))
	ui.Row(c).Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		ui.Scroll(c.Key("tunnel-list")).Width(min(250, width*0.32)).Shrink(0).Background(theme.Surface).BorderWidth(0, 1, 0, 0).BorderColor(theme.Border).Padding(8).Gap(2).Children(func() {
			for i, it := range items {
				row := ui.Row(c.Key("item|"+it.key)).Gap(8).AlignItems(ui.Center).Padding(7, 9).Radius(7).Shrink(0).Role(ui.RoleButton).Label(it.name() + " " + it.listen())
				switch {
				case i == at:
					row.Background(theme.Accent.Alpha(0.15))
				case row.Hovered():
					row.Background(theme.Text.Alpha(0.05))
				}
				if row.Clicked() {
					page.selected = it.key
					a.redraw()
				}
				row.ContextMenu(func(menu *ui.Menu) { a.tunnelItemMenu(c, menu, it) })
				row.Children(func() {
					widgets.StatusDot(c, tunnelItemColor(&it))
					ui.Column(c).Grow(1).MinWidth(0).Children(func() {
						ui.Text(c, it.name()).FontWeight(600).SingleLine().Ellipsis("…")
						sub := it.listen()
						if page.all && it.host != nil {
							sub = it.host.Title() + " · " + sub
						}
						widgets.Muted(c, sub).FontSize(11).SingleLine().Ellipsis("…")
					})
				})
			}
		})
		a.tunnelDetailPane(c, items[at])
	})
}

func (a *App) tunnelDetailPane(c *ui.Context, it tunnelItem) {
	ui.Scroll(c.Key("tunnel-detail|"+it.key)).Grow(1).Basis(0).MinWidth(0).Padding(14, 16).Gap(12).Children(func() {
		ui.Column(c).Gap(4).Shrink(0).Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, it.name()).Bold().FontSize(16).SingleLine().Ellipsis("…").MinWidth(40)
				tunnelTags(c, &it)
				ui.Spacer(c)
				ui.Text(c, tunnelStateLabel(it.state)).FontSize(12).TextColor(tunnelItemColor(&it)).SingleLine().Shrink(0)
				a.tunnelSwitch(c, it)
			})
			if it.note() != "" {
				widgets.Muted(c, it.note()).FontSize(12).FillWidth()
			}
		})
		tunnelFlow(c, &it, false)
		if it.state != tunnelViewListening {
			a.tunnelItemInfo(c, it, false)
		}
		ui.Row(c).Gap(8).Shrink(0).Children(func() {
			for _, stat := range [][2]string{
				{locales.TunStatActive(), strconv.FormatInt(it.active, 10)}, {locales.TunStatTotal(), strconv.FormatInt(it.total, 10)},
				{locales.TunStatUp(), formatSize(it.up)}, {locales.TunStatDown(), formatSize(it.down)},
			} {
				ui.Column(c.Key(stat[0])).Grow(1).Basis(0).MinWidth(0).Padding(6, 10).Radius(7).Background(theme.Surface).Children(func() {
					widgets.Muted(c, stat[0]).FontSize(11).SingleLine()
					ui.Text(c, stat[1]).Bold().FontSize(15).SingleLine()
				})
			}
		})
		ui.Column(c).Gap(5).Shrink(0).Children(func() {
			widgets.Muted(c, locales.TunRecentTraffic()).FontSize(12)
			tunnelChart(c, it.history).FillWidth().Height(56)
		})
		ui.Column(c).Gap(3).Shrink(0).Children(func() { tunnelRecentConns(c, &it) })
		ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center).Wrap().Children(func() {
			if ui.Button(c, locales.TunnelEdit()).Disabled(!it.saved).Clicked() && it.saved {
				a.openTunnelDraft(it.host, it.spec.ID)
			}
			if ui.Button(c, locales.TunConnectionLog()).Disabled(it.conns == nil).Clicked() && it.conns != nil {
				a.tunnelPage.log = &tunnelLog{name: it.name(), conns: it.conns}
			}
			a.tunnelMenuButton(c, it, false)
			ui.Spacer(c)
			if ui.Button(c, locales.TunnelRemove()).TextColor(theme.Danger).Disabled(!it.saved).Clicked() && it.saved {
				a.removeTunnel(it)
			}
		})
	})
}

// tunnelRecentConns are the last connections that ended.
func tunnelRecentConns(c *ui.Context, it *tunnelItem) {
	widgets.Muted(c, locales.TunRecentConns()).FontSize(12)
	var conns []sshx.TunnelConn
	if it.conns != nil {
		conns = it.conns()
	}
	if len(conns) == 0 {
		widgets.Muted(c, locales.TunNoLog()).FontSize(12)
	}
	for i, conn := range conns[:min(4, len(conns))] {
		ui.Row(c.Key(strconv.Itoa(i))).Gap(10).Padding(4, 0).BorderWidth(0, 0, 1, 0).BorderColor(theme.Border).Children(func() {
			widgets.Muted(c, conn.Started.Format("15:04:05")).FontSize(12).Width(58).Shrink(0)
			ui.Text(c, conn.Client).FontSize(12).SingleLine().Ellipsis("…").Grow(1).Basis(0).MinWidth(0)
			widgets.Muted(c, locales.TunnelTraffic(formatSize(conn.Up), formatSize(conn.Down))).FontSize(12).SingleLine().Shrink(0)
			color := theme.Success
			if conn.Err != nil {
				color = theme.Danger
			}
			ui.Text(c, tunnelLogResult(conn.Err)).FontSize(12).TextColor(color).SingleLine().Shrink(0)
		})
	}
}

// tunnelPageDialogs are the page's dialogs: a tunnel's, a question, and a
// tunnel's connections.
func (a *App) tunnelPageDialogs(c *ui.Context) {
	page := &a.tunnelPage
	if draft := page.draft; draft != nil {
		ui.Modal(c.Key("tunnel-draft"), &draft.te.dialog, func() { draft.te.dialogView(c) })
		if !draft.te.dialog {
			page.draft = nil
			if draft.te.accepted {
				a.saveHostTunnels(draft.hostID, draft.before, draft.te.list, draft.te.secrets)
			}
		}
	}
	if ask := page.ask; ask != nil {
		open := true
		ui.Modal(c.Key("tunnel-ask"), &open, func() {
			width, _ := c.Size()
			ui.Column(c).Width(min(400, width-48)).Gap(12).Children(func() {
				ui.Text(c, ask.text).FillWidth()
				if bulkConfirmButtons(c, &open, ask.yes) {
					open = false
					ask.do()
				}
			})
		})
		if !open && page.ask == ask {
			page.ask = nil
		}
	}
	if log := page.log; log != nil {
		open := true
		ui.Modal(c.Key("tunnel-log"), &open, func() { log.view(c, &open) })
		if !open {
			page.log = nil
		}
	}
}
