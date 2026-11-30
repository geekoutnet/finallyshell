package app

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// windowMihomo is the Mihomo window.
const windowMihomo WindowKind = "mihomo"

// mihomoMgrState is the Mihomo window's state.
type mihomoMgrState struct {
	source         string
	query          string
	sources, nodes ui.ListState
	selected       ui.Selection[string]
	message        string
	importing      *mihomoImport
	deleting       *mihomoDelete
	blocked        map[string]struct{} // holds IDs during deletion, under mihomo.mu
	settings       *mihomoSettingsForm
	exitErr        error
	// owner is the window its dialogs show in: the Mihomo window, or
	// Options' Mihomo page.
	owner          WindowKind
	showLog        bool
	refresh        map[string]*mihomoRefreshState
	refreshConsent *mihomoRefreshJob
	refreshTicker  *time.Ticker
	now            func() time.Time
	jitter         func() time.Duration
	delays         map[string]*mihomoDelayTest
	delayQueue     []string
	delayActive    int
	kernelJob      *mihomoKernelJob
	kernelNotice   bool
	kernelMessage  string
	life           context.Context
	stop           context.CancelFunc
}

// openMihomoManager opens the Mihomo window, or brings it to the front.
// The connection editor's "Manage nodes…" calls it.
func (a *App) openMihomoManager() {
	if a.Locked() {
		return
	}
	a.openWindow(WindowSpec{
		Kind: windowMihomo, Title: locales.MihomoTitle,
		Width: 1040, Height: 640, MinWidth: 720, MinHeight: 420,
		Closed: func() {
			m := &a.mihomo.mgr
			if m.owner != windowMihomo {
				return // the dialogs are Options' page's
			}
			a.dismissMihomoImport()
			a.answerMihomoRefreshConsent(false)
			if m.deleting != nil && !m.deleting.busy {
				m.deleting = nil
			}
			m.showLog, m.settings = false, nil
		},
	}, func(c *ui.Context) { a.mihomoManagerView(c, windowMihomo) })
	a.redraw()
}

// mihomoOptionsPage is the Mihomo page of Options: the same subscriptions
// and nodes as the Mihomo window.
func (a *App) mihomoOptionsPage(c *ui.Context) {
	ui.Column(c).FillWidth().Height(600).Border(1, theme.Border).Radius(8).Clip().Children(func() {
		a.mihomoPanel(c, WindowOptions)
	})
	a.mihomoDialogs(c, WindowOptions)
}

// mihomoManagerView is the Mihomo window's content.
func (a *App) mihomoManagerView(c *ui.Context, owner WindowKind) {
	a.mihomoPanel(c, owner)
	a.mihomoDialogs(c, owner)
}

// mihomoDialogOpen reports whether a form, question or log of the
// subscriptions and nodes is open.
func (m *mihomoMgrState) mihomoDialogOpen() bool {
	return m.importing != nil || m.deleting != nil || m.settings != nil || m.showLog || m.refreshConsent != nil
}

// mihomoDialogs are the forms, questions and log, in the window that opened
// them: the Mihomo window or Options' page show the same panel.
func (a *App) mihomoDialogs(c *ui.Context, owner WindowKind) {
	m := &a.mihomo.mgr
	if m.owner != "" && m.owner != owner && a.windowOpen(m.owner) {
		return
	}
	a.mihomoImportView(c)
	a.mihomoRefreshConsentView(c)
	a.mihomoDeleteView(c)
	a.mihomoSettingsView(c)
	a.mihomoLogView(c)
}

// mihomoPanel is the toolbar, sources, nodes and footer, in the window
// owner; a dialog opened from it shows in owner.
func (a *App) mihomoPanel(c *ui.Context, owner WindowKind) {
	m := &a.mihomo.mgr
	opened := m.mihomoDialogOpen()
	defer func() {
		if !opened && m.mihomoDialogOpen() {
			m.owner = owner
		}
	}()
	store := a.mihomo.store
	if m.source != "" && store.Source(m.source) == nil {
		m.source = ""
		m.selected.Clear()
	}
	shown := a.shownMihomoNodes()
	selected := m.selectedNodes(shown)
	source := store.Source(m.source)
	ui.Column(c).Fill().Children(func() {
		a.mihomoToolbar(c, source, shown, selected)
		if a.mihomo.loadErr != nil {
			aiStatus(c, locales.MihomoLoadFailed(), true)
		}
		if m.message != "" {
			aiStatus(c, m.message, true)
		}
		a.mihomoExitBanner(c)
		form := m.importing
		controlsInDialog := m.settings != nil || form != nil &&
			(!a.mihomoKernelAvailable() && form.via == config.MihomoViaNode ||
				form.checked != nil && !form.verified && (!a.mihomoKernelAvailable() || m.kernelJob != nil))
		a.mihomoKernelBanner(c, controlsInDialog)
		ui.Row(c).Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Children(func() {
			a.mihomoSourceList(c)
			ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Padding(10, 12, 8, 12).Children(func() {
				if source != nil && source.Kind == config.MihomoURL {
					ui.Row(c).Gap(8).Padding(0, 0, 6, 0).Children(func() {
						if ui.Button(c, locales.MihomoSourceSettings()).Disabled(m.deleting != nil && m.deleting.busy).Clicked() {
							a.editMihomoSource(source)
						}
					})
				}
				a.mihomoNodeTable(c, shown)
			})
		})
		ui.Row(c).Padding(8, 12).BorderWidth(1, 0, 0, 0).BorderColor(theme.Border).Children(func() {
			widgets.Muted(c, locales.MihomoNodeCount(len(shown))).FontSize(12)
			if len(selected) > 0 {
				widgets.Muted(c, locales.MihomoSelectedCount(len(selected))).FontSize(12).Margin(0, 0, 0, 10)
			}
		})
	})
}

func (a *App) mihomoToolbar(c *ui.Context, source *config.MihomoSource, shown, selected []*config.MihomoNode) {
	m := &a.mihomo.mgr
	testNodes := selected
	testLabel := locales.MihomoTestSelected()
	if len(testNodes) == 0 {
		testNodes, testLabel = shown, locales.MihomoTestShown()
	}
	canTest := slices.ContainsFunc(testNodes, func(n *config.MihomoNode) bool {
		test := m.delays[n.ID]
		return !n.Gone && (test == nil || !test.running)
	})
	busy := m.deleting != nil && m.deleting.busy
	ui.Row(c).Gap(8).Padding(10, 12).FillWidth().AlignItems(ui.Center).
		BorderWidth(0, 0, 1, 0).BorderColor(theme.Border).Children(func() {
		if ui.PrimaryButton(c, locales.MihomoAddSubscription()).Disabled(busy).Clicked() {
			a.beginMihomoImport(config.MihomoURL)
		}
		if ui.Button(c, locales.MihomoImport()).Disabled(busy).Clicked() {
			a.beginMihomoImport(config.MihomoPaste)
		}
		if ui.Button(c, locales.MihomoRefresh()).Disabled(!a.canRefreshMihomo(source)).Clicked() {
			a.startMihomoRefresh(source, false)
		}
		if ui.Button(c, locales.MihomoTestDelay()).Tooltip(testLabel).Disabled(!canTest || busy || m.kernelJob != nil).Clicked() {
			a.startMihomoDelayTests(testNodes)
		}
		if ui.Button(c, locales.MihomoDeleteAction()).Disabled((source == nil && len(selected) == 0) || busy).Clicked() {
			if len(selected) > 0 {
				a.askMihomoDelete("", selected)
			} else {
				a.askMihomoDelete(source.ID, a.mihomo.store.SourceNodes(source.ID))
			}
		}
		ui.Spacer(c)
		if ui.SearchField(c, &m.query).Label(locales.MihomoSearch()).Placeholder(locales.MihomoSearch()).
			Width(205).MinWidth(90).Shrink(1).Changed() {
			m.selected.Clear()
		}
		if widgets.IconButton(c, "settings", locales.MihomoSettings()).Clicked() {
			a.openMihomoSettings()
		}
	})
}

func (a *App) mihomoSourceList(c *ui.Context) {
	m := &a.mihomo.mgr
	sources := a.mihomo.store.Sources
	nodeCounts := make(map[string]int, len(sources))
	for _, n := range a.mihomo.store.Nodes {
		nodeCounts[n.Source]++
	}
	row := slices.IndexFunc(sources, func(s *config.MihomoSource) bool { return s.ID == m.source }) + 1
	m.sources.Selected = &row
	m.sources.Key = func(i int) any {
		if i == 0 {
			return ""
		}
		return sources[i-1].ID
	}
	m.sources.Label = func(i int) string {
		if i == 0 {
			return locales.MihomoAllNodes()
		}
		return sources[i-1].Name
	}
	width, _ := c.Size()
	list := ui.List(c.Key("mihomo-sources"), &m.sources, len(sources)+1, func(i int) {
		if i == 0 {
			ui.Text(c, locales.MihomoAllNodes()).Bold().Padding(8, 6).SingleLine()
			return
		}
		src := sources[i-1]
		chosen := i == row
		ui.Column(c).Gap(2).Padding(7, 6).MinWidth(0).Children(func() {
			ui.Text(c, src.Name).SingleLine().Tooltip(src.Name).Bold()
			mihomoSourceDetail(c, chosen, mihomoSourceKind(src.Kind)+" · "+locales.MihomoNodeCount(nodeCounts[src.ID]), false)
			if !src.UpdatedAt.IsZero() {
				mihomoSourceDetail(c, chosen, locales.MihomoUpdated(mihomoDateTime(src.UpdatedAt)), false)
			}
			if src.Error != "" {
				mihomoSourceDetail(c, chosen, mihomoRefreshErrorText(src.Error), true)
			}
			if state := m.refresh[src.ID]; state != nil && state.job != nil {
				mihomoSourceDetail(c, chosen, locales.MihomoRefreshing(), false)
			} else if src.Kind == config.MihomoURL && src.AutoRefresh {
				mihomoSourceDetail(c, chosen, locales.MihomoNextRefresh(mihomoDateTime(a.mihomoNextRefresh(src))), false)
			}
			if usage := src.Usage; usage != nil {
				used := formatBytes(float64(usage.Upload) + float64(usage.Download))
				text := locales.MihomoUsage(used)
				if usage.Total > 0 {
					text = locales.MihomoUsageOf(used, formatBytes(float64(usage.Total)))
				}
				mihomoSourceDetail(c, chosen, text, false)
				if !usage.Expire.IsZero() {
					mihomoSourceDetail(c, chosen, locales.MihomoExpiry(mihomoDateTime(usage.Expire)), false)
				}
			}
		}).ContextMenu(func(menu *ui.Menu) { a.mihomoSourceMenu(menu, src) })
	}).Width(min(222, max(169, width*0.235))).Shrink(0).Padding(4).Background(colors.sidebar).
		BorderWidth(0, 1, 0, 0).BorderColor(theme.Border)
	if list.Changed() && row >= 0 && row <= len(sources) {
		m.source = m.sources.Key(row).(string)
		m.selected.Clear()
	}
}

func (a *App) mihomoSourceMenu(menu *ui.Menu, src *config.MihomoSource) {
	busy := a.mihomo.mgr.deleting != nil && a.mihomo.mgr.deleting.busy
	if src.Kind == config.MihomoURL {
		if menu.Item(locales.MihomoRefresh()).Disabled(!a.canRefreshMihomo(src)).Chosen() {
			a.startMihomoRefresh(src, false)
		}
		if menu.Item(locales.MihomoSourceSettings()).Disabled(busy).Chosen() {
			a.editMihomoSource(src)
		}
		menu.Separator()
	}
	if menu.Item(locales.MihomoDeleteSource()).Danger().Disabled(busy).Chosen() {
		a.askMihomoDelete(src.ID, a.mihomo.store.SourceNodes(src.ID))
	}
}

// mihomoSourceDetail is a line under a source's name: muted, red when
// it is an error, and readable on the accent of the chosen row.
func mihomoSourceDetail(c *ui.Context, chosen bool, text string, failed bool) {
	color := theme.TextMuted
	switch {
	case chosen:
		color = theme.AccentText.Alpha(0.8)
	case failed:
		color = theme.Danger
	}
	ui.Text(c, text).FontSize(11).TextColor(color).SingleLine().MinWidth(0).Tooltip(text)
}

func mihomoSourceKind(kind config.MihomoSourceKind) string {
	switch kind {
	case config.MihomoURL:
		return locales.MihomoSubscription()
	case config.MihomoFile:
		return locales.MihomoFile()
	default:
		return locales.MihomoPaste()
	}
}

func mihomoDateTime(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

func (a *App) shownMihomoNodes() []*config.MihomoNode {
	m := &a.mihomo.mgr
	query := strings.ToLower(strings.TrimSpace(m.query))
	var shown []*config.MihomoNode
	for _, n := range a.mihomo.store.Nodes {
		if (m.source == "" || n.Source == m.source) &&
			(query == "" || strings.Contains(strings.ToLower(n.Name+" "+mihomoNodeAddress(n)), query)) {
			shown = append(shown, n)
		}
	}
	return shown
}

func (m *mihomoMgrState) selectedNodes(shown []*config.MihomoNode) []*config.MihomoNode {
	var selected []*config.MihomoNode
	for _, n := range shown {
		if m.selected.Has(n.ID) {
			selected = append(selected, n)
		}
	}
	return selected
}

func (a *App) mihomoNodeTable(c *ui.Context, nodes []*config.MihomoNode) {
	m := &a.mihomo.mgr
	if len(nodes) == 0 {
		message := locales.MihomoNoMatch()
		if len(a.mihomo.store.Nodes) == 0 {
			message = locales.MihomoEmpty()
		}
		ui.Column(c).Grow(1).FillWidth().Center().Children(func() { widgets.Muted(c, message) })
		return
	}
	users := make(map[string]int)
	for _, host := range a.hosts.Hosts {
		if p := host.Proxy; p != nil && p.Kind == config.ProxyMihomo {
			users[p.NodeID]++
		}
	}
	width, _ := c.Size()
	serverWidth := float32(0)
	if width < 860 {
		serverWidth = 145
	}
	columns := []ui.TableColumn{
		{ID: "name", Title: locales.MihomoName(), MinWidth: 104},
		{ID: "type", Title: locales.MihomoType(), Width: 58, MinWidth: 46},
		{ID: "server", Title: locales.MihomoServer(), Width: serverWidth, MinWidth: 100},
		{ID: "source", Title: locales.MihomoSource(), MinWidth: 76},
		{ID: "delay", Title: locales.MihomoDelay(), Width: 93, MinWidth: 72},
		{ID: "hosts", Title: locales.MihomoHosts(), Width: 53, MinWidth: 48, Align: ui.End},
	}
	m.nodes.Key = func(i int) any { return nodes[i].ID }
	m.nodes.Label = func(i int) string { return nodes[i].Name }
	m.nodes.Selection = &m.selected
	m.nodes.CellMenu = func(menu *ui.Menu, row, _ int) {
		n := nodes[row]
		selected := m.selectedNodes(nodes)
		if !m.selected.Has(n.ID) {
			selected = []*config.MihomoNode{n}
		}
		busy := m.deleting != nil && m.deleting.busy
		if menu.Item(locales.MihomoTestDelay()).Disabled(busy || n.Gone).Chosen() {
			a.startMihomoDelayTests(selected)
		}
		if menu.Item(locales.Delete()).Danger().Disabled(busy).Chosen() {
			a.askMihomoDelete("", selected)
		}
	}
	ui.Table(c, &m.nodes, columns, len(nodes), func(row, col int) {
		n := nodes[row]
		text := ""
		switch columns[col].ID {
		case "name":
			text = n.Name
			if n.Gone {
				fontSize := float32(13)
				if width < 860 {
					fontSize = 11
				}
				ui.Row(c).Gap(3).AlignItems(ui.Center).MinWidth(0).Children(func() {
					ui.Text(c, n.Name).FontSize(fontSize).SingleLine().MinWidth(0).Shrink(1).Opacity(0.55).Tooltip(n.Name)
					ui.Text(c, locales.MihomoGone()).FontSize(10).Padding(1, 3).Radius(4).
						Background(colors.note).TextColor(theme.TextMuted).SingleLine().Shrink(0)
				})
				return
			}
		case "type":
			text = n.Type
		case "server":
			text = mihomoNodeAddress(n)
		case "source":
			if source := a.mihomo.store.Source(n.Source); source != nil {
				text = source.Name
			}
		case "delay":
			if !n.Gone {
				mihomoDelayCell(c, m.delays[n.ID])
				return
			}
		case "hosts":
			count := users[n.ID]
			ui.Text(c, fmt.Sprint(count)).SingleLine().Opacity(0.7).Tooltip(locales.MihomoUsedBy(count))
			return
		}
		label := ui.Text(c, text).SingleLine().MinWidth(0).Tooltip(text)
		if width < 860 && (columns[col].ID == "server" || columns[col].ID == "source") {
			label.FontSize(11)
		}
		if n.Gone {
			label.Opacity(0.55)
		}
	}).Grow(1).MinHeight(0)
}

func mihomoNodeAddress(n *config.MihomoNode) string {
	server, _ := n.Proxy["server"].(string)
	return mihomoDisplayAddress(server, n.Proxy["port"])
}

func mihomoDisplayAddress(server string, port any) string {
	server = strings.Trim(server, "[]")
	if _, err := netip.ParseAddr(server); err != nil && !mihomoDomain(server) {
		return "—"
	}
	switch p := port.(type) {
	case int, uint, int32, uint32, int64, uint64, float64, string:
		if number, err := strconv.ParseUint(fmt.Sprint(p), 10, 16); err == nil && number > 0 {
			return net.JoinHostPort(server, strconv.FormatUint(number, 10))
		}
	}
	return server
}

func mihomoDomain(host string) bool {
	return host != "" && !strings.ContainsAny(host, " \t\r\n:/@?%#\\[]")
}
