package subscription

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"finallyshell/internal/config"
)

// Fingerprint identifies a proxy independently of its name and dial options.
func Fingerprint(proxy map[string]any) string {
	identity := make(map[string]any, len(proxy))
	for field, value := range proxy {
		switch field {
		case "name", "udp", "skip-cert-verify", "client-fingerprint", "tfo", "mptcp", "ip-version", "interface-name", "routing-mark", "dialer-proxy":
			continue
		}
		identity[field] = value
	}
	canonical, err := json.Marshal(identity)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:16])
}

// Preview returns one status per entry. A nil source previews a new source.
func Preview(store *config.MihomoStore, src *config.MihomoSource, r *Result) []Status {
	var nodes []*config.MihomoNode
	var excluded []string
	if src != nil {
		nodes, excluded = store.SourceNodes(src.ID), src.Excluded
	}
	matches := matchEntries(nodes, r.Entries, excluded)
	statuses := make([]Status, len(r.Entries))
	for i, entry := range r.Entries {
		node := matches[i]
		switch {
		case !entry.OK():
			statuses[i] = StatusInvalid
		case slices.Contains(excluded, entry.Fingerprint):
			statuses[i] = StatusExcluded
		case node == nil:
			statuses[i] = StatusNew
		case entry.Name == node.Name && entry.Type == node.Type && equalProxy(entry.Proxy, node.Proxy):
			statuses[i] = StatusSame
		default:
			statuses[i] = StatusChanged
		}
	}
	return statuses
}

// Import applies the selected result entries and restores any selected exclusions.
func Import(store *config.MihomoStore, src *config.MihomoSource, r *Result, picked []int) Merge {
	if src.ID == "" {
		src.ID = config.NewMihomoSourceID()
	}
	if existing := store.Source(src.ID); existing != nil {
		src = existing
	} else {
		store.Sources = append(store.Sources, src)
	}
	selected := make([]bool, len(r.Entries))
	for _, index := range picked {
		if index >= 0 && index < len(selected) {
			selected[index] = true
		}
	}

	matches := matchEntries(store.SourceNodes(src.ID), r.Entries, src.Excluded)
	var merge Merge
	for i, entry := range r.Entries {
		if !selected[i] || !entry.OK() {
			continue
		}
		merge.apply(src.ID, entry, matches[i])
		src.Excluded = slices.DeleteFunc(src.Excluded, func(fp string) bool { return fp == entry.Fingerprint })
	}
	insertNodes(store, src.ID, merge.Added)
	return merge
}

// Refresh applies a successful refresh and updates the source's refresh metadata.
func Refresh(store *config.MihomoStore, src *config.MihomoSource, r *Result, at time.Time) Merge {
	nodes := store.SourceNodes(src.ID)
	matches := matchEntries(nodes, r.Entries, src.Excluded)
	seen := make(map[*config.MihomoNode]bool, len(nodes))
	var merge Merge
	for i, entry := range r.Entries {
		if !entry.OK() {
			continue
		}
		node := matches[i]
		if node != nil {
			seen[node] = true
		} else if src.Mode != config.MihomoAll || slices.Contains(src.Excluded, entry.Fingerprint) {
			continue
		}
		merge.apply(src.ID, entry, node)
	}
	for _, node := range nodes {
		if !seen[node] && !node.Gone {
			node.Gone = true
			merge.Gone = append(merge.Gone, node)
		}
	}
	insertNodes(store, src.ID, merge.Added)
	src.UpdatedAt, src.TriedAt, src.Error, src.Usage = at, at, "", r.Usage
	return merge
}

func matchEntries(nodes []*config.MihomoNode, entries []*Entry, excluded []string) []*config.MihomoNode {
	type namedFingerprint struct{ fingerprint, name string }
	byFingerprint := make(map[string][]*config.MihomoNode)
	byIdentityAndName := make(map[namedFingerprint][]*config.MihomoNode)
	byName := make(map[string][]*config.MihomoNode)
	for _, node := range nodes {
		if node.Fingerprint != "" {
			key := namedFingerprint{node.Fingerprint, node.Name}
			byIdentityAndName[key] = append(byIdentityAndName[key], node)
			byFingerprint[node.Fingerprint] = append(byFingerprint[node.Fingerprint], node)
		}
		byName[node.Name] = append(byName[node.Name], node)
	}
	matches := make([]*config.MihomoNode, len(entries))
	used := make(map[*config.MihomoNode]bool, len(nodes))
	nameCount := make(map[string]int)
	// Reserve identity matches before considering any fallback by name. When
	// fingerprints repeat, prefer preserving the names already on those IDs.
	for i, entry := range entries {
		if entry != nil {
			nameCount[entry.Name]++
		}
		if !entry.OK() {
			continue
		}
		key := namedFingerprint{entry.Fingerprint, entry.Name}
		if candidates := byIdentityAndName[key]; len(candidates) > 0 {
			node := candidates[0]
			matches[i], used[node] = node, true
			byIdentityAndName[key] = candidates[1:]
		}
	}
	for i, entry := range entries {
		if !entry.OK() || matches[i] != nil {
			continue
		}
		candidates := byFingerprint[entry.Fingerprint]
		for len(candidates) > 0 && used[candidates[0]] {
			candidates = candidates[1:]
		}
		if len(candidates) > 0 {
			node := candidates[0]
			matches[i], used[node] = node, true
			candidates = candidates[1:]
		}
		byFingerprint[entry.Fingerprint] = candidates
	}
	for i, entry := range entries {
		if !entry.OK() || matches[i] != nil || entry.Name == "" || nameCount[entry.Name] != 1 {
			continue
		}
		// An explicitly excluded identity can return only through a pick or
		// an exact match to another copy, even if a different node has its name.
		if slices.Contains(excluded, entry.Fingerprint) {
			continue
		}
		if candidates := byName[entry.Name]; len(candidates) == 1 && !used[candidates[0]] {
			matches[i] = candidates[0]
		}
	}
	return matches
}

func equalProxy(a, b map[string]any) bool {
	// Nodes read back from JSON use float64 for numbers and []any for lists.
	left, leftErr := json.Marshal(a)
	right, rightErr := json.Marshal(b)
	return leftErr == nil && rightErr == nil && bytes.Equal(left, right)
}

func (m *Merge) apply(sourceID string, entry *Entry, node *config.MihomoNode) {
	if node == nil {
		node = &config.MihomoNode{ID: config.NewMihomoNodeID(), Source: sourceID}
		m.Added = append(m.Added, node)
	} else {
		m.Updated = append(m.Updated, node)
	}
	node.Name, node.Type, node.Fingerprint, node.Proxy = entry.Name, entry.Type, entry.Fingerprint, entry.Proxy
	node.Gone = false
}

func insertNodes(store *config.MihomoStore, sourceID string, nodes []*config.MihomoNode) {
	if len(nodes) == 0 {
		return
	}
	for i := len(store.Nodes) - 1; i >= 0; i-- {
		if store.Nodes[i].Source == sourceID {
			store.Nodes = slices.Insert(store.Nodes, i+1, nodes...)
			return
		}
	}
	store.Nodes = append(store.Nodes, nodes...)
}
