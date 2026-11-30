package subscription

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"

	"finallyshell/internal/config"
)

func TestFingerprint(t *testing.T) {
	base := map[string]any{"type": "ss", "server": "edge.invalid", "port": 443, "cipher": "aes-128-gcm", "password": "demo", "plugin-opts": map[string]any{"mode": "tls", "host": "front.invalid"}}
	first := Fingerprint(base)
	if first == "" {
		t.Fatal("fingerprint is empty")
	}
	variants := map[string]any{
		"server": "alt.invalid", "password": "different-demo", "port": 444,
		"plugin-opts": map[string]any{"mode": "http", "host": "front.invalid"},
	}
	for key, value := range variants {
		modified := maps.Clone(base)
		modified[key] = value
		if Fingerprint(modified) == first {
			t.Errorf("fingerprint ignored %s", key)
		}
	}
	alias := maps.Clone(base)
	maps.Copy(alias, map[string]any{
		"name": "renamed", "udp": true, "skip-cert-verify": true, "client-fingerprint": "chrome",
		"tfo": true, "mptcp": true, "ip-version": "ipv6", "interface-name": "dummy",
		"routing-mark": 7, "dialer-proxy": "other", "plugin-opts": map[string]any{"host": "front.invalid", "mode": "tls"},
		"port": float64(443),
	})
	if Fingerprint(alias) != first || alias["name"] == nil {
		t.Fatal("renaming, runtime options, key order or JSON decoding changed identity or modified input")
	}
}

func TestPreview(t *testing.T) {
	result := mergeFixture(t, "a:first", "b:second", "c:third", "d:fourth", "e:fifth")
	a, b, c, d := result.Entries[0], result.Entries[1], result.Entries[2], result.Entries[3]
	src := &config.MihomoSource{ID: "source", Excluded: []string{d.Fingerprint}}
	store := &config.MihomoStore{Sources: []*config.MihomoSource{src}, Nodes: []*config.MihomoNode{
		{ID: "same", Source: src.ID, Name: a.Name, Type: a.Type, Fingerprint: a.Fingerprint, Proxy: a.Proxy},
		{ID: "old-name", Source: src.ID, Name: "old", Type: b.Type, Fingerprint: b.Fingerprint, Proxy: b.Proxy},
		{ID: "changed-config", Source: src.ID, Name: c.Name, Type: c.Type, Fingerprint: a.Fingerprint + "other", Proxy: a.Proxy},
		{ID: "other", Source: "other", Name: "fifth", Fingerprint: result.Entries[4].Fingerprint},
	}}
	result.Entries = append(result.Entries, &Entry{Problem: "missing field", Fingerprint: d.Fingerprint})
	want := []Status{StatusSame, StatusChanged, StatusChanged, StatusExcluded, StatusNew, StatusInvalid}
	if got := Preview(store, src, result); !slices.Equal(got, want) {
		t.Errorf("preview statuses %v, want %v", got, want)
	}
	if got := Preview(store, nil, result); !slices.Equal(got, []Status{StatusNew, StatusNew, StatusNew, StatusNew, StatusNew, StatusInvalid}) {
		t.Errorf("new source preview statuses %v", got)
	}
}

func TestImportKeepsBindingAndOrder(t *testing.T) {
	store := config.NewMihomoStore()
	src := &config.MihomoSource{Name: "source", Mode: config.MihomoPicked}
	first := Import(store, src, mergeFixture(t, "a:first", "b:unpicked"), []int{1, 0, 0, -1, 7})
	if src.ID == "" || store.Source(src.ID) != src || len(first.Added) != 2 || first.Added[0].Name != "first" || first.Added[1].Name != "unpicked" {
		t.Fatal("source ID or import ordering is incorrect")
	}
	old := first.Added[0]
	old.Gone = true
	host := &config.Host{Proxy: &config.ProxyConfig{Kind: config.ProxyMihomo, NodeID: old.ID}}
	other := &config.MihomoSource{ID: "other"}
	otherNode := Import(store, other, mergeFixture(t, "a:first"), []int{0}).Added[0]
	result := mergeFixture(t, "a:renamed", "c:restored", "d:skipped")
	result.Entries = append(result.Entries, &Entry{Problem: "invalid"})
	src.Excluded = []string{result.Entries[1].Fingerprint, "keep"}
	patch := Import(store, src, result, []int{0, 1, 3})
	if len(patch.Updated) != 1 || patch.Updated[0] != old || len(patch.Added) != 1 || len(patch.Gone) != 0 || len(store.Sources) != 2 {
		t.Fatal("unexpected merge outcome")
	}
	if host.Proxy.NodeID == "" || store.Node(host.Proxy.NodeID) != old || old.Name != "renamed" || old.Gone {
		t.Fatal("renaming or restoring a node changed its host binding")
	}
	if !slices.Equal(src.Excluded, []string{"keep"}) || len(store.Nodes) != 4 || store.Nodes[1].Name != "unpicked" || store.Nodes[1].Gone || store.Nodes[2] != patch.Added[0] || store.Nodes[3] != otherNode {
		t.Fatal("import did not preserve the unpicked node, exclusions, or source grouping")
	}
}

func TestMatchFingerprintBeforeUniqueName(t *testing.T) {
	for _, tc := range []struct {
		label         string
		prior, remote []string
		wantIndex     []int
	}{
		{"fingerprint reserved for late entry", []string{"a:repeat"}, []string{"b:repeat", "a:new name"}, []int{-1, 0}},
		{"unique name", []string{"a:name"}, []string{"b:name"}, []int{0}},
		{"ambiguous existing name", []string{"a:repeat", "b:repeat"}, []string{"c:repeat"}, []int{-1}},
		{"ambiguous incoming name", []string{"a:repeat"}, []string{"b:repeat", "c:repeat"}, []int{-1, -1}},
		{"duplicate fingerprint names retain IDs", []string{"a:first", "a:second"}, []string{"a:second", "a:first"}, []int{1, 0}},
		{"duplicate fingerprint consumes each existing ID once", []string{"a:old"}, []string{"a:first", "a:second"}, []int{0, -1}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			store := config.NewMihomoStore()
			src := &config.MihomoSource{Mode: config.MihomoAll}
			picked := make([]int, len(tc.prior))
			for i := range picked {
				picked[i] = i
			}
			before := Import(store, src, mergeFixture(t, tc.prior...), picked)
			if len(before.Added) != len(tc.prior) {
				t.Fatal("initial import did not keep every node")
			}
			remote := mergeFixture(t, tc.remote...)
			var updates, adds []*config.MihomoNode
			for i, index := range tc.wantIndex {
				if index < 0 {
					adds = append(adds, &config.MihomoNode{Name: remote.Entries[i].Name})
				} else {
					updates = append(updates, before.Added[index])
				}
			}
			merged := Refresh(store, src, remote, time.Unix(1000, 0))
			if !slices.Equal(merged.Updated, updates) || len(merged.Added) != len(adds) {
				t.Fatal("wrong nodes matched")
			}
			for i, node := range merged.Added {
				if node.Name != adds[i].Name {
					t.Error("wrong node added")
				}
			}
		})
	}
}

func TestRefreshModesAndLifecycle(t *testing.T) {
	for _, mode := range []config.MihomoMode{config.MihomoAll, config.MihomoPicked} {
		t.Run(string(mode), func(t *testing.T) {
			store := config.NewMihomoStore()
			src := &config.MihomoSource{Mode: mode, Error: "previous failure"}
			first := Import(store, src, mergeFixture(t, "a:active", "b:gone", "c:excluded"), []int{0, 1, 2})
			if len(first.Added) != 3 {
				t.Fatal("initial import failed")
			}
			active, gone, excluded := first.Added[0], first.Added[1], first.Added[2]
			store.RemoveNodes(excluded.ID)
			other := &config.MihomoSource{ID: "other"}
			otherNode := Import(store, other, mergeFixture(t, "e:other"), []int{0}).Added[0]

			result := mergeFixture(t, "f:active", "c:excluded", "d:new")
			result.Usage = &config.MihomoUsage{Upload: 2, Download: 5}
			at := time.Unix(1000, 0)
			merged := Refresh(store, src, result, at)
			if !slices.Equal(merged.Updated, []*config.MihomoNode{active}) || active.Proxy["server"] != "f.invalid" || !slices.Equal(merged.Gone, []*config.MihomoNode{gone}) || !gone.Gone {
				t.Fatal("refresh did not update the matched node or mark the missing one gone")
			}
			if !src.TriedAt.Equal(at) || !src.UpdatedAt.Equal(at) || src.Error != "" || src.Usage != result.Usage || store.Node(excluded.ID) != nil || otherNode.Gone {
				t.Fatal("refresh metadata or isolation is wrong")
			}
			if mode == config.MihomoAll {
				if len(merged.Added) != 1 || merged.Added[0].Name != "new" || store.Nodes[2] != merged.Added[0] || store.Nodes[3] != otherNode {
					t.Fatal("all mode did not insert the new unexcluded node after its source")
				}
			} else if len(merged.Added) != 0 || len(store.Nodes) != 3 {
				t.Fatal("picked mode grew on refresh")
			}
			if again := Refresh(store, src, result, at); len(again.Gone) != 0 || len(again.Added) != 0 {
				t.Fatal("repeated refresh repeated gone or added events")
			}
			result = mergeFixture(t, "f:active", "b:back", "d:new")
			Refresh(store, src, result, at.Add(time.Minute))
			if gone.Gone || gone.Name != "back" || store.Node(gone.ID) != gone || src.Usage != nil {
				t.Fatal("returning node did not regain availability with its original ID")
			}
		})
	}
}

func TestPreviewAfterJSONRoundTrip(t *testing.T) {
	result := mustParse(t, `proxies: [{name: sample, type: vmess, server: edge.invalid, port: 443, ws-opts: {path: /demo}, alpn: [h2]}]`, FormatClash, 1)
	store := config.NewMihomoStore()
	src := &config.MihomoSource{}
	Import(store, src, result, []int{0})
	encoded, err := json.Marshal(store)
	if err != nil {
		t.Fatal("could not encode store fixture")
	}
	var restored config.MihomoStore
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal("could not decode store fixture")
	}
	if got := Preview(&restored, restored.Source(src.ID), result); !slices.Equal(got, []Status{StatusSame}) {
		t.Fatalf("preview after JSON round trip reported %v", got)
	}
}

func TestRefreshExcludedFingerprintCannotReplaceAnotherNodeByName(t *testing.T) {
	store := config.NewMihomoStore()
	src := &config.MihomoSource{Mode: config.MihomoAll}
	first := Import(store, src, mergeFixture(t, "a:repeat", "b:repeat"), []int{0, 1})
	removed, remaining := first.Added[0], first.Added[1]
	store.RemoveNodes(removed.ID)
	remote := mergeFixture(t, "a:repeat")
	merged := Refresh(store, src, remote, time.Unix(1000, 0))
	if len(merged.Added) != 0 || len(merged.Updated) != 0 || !slices.Equal(merged.Gone, []*config.MihomoNode{remaining}) || remaining.Proxy["server"] != "b.invalid" {
		t.Fatal("an excluded identity replaced an existing node with the same name")
	}
	restored := Import(store, src, remote, []int{0})
	if len(restored.Added) != 1 || len(restored.Updated) != 0 || remaining.Proxy["server"] != "b.invalid" || len(src.Excluded) != 0 {
		t.Fatal("restoring the excluded entry replaced a different node")
	}
}

func mergeFixture(t *testing.T, specs ...string) *Result {
	t.Helper()
	result := &Result{Format: FormatLinks}
	for _, spec := range specs {
		server := spec[:1] + ".invalid"
		proxy := map[string]any{"type": "trojan", "server": server, "port": 443, "password": "demo"}
		result.Entries = append(result.Entries, &Entry{Name: spec[2:], Type: "trojan", Server: server, Port: 443, Proxy: proxy, Fingerprint: Fingerprint(proxy)})
	}
	return result
}
