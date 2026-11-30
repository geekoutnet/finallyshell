package app

import (
	"slices"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

var mihomoRuntimeForget = (*mihomo.Runtime).Forget

type mihomoDelete struct {
	source   string
	ids      []string
	sessions []*Session
	online   int
	tunnels  []string
	users    int
	busy     bool
}

func (a *App) askMihomoDelete(sourceID string, nodes []*config.MihomoNode) {
	if len(nodes) == 0 && sourceID == "" || a.mihomo.mgr.deleting != nil {
		return
	}
	d := &mihomoDelete{source: sourceID}
	for _, n := range nodes {
		d.ids = append(d.ids, n.ID)
	}
	a.mihomoDeleteImpact(d)
	a.mihomo.mgr.deleting = d
}

func mihomoHostUses(host *config.Host, ids []string) bool {
	return host != nil && host.Proxy != nil && host.Proxy.Kind == config.ProxyMihomo && slices.Contains(ids, host.Proxy.NodeID)
}

func (a *App) mihomoRouteUses(host *config.Host, ids []string) bool {
	if host == nil {
		return false
	}
	if mihomoHostUses(host, ids) {
		return true
	}
	jumps, _ := a.hosts.JumpHosts(host)
	return slices.ContainsFunc(jumps, func(hop *config.Host) bool { return mihomoHostUses(hop, ids) })
}

func (a *App) mihomoDeleteImpact(d *mihomoDelete) {
	d.users = len(a.hosts.NodeUsers(d.ids...))
	d.online = 0
	d.sessions, d.tunnels = nil, nil
	for _, s := range a.sessions {
		// The node the session actually dialed counts too: its host may have
		// been edited since, but the runtime closes that connection.
		if !s.isPanelTab() && (s.status == statusConnected || s.status == statusConnecting) &&
			(a.mihomoRouteUses(s.Host, d.ids) || s.proxyNodeID != "" && slices.Contains(d.ids, s.proxyNodeID)) {
			d.sessions = append(d.sessions, s)
			if s.status == statusConnected {
				d.online++
			}
		}
	}
	for id, state := range a.tmgr.hosts {
		if slices.ContainsFunc(state.route, func(h *config.Host) bool { return mihomoHostUses(h, d.ids) }) ||
			a.mihomoRouteUses(a.hosts.Host(id), d.ids) {
			d.tunnels = append(d.tunnels, id)
		}
	}
}

func (a *App) mihomoDeleteView(c *ui.Context) {
	m := &a.mihomo.mgr
	d := m.deleting
	if d == nil {
		return
	}
	open := true
	ui.Modal(c.Key("mihomo-delete"), &open, func() {
		ui.Column(c).Width(540).MaxWidthPercent(95).Gap(12).Children(func() {
			title := locales.MihomoDeleteNodes(len(d.ids))
			if src := a.mihomo.store.Source(d.source); src != nil {
				title = locales.MihomoDeleteSourceName(src.Name)
			}
			ui.Text(c, title).FontSize(17).Bold().FillWidth()
			ui.Text(c, locales.MihomoDeleteImpact(d.online, d.users)).FillWidth()
			if d.online < len(d.sessions) {
				widgets.Muted(c, locales.MihomoDeletePending()).FontSize(12).FillWidth()
			}
			if len(d.tunnels) != 0 {
				widgets.Muted(c, locales.MihomoDeleteTunnels()).FontSize(12).FillWidth()
			}
			ui.Row(c).Gap(8).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				if d.busy {
					ui.Spinner(c).Size(14, 14)
					widgets.Muted(c, locales.MihomoDeleting())
				}
				if ui.Button(c, locales.Cancel()).Disabled(d.busy).Clicked() {
					open = false
				}
				if ui.PrimaryButton(c, locales.MihomoConfirmDelete()).Disabled(d.busy).Clicked() {
					a.confirmMihomoDelete(d)
				}
			})
		})
	})
	if !open && !d.busy {
		m.deleting = nil
	}
}

func (a *App) confirmMihomoDelete(d *mihomoDelete) {
	m := &a.mihomo
	if d.busy {
		return
	}
	// Refresh the effect of the deletion if the library or the saved
	// connections changed while the confirmation was open.
	if d.source != "" {
		d.ids = nil
		for _, n := range m.store.SourceNodes(d.source) {
			d.ids = append(d.ids, n.ID)
		}
	}
	users, online, sessions, tunnels := d.users, d.online, len(d.sessions), len(d.tunnels)
	a.mihomoDeleteImpact(d)
	if users != d.users || online != d.online || sessions != len(d.sessions) || tunnels != len(d.tunnels) {
		return
	}
	d.busy, m.mgr.message = true, ""
	m.mu.Lock()
	m.mgr.blocked = make(map[string]struct{}, len(d.ids))
	for _, id := range d.ids {
		m.mgr.blocked[id] = struct{}{}
	}
	m.mu.Unlock()
	if d.source != "" {
		a.cancelMihomoRefresh(d.source)
	} else {
		for _, id := range d.ids {
			if node := m.store.Node(id); node != nil {
				a.cancelMihomoRefresh(node.Source)
			}
		}
	}
	if runtime := m.runtime; runtime != nil && len(d.ids) > 0 {
		ids := slices.Clone(d.ids)
		go func() {
			mihomoRuntimeForget(runtime, ids...)
			a.post(func() { a.finishMihomoDelete(d) })
		}()
		return
	}
	a.finishMihomoDelete(d)
}

func (a *App) finishMihomoDelete(d *mihomoDelete) {
	m := &a.mihomo
	if m.mgr.life.Err() != nil {
		return
	}
	defer func() {
		m.mu.Lock()
		m.mgr.blocked = nil
		m.mu.Unlock()
		m.mgr.deleting = nil
		a.redraw()
	}()
	// The runtime has stopped using the nodes. End the tabs' current work
	// and the tunnel manager's active connections and pending retries.
	current := &mihomoDelete{ids: d.ids}
	a.mihomoDeleteImpact(current)
	disconnected := make(map[*Session]bool, len(d.sessions))
	for _, s := range slices.Concat(d.sessions, current.sessions) {
		if !disconnected[s] && slices.Contains(a.sessions, s) {
			disconnected[s] = true
			a.transfers.cancelSession(s)
			s.disconnect()
			s.status, s.err = statusClosed, nil
		}
	}
	for _, id := range slices.Concat(d.tunnels, current.tunnels) {
		a.stopBackgroundHost(id)
	}
	if a.pwNeed != nil && (a.mihomoRouteUses(a.pwNeed.host, d.ids) ||
		slices.ContainsFunc(a.sessions, func(s *Session) bool {
			return a.pwNeed.via != "" && s.Host != nil && s.Host.Title() == a.pwNeed.via && a.mihomoRouteUses(s.Host, d.ids)
		})) {
		a.pwOpen, a.pwText, a.pwNeed, a.pwThen, a.pwCancel, a.pwErr = false, "", nil, nil, nil, nil
	}
	a.syncAlertSessions()

	users := a.hosts.NodeUsers(d.ids...)
	proxies := make([]*config.ProxyConfig, len(users))
	for i, host := range users {
		proxies[i] = host.Proxy
	}
	rollback := func() {
		for i, host := range users {
			host.Proxy = proxies[i]
		}
		if m.runtime != nil {
			settings := m.store.Settings
			mihomoRuntimeUpdate(m.runtime, a.mihomoNodes(), settings.TestURLOrDefault(), settings.TestTimeoutOrDefault())
		}
	}
	a.hosts.ResetNodeUsers(d.ids...)
	if len(users) != 0 && a.saveHosts(a.hosts) != nil {
		rollback()
		m.mgr.message = locales.MihomoSaveFailed()
		return
	}
	next := cloneMihomoStore(m.store)
	if d.source != "" {
		next.RemoveSource(d.source)
	} else {
		next.RemoveNodes(d.ids...)
	}
	if a.saveMihomoStore(next) != nil {
		rollback()
		if len(users) != 0 {
			_ = a.saveHosts(a.hosts)
		}
		m.mgr.message = locales.MihomoSaveFailed()
		return
	}
	if d.source != "" {
		a.deleteMihomoSourceSecrets(d.source)
		if m.mgr.source == d.source {
			m.mgr.source = ""
		}
	}
	for _, id := range d.ids {
		m.mgr.selected.Remove(id)
		a.forgetMihomoDelay(id)
	}
}
