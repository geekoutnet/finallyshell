package monitor

import (
	"fmt"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// NginxManagedSite renders new, client-managed HTTP sites. It does not
// import existing configuration or decide whether it may be written.
type NginxManagedSite struct {
	Names            []string
	Listeners        []NginxManagedListen
	Certificate, Key string
	Routes           []NginxManagedRoute
}

type NginxManagedListen struct {
	Address string
	Port    int
	TLS     bool
}

type NginxManagedRoute struct {
	Path, Kind, Target string
	Exact, WebSocket   bool
	Headers            []NginxManagedHeader
}

// NginxManagedHeader is a literal, non-secret header written into the config.
// Validation cannot detect a secret placed under an arbitrary header name.
type NginxManagedHeader struct{ Name, Value string }

var nginxManagedLocation = regexp.MustCompile(`^/[a-zA-Z0-9_./+~-]*$`)
var nginxManagedURL = regexp.MustCompile(`^https?://[a-zA-Z0-9_./+:\[\]~-]+$`)
var nginxManagedUpstream = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,127}$`)
var nginxManagedHeaderName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,63}$`)

func (site NginxManagedSite) Render() (string, error) {
	if len(site.Names) == 0 || len(site.Names) > 30 || len(site.Listeners) == 0 || len(site.Listeners) > 8 || len(site.Routes) == 0 || len(site.Routes) > 64 {
		return "", errNginxInput
	}
	seenNames := make(map[string]bool, len(site.Names))
	for _, name := range site.Names {
		key := strings.ToLower(name)
		if !ValidSiteHost(name) || seenNames[key] {
			return "", errNginxInput
		}
		seenNames[key] = true
	}

	var out strings.Builder
	out.WriteString("server {\n")
	seenListeners := make(map[netip.AddrPort]bool, len(site.Listeners))
	var useTLS bool
	for _, listener := range site.Listeners {
		if listener.Port < 1 || listener.Port > 65535 {
			return "", errNginxInput
		}
		addr := netip.IPv4Unspecified()
		if listener.Address != "" {
			var err error
			addr, err = netip.ParseAddr(listener.Address)
			// Do not silently turn an IPv6 listen address into an IPv4 bind.
			if err != nil || addr.Zone() != "" || addr.Is4In6() {
				return "", errNginxInput
			}
		}
		binding := netip.AddrPortFrom(addr, uint16(listener.Port))
		if seenListeners[binding] {
			return "", errNginxInput
		}
		seenListeners[binding] = true
		target := binding.String()
		if listener.Address == "" {
			target = strconv.Itoa(listener.Port)
		}
		if listener.TLS {
			useTLS = true
			target += " ssl"
		}
		fmt.Fprintf(&out, "    listen %s;\n", target)
	}
	fmt.Fprintf(&out, "    server_name %s;\n", strings.Join(site.Names, " "))
	if useTLS {
		if !ValidNginxPath(site.Certificate) || !ValidNginxPath(site.Key) {
			return "", errNginxInput
		}
		fmt.Fprintf(&out, "    ssl_certificate %s;\n    ssl_certificate_key %s;\n", site.Certificate, site.Key)
	} else if site.Certificate != "" || site.Key != "" {
		return "", errNginxInput
	}

	seenRoutes := make(map[string]bool, len(site.Routes))
	for _, route := range site.Routes {
		if len(route.Path) > 1024 || !nginxManagedLocation.MatchString(route.Path) {
			return "", errNginxInput
		}
		// Match the normalized request path without changing the user's route.
		clean := path.Clean(route.Path)
		if route.Path != clean && (clean == "/" || route.Path != clean+"/") {
			return "", errNginxInput
		}
		match := route.Path
		if route.Exact {
			match = "= " + match
		}
		if seenRoutes[match] || !route.render(&out, match) {
			return "", errNginxInput
		}
		seenRoutes[match] = true
	}
	out.WriteString("}\n")
	text := out.String()
	if !NginxConfigSafe(text) {
		return "", errNginxInput
	}
	return text, nil
}

func (route NginxManagedRoute) render(out *strings.Builder, match string) bool {
	if route.Kind != "proxy" && (route.WebSocket || len(route.Headers) != 0) {
		return false
	}
	fmt.Fprintf(out, "    location %s {\n", match)
	switch route.Kind {
	case "static":
		if !ValidNginxPath(route.Target) {
			return false
		}
		fmt.Fprintf(out, "        root %s;\n        try_files $uri $uri/ =404;\n", route.Target)
	case "redirect":
		if !validNginxManagedURL(route.Target, false) {
			return false
		}
		fmt.Fprintf(out, "        return 301 %s;\n", route.Target)
	case "proxy":
		if !validNginxManagedURL(route.Target, true) || len(route.Headers) > 32 {
			return false
		}
		fmt.Fprintf(out, "        proxy_pass %s;\n", route.Target)
		out.WriteString("        proxy_set_header Host $host;\n" +
			"        proxy_set_header X-Real-IP $remote_addr;\n" +
			"        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n" +
			"        proxy_set_header X-Forwarded-Proto $scheme;\n")
		if route.WebSocket {
			out.WriteString("        proxy_http_version 1.1;\n" +
				"        proxy_set_header Upgrade $http_upgrade;\n" +
				"        proxy_set_header Connection \"upgrade\";\n")
		}
		seenHeaders := make(map[string]bool, len(route.Headers))
		for _, header := range route.Headers {
			name := strings.ToLower(header.Name)
			if seenHeaders[name] || !validNginxManagedHeader(header, name) {
				return false
			}
			seenHeaders[name] = true
			fmt.Fprintf(out, "        proxy_set_header %s \"%s\";\n", header.Name, header.Value)
		}
	default:
		return false
	}
	out.WriteString("    }\n")
	return true
}

func validNginxManagedURL(target string, proxy bool) bool {
	if len(target) > 2048 || !nginxManagedURL.MatchString(target) {
		return false
	}
	u, err := url.Parse(target)
	// HTTPS proxying needs a separately configured, authenticated upstream.
	if err != nil || u.Host == "" || u.User != nil || proxy && u.Scheme != "http" || strings.HasSuffix(u.Host, ":") {
		return false
	}
	host := u.Hostname()
	addr, ipErr := netip.ParseAddr(host)
	if strings.HasPrefix(u.Host, "[") {
		if ipErr != nil || !addr.Is6() {
			return false
		}
	} else if strings.Count(u.Host, ":") > 1 || ipErr != nil && !ValidSiteHost(host) && (!proxy || !nginxManagedUpstream.MatchString(host)) {
		return false
	}
	if u.Path != "" && !nginxManagedLocation.MatchString(u.Path) {
		return false
	}
	if port := u.Port(); port != "" {
		p, err := strconv.ParseUint(port, 10, 16)
		if err != nil || p == 0 {
			return false
		}
	}
	return true
}

func validNginxManagedHeader(header NginxManagedHeader, name string) bool {
	// An empty value suppresses the incoming header; this form only sets headers.
	if !nginxManagedHeaderName.MatchString(header.Name) || header.Value == "" || len(header.Value) > 256 {
		return false
	}
	switch name {
	case "host", "x-real-ip", "x-forwarded-for", "x-forwarded-proto", "forwarded", "upgrade", "connection",
		"authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "x-auth-key", "x-functions-key", "ocp-apim-subscription-key",
		"content-length", "transfer-encoding", "te", "trailer", "expect", "keep-alive":
		return false
	}
	for _, c := range header.Value {
		if c < ' ' || c > '~' || strings.ContainsRune(`"$\;{}#`, c) {
			return false
		}
	}
	return true
}
