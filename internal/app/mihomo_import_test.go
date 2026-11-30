package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/internal/subscription"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func replaceMihomoTestFunc[T any](t *testing.T, target *T, value T) {
	t.Helper()
	old := *target
	*target = value
	t.Cleanup(func() { *target = old })
}

func openMihomoTestWindow(t *testing.T) (*App, *fakePlatform, *ui.Tester) {
	t.Helper()
	a, p := testApp(t)
	p.SetLocale("en")
	a.openMihomoManager()
	tt := p.show(t, windowMihomo)
	p.tt = tt
	t.Cleanup(a.closeMihomo)
	return a, p, tt
}

func mihomoClick(t *testing.T, tt *ui.Tester, text string) {
	t.Helper()
	tt.Frame()
	if err := tt.Click(text); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
}

func mihomoTestStore() *config.MihomoStore {
	store := config.NewMihomoStore()
	store.Sources = []*config.MihomoSource{
		{ID: "s-east", Name: "East Asia", Kind: config.MihomoURL, Mode: config.MihomoAll,
			UpdatedAt: time.Date(2026, 11, 30, 8, 15, 0, 0, time.Local),
			Usage:     &config.MihomoUsage{Download: 8 << 30, Total: 100 << 30, Expire: time.Date(2026, 12, 31, 0, 0, 0, 0, time.Local)}},
		{ID: "s-lab", Name: "Lab nodes", Kind: config.MihomoFile},
		{ID: "s-paste", Name: "Share links", Kind: config.MihomoPaste},
	}
	store.Nodes = []*config.MihomoNode{
		mihomoTestNode("n-tokyo", "s-east", "Tokyo 01", "ss", "tokyo.example.org", 443),
		mihomoTestNode("n-hongkong", "s-east", "Hong Kong", "vless", "hk.example.org", 8443),
		mihomoTestNode("n-seoul", "s-east", "Seoul", "trojan", "seoul.example.org", 443),
		mihomoTestNode("n-lab", "s-lab", "Lab relay", "socks5", "203.0.113.8", 1080),
		mihomoTestNode("n-paste", "s-paste", "Home relay", "tuic", "home.example.org", 443),
	}
	store.Nodes[2].Gone = true
	return store
}

func mihomoTestNode(id, source, name, protocol, server string, port int) *config.MihomoNode {
	return &config.MihomoNode{ID: id, Source: source, Name: name, Type: protocol, Fingerprint: server,
		Proxy: map[string]any{"type": protocol, "server": server, "port": port}}
}

func mihomoTestEntry(name, server string) *subscription.Entry {
	return &subscription.Entry{Name: name, Type: "ss", Server: server, Port: 443, Fingerprint: server,
		Proxy: map[string]any{"type": "ss", "server": server, "port": 443}}
}

func fakeMihomoValidation(t *testing.T) {
	t.Helper()
	useMihomoValidationDir(t)
	replaceMihomoTestFunc(t, &mihomoKernelPath, func(*mihomo.Kernel) (string, error) { return "fixture-kernel", nil })
	replaceMihomoTestFunc(t, &mihomoRender, func([]*config.MihomoNode, []string, []mihomo.Listener, int, mihomo.Credentials) ([]byte, error) {
		return []byte("{}"), nil
	})
	replaceMihomoTestFunc(t, &mihomoCheck, func(context.Context, string, string, string) error { return nil })
}

func useMihomoValidationDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	replaceMihomoTestFunc(t, &mihomoValidationDir, func(_ string, pattern string) (string, error) {
		return os.MkdirTemp(dir, pattern)
	})
}

func fakeMihomoImport(t *testing.T, record func([]int)) {
	t.Helper()
	replaceMihomoTestFunc(t, &subscriptionPreview, func(store *config.MihomoStore, src *config.MihomoSource, r *subscription.Result) []subscription.Status {
		statuses := make([]subscription.Status, len(r.Entries))
		if src != nil {
			for i, entry := range r.Entries {
				for _, node := range store.SourceNodes(src.ID) {
					if node.Fingerprint == entry.Fingerprint {
						statuses[i] = subscription.StatusChanged
					}
				}
			}
		}
		return statuses
	})
	replaceMihomoTestFunc(t, &importNodes, func(store *config.MihomoStore, src *config.MihomoSource, r *subscription.Result, picked []int) subscription.Merge {
		record(slices.Clone(picked))
		if store.Source(src.ID) == nil {
			store.Sources = append(store.Sources, src)
		}
		var changed subscription.Merge
		for _, i := range picked {
			e := r.Entries[i]
			found := slices.IndexFunc(store.Nodes, func(n *config.MihomoNode) bool { return n.Source == src.ID && n.Fingerprint == e.Fingerprint })
			if found >= 0 {
				store.Nodes[found].Name = e.Name
				changed.Updated = append(changed.Updated, store.Nodes[found])
				continue
			}
			node := mihomoTestNode(config.NewMihomoNodeID(), src.ID, e.Name, e.Type, e.Server, e.Port)
			store.Nodes = append(store.Nodes, node)
			changed.Added = append(changed.Added, node)
		}
		return changed
	})
}

func TestMihomoImportPreviewReusesSubscription(t *testing.T) {
	const address = "https://subscriptions.example.org/list?key=fixture-only"
	first := &subscription.Result{Interval: 12, Entries: []*subscription.Entry{
		mihomoTestEntry("Tokyo", "tokyo.example.org"), mihomoTestEntry("Osaka", "osaka.example.org"),
		{Name: "Unsupported link", Problem: "unsupported transport"},
	}}
	response := first
	var chosen []int
	fakeMihomoValidation(t)
	fakeMihomoImport(t, func(picked []int) { chosen = picked })
	replaceMihomoTestFunc(t, &subscriptionFetch, func(_ context.Context, _ *http.Client, received string) (*subscription.Result, error) {
		if received != address {
			return nil, errors.New("unexpected fixture address")
		}
		return response, nil
	})
	a, p, tt := openMihomoTestWindow(t)
	preview := func() *mihomoImport {
		mihomoClick(t, tt, locales.MihomoAddSubscription())
		e := a.mihomo.mgr.importing
		e.name, e.address, e.auto = "Asia", address, true
		tt.Frame()
		mihomoClick(t, tt, locales.MihomoPreview())
		if e.work == nil && e.result == nil {
			t.Fatalf("preview did not start, import open %v, problem %q", a.mihomo.mgr.importing == e, e.problem)
		}
		p.until(t, "verified preview", func() bool { return e.verified })
		tt.Frame()
		return e
	}
	e := preview()
	if !tt.HasText(locales.MihomoFollowAll()) || !tt.HasText(locales.MihomoIntervalEffective(12)) ||
		!tt.HasText(locales.MihomoInvalidEntry(locales.MihomoReasonTransport())) {
		t.Fatal("preview did not show the import mode, refresh interval and invalid reason")
	}
	mihomoClick(t, tt, locales.MihomoPickEntry("Osaka"))
	if e.checked[1] || e.checked[2] || !tt.HasText(locales.MihomoFollowPicked()) {
		t.Fatal("partial selection not reflected in preview")
	}
	mihomoClick(t, tt, locales.MihomoImportSelected())
	p.until(t, "saved subscription", func() bool { return len(a.mihomo.store.Sources) == 1 })
	src := a.mihomo.store.Sources[0]
	if !slices.Equal(chosen, []int{0}) || src.Mode != config.MihomoPicked || src.Interval != 12*60 || !src.AutoRefresh || len(a.mihomo.store.Nodes) != 1 {
		t.Fatal("the selected node or subscription settings were not saved")
	}
	id, nodeID := src.ID, a.mihomo.store.Nodes[0].ID
	if got, found, err := p.SecretGet(mihomoSourceSecret(id)); err != nil || !found || got != address {
		t.Fatal("subscription address was not stored in credentials")
	}
	data, err := os.ReadFile(filepath.Join(config.Dir(), "mihomo.json"))
	if err != nil || strings.Contains(string(data), address) {
		t.Fatal("the node library is missing or contains the subscription address")
	}

	response = &subscription.Result{Entries: []*subscription.Entry{
		mihomoTestEntry("Tokyo renamed", "tokyo.example.org"), mihomoTestEntry("Osaka", "osaka.example.org"),
	}}
	e = preview()
	if e.sourceID != id || !tt.HasText(locales.MihomoChanged()) {
		t.Fatal("the duplicate URL was not previewed against its source")
	}
	mihomoClick(t, tt, locales.MihomoImportSelected())
	p.until(t, "merged subscription", func() bool { return a.mihomo.mgr.importing == nil })
	if len(a.mihomo.store.Sources) != 1 || a.mihomo.store.Source(id).Mode != config.MihomoAll ||
		len(a.mihomo.store.Nodes) != 2 || a.mihomo.store.Node(nodeID).Name != "Tokyo renamed" {
		t.Fatal("the original subscription and node IDs were not reused")
	}
}

func TestMihomoProvidersRequireConsent(t *testing.T) {
	fakeMihomoValidation(t)
	provider := "https://provider.example.org/nodes?key=fixture-only"
	replaceMihomoTestFunc(t, &parseImport, func([]byte) (*subscription.Result, error) {
		return &subscription.Result{Providers: []string{provider}}, nil
	})
	fetches := 0
	replaceMihomoTestFunc(t, &subscriptionFetchProviders, func(_ context.Context, client *http.Client, r *subscription.Result, urls []string) error {
		fetches++
		if len(urls) != 1 || urls[0] != provider {
			return errors.New("wrong provider fixture")
		}
		for _, address := range []string{"https://elsewhere.example.org/nodes", "http://provider.example.org/nodes"} {
			req, _ := http.NewRequest(http.MethodGet, address, nil)
			if client.CheckRedirect(req, nil) == nil {
				return errors.New("unapproved provider redirect")
			}
		}
		r.Entries = append(r.Entries, mihomoTestEntry("Provider node", "node.example.org"))
		return nil
	})
	a, p, tt := openMihomoTestWindow(t)
	mihomoClick(t, tt, locales.MihomoImport())
	e := a.mihomo.mgr.importing
	e.kind, e.name = config.MihomoFile, "Fixture file"
	file := filepath.Join(t.TempDir(), "nodes.yaml")
	if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	p.pick(file)
	tt.Frame()
	mihomoClick(t, tt, locales.MihomoChooseFile())
	p.until(t, "file selection", func() bool { return e.path != "" })
	mihomoClick(t, tt, locales.MihomoPreview())
	p.until(t, "provider consent", func() bool { return len(e.providers) == 1 })
	tt.Frame()
	if fetches != 0 || !tt.HasText("https://provider.example.org") || tt.HasText(provider) {
		t.Fatal("provider fetched too early or its full address was shown")
	}
	mihomoClick(t, tt, locales.MihomoFetchProviders())
	p.until(t, "provider preview", func() bool { return e.verified })
	tt.Frame()
	if fetches != 1 || !tt.HasText("Provider node") {
		t.Fatal("the provider node did not appear after consent")
	}
}

func TestMihomoValidationIsolatesRejectedEntry(t *testing.T) {
	useMihomoValidationDir(t)
	result := &subscription.Result{Entries: []*subscription.Entry{
		mihomoTestEntry("Valid", "valid.example.org"), mihomoTestEntry("Rejected", "rejected.example.org"),
	}}
	replaceMihomoTestFunc(t, &mihomoRender, func(nodes []*config.MihomoNode, _ []string, listeners []mihomo.Listener, _ int, _ mihomo.Credentials) ([]byte, error) {
		if len(listeners) != 0 {
			return nil, errors.New("unexpected listeners")
		}
		var out strings.Builder
		for _, n := range nodes {
			out.WriteString(mihomoNodeAddress(n))
		}
		return json.Marshal(map[string]string{"fixture": out.String(), "external-controller": "127.0.0.1:0"})
	})
	checks := 0
	replaceMihomoTestFunc(t, &mihomoCheck, func(_ context.Context, _, _, file string) error {
		checks++
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "external-controller") {
			return errors.New("validation must not have a control listener")
		}
		if strings.Contains(string(data), "rejected.example.org") {
			return errors.New("raw kernel diagnostic")
		}
		return nil
	})
	if err := checkMihomoEntries(context.Background(), "fixture-kernel", result); err != nil {
		t.Fatal("node validation failed")
	}
	if checks != 3 || !result.Entries[0].OK() || result.Entries[1].OK() || result.Entries[1].Problem != mihomoRejectedEntry {
		t.Fatal("validation did not isolate the rejected entry")
	}
}
