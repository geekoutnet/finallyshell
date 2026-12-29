package app

import (
	"errors"
	"net"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/sshx"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// tunnelLog shows a tunnel's connections that ended.
type tunnelLog struct {
	name  string
	conns func() []sshx.TunnelConn
	query string
	table ui.ListState
}

func (run *tunnelRun) address() string {
	if run.fwd != nil {
		return run.fwd.Addr().String()
	}
	return configuredTunnelAddr(&run.spec)
}

func tunnelProxyScheme(kind config.TunnelKind) string {
	switch kind {
	case config.TunnelDynamic, config.TunnelRemoteDynamic:
		return "socks5"
	case config.TunnelHTTP, config.TunnelRemoteHTTP:
		return "http"
	}
	return ""
}

// tunnelCopyAddress is the address to connect to a tunnel that listens on
// addr, "" while it does not.
func tunnelCopyAddress(spec *config.Tunnel, addr string) string {
	if addr == "" {
		return ""
	}
	if host, port, err := net.SplitHostPort(addr); err == nil {
		if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
			// Listening on 0.0.0.0 too, Go says [::].
			addr = net.JoinHostPort(config.LoopbackHost, port)
			if spec.ListenHost == "::" {
				addr = net.JoinHostPort("::1", port)
			}
		}
	}
	if scheme := tunnelProxyScheme(spec.Kind); scheme != "" {
		return scheme + "://" + addr
	}
	return addr
}

func tunnelCommand(spec *config.Tunnel, listens string) string {
	addr := tunnelCopyAddress(spec, listens)
	if addr == "" {
		return ""
	}
	switch tunnelProxyScheme(spec.Kind) {
	case "http":
		return "export http_proxy=" + tunnelShellArg(addr) + " https_proxy=" + tunnelShellArg(addr)
	case "socks5":
		return "export all_proxy=" + tunnelShellArg(strings.Replace(addr, "socks5://", "socks5h://", 1))
	}
	if strings.HasSuffix(spec.TargetSocket, "/docker.sock") {
		return "docker -H " + tunnelShellArg("tcp://"+addr) + " version"
	}
	return ""
}

func tunnelShellArg(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func tunnelLogResult(err error) string {
	switch {
	case err == nil:
		return locales.TunLogOK()
	case errors.Is(err, sshx.ErrTunnelPeerDenied):
		return locales.TunLogRejected()
	case errors.Is(err, sshx.ErrTunnelCapacity):
		return locales.TunLogAtCapacity()
	case errors.Is(err, sshx.ErrTunnelIdle):
		return locales.TunLogIdle()
	case errors.Is(err, sshx.ErrProxyAuth):
		return locales.TunLogAuth()
	case errors.Is(err, sshx.ErrConnectionClosed):
		return locales.ErrTunnelLost()
	case errors.Is(err, sshx.ErrTunnelDialDenied):
		return locales.TunTargetDenied()
	case errors.Is(err, sshx.ErrTunnelDialRefused):
		return locales.TunTargetRefused()
	case errors.Is(err, sshx.ErrTunnelDialNetwork):
		return locales.TunTargetNetwork()
	case errors.Is(err, sshx.ErrTunnelDialTimeout):
		return locales.TunTargetTimeout()
	default:
		return locales.TunLogFailed()
	}
}

func tunnelLogValues(entry sshx.TunnelConn) []string {
	return []string{entry.Started.Format("2006-01-02 15:04:05"), entry.Client, orDash(entry.Target),
		locales.TunnelTraffic(formatSize(entry.Up), formatSize(entry.Down)), entry.Duration.Round(time.Millisecond).String(), tunnelLogResult(entry.Err)}
}

func (log *tunnelLog) view(c *ui.Context, open *bool) {
	width, height := c.Size()
	cols := []ui.TableColumn{
		{ID: "time", Title: locales.TunLogTime(), Width: 146}, {ID: "client", Title: locales.TunLogClient(), MinWidth: 127},
		{ID: "target", Title: locales.ColTunnelTarget(), MinWidth: 120}, {ID: "bytes", Title: locales.ColTunnelTraffic(), Width: 138},
		{ID: "duration", Title: locales.TunLogDuration(), Width: 85}, {ID: "result", Title: locales.TunLogResult(), MinWidth: 120},
	}
	rows := make([][]string, 0)
	query := strings.ToLower(strings.TrimSpace(log.query))
	for _, entry := range log.conns() {
		row := tunnelLogValues(entry)
		if strings.Contains(strings.ToLower(strings.Join(row, " ")), query) {
			rows = append(rows, row)
		}
	}
	ui.Column(c).Width(min(850, width-48)).Height(min(490, height-95)).Gap(8).Children(func() {
		ui.Text(c, locales.TunConnectionLog()+" · "+log.name).Bold().SingleLine()
		ui.Row(c).Gap(8).Children(func() {
			ui.SearchField(c, &log.query).Grow(1).MinWidth(0).Placeholder(locales.TunLogFilter()).Label(locales.TunLogFilter())
			if ui.Button(c, locales.Copy()).Disabled(len(rows) == 0).Clicked() {
				var text strings.Builder
				for _, row := range rows {
					text.WriteString(strings.Join(row, "\t") + "\n")
				}
				c.WriteClipboard(text.String())
			}
		})
		ui.Table(c, &log.table, cols, len(rows), func(row, col int) {
			text := rows[row][col]
			ui.Text(c, text).SingleLine().Tooltip(text)
		}).Grow(1).MinHeight(0).Children(func() {
			if len(rows) == 0 {
				widgets.Muted(c, locales.TunNoLog()).Padding(10)
			}
		})
		ui.Row(c).Justify(ui.End).Children(func() {
			if ui.Button(c, locales.Close()).Clicked() {
				*open = false
			}
		})
	})
}
