package app

import (
	"context"
	"errors"
	"net"
	"slices"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

const mihomoDelayWorkers = 8

var mihomoRuntimeDelay = (*mihomo.Runtime).Delay

type mihomoDelayTest struct {
	running bool
	cancel  context.CancelFunc
	delay   time.Duration
	err     error
	at      time.Time
}

func (a *App) mihomoDelayRunner() func(context.Context, string) (time.Duration, error) {
	runtime := a.mihomoRuntime()
	return func(ctx context.Context, id string) (time.Duration, error) {
		return mihomoRuntimeDelay(runtime, ctx, id)
	}
}

func (a *App) startMihomoDelayTests(nodes []*config.MihomoNode) {
	m := &a.mihomo.mgr
	if m.kernelJob != nil || m.life.Err() != nil {
		return
	}
	if !a.mihomoKernelAvailable() {
		m.kernelNotice = true
		return
	}
	if m.delays == nil {
		m.delays = make(map[string]*mihomoDelayTest)
	}
	for _, node := range nodes {
		if test := m.delays[node.ID]; node.Gone || test != nil && test.running {
			continue
		}
		m.delays[node.ID] = &mihomoDelayTest{running: true}
		m.delayQueue = append(m.delayQueue, node.ID)
	}
	a.runMihomoDelayQueue()
}

func (a *App) runMihomoDelayQueue() {
	m := &a.mihomo.mgr
	for m.life.Err() == nil && m.kernelJob == nil && m.delayActive < mihomoDelayWorkers && len(m.delayQueue) > 0 {
		id := m.delayQueue[0]
		m.delayQueue = m.delayQueue[1:]
		test := m.delays[id]
		if test == nil {
			continue
		}
		m.delayActive++
		ctx, cancel := context.WithCancel(m.life)
		test.cancel = cancel
		delay := a.mihomoDelayRunner()
		checkLocal := a.mihomo.checkLocal
		go func() {
			defer cancel()
			var value time.Duration
			err := mihomoCheckSelectedKernel(checkLocal)
			if err == nil {
				value, err = delay(ctx, id)
			}
			a.post(func() {
				m.delayActive--
				if m.life.Err() != nil {
					return
				}
				if m.delays[id] == test {
					test.running, test.cancel, test.delay, test.err, test.at = false, nil, value, err, m.time()
					if errors.Is(err, mihomo.ErrNotInstalled) || errors.Is(err, mihomo.ErrWrongVersion) {
						m.kernelNotice = true
					}
				}
				a.runMihomoDelayQueue()
			})
		}()
	}
}

func (a *App) forgetMihomoDelay(id string) {
	m := &a.mihomo.mgr
	test := m.delays[id]
	if test != nil && test.cancel != nil {
		test.cancel()
	}
	delete(m.delays, id)
	m.delayQueue = slices.DeleteFunc(m.delayQueue, func(queued string) bool { return queued == id })
}

func mihomoDelayCell(c *ui.Context, test *mihomoDelayTest) {
	if test == nil {
		widgets.Muted(c, locales.MihomoNotTested()).FontSize(12).SingleLine()
		return
	}
	ui.Row(c).Gap(5).AlignItems(ui.Center).MinWidth(0).Children(func() {
		if test.running {
			ui.Spinner(c).Size(12, 12).Shrink(0)
			widgets.Muted(c, locales.MihomoTesting()).FontSize(12).SingleLine().MinWidth(0)
			return
		}
		text, color := proxyLatencyText(test.delay), proxyLatencyColor(test.delay)
		if test.err != nil {
			text, color = mihomoDelayErrorText(test.err), theme.Danger
		}
		widgets.StatusDot(c, color)
		ui.Text(c, text).FontSize(12).SingleLine().MinWidth(0).Tooltip(text + " · " + mihomoDateTime(test.at))
	})
}

// mihomoDelaySummary is the node's last delay test in words, for lists
// that show no colors: "62 ms", "Timed out", "Testing…", "Not tested".
func (a *App) mihomoDelaySummary(id string) string {
	test := a.mihomo.mgr.delays[id]
	switch {
	case test == nil:
		return locales.MihomoNotTested()
	case test.running:
		return locales.MihomoTesting()
	case test.err != nil:
		return mihomoDelayErrorText(test.err)
	}
	return proxyLatencyText(test.delay)
}

func mihomoDelayErrorText(err error) string {
	var timeout net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return locales.MihomoDelayTimeout()
	case errors.Is(err, mihomo.ErrNotInstalled), errors.Is(err, mihomo.ErrNodeGone), errors.Is(err, mihomo.ErrNodeMissing):
		return locales.MihomoUnavailable()
	default:
		return locales.MihomoDelayFailed()
	}
}
