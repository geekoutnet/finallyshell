package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"time"
)

// The Mihomo node library: subscriptions and the nodes imported from them,
// which hosts connect through (ProxyMihomo) by the app's own mihomo
// process (internal/mihomo). It is kept in mihomo.json in Dir(), apart from
// hosts.json, as it is not synced: the nodes hold their credentials, and a
// subscription's URL, which holds its token, is in the credential store
// (internal/app). The file is written with mode 600.
//
// A host keeps the ID of its node, never a port: ports are given out while
// the process runs.

// MihomoVersion is the version of mihomo.json this build writes.
const MihomoVersion = 1

// MihomoSourceKind is where a source's nodes come from.
type MihomoSourceKind string

const (
	// MihomoURL is a subscription downloaded from a URL, which can be
	// refreshed. The URL is in the credential store, not here.
	MihomoURL MihomoSourceKind = "url"
	// MihomoFile is a file imported once.
	MihomoFile MihomoSourceKind = "file"
	// MihomoPaste is text pasted in: share links, YAML or JSON.
	MihomoPaste MihomoSourceKind = "paste"
)

// MihomoMode is which of a source's nodes refreshing keeps.
type MihomoMode string

const (
	// MihomoAll follows the subscription: refreshing adds the nodes it
	// gains, except those removed by hand (Excluded).
	MihomoAll MihomoMode = "all"
	// MihomoPicked keeps the nodes picked: refreshing updates them and
	// adds none.
	MihomoPicked MihomoMode = "picked"
)

// MihomoVia is the network a subscription is downloaded through.
type MihomoVia string

const (
	MihomoViaDirect MihomoVia = ""       // directly
	MihomoViaSystem MihomoVia = "system" // the system's proxy
	MihomoViaNode   MihomoVia = "node"   // a node of the library, ViaNode
)

// MihomoStore is the content of mihomo.json.
type MihomoStore struct {
	// Version is the file's version: MihomoVersion, or more for a file a
	// newer build wrote, which saving keeps.
	Version  int             `json:"version"`
	Sources  []*MihomoSource `json:"sources"`
	Nodes    []*MihomoNode   `json:"nodes"`
	Settings MihomoSettings  `json:"settings"`

	extra extras
}

// MihomoSource is a subscription, a file or pasted text the nodes came
// from.
type MihomoSource struct {
	ID   string           `json:"id"`
	Name string           `json:"name"`
	Kind MihomoSourceKind `json:"kind"`
	Mode MihomoMode       `json:"mode"`
	// AutoRefresh refreshes a URL subscription every Interval minutes
	// while the app runs; Interval 0 is the subscription's own
	// profile-update-interval, or 24 hours.
	AutoRefresh bool `json:"autoRefresh,omitempty"`
	Interval    int  `json:"interval,omitempty"`
	// Via is the network refreshing goes through; ViaNode the node's ID.
	Via     MihomoVia `json:"via,omitempty"`
	ViaNode string    `json:"viaNode,omitempty"`
	// Excluded are the fingerprints of the nodes removed by hand, which
	// refreshing does not add again; importing them again by choice
	// takes them off.
	Excluded []string `json:"excluded,omitempty"`

	// UpdatedAt is the last refresh that worked; TriedAt the last one;
	// Error why the last one failed, "" when it worked.
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
	TriedAt   time.Time `json:"triedAt,omitzero"`
	Error     string    `json:"error,omitempty"`
	// Usage is the subscription-userinfo header of the last refresh.
	Usage *MihomoUsage `json:"usage,omitempty"`

	extra extras
}

// MihomoUsage is a subscription's traffic and expiry, as its server says.
type MihomoUsage struct {
	Upload   int64     `json:"upload"`
	Download int64     `json:"download"`
	Total    int64     `json:"total"`
	Expire   time.Time `json:"expire,omitzero"`
}

// MihomoNode is an imported node.
type MihomoNode struct {
	// ID is the node's, which hosts keep; it never changes, even when the
	// subscription renames the node.
	ID     string `json:"id"`
	Source string `json:"source"`
	Name   string `json:"name"`
	// Type is the mihomo proxy type: ss, vmess, vless, trojan, ...
	Type string `json:"type"`
	// Fingerprint identifies the node within its source apart from its
	// name (internal/subscription.Fingerprint).
	Fingerprint string `json:"fingerprint"`
	// Proxy is the node as a mihomo proxy, without its name: the fields
	// of one entry of proxies:, credentials included.
	Proxy map[string]any `json:"proxy"`
	// Gone marks a node the last refresh no longer had: it cannot be
	// chosen, and a host using it is asked to choose another.
	Gone bool `json:"gone,omitempty"`

	extra extras
}

// MihomoSettings are the node library's settings.
type MihomoSettings struct {
	// TestURL is what testing a node's delay fetches: "" for
	// DefaultMihomoTestURL. TestTimeout is in milliseconds, 0 for 5000.
	TestURL     string `json:"testURL,omitempty"`
	TestTimeout int    `json:"testTimeout,omitempty"`
	// LocalKernel is a mihomo executable of the user's own, used instead
	// of the downloaded one: it must be the pinned version.
	LocalKernel string `json:"localKernel,omitempty"`

	extra extras
}

// DefaultMihomoTestURL is the URL a node's delay test fetches by default.
const DefaultMihomoTestURL = "https://www.gstatic.com/generate_204"

// TestURLOrDefault is the URL a node's delay test fetches.
func (s MihomoSettings) TestURLOrDefault() string {
	if s.TestURL == "" {
		return DefaultMihomoTestURL
	}
	return s.TestURL
}

// TestTimeoutOrDefault is how long a node's delay test may take.
func (s MihomoSettings) TestTimeoutOrDefault() time.Duration {
	if s.TestTimeout <= 0 {
		return 5 * time.Second
	}
	return time.Duration(s.TestTimeout) * time.Millisecond
}

type (
	mihomoStoreJSON    MihomoStore
	mihomoSourceJSON   MihomoSource
	mihomoNodeJSON     MihomoNode
	mihomoSettingsJSON MihomoSettings
)

var (
	mihomoStoreKeys    = knownKeys(reflect.TypeFor[mihomoStoreJSON]())
	mihomoSourceKeys   = knownKeys(reflect.TypeFor[mihomoSourceJSON]())
	mihomoNodeKeys     = knownKeys(reflect.TypeFor[mihomoNodeJSON]())
	mihomoSettingsKeys = knownKeys(reflect.TypeFor[mihomoSettingsJSON]())
)

func (m MihomoStore) MarshalJSON() ([]byte, error) {
	v := mihomoStoreJSON(m)
	v.Version = max(v.Version, MihomoVersion)
	if v.Sources == nil {
		v.Sources = []*MihomoSource{}
	}
	if v.Nodes == nil {
		v.Nodes = []*MihomoNode{}
	}
	return encodeObject(v, m.extra)
}

func (m *MihomoStore) UnmarshalJSON(data []byte) error {
	var v mihomoStoreJSON
	ex, err := decodeObject(data, &v, mihomoStoreKeys)
	if err != nil {
		return err
	}
	*m = MihomoStore(v)
	m.extra = ex
	return nil
}

func (s MihomoSource) MarshalJSON() ([]byte, error) {
	return encodeObject(mihomoSourceJSON(s), s.extra)
}

func (s *MihomoSource) UnmarshalJSON(data []byte) error {
	var v mihomoSourceJSON
	ex, err := decodeObject(data, &v, mihomoSourceKeys)
	if err != nil {
		return err
	}
	*s = MihomoSource(v)
	s.extra = ex
	return nil
}

func (n MihomoNode) MarshalJSON() ([]byte, error) { return encodeObject(mihomoNodeJSON(n), n.extra) }

func (n *MihomoNode) UnmarshalJSON(data []byte) error {
	var v mihomoNodeJSON
	ex, err := decodeObject(data, &v, mihomoNodeKeys)
	if err != nil {
		return err
	}
	*n = MihomoNode(v)
	n.extra = ex
	return nil
}

func (s MihomoSettings) MarshalJSON() ([]byte, error) {
	return encodeObject(mihomoSettingsJSON(s), s.extra)
}

func (s *MihomoSettings) UnmarshalJSON(data []byte) error {
	var v mihomoSettingsJSON
	ex, err := decodeObject(data, &v, mihomoSettingsKeys)
	if err != nil {
		return err
	}
	*s = MihomoSettings(v)
	s.extra = ex
	return nil
}

// NewMihomoStore is an empty node library.
func NewMihomoStore() *MihomoStore { return &MihomoStore{Version: MihomoVersion} }

func mihomoPath() string { return filepath.Join(Dir(), "mihomo.json") }

// MihomoDir is the folder of the downloaded kernel and the running
// process's work files: <config dir>/mihomo.
func MihomoDir() string { return filepath.Join(Dir(), "mihomo") }

// LoadMihomo reads mihomo.json: an empty library when there is none yet.
// A file that does not parse is copied aside first, as hosts.json is, and
// the error is a *BrokenFileError.
func LoadMihomo() (*MihomoStore, error) {
	data, err := os.ReadFile(mihomoPath())
	if os.IsNotExist(err) {
		return NewMihomoStore(), nil
	}
	if err != nil {
		return NewMihomoStore(), err
	}
	m := NewMihomoStore()
	if err := json.Unmarshal(data, m); err != nil {
		broken := mihomoPath() + ".broken-" + now().Format("20060102-150405")
		if werr := writeFileAtomic(broken, data); werr != nil {
			return NewMihomoStore(), fmt.Errorf("%s: %w", mihomoPath(), err)
		}
		return NewMihomoStore(), &BrokenFileError{Path: mihomoPath(), Copy: broken, Err: err}
	}
	return m, nil
}

// SaveMihomo writes m as mihomo.json, replacing the file at once, with
// mode 600 as writeFileAtomic makes it.
func SaveMihomo(m *MihomoStore) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(mihomoPath(), append(data, '\n'))
}

// NewMihomoSourceID and NewMihomoNodeID are the IDs of a new source and a
// new node.
func NewMihomoSourceID() string { return fmt.Sprintf("s%d", uniqueNano()) }
func NewMihomoNodeID() string   { return fmt.Sprintf("n%d", uniqueNano()) }

// Source is the source with the ID; nil for none.
func (m *MihomoStore) Source(id string) *MihomoSource {
	for _, s := range m.Sources {
		if s.ID == id {
			return s
		}
	}
	return nil
}

// Node is the node with the ID; nil for none, as for "".
func (m *MihomoStore) Node(id string) *MihomoNode {
	if id == "" {
		return nil
	}
	for _, n := range m.Nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// SourceNodes are the nodes of the source with the ID, in the library's
// order.
func (m *MihomoStore) SourceNodes(id string) []*MihomoNode {
	var out []*MihomoNode
	for _, n := range m.Nodes {
		if n.Source == id {
			out = append(out, n)
		}
	}
	return out
}

// RemoveNodes deletes the nodes with the IDs. A node of a source keeps
// following it otherwise: its fingerprint is added to the source's
// Excluded, so refreshing does not add it again.
func (m *MihomoStore) RemoveNodes(ids ...string) {
	for _, id := range ids {
		n := m.Node(id)
		if n == nil {
			continue
		}
		if s := m.Source(n.Source); s != nil && !slices.Contains(s.Excluded, n.Fingerprint) {
			s.Excluded = append(s.Excluded, n.Fingerprint)
		}
	}
	m.Nodes = slices.DeleteFunc(m.Nodes, func(n *MihomoNode) bool { return slices.Contains(ids, n.ID) })
}

// RemoveSource deletes the source with the ID and all its nodes. It
// returns the IDs of the nodes deleted.
func (m *MihomoStore) RemoveSource(id string) []string {
	var ids []string
	for _, n := range m.SourceNodes(id) {
		ids = append(ids, n.ID)
	}
	m.Nodes = slices.DeleteFunc(m.Nodes, func(n *MihomoNode) bool { return n.Source == id })
	m.Sources = slices.DeleteFunc(m.Sources, func(s *MihomoSource) bool { return s.ID == id })
	return ids
}

// Clone is a copy of n sharing nothing with it but the values of Proxy,
// which are only replaced, never changed in place.
func (n *MihomoNode) Clone() *MihomoNode {
	c := *n
	c.Proxy = maps.Clone(n.Proxy)
	c.extra = maps.Clone(n.extra)
	return &c
}

// NodeUsers are the hosts, deleted ones too, that connect through one of
// the nodes with the IDs: by their own proxy (a jump host through one is
// such a host too).
func (s *Store) NodeUsers(ids ...string) []*Host {
	var out []*Host
	for _, h := range s.Hosts {
		if h.Proxy != nil && h.Proxy.Kind == ProxyMihomo && slices.Contains(ids, h.Proxy.NodeID) {
			out = append(out, h)
		}
	}
	return out
}

// ResetNodeUsers makes the hosts that connect through one of the nodes
// with the IDs connect without a proxy, as deleting a node does. It
// returns those hosts.
func (s *Store) ResetNodeUsers(ids ...string) []*Host {
	users := s.NodeUsers(ids...)
	for _, h := range users {
		h.Proxy = nil
	}
	return users
}
