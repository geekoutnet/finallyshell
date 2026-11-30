package app

// Testing the nodes of an import preview before importing them: they are
// not in the library yet, so a kernel of their own runs them, apart from
// the one hosts connect through, and stops when the preview closes. The
// user then picks the reachable ones with a click, or by hand.

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/internal/subscription"
	"finallyshell/locales"
)

// mihomoPreviewTests is a preview's delay tests, by entry.
type mihomoPreviewTests struct {
	runtime *mihomo.Runtime
	cancel  context.CancelFunc
	results []*mihomoDelayTest
}

// newMihomoPreviewRuntime makes the preview's kernel: replaced in tests.
var newMihomoPreviewRuntime = func(kernel *mihomo.Kernel, nodes []*config.MihomoNode, url string, timeout time.Duration) *mihomo.Runtime {
	return mihomo.New(mihomo.Options{
		Kernel:      kernel,
		WorkDir:     filepath.Join(config.MihomoDir(), "preview"),
		Nodes:       nodes,
		TestURL:     url,
		TestTimeout: timeout,
	})
}

// mihomoPreviewNodeID is the ID of the preview's entry i in its kernel.
func mihomoPreviewNodeID(i int) string { return fmt.Sprintf("preview-%d", i) }

// testMihomoPreview tests every importable entry of the preview, at most
// mihomoDelayWorkers at a time.
func (a *App) testMihomoPreview(e *mihomoImport) {
	m := &a.mihomo.mgr
	if !a.mihomoKernelAvailable() {
		e.problem = locales.MihomoKernelNeeded()
		m.kernelNotice = true
		return
	}
	a.stopMihomoPreviewTests(e)
	var nodes []*config.MihomoNode
	var rows []int
	for i, entry := range e.result.Entries {
		if e.statuses[i] == subscription.StatusInvalid || entry.Proxy == nil {
			continue
		}
		nodes = append(nodes, &config.MihomoNode{ID: mihomoPreviewNodeID(i), Name: entry.Name, Type: entry.Type, Proxy: entry.Proxy})
		rows = append(rows, i)
	}
	if len(rows) == 0 {
		return
	}
	s := a.mihomo.store.Settings
	url, timeout := s.TestURLOrDefault(), s.TestTimeoutOrDefault()
	ctx, cancel := context.WithCancel(m.life)
	t := &mihomoPreviewTests{
		runtime: newMihomoPreviewRuntime(a.mihomo.kernel, nodes, url, timeout),
		cancel:  cancel,
		results: make([]*mihomoDelayTest, len(e.result.Entries)),
	}
	e.tests, e.problem = t, ""
	for _, i := range rows {
		t.results[i] = &mihomoDelayTest{running: true}
	}
	runtime := t.runtime
	work := make(chan int)
	for range min(mihomoDelayWorkers, len(rows)) {
		go func() {
			for i := range work {
				test, tctx := t.results[i], ctx
				var stop context.CancelFunc
				tctx, stop = context.WithTimeout(tctx, timeout+5*time.Second)
				value, err := mihomoRuntimeDelay(runtime, tctx, mihomoPreviewNodeID(i))
				stop()
				a.post(func() {
					if e.tests == t {
						test.running, test.delay, test.err, test.at = false, value, err, m.time()
					}
				})
			}
		}()
	}
	go func() {
		defer close(work)
		for _, i := range rows {
			select {
			case work <- i:
			case <-ctx.Done():
				return
			}
		}
	}()
}

// stopMihomoPreviewTests ends the preview's tests and its kernel.
func (a *App) stopMihomoPreviewTests(e *mihomoImport) {
	t := e.tests
	if t == nil {
		return
	}
	e.tests = nil
	t.cancel()
	go mihomoRuntimeClose(t.runtime)
}

// mihomoPreviewTesting reports whether the preview's tests run.
func (e *mihomoImport) mihomoPreviewTesting() bool {
	if e.tests == nil {
		return false
	}
	for _, test := range e.tests.results {
		if test != nil && test.running {
			return true
		}
	}
	return false
}

// mihomoPreviewReachable reports whether entry i's test went through.
func (e *mihomoImport) mihomoPreviewReachable(i int) bool {
	if e.tests == nil || i >= len(e.tests.results) {
		return false
	}
	test := e.tests.results[i]
	return test != nil && !test.running && test.err == nil
}

// mihomoPreviewTested reports whether any entry has a result.
func (e *mihomoImport) mihomoPreviewTested() bool {
	if e.tests == nil {
		return false
	}
	for _, test := range e.tests.results {
		if test != nil && !test.running {
			return true
		}
	}
	return false
}

// pickReachable checks the entries whose test went through and unchecks
// the others: a start the user then changes by hand.
func (e *mihomoImport) pickReachable() {
	for i, status := range e.statuses {
		e.checked[i] = status != subscription.StatusInvalid && e.mihomoPreviewReachable(i)
	}
}
