package app

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/internal/sysproxy"
	"golang.org/x/net/http/httpproxy"
)

const mihomoHTTPTimeout = 45 * time.Second

// A transport with no Proxy function goes direct. In node mode every dial,
// including on redirects, must go through that node.
func (a *App) mihomoHTTPClient(via config.MihomoVia, nodeID string) (*http.Client, error) {
	transport := &http.Transport{ForceAttemptHTTP2: true, TLSHandshakeTimeout: 10 * time.Second}
	switch via {
	case config.MihomoViaDirect:
	case config.MihomoViaSystem:
		transport.Proxy = mihomoSystemProxy()
	case config.MihomoViaNode:
		node := a.mihomo.store.Node(nodeID)
		if node == nil {
			return nil, mihomo.ErrNodeMissing
		}
		if node.Gone {
			return nil, mihomo.ErrNodeGone
		}
		dial := a.mihomoDialer()
		transport.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
			return dial(ctx, nodeID, addr, 15*time.Second)
		}
	default:
		return nil, errMihomoSystemProxy
	}
	return &http.Client{Transport: transport, Timeout: mihomoHTTPTimeout}, nil
}

func mihomoHTTPURL(text string) *url.URL {
	u, err := url.Parse(text)
	if err != nil || u.Hostname() == "" || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	return u
}

func mihomoProviderOrigin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// Keep provider approval scoped to the shown endpoints. Redirects to a
// different endpoint require a new approval, including scheme changes.
func mihomoProviderOrigins(addresses []string) map[string]string {
	origins := make(map[string]string)
	for _, address := range addresses {
		if u := mihomoHTTPURL(address); u != nil {
			origins[mihomoProviderOrigin(u)] = u.Scheme + "://" + u.Host
		}
	}
	return origins
}

var errMihomoSystemProxy = errors.New("system proxy settings could not be used")

// The environment takes precedence, including its bypass rules. The system
// backend supplies a read-only snapshot of manual desktop proxy settings.
func mihomoSystemProxy() func(*http.Request) (*url.URL, error) {
	environment := httpproxy.FromEnvironment()
	var load sync.Once
	var native mihomoDesktopProxy
	var loadErr error
	return func(r *http.Request) (*url.URL, error) {
		if (r.URL.Scheme == "https" && environment.HTTPSProxy != "") ||
			(r.URL.Scheme == "http" && environment.HTTPProxy != "") {
			return http.ProxyFromEnvironment(r)
		}
		load.Do(func() {
			snapshot, err := sysproxy.NativeBackend().Snapshot()
			if err != nil {
				// Other Linux desktops may have no supported native settings.
				if runtime.GOOS != "linux" || !errors.Is(err, sysproxy.ErrUnsupported) {
					loadErr = errMihomoSystemProxy
				}
				return
			}
			native, loadErr = readMihomoDesktopProxy(runtime.GOOS, snapshot)
		})
		if loadErr != nil {
			return nil, loadErr
		}
		if native.local && !strings.Contains(r.URL.Hostname(), ".") && net.ParseIP(r.URL.Hostname()) == nil {
			return nil, nil
		}
		proxy := httpproxy.Config{HTTPProxy: native.http, HTTPSProxy: native.https,
			NoProxy: strings.Join([]string{environment.NoProxy, native.bypass}, ",")}
		return proxy.ProxyFunc()(r.URL)
	}
}

type mihomoDesktopProxy struct {
	http, https, bypass string
	local               bool
}

// Snapshot is sysproxy's backup format. Read only the manual endpoints and
// bypass rules available in it. PAC requires a separate resolver.
func readMihomoDesktopProxy(goos string, snapshot json.RawMessage) (p mihomoDesktopProxy, err error) {
	switch goos {
	case "windows":
		var state struct {
			Enable                *uint32
			Server, Override, URL *struct{ Value string }
		}
		if json.Unmarshal(snapshot, &state) != nil || state.URL != nil && state.URL.Value != "" {
			return p, errMihomoSystemProxy
		}
		if state.Enable == nil || *state.Enable == 0 || state.Server == nil {
			return p, nil
		}
		p.http, p.https = mihomoWindowsProxyServers(state.Server.Value)
		if state.Override != nil {
			var bypass []string
			for _, host := range strings.Split(state.Override.Value, ";") {
				if strings.EqualFold(strings.TrimSpace(host), "<local>") {
					p.local = true
				} else {
					bypass = append(bypass, host)
				}
			}
			p.bypass = strings.Join(bypass, ",")
		}
	case "darwin":
		var services []struct {
			Manual [3]struct {
				Enabled    bool
				Host, Port string
			}
			PAC, Discover bool
		}
		if json.Unmarshal(snapshot, &services) != nil {
			return p, errMihomoSystemProxy
		}
		for _, service := range services {
			if service.PAC || service.Discover {
				return p, errMihomoSystemProxy
			}
			var endpoints [3]string
			for i, proxy := range service.Manual {
				if proxy.Enabled {
					endpoints[i] = net.JoinHostPort(proxy.Host, proxy.Port)
				}
			}
			p.http, p.https = mihomoManualProxies(endpoints[0], endpoints[1], endpoints[2])
			if p.http != "" || p.https != "" {
				break
			}
		}
	case "linux":
		var settings []string
		if json.Unmarshal(snapshot, &settings) != nil || len(settings) < 10 {
			return p, errMihomoSystemProxy
		}
		switch strings.Trim(settings[0], "'\"") {
		case "none":
		case "manual":
			if settings[5] == "true" {
				return p, errMihomoSystemProxy
			}
			address := func(index int) string {
				host := strings.Trim(settings[index], "'\"")
				if host == "" || settings[index+1] == "0" {
					return ""
				}
				return net.JoinHostPort(host, settings[index+1])
			}
			p.http, p.https = mihomoManualProxies(address(3), address(6), address(8))
			if settings[2] == "true" && p.http != "" {
				p.https = p.http
			}
		default:
			return p, errMihomoSystemProxy
		}
	}
	return p, nil
}

func mihomoWindowsProxyServers(servers string) (httpProxy, httpsProxy string) {
	if !strings.Contains(servers, "=") {
		return mihomoManualProxies(servers, servers, "")
	}
	byScheme := map[string]string{}
	for _, entry := range strings.Split(servers, ";") {
		if scheme, addr, ok := strings.Cut(entry, "="); ok {
			byScheme[strings.ToLower(strings.TrimSpace(scheme))] = addr
		}
	}
	return mihomoManualProxies(byScheme["http"], byScheme["https"], byScheme["socks"])
}

func mihomoManualProxies(httpAddr, httpsAddr, socksAddr string) (string, string) {
	proxy := func(addr, scheme string) string {
		addr = strings.TrimSpace(addr)
		if addr != "" && !strings.Contains(addr, "://") {
			return scheme + "://" + addr
		}
		return addr
	}
	socks := proxy(socksAddr, "socks5")
	if httpAddr == "" {
		httpAddr = socks
	}
	if httpsAddr == "" {
		httpsAddr = socks
	}
	return proxy(httpAddr, "http"), proxy(httpsAddr, "http")
}
