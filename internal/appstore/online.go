package appstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"finallyshell/internal/appstore/baota"
	"finallyshell/internal/monitor"

	"golang.org/x/net/idna"
)

// DefaultOnlineStoreURL is the directory of the disabled BaoTa preset.
const DefaultOnlineStoreURL = "https://download.bt.cn/src/dk_app/apps/"

const (
	onlineStateFile = "sources.json"
	onlineTimeout   = 30 * time.Second
)

var (
	errOnlineURL        = errors.New("expected an HTTPS directory address without credentials, query or fragment")
	errOnlineMissing    = fmt.Errorf("online source or snapshot unavailable: %w", fs.ErrNotExist)
	errOnlineSuperseded = errors.New("online source sync was superseded")
)

// OnlineSource is a configured HTTPS catalog directory.
type OnlineSource struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

// OnlineSourceView contains the last valid catalog, if any, and its update time.
// Treat the Catalog and everything reachable from it as read-only.
type OnlineSourceView struct {
	OnlineSource
	Catalog *Catalog
	Updated time.Time
}

type onlineRecord struct {
	OnlineSource
	Cache *onlineCache `json:"cache,omitempty"`
}

type onlineCache struct {
	Apps    json.RawMessage `json:"apps"`
	Tags    json.RawMessage `json:"tags,omitempty"`
	Updated time.Time       `json:"updated"`
}

type onlineEntry struct {
	onlineRecord
	catalog    *Catalog
	generation uint64
}

// OnlineSources owns the source list and read-only catalog snapshots for one
// directory. Use one opened store per directory. Its methods are safe to run
// concurrently.
type OnlineSources struct {
	dir    string
	client http.Client

	mu         sync.Mutex
	entries    []onlineEntry
	generation uint64
}

// OpenOnlineSources loads local settings and cached metadata without using the
// network. A nil transport uses the production HTTPS transport.
func OpenOnlineSources(dir string, transport http.RoundTripper) (*OnlineSources, error) {
	if dir == "" {
		return nil, fmt.Errorf("online source directory: %w", fs.ErrInvalid)
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, safeImportError("cannot locate online source directory", err)
	}
	records, err := readOnlineRecords(dir)
	if err != nil {
		return nil, err
	}
	if transport == nil {
		clientTransport := http.DefaultTransport.(*http.Transport).Clone()
		clientTransport.Proxy = nil // Environment proxy URLs may contain credentials.
		transport = clientTransport
	}
	store := &OnlineSources{dir: dir, client: http.Client{
		Transport: transport, Timeout: onlineTimeout, CheckRedirect: checkOnlineRedirect,
	}}
	seen := make(map[string]bool, len(records))
	for _, record := range records {
		u, err := normalizeOnlineURL(record.URL)
		if err != nil || record.URL != u || seen[u] {
			return nil, fmt.Errorf("invalid online source configuration: %w", baota.ErrInvalid)
		}
		seen[u] = true
		entry := onlineEntry{onlineRecord: record}
		if cache := entry.Cache; cache != nil {
			catalog, err := cache.catalog(u)
			if err != nil || cache.Updated.IsZero() {
				entry.Cache = nil
			} else {
				entry.catalog = catalog
			}
		}
		store.entries = append(store.entries, entry)
	}
	return store, nil
}

func readOnlineRecords(dir string) ([]onlineRecord, error) {
	root, err := os.OpenRoot(dir)
	if err == nil {
		defer root.Close()
		var file *os.File
		file, err = openImportFile(root, onlineStateFile)
		if err == nil {
			defer file.Close()
			var records []onlineRecord
			decoder := json.NewDecoder(file)
			if err := decoder.Decode(&records); err == nil && records != nil && decoder.Decode(new(json.RawMessage)) == io.EOF {
				return records, nil
			}
			return nil, fmt.Errorf("invalid online source configuration: %w", baota.ErrInvalid)
		}
	}
	if errors.Is(err, fs.ErrNotExist) {
		return []onlineRecord{{OnlineSource: OnlineSource{URL: DefaultOnlineStoreURL}}}, nil
	}
	return nil, safeImportError("cannot load online sources", err)
}

// List returns the sources in configuration order, including disabled sources.
// Published catalogs retain their identity until their snapshot is replaced.
func (s *OnlineSources) List() []OnlineSourceView {
	s.mu.Lock()
	defer s.mu.Unlock()
	views := make([]OnlineSourceView, 0, len(s.entries))
	for _, entry := range s.entries {
		view := OnlineSourceView{OnlineSource: entry.OnlineSource, Catalog: entry.catalog}
		if entry.Cache != nil {
			view.Updated = entry.Cache.Updated
		}
		views = append(views, view)
	}
	return views
}

// Set adds a source if previousURL is empty, or edits the source with that
// exact URL as returned by List.
func (s *OnlineSources) Set(previousURL string, source OnlineSource) error {
	canonical, err := normalizeOnlineURL(source.URL)
	if err != nil {
		return err
	}
	source.URL, source.Name = canonical, strings.TrimSpace(source.Name)
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(previousURL)
	if previousURL != "" && i == -1 {
		return errOnlineMissing
	}
	if j := s.index(source.URL); j != -1 && j != i {
		return fmt.Errorf("online source already exists: %w", baota.ErrDuplicate)
	}
	next := slices.Clone(s.entries)
	entry := onlineEntry{onlineRecord: onlineRecord{OnlineSource: source}}
	if i == -1 {
		next = append(next, entry)
	} else {
		if source.URL == previousURL {
			entry = next[i]
			if entry.Enabled != source.Enabled {
				entry.generation = 0
			}
			entry.OnlineSource = source
		}
		next[i] = entry
	}
	return s.publish(next)
}

// Delete removes the exact source URL and its cached catalog from storage.
func (s *OnlineSources) Delete(url string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(url)
	if i == -1 {
		return errOnlineMissing
	}
	return s.publish(slices.Delete(slices.Clone(s.entries), i, i+1))
}

// index and publish require s.mu.
func (s *OnlineSources) index(url string) int {
	return slices.IndexFunc(s.entries, func(entry onlineEntry) bool { return entry.URL == url })
}

func (s *OnlineSources) publish(entries []onlineEntry) error {
	// One replacement commits both the configuration and its snapshots. In
	// particular an empty list is persisted as [] after deleting every source.
	records := make([]onlineRecord, 0, len(entries))
	for _, entry := range entries {
		records = append(records, entry.onlineRecord)
	}
	if err := writeOnlineRecords(s.dir, records); err != nil {
		return safeImportError("cannot save online sources", err)
	}
	s.entries = entries
	return nil
}

func writeOnlineRecords(dir string, records []onlineRecord) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".sources-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	encoder := json.NewEncoder(file)
	encoder.SetEscapeHTML(false) // Escaping could push a cached document beyond its input limit.
	err = encoder.Encode(records)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(dir, onlineStateFile))
}

// Sync fetches metadata for one enabled source. Only a successful, current
// sync replaces its cached catalog.
func (s *OnlineSources) Sync(ctx context.Context, url string) error {
	s.mu.Lock()
	i := s.index(url)
	if i == -1 || !s.entries[i].Enabled {
		s.mu.Unlock()
		return errOnlineMissing
	}
	s.generation++
	generation := s.generation
	s.entries[i].generation = generation
	s.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, onlineTimeout)
	defer cancel()
	apps, err := s.get(ctx, url, "apps.json", baota.MaxJSONBytes)
	if err != nil {
		return err
	}
	tags, err := s.get(ctx, url, "apptags.json", baota.MaxJSONBytes)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	cache := &onlineCache{Apps: apps, Tags: tags, Updated: time.Now().UTC()}
	catalog, err := cache.catalog(url)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	i = s.index(url)
	if i == -1 || !s.entries[i].Enabled || s.entries[i].generation != generation {
		return errOnlineSuperseded
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	next := slices.Clone(s.entries)
	next[i].Cache, next[i].catalog = cache, catalog
	return s.publish(next)
}

func (cache *onlineCache) catalog(url string) (*Catalog, error) {
	var tags io.Reader
	if cache.Tags != nil {
		tags = bytes.NewReader(cache.Tags)
	}
	parsed, err := baota.ParseCatalog(bytes.NewReader(cache.Apps), tags)
	if err != nil {
		return nil, baotaLocalError("cannot read online catalog", err)
	}
	if len(parsed.Apps) == 0 && len(parsed.Diagnostics) != 0 {
		return nil, fmt.Errorf("online catalog has no valid app rows: %w", baota.ErrInvalid)
	}
	// Preserve discarded row counts and error classes for callers that display
	// diagnostics without propagating field names or values from invalid rows.
	for i := range parsed.Diagnostics {
		diagnostic := &parsed.Diagnostics[i]
		diagnostic.Err = baotaLocalError("invalid online app row", diagnostic.Err)
	}
	catalog := &Catalog{
		Baota:      &baota.LocalCatalog{Catalog: parsed},
		Source:     "online:" + url,
		onlineURL:  url,
		onlineApps: make(map[string]bool),
	}
	for _, app := range parsed.Apps {
		if baota.ValidTemplateAppName(app.Name) {
			catalog.onlineApps[app.Name] = true
		}
	}
	return catalog, nil
}

// Online reports whether c is a snapshot of an online source.
func (c *Catalog) Online() bool { return c != nil && c.onlineURL != "" }

// OnlineTemplate reports whether this snapshot contains an app with the given
// original name that can be checked for an ordinary template on demand.
func (c *Catalog) OnlineTemplate(name string) bool { return c.Online() && c.onlineApps[name] }

// OpenArchive fetches and reads the ordinary template for an original app name
// in the current snapshot of an enabled online source. The returned archive
// owns the downloaded bytes.
func (s *OnlineSources) OpenArchive(ctx context.Context, catalog *Catalog, name string) (*baota.Archive, error) {
	if !s.current(catalog) {
		return nil, errOnlineMissing
	}
	if !baota.ValidTemplateAppName(name) {
		return nil, fmt.Errorf("online template appname: %w", baota.ErrInvalid)
	}
	if !catalog.OnlineTemplate(name) {
		return nil, errOnlineMissing
	}
	data, err := s.get(ctx, catalog.onlineURL, "templates/"+name+".zip", baota.MaxArchiveBytes)
	if err != nil {
		return nil, err
	}
	archive, err := baota.OpenArchive(bytes.NewReader(data), int64(len(data)), name)
	if err != nil {
		return nil, baotaLocalError("cannot read online template ZIP", err)
	}
	if !s.current(catalog) {
		return nil, errOnlineMissing
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return archive, nil
}

func (s *OnlineSources) current(catalog *Catalog) bool {
	if !catalog.Online() {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.index(catalog.onlineURL)
	return i != -1 && s.entries[i].Enabled && s.entries[i].catalog == catalog
}

func (s *OnlineSources) get(ctx context.Context, base, resource string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+resource, nil)
	if err != nil {
		return nil, errOnlineURL
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, onlineRequestError(err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, fmt.Errorf("online resource not found: %w", fs.ErrNotExist)
	default:
		return nil, fmt.Errorf("online store returned HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, baota.ErrLimit
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(data)) > limit {
		return nil, baota.ErrLimit
	}
	if err != nil {
		return nil, onlineRequestError(err)
	}
	return data, nil
}

func onlineRequestError(err error) error {
	if errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
		return context.DeadlineExceeded
	}
	return errors.New("online store request failed")
}

func checkOnlineRedirect(req *http.Request, via []*http.Request) error {
	host, err := onlineAuthority(req.URL)
	origin, originErr := onlineAuthority(via[0].URL)
	if len(via) >= 10 || err != nil || originErr != nil || host != origin {
		return errors.New("online store redirect rejected")
	}
	req.Header.Del("Referer")
	return nil
}

func normalizeOnlineURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || strings.Contains(raw, "#") {
		return "", errOnlineURL
	}
	u.Host, err = onlineAuthority(u)
	if err != nil {
		return "", err
	}
	u.Path, u.RawPath = strings.TrimSuffix(path.Clean("/"+u.Path), "/")+"/", ""
	return u.String(), nil
}

func onlineAuthority(u *url.URL) (string, error) {
	if u.Scheme != "https" || u.Opaque != "" || u.User != nil || u.ForceQuery || u.RawQuery != "" ||
		u.Fragment != "" || strings.Contains(u.Path, `\`) || strings.ContainsFunc(u.Path, unicode.IsControl) ||
		strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") || strings.HasSuffix(u.Host, ":") {
		return "", errOnlineURL
	}
	host := u.Hostname()
	if strings.HasPrefix(u.Host, "[") {
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is6() || ip.Zone() != "" {
			return "", errOnlineURL
		}
		host = ip.String()
	} else {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil || strings.ContainsAny(ascii, "[]:") || !monitor.ValidDockerRegistry(strings.TrimSuffix(ascii, ".")) {
			return "", errOnlineURL
		}
		host = strings.ToLower(ascii)
	}
	if port := u.Port(); port != "" {
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 {
			return "", errOnlineURL
		}
		if number != 443 {
			return net.JoinHostPort(host, strconv.FormatUint(number, 10)), nil
		}
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]", nil
	}
	return host, nil
}
