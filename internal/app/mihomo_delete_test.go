package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/locales"
)

func TestMihomoDeleteDisconnectsOnlyAffectedRoutes(t *testing.T) {
	a, p, tt := openMihomoTestWindow(t)
	a.mihomo.store = mihomoTestStore()
	direct := demoSession(a, "Direct through node", "203.0.113.10")
	direct.Host.Proxy = &config.ProxyConfig{Kind: config.ProxyMihomo, NodeID: "n-tokyo"}
	client := demoSession(a, "Through jump", "203.0.113.11")
	client.Host.Proxy = &config.ProxyConfig{Kind: config.ProxyJump, JumpHost: direct.Host.ID}
	other := demoSession(a, "Other route", "203.0.113.12")
	other.Host.Proxy = &config.ProxyConfig{Kind: config.ProxyMihomo, NodeID: "n-lab"}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a.tmgr.hosts = map[string]*tunnelBackgroundHost{
		client.Host.ID: {route: a.tunnelRoute(client.Host), life: ctx, cancel: cancel, retryAt: time.Now()},
		other.Host.ID:  {route: a.tunnelRoute(other.Host)},
	}
	a.tmgr.runs = map[tunnelKey]*tunnelBackground{{host: client.Host.ID, id: "t1"}: {retryAt: time.Now()}}
	forgot := make(chan []string, 1)
	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	replaceMihomoTestFunc(t, &mihomoRuntimeForget, func(_ *mihomo.Runtime, ids ...string) {
		forgot <- ids
		<-release
	})
	dial := a.mihomoDialer()
	a.saveHosts = config.SaveHosts
	tt.Frame()
	mihomoClick(t, tt, "Tokyo 01")
	mihomoClick(t, tt, locales.MihomoDeleteAction())
	if !tt.HasText(locales.MihomoDeleteImpact(2, 1)) || !tt.HasText(locales.MihomoDeleteTunnels()) {
		t.Fatal("deletion question did not show both active routes, the saved binding and the background tunnel")
	}
	mihomoClick(t, tt, locales.MihomoConfirmDelete())
	select {
	case ids := <-forgot:
		if !slices.Equal(ids, []string{"n-tokyo"}) {
			t.Fatal("runtime was asked to forget the wrong node")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runtime did not receive deletion")
	}
	if direct.status != statusConnected || direct.Host.Proxy == nil || a.mihomo.store.Node("n-tokyo") == nil {
		t.Fatal("app state changed before the runtime forgot the node")
	}
	if conn, err := dial(context.Background(), "n-tokyo", "fixture.invalid:22", time.Second); conn != nil || !errors.Is(err, mihomo.ErrNodeMissing) {
		t.Fatal("new dials through the deleting node were not blocked")
	}
	close(release)
	p.until(t, "node deletion", func() bool { return a.mihomo.store.Node("n-tokyo") == nil })
	if len(a.sessions) != 3 || direct.statusText() != locales.StatusDisconnected() || client.statusText() != locales.StatusDisconnected() ||
		other.status != statusConnected || other.Host.Proxy.NodeID != "n-lab" || a.mihomo.store.Node("n-lab") == nil {
		t.Fatal("affected tabs were not disconnected in place or an unrelated tab changed")
	}
	if ctx.Err() == nil || a.tmgr.hosts[client.Host.ID] != nil || len(a.tmgr.runs) != 0 || a.tmgr.hosts[other.Host.ID] == nil {
		t.Fatal("affected background retries remained or an unrelated background route was stopped")
	}
	if direct.Host.Proxy != nil || client.Host.Proxy == nil || !slices.Contains(a.mihomo.store.Source("s-east").Excluded, "tokyo.example.org") {
		t.Fatal("saved binding or node exclusion is wrong")
	}
	hosts, err := config.LoadHosts()
	if err != nil || hosts.Host(direct.Host.ID) == nil || hosts.Host(direct.Host.ID).Proxy != nil {
		t.Fatal("the host proxy reset was not persisted")
	}
}

func TestMihomoDeleteSourceRemovesCredentials(t *testing.T) {
	a, p, tt := openMihomoTestWindow(t)
	a.mihomo.store = mihomoTestStore()
	a.mihomo.mgr.source = "s-east"
	if p.SecretSet(mihomoSourceSecret("s-east"), "https://fixture.invalid/") != nil ||
		p.SecretSet(mihomoProvidersSecret("s-east"), `["provider.example.org"]`) != nil {
		t.Fatal("could not prepare the credential fixture")
	}
	mihomoClick(t, tt, locales.MihomoDeleteAction())
	if !tt.HasText(locales.MihomoDeleteSourceName("East Asia")) {
		t.Fatal("deletion did not ask about the selected source")
	}
	mihomoClick(t, tt, locales.MihomoConfirmDelete())
	p.until(t, "credential cleanup", a.secrets.queue.idle)
	if a.mihomo.store.Source("s-east") != nil || len(a.mihomo.store.Nodes) != 2 {
		t.Fatal("the selected source was not removed in isolation")
	}
	for _, key := range []string{mihomoSourceSecret("s-east"), mihomoProvidersSecret("s-east")} {
		if _, ok, err := p.SecretGet(key); err != nil || ok {
			t.Fatal("credentials of the deleted source remained")
		}
	}
}
