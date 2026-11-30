package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/subscription"
	"finallyshell/locales"
)

func TestMihomoRefreshFailureKeepsNodes(t *testing.T) {
	const address = "https://subscriptions.example.org/list?key=fixture-only"
	replaceMihomoTestFunc(t, &subscriptionFetch, func(context.Context, *http.Client, string) (*subscription.Result, error) {
		return nil, errors.New(address)
	})
	replaceMihomoTestFunc(t, &refreshNodes, func(*config.MihomoStore, *config.MihomoSource, *subscription.Result, time.Time) subscription.Merge {
		t.Error("refresh attempted to merge failed input")
		return subscription.Merge{}
	})
	a, p, tt := openMihomoTestWindow(t)
	a.mihomo.store = mihomoTestStore()
	src := a.mihomo.store.Sources[0]
	updated := src.UpdatedAt
	now := updated.Add(48 * time.Hour)
	a.mihomo.mgr.now = func() time.Time { return now }
	if p.SecretSet(mihomoSourceSecret(src.ID), address) != nil {
		t.Fatal("could not prepare the credential fixture")
	}
	mihomoClick(t, tt, src.Name)
	if a.mihomo.mgr.source != src.ID {
		t.Fatal("selecting a source did not select its nodes")
	}
	mihomoClick(t, tt, locales.MihomoRefresh())
	p.until(t, "refresh error", func() bool { return src.Error != "" })
	tt.Frame()
	saved, err := config.LoadMihomo()
	if err != nil || len(saved.Nodes) != 5 || len(a.mihomo.store.Nodes) != 5 || src.UpdatedAt != updated || src.TriedAt != now {
		t.Fatal("refresh failure did not retain and save the last usable nodes")
	}
	if src.Error != mihomoRefreshDownload || !tt.HasText(locales.MihomoDownloadFailed()) || tt.HasText(address) {
		t.Fatal("the download failure was not shown safely")
	}
}

func TestMihomoAutoRefreshDueOnce(t *testing.T) {
	const address = "https://subscriptions.example.org/list?key=fixture-only"
	called := make(chan struct{}, 4)
	allow := make(chan struct{})
	replaceMihomoTestFunc(t, &subscriptionFetch, func(ctx context.Context, _ *http.Client, _ string) (*subscription.Result, error) {
		called <- struct{}{}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-allow:
			return &subscription.Result{Entries: []*subscription.Entry{mihomoTestEntry("Node", "node.example.org")}}, nil
		}
	})
	replaceMihomoTestFunc(t, &refreshNodes, func(_ *config.MihomoStore, src *config.MihomoSource, _ *subscription.Result, at time.Time) subscription.Merge {
		src.UpdatedAt, src.TriedAt, src.Error = at, at, ""
		return subscription.Merge{}
	})
	a, p, _ := openMihomoTestWindow(t)
	a.closeWindow(windowMihomo)
	a.mihomo.store = mihomoTestStore()
	src := a.mihomo.store.Sources[0]
	src.AutoRefresh, src.Interval = true, 60
	a.mihomo.mgr.jitter = func() time.Duration { return 2 * time.Minute }
	now := src.UpdatedAt.Add(time.Hour)
	a.mihomo.mgr.now = func() time.Time { return now }
	if p.SecretSet(mihomoSourceSecret(src.ID), address) != nil {
		t.Fatal("could not prepare the credential fixture")
	}
	a.scheduleMihomoRefresh()
	a.tickMihomoRefresh()
	if a.mihomoRefreshState(src.ID).job != nil || !a.mihomoNextRefresh(src).Equal(now.Add(2*time.Minute)) {
		t.Fatal("auto-refresh did not honor jitter")
	}
	now = now.Add(2 * time.Minute)
	a.tickMihomoRefresh()
	a.tickMihomoRefresh()
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("scheduled refresh did not run")
	}
	close(allow)
	p.until(t, "finished auto-refresh", func() bool { return a.mihomo.store.Source(src.ID).UpdatedAt == now })
	a.tickMihomoRefresh()
	if a.mihomoRefreshState(src.ID).job != nil || len(called) != 0 {
		t.Fatal("the same refresh was started more than once")
	}
	a.closeMihomo()
	if a.mihomo.mgr.refreshTicker != nil {
		t.Fatal("refresh timer remained scheduled after shutdown")
	}
}

func TestMihomoRefreshRetryIsCapped(t *testing.T) {
	for i, want := range []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
		if got := mihomoRefreshRetry(i+1, 30*time.Minute); got != want {
			t.Fatalf("retry %d: got %s, want %s", i+1, got, want)
		}
	}
}

func TestMihomoRefreshEmptySubscriptionCanMarkNodesGone(t *testing.T) {
	replaceMihomoTestFunc(t, &subscriptionFetch, func(context.Context, *http.Client, string) (*subscription.Result, error) {
		return &subscription.Result{Format: subscription.FormatClash}, nil
	})
	replaceMihomoTestFunc(t, &refreshNodes, func(store *config.MihomoStore, src *config.MihomoSource, _ *subscription.Result, at time.Time) subscription.Merge {
		src.UpdatedAt, src.TriedAt = at, at
		store.Node("n-tokyo").Gone = true
		return subscription.Merge{Gone: []*config.MihomoNode{store.Node("n-tokyo")}}
	})
	a, p, tt := openMihomoTestWindow(t)
	a.mihomo.store = mihomoTestStore()
	src := a.mihomo.store.Sources[0]
	if p.SecretSet(mihomoSourceSecret(src.ID), "https://fixture.invalid/") != nil {
		t.Fatal("could not prepare the credential fixture")
	}
	s := demoSession(a, "Online host", "203.0.113.7")
	s.Host.Proxy = &config.ProxyConfig{Kind: config.ProxyMihomo, NodeID: "n-tokyo"}
	mihomoClick(t, tt, src.Name)
	mihomoClick(t, tt, locales.MihomoRefresh())
	p.until(t, "node marked gone", func() bool { return a.mihomo.store.Node("n-tokyo").Gone })
	if s.status != statusConnected || s.Host.Proxy == nil || !tt.HasText(locales.MihomoGone()) {
		t.Fatal("remote removal disconnected an existing session or was not shown")
	}
}

func TestMihomoDownloadViaNodeFailsClosed(t *testing.T) {
	a, _, _ := openMihomoTestWindow(t)
	a.mihomo.store = mihomoTestStore()
	var node, target string
	refused := errors.New("fixture route failure")
	a.mihomo.dial = func(_ context.Context, id, addr string, _ time.Duration) (net.Conn, error) {
		node, target = id, addr
		return nil, refused
	}
	client, err := a.mihomoHTTPClient(config.MihomoViaNode, "n-tokyo")
	if err != nil {
		t.Fatal("could not prepare a node-routed client")
	}
	defer client.CloseIdleConnections()
	response, err := client.Get("https://fixture.invalid/")
	if response != nil {
		response.Body.Close()
	}
	if !errors.Is(err, refused) || node != "n-tokyo" || target != "fixture.invalid:443" {
		t.Fatal("download did not exclusively use the selected node")
	}
}

func TestMihomoReadsManualSystemProxy(t *testing.T) {
	proxy, err := readMihomoDesktopProxy("windows", []byte(`{"Enable":1,"Server":{"Value":"http=proxy.example.org:3128;https=proxy.example.org:3129"},"Override":{"Value":"<local>;*.example.net"}}`))
	if err != nil || !proxy.local || proxy.bypass != "*.example.net" || proxy.http != "http://proxy.example.org:3128" || proxy.https != "http://proxy.example.org:3129" {
		t.Fatal("Windows manual proxy settings were not read")
	}
	if _, err := readMihomoDesktopProxy("windows", []byte(`{"Enable":0,"URL":{"Value":"http://proxy.example.org/proxy.pac"}}`)); !errors.Is(err, errMihomoSystemProxy) {
		t.Fatal("unsupported automatic proxy configuration silently used a direct route")
	}
}
