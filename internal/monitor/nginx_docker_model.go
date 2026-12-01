package monitor

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
)

const (
	NginxDockerHTTPPort    = 8080
	NginxDockerDefaultBind = "127.0.0.1:18080"
	NginxDockerHealthPath  = "/_finallyshell_nginx_health"
	NginxDockerHealthHost  = "finallyshell-health.invalid"
	NginxDockerStaticRoot  = "/srv/finallyshell/nginx/sites"
)

// NginxDockerBinding records the identity and observed state of a managed container.
// ContainerID is the full Docker ID; ImageID is the immutable sha256 image ID.
type NginxDockerBinding struct {
	EngineID     string         `json:"engine_id"`
	DeploymentID string         `json:"deployment_id"`
	ContainerID  string         `json:"container_id"`
	ImageID      string         `json:"image_id"`
	Revision     string         `json:"revision"`
	Bind         netip.AddrPort `json:"bind"`
	Running      bool           `json:"running"`
}

var nginxDockerSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Validate checks the binding format, not whether the Docker engine still matches it.
func (b NginxDockerBinding) Validate() error {
	image, ok := strings.CutPrefix(b.ImageID, "sha256:")
	if strings.TrimSpace(b.EngineID) == "" || strings.TrimSpace(b.DeploymentID) == "" ||
		!nginxDockerSHA256.MatchString(b.ContainerID) || !ok || !nginxDockerSHA256.MatchString(image) ||
		!nginxDockerSHA256.MatchString(b.Revision) || !validNginxDockerBind(b.Bind) {
		return fmt.Errorf("invalid nginx docker binding")
	}
	return nil
}

// NginxDockerSite holds structured HTTP settings only. Disabled sites do not
// contribute to the config, but their IDs must still be unique and valid.
type NginxDockerSite struct {
	ID               string
	Enabled          bool
	NginxManagedSite NginxManagedSite
}

// NginxDockerBind parses a concrete IPv4 host bind. Every observed listener or
// published port with the same number conflicts, irrespective of its address.
func NginxDockerBind(address string, hostListeningPorts, dockerPublishedPorts []int) (netip.AddrPort, error) {
	if address == "" {
		address = NginxDockerDefaultBind
	}
	bind, err := netip.ParseAddrPort(address)
	if err != nil || !validNginxDockerBind(bind) {
		return netip.AddrPort{}, fmt.Errorf("nginx docker bind requires an explicit IPv4 address and port 1024–65535")
	}
	port := int(bind.Port())
	if slices.Contains(hostListeningPorts, port) || slices.Contains(dockerPublishedPorts, port) {
		return netip.AddrPort{}, fmt.Errorf("nginx docker host port %d is already in use", port)
	}
	return bind, nil
}

func validNginxDockerBind(bind netip.AddrPort) bool {
	addr := bind.Addr()
	return bind.Port() >= 1024 && addr.Is4() && (addr.IsGlobalUnicast() || addr.IsLoopback() || addr.IsLinkLocalUnicast())
}

const nginxDockerConfigStart = `worker_processes 1;
pid /tmp/finallyshell-nginx.pid;
error_log stderr;
events {
    worker_connections 1024;
}
http {
    access_log /dev/stdout;
    server_names_hash_bucket_size 512;
    disable_symlinks on;
    types {
        text/html html htm;
        text/css css;
        text/javascript js mjs;
        application/json json;
        image/svg+xml svg;
        image/png png;
        image/jpeg jpg jpeg;
    }
    default_type application/octet-stream;
    server {
        listen %d default_server;
        server_name %s;
        location = %s {
            default_type text/plain;
            return 200 "%s";
        }
        location / {
            return 404;
        }
    }
`

// RenderNginxDockerConfig returns the full config, the SHA-256 of its exact
// bytes, and the expected body of a fresh HTTP request to the health endpoint.
func RenderNginxDockerConfig(sites []NginxDockerSite) (config, revision, healthBody string, err error) {
	ordered := slices.Clone(sites)
	slices.SortFunc(ordered, func(a, b NginxDockerSite) int { return cmp.Compare(a.ID, b.ID) })
	seenNames := map[string]bool{NginxDockerHealthHost: true}
	var servers strings.Builder
	for i, site := range ordered {
		if !nginxFileName.MatchString(site.ID) || i > 0 && ordered[i-1].ID == site.ID {
			return "", "", "", errNginxInput
		}
		if !site.Enabled {
			continue
		}
		server, err := site.render(seenNames)
		if err != nil {
			return "", "", "", err
		}
		for line := range strings.SplitSeq(strings.TrimSuffix(server, "\n"), "\n") {
			servers.WriteString("    ")
			servers.WriteString(line)
			servers.WriteByte('\n')
		}
		if servers.Len() > SystemEditLimit {
			return "", "", "", errNginxInput
		}
	}
	servers.WriteString("}\n")
	start := func(body string) string {
		return fmt.Sprintf(nginxDockerConfigStart, NginxDockerHTTPPort, NginxDockerHealthHost, NginxDockerHealthPath, body)
	}
	// Hash the canonical config with the response body omitted. The probe
	// changes with the loaded config without depending on its own final digest.
	healthBody = fmt.Sprintf("finallyshell-nginx:%x", sha256.Sum256([]byte(start("")+servers.String())))
	config = start(healthBody) + servers.String()
	if !NginxConfigSafe(config) {
		return "", "", "", errNginxInput
	}
	return config, fmt.Sprintf("%x", sha256.Sum256([]byte(config))), healthBody, nil
}

func (site NginxDockerSite) render(seenNames map[string]bool) (string, error) {
	managed := site.NginxManagedSite
	if managed.Certificate != "" || managed.Key != "" || len(managed.Listeners) > 1 {
		return "", errNginxInput
	}
	if len(managed.Listeners) == 1 {
		listener := managed.Listeners[0]
		if listener.TLS || listener.Port != NginxDockerHTTPPort || listener.Address != "" && listener.Address != "0.0.0.0" {
			return "", errNginxInput
		}
	}
	managed.Listeners = []NginxManagedListen{{Port: NginxDockerHTTPPort}}
	managed.Names = slices.Clone(managed.Names)
	for i, name := range managed.Names {
		// Use ASCII DNS names (including punycode); Unicode case folding
		// would silently rewrite some characters as ASCII before validation.
		if strings.IndexFunc(name, func(r rune) bool { return r > unicode.MaxASCII }) >= 0 {
			return "", errNginxInput
		}
		name = strings.ToLower(name)
		if seenNames[name] {
			return "", errNginxInput
		}
		seenNames[name] = true
		managed.Names[i] = name
	}
	slices.Sort(managed.Names)
	managed.Routes = slices.Clone(managed.Routes)
	for _, route := range managed.Routes {
		if route.Path == NginxDockerHealthPath || strings.HasPrefix(route.Path, NginxDockerHealthPath+"/") {
			return "", errNginxInput
		}
		if route.Kind == "static" && route.Target != NginxDockerStaticRoot && !strings.HasPrefix(route.Target, NginxDockerStaticRoot+"/") {
			return "", errNginxInput
		}
	}
	sort.Slice(managed.Routes, func(i, j int) bool {
		a, b := managed.Routes[i], managed.Routes[j]
		return a.Path < b.Path || a.Path == b.Path && a.Exact && !b.Exact
	})
	return managed.Render()
}
