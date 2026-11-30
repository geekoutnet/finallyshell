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
// caller. A node it cannot convert faithfully is reported with the reason.
// Errors omit URL tokens and node credentials.
package subscription

import "finallyshell/internal/config"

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
func (e *Entry) OK() bool { return e != nil && e.Problem == "" && e.Proxy != nil }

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

// Status is how an entry of an import compares with the library.
type Status int

const (
	StatusNew      Status = iota // not in the source yet
	StatusSame                   // in it, unchanged
	StatusChanged                // in it, with other fields or name
	StatusExcluded               // removed by hand before
	StatusInvalid                // cannot be imported
)

// Merge is the outcome of applying an import or refresh.
type Merge struct {
	Added, Updated []*config.MihomoNode
	// Gone are the nodes newly marked Gone: the refresh no longer has
	// them. Nothing is deleted.
	Gone []*config.MihomoNode
}
