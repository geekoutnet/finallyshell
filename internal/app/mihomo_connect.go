package app

import (
	"bufio"
	"context"
	"errors"
	"net"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/internal/sshx"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func mihomoNodeStatus(store *config.MihomoStore, id string) (*config.MihomoNode, error) {
	if store != nil {
		if node := store.Node(id); node != nil {
			if node.Gone {
				return node, mihomo.ErrNodeGone
			}
			return node, nil
		}
	}
	return nil, mihomo.ErrNodeMissing
}

func usesMihomoProxy(h *config.Host) bool {
	return h != nil && h.Proxy != nil && h.Proxy.Kind == config.ProxyMihomo
}

// A jump chain can use a node proxy only on its outermost host.
func mihomoRouteHost(h *config.Host, jumps []*config.Host) *config.Host {
	if len(jumps) != 0 {
		h = jumps[len(jumps)-1]
	}
	if usesMihomoProxy(h) {
		return h
	}
	return nil
}

func (a *App) mihomoProxyOnRoute(h *config.Host) *config.Host {
	var jumps []*config.Host
	if p := config.ProxyOf(h); p != nil && p.Kind == config.ProxyJump {
		jumps, _ = a.hosts.JumpHosts(h)
	}
	return mihomoRouteHost(h, jumps)
}

func (a *App) mihomoRouteError(h *config.Host) error {
	return a.mihomoHostError(a.mihomoProxyOnRoute(h))
}

func (a *App) mihomoRouteNodeID(h *config.Host) string {
	if host := a.mihomoProxyOnRoute(h); host != nil {
		return host.Proxy.NodeID
	}
	return ""
}

func (a *App) mihomoHostError(h *config.Host) error {
	if h == nil {
		return nil
	}
	node, err := mihomoNodeStatus(a.mihomo.store, h.Proxy.NodeID)
	if err == nil {
		return nil
	}
	label := ""
	if node != nil {
		label = a.mihomoNodeLabel(node)
	}
	return newNodeProxyHop(h.ID, label, "", err)
}

func (a *App) mihomoProxyLabel(id string) string {
	if node, err := mihomoNodeStatus(a.mihomo.store, id); err == nil {
		return "Mihomo · " + a.mihomoNodeLabel(node)
	}
	return "Mihomo · " + locales.NodeProxyUnavailable()
}

// nodeProxyDialError keeps the display label of the node actually dialed,
// even if the host is edited while the connection is in progress.
type nodeProxyDialError struct {
	label, addr string
	stage       nodeProxyStage
	err         error
}

// The transport reaches a loopback proxy. SSH uses the actual destination
// for its host key and connection information.
type nodeProxyConn struct {
	net.Conn
	destination net.Addr
}

func (c nodeProxyConn) RemoteAddr() net.Addr { return c.destination }

type nodeProxyAddr string

func (a nodeProxyAddr) Network() string { return "tcp" }
func (a nodeProxyAddr) String() string  { return string(a) }

func nodeProxyDestination(addr string) net.Addr {
	if host, port, err := net.SplitHostPort(addr); err == nil {
		if ip := net.ParseIP(host); ip != nil {
			n, _ := strconv.Atoi(port)
			return &net.TCPAddr{IP: ip, Port: n}
		}
	}
	return nodeProxyAddr(addr)
}

func (e *nodeProxyDialError) Error() string { return "Mihomo node proxy failed" }
func (e *nodeProxyDialError) Unwrap() error { return e.err }

func newNodeProxyHop(hostID, label, addr string, err error) *sshx.HopError {
	failure := nodeProxyFailure(err, addr)
	failure.label = label
	return &sshx.HopError{HostID: hostID, Proxy: sshx.MihomoProxy, Err: failure}
}

// mihomoHop also recognizes failures under bulk SSH's jump-host errors.
func mihomoHop(err error) *sshx.HopError {
	var hop *sshx.HopError
	for errors.As(err, &hop) {
		if hop.Proxy == sshx.MihomoProxy {
			return hop
		}
		err = hop.Err
	}
	return nil
}

var (
	errNodeProxySSHOnly       = errors.New("Mihomo node proxies require SSH")
	errNodeProxyBanner        = errors.New("invalid SSH banner")
	errNodeProxyBannerTimeout = errors.New("timed out waiting for the SSH banner")
	errNodeProxyRefused       = errors.New("Mihomo local proxy refused the connection")
	errNodeProxyNoHost        = errors.New("Mihomo proxy could not resolve the host")
	errNodeProxyDial          = errors.New("Mihomo proxy dial failed")
)

type nodeProxySOCKSReply int

const (
	nodeProxyTargetRejected nodeProxySOCKSReply = iota
	nodeProxyTargetRefused
	nodeProxyTargetUnreachable
	nodeProxyTargetTimeout
)

func (nodeProxySOCKSReply) Error() string { return "Mihomo proxy could not reach the target" }

type nodeProxyStage int

const (
	nodeProxyDialStage nodeProxyStage = iota
	nodeProxyKernelStage
	nodeProxyTargetStage
)

func describeMihomoHop(hop *sshx.HopError) string {
	var failure *nodeProxyDialError
	if !errors.As(hop.Err, &failure) {
		failure = nodeProxyFailure(hop.Err, "")
	}
	text := failure.reason()
	if failure.label != "" {
		return locales.NodeProxyVia(failure.label, text)
	}
	return text
}

func nodeProxyFailure(err error, addr string) *nodeProxyDialError {
	stage, reason := classifyMihomoFailure(err)
	return &nodeProxyDialError{addr: addr, stage: stage, err: reason}
}

// Keep only known errors and SOCKS replies when bringing a failure into
// the app. Runtime errors can contain kernel logs or listener details.
func classifyMihomoFailure(err error) (nodeProxyStage, error) {
	for _, cause := range []error{mihomo.ErrNotInstalled, mihomo.ErrWrongVersion, mihomo.ErrStartTimeout, mihomo.ErrExited, mihomo.ErrClosed, mihomo.ErrUnsupported} {
		if errors.Is(err, cause) {
			return nodeProxyKernelStage, cause
		}
	}
	for _, cause := range []error{mihomo.ErrNodeMissing, mihomo.ErrNodeGone, mihomo.ErrNoPort, sshx.ErrProxyAuth} {
		if errors.Is(err, cause) {
			return nodeProxyDialStage, cause
		}
	}
	var target *sshx.ProxyTargetError
	var socks *net.OpError
	switch {
	case errors.As(err, &target):
		return nodeProxyTargetStage, parseNodeProxyReply(target.Reason)
	case errors.As(err, &socks) && socks.Op == "socks connect" && socks.Err != nil:
		reply := socks.Err.Error()
		if code, ok := strings.CutPrefix(reply, "unknown error "); ok {
			return nodeProxyTargetStage, parseNodeProxyReply(code)
		}
		switch reply {
		case "username/password authentication failed", "no acceptable authentication methods":
			return nodeProxyDialStage, sshx.ErrProxyAuth
		}
	}
	var timeout net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return nodeProxyDialStage, context.Canceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return nodeProxyDialStage, context.DeadlineExceeded
	}
	switch sshx.Classify(err) {
	case "timeout":
		return nodeProxyDialStage, context.DeadlineExceeded
	case "refused":
		return nodeProxyDialStage, errNodeProxyRefused
	case "nohost":
		return nodeProxyDialStage, errNodeProxyNoHost
	default:
		return nodeProxyDialStage, errNodeProxyDial
	}
}

func (failure *nodeProxyDialError) reason() string {
	if reply, ok := failure.err.(nodeProxySOCKSReply); ok {
		return reply.reason(failure.addr)
	}
	switch failure.err {
	case mihomo.ErrNotInstalled:
		return locales.NodeProxyNotInstalled()
	case mihomo.ErrWrongVersion:
		return locales.NodeProxyWrongVersion(mihomo.Version)
	case mihomo.ErrStartTimeout:
		return locales.NodeProxyStartTimeout()
	case mihomo.ErrExited, mihomo.ErrClosed:
		return locales.NodeProxyKernelExited()
	case mihomo.ErrUnsupported:
		return locales.NodeProxyKernelUnsupported()
	case mihomo.ErrNodeMissing:
		return locales.NodeProxyMissing()
	case mihomo.ErrNodeGone:
		return locales.NodeProxyGone()
	case mihomo.ErrNoPort:
		return locales.NodeProxyNoPort()
	case errNodeProxyBanner:
		return locales.NodeProxyInvalidBanner()
	case errNodeProxyBannerTimeout:
		return locales.NodeProxyBannerTimeout()
	case context.DeadlineExceeded:
		return locales.ErrTimeout()
	case sshx.ErrProxyAuth:
		return locales.NodeProxyAuthFailed()
	case errNodeProxyRefused:
		return locales.ErrProxyRefused()
	case errNodeProxyNoHost:
		return locales.ErrNoSuchHost()
	default:
		return locales.NodeProxyDialFailed()
	}
}

func parseNodeProxyReply(reply string) nodeProxySOCKSReply {
	switch strings.ToLower(reply) {
	case "connection refused":
		return nodeProxyTargetRefused
	case "network unreachable", "host unreachable":
		return nodeProxyTargetUnreachable
	case "ttl expired":
		return nodeProxyTargetTimeout
	default:
		return nodeProxyTargetRejected
	}
}

func (reply nodeProxySOCKSReply) reason(addr string) string {
	var reason string
	switch reply {
	case nodeProxyTargetRefused:
		reason = locales.NodeProxyTargetRefused()
	case nodeProxyTargetUnreachable:
		reason = locales.NodeProxyTargetUnreachable()
	case nodeProxyTargetTimeout:
		reason = locales.ErrTimeout()
	default:
		reason = locales.NodeProxyTargetRejected()
	}
	if host, _, err := net.SplitHostPort(addr); err == nil && validTelnetHost(host) {
		return locales.ErrCannotReach(addr, reason)
	}
	return reason
}

func (a *App) nodeProxyDownloadButton(c *ui.Context, err error) {
	if errors.Is(err, mihomo.ErrNotInstalled) && ui.Button(c, locales.NodeProxyOpenManager()).Clicked() {
		a.openMihomoManager()
	}
}

func nodeProxyChoiceLabel(label string, used map[string]string) string {
	choice := label
	for i := 2; ; i++ {
		if _, exists := used[choice]; !exists {
			return choice
		}
		choice = label + " #" + strconv.Itoa(i)
	}
}

func (a *App) mihomoSourceSelect(c *ui.Context, pf *proxyFields) {
	all := locales.NodeProxyAllSources()
	chosen := all
	labels, ids := []string{all}, map[string]string{all: ""}
	for _, source := range a.mihomo.store.Sources {
		label := nodeProxyChoiceLabel(source.Name, ids)
		labels, ids[label] = append(labels, label), source.ID
		if source.ID == pf.nodeSource {
			chosen = label
		}
	}
	if chosen == all {
		pf.nodeSource = ""
	}
	ui.Field(c.Key("mihomo-source"), locales.NodeProxySource(), func() {
		if ui.Select(c, &chosen, labels).Width(220).MinWidth(0).Label(locales.NodeProxySource()).Changed() {
			pf.nodeSource = ids[chosen]
		}
	})
}

func (a *App) mihomoProxyFields(c *ui.Context, ed *connEditor, problem string) {
	pf := &ed.proxy
	a.mihomoSourceSelect(c, pf)
	var labels []string
	var listed []*config.MihomoNode
	ids := map[string]string{}
	chosen := ""
	for _, node := range a.mihomo.store.Nodes {
		if node.Gone {
			continue
		}
		// Each choice says how its last delay test went, so a node that
		// timed out is not picked by mistake.
		label := nodeProxyChoiceLabel(a.mihomoNodeLabel(node)+" · "+a.mihomoDelaySummary(node.ID), ids)
		ids[label] = node.ID
		if node.ID == pf.nodeID {
			chosen = label
		}
		if pf.nodeSource == "" || node.Source == pf.nodeSource {
			labels = append(labels, label)
			listed = append(listed, node)
		}
	}
	if chosen == "" && pf.nodeProblem(a.mihomo.store) == locales.NodeProxyUnavailable() {
		problem = locales.NodeProxyUnavailable()
		pf.clearNodeProbe()
	}
	ui.Field(c.Key("mihomo-node"), locales.NodeProxyNode(), func() {
		if len(ids) == 0 {
			widgets.Muted(c, locales.NodeProxyEmpty()).Wrap()
			return
		}
		if len(labels) == 0 {
			widgets.Muted(c, locales.NodeProxySourceEmpty()).Wrap()
			if chosen == "" {
				return
			}
		}
		label := locales.NodeProxyNode()
		if ui.Combobox(c, &chosen, labels).FillWidth().MinWidth(0).Label(label).Placeholder(locales.NodeProxySearch()).Tooltip(chosen).Changed() {
			if id := ids[chosen]; id != "" && id != pf.nodeID {
				pf.nodeID = id
				pf.clearNodeProbe()
			}
		}
		if pf.nodeID != "" && chosen != "" {
			mihomoDelayCell(c, a.mihomo.mgr.delays[pf.nodeID])
		}
	}).Error(problem)
	ui.Field(c.Key("mihomo-actions"), "", func() {
		ui.Row(c).Gap(6).Wrap().Children(func() {
			if ui.Button(c, locales.NodeProxyManage()).Clicked() {
				a.openMihomoManager()
			}
			// Tests the nodes the list shows; without the kernel, the Mihomo
			// window offers its download.
			if ui.Button(c, locales.MihomoTestDelay()).Disabled(len(listed) == 0 || a.mihomo.mgr.kernelJob != nil).Clicked() {
				if a.mihomoKernelAvailable() {
					a.startMihomoDelayTests(listed)
				} else {
					a.openMihomoManager()
				}
			}
			if pf.nodeID != "" && chosen != "" {
				a.mihomoProbeButton(c, ed)
			}
		})
		if probe := pf.nodeProbe; probe != nil {
			text, tint := probe.summary()
			ui.Text(c, text).TextColor(tint).Wrap().MinWidth(0)
		}
	})
}

const nodeProxyProbeTimeout = 15 * time.Second

type nodeProxyProbe struct {
	cancel   context.CancelFunc
	software string
	elapsed  time.Duration
	failure  *nodeProxyDialError
}

func (pf *proxyFields) clearNodeProbe() {
	if probe := pf.nodeProbe; probe != nil && probe.cancel != nil {
		probe.cancel()
	}
	pf.nodeProbe = nil
}

func (a *App) mihomoProbeButton(c *ui.Context, ed *connEditor) {
	pf := &ed.proxy
	host := strings.TrimSpace(ed.addr)
	port, err := strconv.Atoi(strings.TrimSpace(ed.port))
	if err != nil || port < 1 || port > 65535 || !validTelnetHost(host) {
		ui.Button(c, locales.NodeProxyTest()).Disabled(true).Tooltip(locales.NodeProxyTestAddress())
		return
	}
	busy := pf.nodeProbe != nil && pf.nodeProbe.cancel != nil
	if !ui.Button(c, locales.NodeProxyTest()).Disabled(busy).Clicked() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), nodeProxyProbeTimeout)
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	probe := &nodeProxyProbe{cancel: cancel}
	pf.nodeProbe = probe
	nodeID, dial := pf.nodeID, a.mihomoDialer()
	go func() {
		defer cancel()
		start := time.Now()
		conn, err := dial(ctx, nodeID, addr, nodeProxyProbeTimeout)
		software := ""
		var failure *nodeProxyDialError
		if err == nil {
			software, err = readNodeProxyBanner(ctx, conn)
			conn.Close()
			if err != nil {
				failure = &nodeProxyDialError{stage: nodeProxyTargetStage, err: err}
			}
		} else {
			if conn != nil {
				conn.Close()
			}
			failure = nodeProxyFailure(err, addr)
		}
		elapsed := time.Since(start)
		a.post(func() {
			if pf.nodeProbe == probe {
				probe.cancel, probe.software, probe.elapsed, probe.failure = nil, software, elapsed, failure
			}
		})
	}()
}

func readNodeProxyBanner(ctx context.Context, conn net.Conn) (string, error) {
	deadline, _ := ctx.Deadline()
	if err := conn.SetReadDeadline(deadline); err != nil {
		return "", errNodeProxyBanner
	}
	stop := context.AfterFunc(ctx, func() { conn.SetReadDeadline(time.Now()) })
	defer stop()
	// RFC 4253 limits the identification line to 255 bytes including CRLF.
	line, err := bufio.NewReaderSize(conn, 255).ReadSlice('\n')
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return "", errNodeProxyBannerTimeout
	}
	lineText := strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
	version, ok := strings.CutPrefix(lineText, "SSH-2.0-")
	software, _, _ := strings.Cut(version, " ")
	if err != nil || !ok || software == "" || strings.ContainsFunc(software, func(r rune) bool { return r < '!' || r > '~' }) {
		return "", errNodeProxyBanner
	}
	return software, nil
}

func (probe *nodeProxyProbe) summary() (string, ui.Color) {
	switch {
	case probe.cancel != nil:
		return locales.NodeProxyTesting(), theme.TextMuted
	case probe.failure == nil:
		return locales.NodeProxyTestOK(int(probe.elapsed.Milliseconds()), probe.software), theme.Success
	}
	reason := probe.failure.reason()
	switch probe.failure.stage {
	case nodeProxyKernelStage:
		return locales.NodeProxyTestKernel(reason), theme.Danger
	case nodeProxyTargetStage:
		return locales.NodeProxyTestTarget(reason), theme.Danger
	default:
		return locales.NodeProxyTestDial(reason), theme.Danger
	}
}
