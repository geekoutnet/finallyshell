package app

import (
	"cmp"
	"errors"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/config"
	"finallyshell/internal/sshx"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// tunnelPage is what the Tunnels page shows, the tab's and the desktop
// window's: one, as only one is in view. The tunnels themselves are the
// saved hosts' and the sessions', which the manager's window and the
// connection editor show too.
type tunnelPage struct {
	all      bool   // every server's tunnels, not the session's alone
	query    string // of all
	selected string // tunnelItem.key, in the table and the detail layout
	table    ui.ListState
	row      int
	draft    *tunnelDraft
	ask      *tunnelAsk
	log      *tunnelLog
}

// tunnelDraft is a tunnel being added or changed on the page, saved into
// its host as the dialog's OK is pressed.
type tunnelDraft struct {
	hostID string
	before []config.Tunnel // the host's, as the dialog opened
	te     tunnelEditor
}

// tunnelAsk is a question before do.
type tunnelAsk struct {
	text, yes string
	do        func()
}

// tunnelItem is a tunnel as the page shows it: a session's, with run, or
// one of a host as the manager knows it, with row.
type tunnelItem struct {
	key     string
	host    *config.Host
	spec    config.Tunnel
	state   tunnelViewState
	addr    string // where it listens, while it does
	err     string
	badPort bool // another port may help

	active, total int64
	up, down      int64
	history       []float64
	conns         func() []sshx.TunnelConn

	session *Session
	run     *tunnelRun
	row     *tunnelManagerRow
	saved   bool // one of its host's, to edit and remove
}

func (it *tunnelItem) on() bool {
	return it.state == tunnelViewListening || it.state == tunnelViewConnecting || it.state == tunnelViewRetry
}

func (it *tunnelItem) name() string { return tunnelName(&it.spec) }

func (it *tunnelItem) note() string { return strings.Join(strings.Fields(it.spec.Description), " ") }

// offline tells whether it waits for its session to connect.
func (it *tunnelItem) offline() bool {
	return it.run != nil && (it.session.status != statusConnected || it.session.client == nil)
}

// listen is where the tunnel listens, in words where the address alone
// says little.
func (it *tunnelItem) listen() string {
	host, port := it.spec.ListenHostOrLoopback(), strconv.Itoa(it.spec.ListenPort)
	if it.addr != "" {
		var err error
		if host, port, err = net.SplitHostPort(it.addr); err != nil {
			return it.addr
		}
	} else if it.spec.ListenPort == 0 {
		return configuredTunnelAddr(&it.spec)
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		return locales.TunAllInterfaces(port)
	}
	return net.JoinHostPort(host, port)
}

// ends are what this computer's end and the server's show.
func (it *tunnelItem) ends() (local, server string) {
	if it.spec.Kind.IsRemote() {
		return tunnelTarget(&it.spec), it.listen()
	}
	return it.listen(), tunnelTarget(&it.spec)
}

func tunnelBadPort(err error) bool {
	var te *sshx.TunnelError
	return errors.As(err, &te) && !te.Remote && (te.InUse || te.Forbidden)
}

func tunnelRunItem(s *Session, run *tunnelRun, index int) tunnelItem {
	it := tunnelItem{key: "session/" + cmp.Or(run.spec.ID, strconv.Itoa(index)), host: s.Host, spec: run.spec, state: tunnelViewStopped, session: s, run: run}
	it.saved = run.spec.ID != "" && s.Host != nil && slices.ContainsFunc(s.Host.Tunnels, func(spec config.Tunnel) bool { return spec.ID == run.spec.ID })
	switch {
	case run.starting:
		it.state = tunnelViewConnecting
	case run.fwd != nil:
		it.state, it.addr = tunnelViewListening, run.fwd.Addr().String()
		st := run.fwd.Stats()
		it.active, it.total, it.up, it.down = st.Active, st.Total, st.Up, st.Down
		it.history = make([]float64, len(st.UpHistory))
		for i := range it.history {
			it.history[i] = st.UpHistory[i] + st.DownHistory[i]
		}
	case run.err != nil:
		it.state, it.err, it.badPort = tunnelViewError, describeTunnelError(run.err), tunnelBadPort(run.err)
	}
	if run.last != nil {
		it.conns = run.last.Conns
	}
	return it
}

func (a *App) tunnelRowItem(row tunnelManagerRow) tunnelItem {
	it := tunnelItem{key: row.key.host + "/" + row.key.id, host: a.hosts.Host(row.key.host), spec: row.spec, state: row.state, addr: row.address,
		err: row.errorText(), badPort: tunnelBadPort(row.err), active: row.stats.Active, total: row.stats.Total, up: row.stats.Up, down: row.stats.Down,
		history: row.traffic, row: &row, saved: true}
	if row.state == tunnelViewRetry {
		it.err = locales.TmgrRetryIn(int(max(0, row.retryAt.Sub(a.tmgr.time())).Seconds())) + " · " + it.err
	}
	if run := a.tmgr.runs[row.key]; run != nil && run.handle != nil {
		it.conns = run.handle.Conns
	} else if len(row.sessions) > 0 && row.sessions[0].run.last != nil {
		it.conns = row.sessions[0].run.last.Conns
	}
	return it
}

// tunnelItems are the tunnels to show: s's, with those of its host that
// are not the session's, as the background ones, or every host's.
func (a *App) tunnelItems(s *Session) []tunnelItem {
	page := &a.tunnelPage
	var items []tunnelItem
	if page.all {
		a.ensureTunnelManagerIDs()
		query := strings.ToLower(strings.TrimSpace(page.query))
		for _, row := range a.tunnelManagerRows() {
			it := a.tunnelRowItem(row)
			if strings.Contains(strings.ToLower(strings.Join([]string{it.name(), it.note(), row.host, row.hostAddr, it.listen(), tunnelTarget(&it.spec)}, " ")), query) {
				items = append(items, it)
			}
		}
		return items
	}
	for i, run := range s.tunnels.runs {
		items = append(items, tunnelRunItem(s, run, i))
	}
	if s.Host == nil {
		return items
	}
	if h := a.hosts.Host(s.Host.ID); tunnelManagerHost(h) {
		h.EnsureTunnelIDs()
		for _, spec := range h.Tunnels {
			if !slices.ContainsFunc(s.tunnels.runs, func(run *tunnelRun) bool {
				return run.spec.ID == spec.ID || run.spec.ID == "" && sameTunnelDefinition(run.spec, spec)
			}) {
				items = append(items, a.tunnelRowItem(a.tunnelManagerRow(h, spec)))
			}
		}
	}
	return items
}

// setTunnel starts or stops it, where it runs: in its session, or in the
// background for a host without one.
func (a *App) setTunnel(it tunnelItem, on bool) {
	switch {
	case it.run != nil && on:
		if !it.offline() {
			a.startTunnel(it.session, it.run)
		}
	case it.run != nil:
		it.run.stop()
	case on:
		a.startManagerRow(*it.row, false)
	default:
		a.stopManagerRow(*it.row)
	}
	a.scheduleTunnelManagerTick()
	a.redraw()
}

// toggleTunnel is setTunnel, asking first when stopping cuts connections.
func (a *App) toggleTunnel(it tunnelItem, on bool) {
	if !on && it.active > 0 {
		a.tunnelPage.ask = &tunnelAsk{locales.TunStopQuestion(it.name(), it.listen()), locales.TunnelStop(), func() { a.setTunnel(it, false) }}
		return
	}
	a.setTunnel(it, on)
}

// openTunnelDraft opens the page's dialog on a tunnel of h, or on a new
// one for "".
func (a *App) openTunnelDraft(h *config.Host, id string) {
	if h != nil {
		h = a.hosts.Host(h.ID)
	}
	switch {
	case !tunnelManagerHost(h):
		a.notify(locales.ErrHostDeleted())
		return
	case a.tunnelEditorOpen(h.ID):
		a.notify(locales.TmgrEditorOpen())
		return
	}
	h.EnsureTunnelIDs()
	index := -1
	if id != "" {
		if index = slices.IndexFunc(h.Tunnels, func(spec config.Tunnel) bool { return spec.ID == id }); index < 0 {
			return
		}
	}
	draft := &tunnelDraft{hostID: h.ID, before: slices.Clone(h.Tunnels), te: newTunnelEditor(h)}
	draft.te.server = h.Title()
	draft.te.open(index)
	a.tunnelPage.draft = draft
	a.redraw()
}

// removeTunnel asks, then removes it from its host.
func (a *App) removeTunnel(it tunnelItem) {
	hostID, id := it.host.ID, it.spec.ID
	a.tunnelPage.ask = &tunnelAsk{locales.TunDeleteQuestion(it.name()), locales.TunnelRemove(), func() {
		if a.tunnelEditorOpen(hostID) {
			a.notify(locales.TmgrEditorOpen())
			return
		}
		if h := a.hosts.Host(hostID); h != nil {
			list := slices.DeleteFunc(slices.Clone(h.Tunnels), func(spec config.Tunnel) bool { return spec.ID == id })
			a.saveHostTunnels(hostID, h.Tunnels, list, nil)
		}
	}}
}

// saveHostTunnels makes list the tunnels of a host, which had before when
// they were read, saves them and applies them to what runs. It tells the
// user why when it does not.
func (a *App) saveHostTunnels(hostID string, before, list []config.Tunnel, secrets map[string]tunnelSecretEdit) {
	h := a.hosts.Host(hostID)
	if !tunnelManagerHost(h) {
		a.notify(locales.ErrHostDeleted())
		return
	}
	if !slices.EqualFunc(h.Tunnels, before, func(x, y config.Tunnel) bool { return reflect.DeepEqual(x, y) }) {
		a.notify(locales.BulkTargetChanged())
		return
	}
	previous := h.Tunnels
	h.Tunnels = nil
	if len(list) > 0 {
		h.Tunnels = slices.Clone(list)
	}
	h.EnsureTunnelIDs()
	if err := a.saveHosts(a.hosts); err != nil {
		h.Tunnels = previous
		a.notify(locales.ErrSaveFailed(err.Error()))
		return
	}
	a.saveTunnelSecrets(h, previous, secrets)
	a.applyTunnelEdits(h, previous, secrets)
	a.redraw()
}
