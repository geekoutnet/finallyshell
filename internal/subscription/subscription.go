// Package subscription reads proxy nodes from what users import, and
// turns them into mihomo proxies (config.MihomoNode.Proxy): Clash/mihomo
// YAML (proxies:, and proxy-providers: whose URLs the caller agreed to
// fetch), Base64 or plain lists of share links, single share links
// (ss, vmess, vless, trojan, hysteria2/hy2, tuic, ...), and Xray JSON
// outbounds. It also downloads subscriptions and merges what a refresh or
// a new import finds into the library.
//
// It never imports mihomo's code (GPL-3.0): the conversion is its own,
// and the result is checked by the pinned kernel (mihomo.Check) by the
// caller. A node it cannot convert faithfully is reported with the reason,
// never imported with fields dropped. Secrets (URL tokens, node
// credentials) never appear in errors.
package subscription

import (
	"context"
	"net/http"
	"time"

	"finallyshell/internal/config"
)

// Format is what an import was read as.
type Format string

const (
	FormatClash Format = "clash" // Clash / mihomo YAML
	FormatLinks Format = "links" // share links, plain or Base64
	FormatXray  Format = "xray"  // Xray JSON
)

// Entry is one node found, convertible or not.
type Entry struct {
	Name string
	// Type is the mihomo proxy type: "" when not convertible.
	Type string
	// Server and Port are shown in the preview.
	Server string
	Port   int
	// Proxy is the mihomo proxy without "name"; nil when not convertible.
	Proxy       map[string]any
	Fingerprint string
	// Problem says why the node cannot be imported, in English, for a
	// key of locales: "" when it can.
	Problem string
}

// OK reports whether the entry can be imported.
func (e *Entry) OK() bool { return e.Problem == "" && e.Proxy != nil }

// Result is what reading an import found.
type Result struct {
	Format  Format
	Entries []*Entry
	// Providers are the URLs of proxy-providers a Clash file lists, which
	// Parse did not fetch: the caller asks the user, then FetchProviders.
	Providers []string
	// Usage is the subscription-userinfo header; Interval the
	// profile-update-interval header, in hours: 0 when absent.
	Usage    *config.MihomoUsage
	Interval int
}

// Parse reads data, a downloaded subscription, a file or pasted text, in
// whichever format it is in.
func Parse(data []byte) (*Result, error) {
	return nil, errNotImplemented
}

// Fetch downloads the subscription at url with c (whose transport is the
// network the source refreshes through), at most 16 MiB, and parses it,
// with its headers' usage and interval. The URL never appears in errors.
func Fetch(ctx context.Context, c *http.Client, url string) (*Result, error) {
	return nil, errNotImplemented
}

// FetchProviders downloads the proxy-providers the user agreed to and
// adds their nodes to r.
func FetchProviders(ctx context.Context, c *http.Client, r *Result, urls []string) error {
	return errNotImplemented
}

// Fingerprint identifies a proxy within its source, apart from its name:
// a hash of its type, server, port, credentials and transport fields.
func Fingerprint(proxy map[string]any) string {
	return ""
}

// Status is how an entry of an import compares with the library.
type Status int

const (
	StatusNew      Status = iota // not in the source yet
	StatusSame                   // in it, unchanged
	StatusChanged                // in it, with other fields or name
	StatusExcluded               // removed by hand before
	StatusInvalid                // cannot be imported
)

// Preview is an import compared with a source: Status per entry of r.
// src nil is a new source.
func Preview(store *config.MihomoStore, src *config.MihomoSource, r *Result) []Status {
	return nil
}

// Merge is the outcome of applying an import or refresh.
type Merge struct {
	Added, Updated []*config.MihomoNode
	// Gone are the nodes newly marked Gone: the refresh no longer has
	// them. Nothing is deleted.
	Gone []*config.MihomoNode
}

// Import adds the picked entries of r to the source src (a new source
// when it is not in store yet), as the user chose them in the preview:
// new ones are added, known ones updated in place (same ID), excluded
// ones picked again are taken off Excluded. Nodes not picked are left as
// they are: none is deleted.
func Import(store *config.MihomoStore, src *config.MihomoSource, r *Result, picked []int) Merge {
	return Merge{}
}

// Refresh applies a refresh of src: known nodes are updated in place
// (matched by fingerprint, then by a name unique in the source), and
// marked Gone when missing, or unmarked when back; with MihomoAll, new
// ones are added unless Excluded; with MihomoPicked, none is added. It
// sets src's UpdatedAt, Usage and Error.
func Refresh(store *config.MihomoStore, src *config.MihomoSource, r *Result, at time.Time) Merge {
	return Merge{}
}
