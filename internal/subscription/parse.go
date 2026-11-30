package subscription

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
)

// Parse reads a downloaded subscription, a file or pasted text.
func Parse(data []byte) (*Result, error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\ufeff")))
	if len(data) == 0 || !utf8.Valid(data) {
		return nil, errors.New("empty or invalid subscription text")
	}

	if data[0] == '{' {
		var doc map[string]json.RawMessage
		if json.Unmarshal(data, &doc) == nil {
			if raw, found := doc["outbounds"]; found {
				var outbounds []json.RawMessage
				if json.Unmarshal(raw, &outbounds) != nil || outbounds == nil {
					return nil, errors.New("invalid Xray outbounds list")
				}
				return parseXray(outbounds), nil
			}
		}
	}
	if r, err := parseClash(data); r != nil || err != nil {
		return r, err
	}

	text := string(data)
	if decoded := decodeBase64(text); len(decoded) > 0 && utf8.Valid(decoded) && hasShareLinks(string(decoded)) {
		text = string(bytes.TrimPrefix(decoded, []byte("\ufeff")))
	}
	if !hasShareLinks(text) {
		return nil, errors.New("unrecognized subscription format")
	}
	r := &Result{Format: FormatLinks}
	for line := range strings.SplitSeq(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			r.Entries = append(r.Entries, parseLink(line))
		}
	}
	return r, nil
}

func parseClash(data []byte) (*Result, error) {
	var doc map[string]any
	if yaml.Unmarshal(data, &doc) != nil {
		return nil, nil
	}
	rawProxies, haveProxies := doc["proxies"]
	rawProviders, haveProviders := doc["proxy-providers"]
	if !haveProxies && !haveProviders {
		return nil, nil
	}
	proxies, validProxies := rawProxies.([]any)
	providers, validProviders := rawProviders.(map[string]any)
	if (rawProxies != nil && !validProxies) || (rawProviders != nil && !validProviders) || (!validProxies && !validProviders) {
		return nil, errors.New("invalid Clash proxies or proxy-providers")
	}
	r := &Result{Format: FormatClash}
	for _, raw := range proxies {
		proxy, ok := raw.(map[string]any)
		if !ok {
			r.Entries = append(r.Entries, &Entry{Problem: "invalid Clash proxy map"})
			continue
		}
		name, _ := proxy["name"].(string)
		proxy = maps.Clone(proxy) // YAML aliases may share a map across entries.
		delete(proxy, "name")
		r.Entries = append(r.Entries, proxyEntry(name, proxy))
	}
	for _, name := range slices.Sorted(maps.Keys(providers)) {
		provider, _ := providers[name].(map[string]any)
		kind, _ := provider["type"].(string)
		problem := "unsupported provider type"
		switch kind {
		case "file":
			problem = "unsupported file provider"
		case "http":
			raw, _ := provider["url"].(string)
			raw = strings.TrimSpace(raw)
			if u, err := url.Parse(raw); err == nil && isHTTPURL(u) {
				r.Providers = append(r.Providers, raw)
				continue
			}
			problem = "invalid provider URL"
		}
		r.Entries = append(r.Entries, &Entry{Name: name, Problem: problem})
	}
	return r, nil
}

func isHTTPURL(u *url.URL) bool {
	return (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != ""
}

func hasShareLinks(text string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if _, _, ok := splitShareLink(strings.TrimSpace(line)); ok {
			return true
		}
	}
	return false
}

func splitShareLink(line string) (scheme, body string, ok bool) {
	scheme, body, ok = strings.Cut(line, "://")
	if !ok || scheme == "" {
		return "", "", false
	}
	for i, c := range scheme {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z':
		case i > 0 && (('0' <= c && c <= '9') || c == '+' || c == '-' || c == '.'):
		default:
			return "", "", false
		}
	}
	return strings.ToLower(scheme), body, true
}

func decodeBase64(s string) []byte {
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.StdEncoding, base64.RawURLEncoding, base64.URLEncoding} {
		if data, err := enc.DecodeString(s); err == nil {
			return data
		}
	}
	return nil
}

func proxyEntry(name string, proxy map[string]any) *Entry {
	kind, _ := proxy["type"].(string)
	if kind == "" {
		return &Entry{Name: name, Problem: "missing proxy type"}
	}
	server, _ := proxy["server"].(string)
	port := proxyPort(proxy["port"])
	if strings.TrimSpace(name) == "" {
		name = kind
		if server != "" {
			name += " " + net.JoinHostPort(server, strconv.Itoa(port))
		}
	}
	fingerprint := Fingerprint(proxy)
	if fingerprint == "" {
		return &Entry{Name: name, Problem: "invalid proxy fields"}
	}
	return &Entry{Name: name, Type: kind, Server: server, Port: port, Proxy: proxy, Fingerprint: fingerprint}
}

func convertedEntry(name string, proxy map[string]any, problem string) *Entry {
	if problem == "" {
		server, _ := proxy["server"].(string)
		switch {
		case server == "", strings.ContainsAny(server, `/\@?#`), strings.ContainsFunc(server, unicode.IsSpace):
			problem = "missing or invalid server"
		case proxyPort(proxy["port"]) == 0:
			problem = "missing or invalid port"
		}
	}
	if problem != "" {
		return &Entry{Name: name, Problem: problem}
	}
	return proxyEntry(name, proxy)
}

func proxyPort(raw any) int {
	var value int
	switch n := raw.(type) {
	case int:
		value = n
	case uint64:
		if n <= 65535 {
			value = int(n)
		}
	case float64:
		if n >= 1 && n <= 65535 && n == float64(int(n)) {
			value = int(n)
		}
	case string:
		value, _ = strconv.Atoi(n)
	}
	if value <= 0 || value > 65535 {
		return 0
	}
	return value
}
