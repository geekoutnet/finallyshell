package monitor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestNginxDockerBind(t *testing.T) {
	for _, tc := range []struct {
		name, address, want string
		host, docker        []int
	}{
		{name: "default", want: "127.0.0.1:18080"},
		{name: "explicit public", address: "192.0.2.5:1024", want: "192.0.2.5:1024"},
		{name: "highest port", address: "10.0.0.2:65535", want: "10.0.0.2:65535", host: []int{65534}, docker: []int{18080}},
		{name: "different local address", address: "127.0.0.2:18080", host: []int{18080}},
		{name: "host IPv6 listener still conflicts", address: "192.0.2.5:18080", host: []int{18079, 18080}},
		{name: "Docker published port still conflicts", address: "192.0.2.5:18080", docker: []int{18079, 18080}},
		{name: "default port already published", docker: []int{18080}},
		{name: "wildcard", address: "0.0.0.0:18080"},
		{name: "broadcast", address: "255.255.255.255:18080"},
		{name: "multicast", address: "224.0.0.1:18080"},
		{name: "hostname", address: "localhost:18080"},
		{name: "IPv6", address: "[::1]:18080"},
		{name: "IPv4 mapped", address: "[::ffff:127.0.0.1]:18080"},
		{name: "no address", address: ":18080"},
		{name: "no port", address: "127.0.0.1"},
		{name: "privileged port", address: "127.0.0.1:1023"},
		{name: "port overflow", address: "127.0.0.1:65536"},
		{name: "whitespace is not a default", address: " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NginxDockerBind(tc.address, tc.host, tc.docker)
			if tc.want == "" {
				if err == nil || got.IsValid() {
					t.Fatalf("expected invalid bind, got %s, %v", got, err)
				}
			} else if err != nil || got != netip.MustParseAddrPort(tc.want) {
				t.Fatalf("got %s, %v; want %s", got, err, tc.want)
			}
		})
	}
}

func TestNginxDockerBinding(t *testing.T) {
	binding := NginxDockerBinding{
		EngineID: "daemon-id", DeploymentID: "deployment-id", ContainerID: strings.Repeat("a", 64),
		ImageID: "sha256:" + strings.Repeat("b", 64), Revision: strings.Repeat("c", 64),
		Bind: netip.MustParseAddrPort("127.0.0.1:18080"), Running: true,
	}
	if err := binding.Validate(); err != nil {
		t.Fatalf("valid binding rejected: %v", err)
	}
	wire, err := json.Marshal(binding)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(wire, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 7 || fields["engine_id"] != binding.EngineID || fields["deployment_id"] != binding.DeploymentID ||
		fields["container_id"] != binding.ContainerID || fields["image_id"] != binding.ImageID || fields["revision"] != binding.Revision ||
		fields["bind"] != binding.Bind.String() || fields["running"] != true {
		t.Fatalf("unexpected binding JSON: %s", wire)
	}
	stopped := binding
	stopped.Running = false
	if err := stopped.Validate(); err != nil {
		t.Fatalf("stopped binding rejected: %v", err)
	}
	for _, mutate := range []func(*NginxDockerBinding){
		func(b *NginxDockerBinding) { b.EngineID = "" },
		func(b *NginxDockerBinding) { b.DeploymentID = "" },
		func(b *NginxDockerBinding) { b.ContainerID = b.ContainerID[:12] },
		func(b *NginxDockerBinding) { b.ImageID = "nginx:latest" },
		func(b *NginxDockerBinding) { b.ImageID = "nginx@" + b.ImageID },
		func(b *NginxDockerBinding) { b.Revision = strings.Repeat("z", 64) },
		func(b *NginxDockerBinding) { b.Bind = netip.MustParseAddrPort("0.0.0.0:18080") },
	} {
		bad := binding
		mutate(&bad)
		if err := bad.Validate(); err == nil {
			t.Fatalf("accepted invalid binding: %#v", bad)
		}
	}
}

func nginxDockerTestSite(id, name string) NginxDockerSite {
	return NginxDockerSite{
		ID: id, Enabled: true,
		NginxManagedSite: NginxManagedSite{
			Names: []string{name},
			Routes: []NginxManagedRoute{
				{Path: "/", Kind: "static", Target: NginxDockerStaticRoot + "/" + id},
				{Path: "/api/", Kind: "proxy", Target: "http://backend:9000/api/", WebSocket: true,
					Headers: []NginxManagedHeader{{Name: "X-App-Version", Value: "1"}}},
				{Path: "/old", Exact: true, Kind: "redirect", Target: "https://new.example.com/"},
			},
		},
	}
}

func TestRenderNginxDockerConfigHealthOnly(t *testing.T) {
	config, revision, health, err := RenderNginxDockerConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{
		"events {", "http {", "listen 8080 default_server;", "server_name " + NginxDockerHealthHost + ";",
		"location = " + NginxDockerHealthPath + " {", "return 200 \"" + health + "\";", "return 404;",
	} {
		if !strings.Contains(config, fragment) {
			t.Errorf("missing %q in %s", fragment, config)
		}
	}
	if strings.Count(config, "listen ") != 1 || strings.Contains(config, "include ") || strings.Contains(config, "proxy_pass") {
		t.Fatalf("unexpected listener or external dependency: %s", config)
	}
	if hash := sha256.Sum256([]byte(config)); revision != hex.EncodeToString(hash[:]) {
		t.Fatalf("revision %q is not the digest of the complete config", revision)
	}
	token, ok := strings.CutPrefix(health, "finallyshell-nginx:")
	if decoded, decodeErr := hex.DecodeString(token); !ok || decodeErr != nil || len(decoded) != 32 || token == revision {
		t.Fatalf("invalid independent health token %q for %q", health, revision)
	}
}

func TestRenderNginxDockerConfigDeterministic(t *testing.T) {
	first := nginxDockerTestSite("1-first", "ONE.example.com")
	first.NginxManagedSite.Names = append(first.NginxManagedSite.Names, "alt.example.com")
	second := nginxDockerTestSite("2-second", "two.example.com")
	second.NginxManagedSite.Listeners = []NginxManagedListen{{Port: 8080, Address: "0.0.0.0"}}
	config, revision, health, err := RenderNginxDockerConfig([]NginxDockerSite{second, first})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(config, "listen 8080;") != 2 || strings.Count(config, "listen ") != 3 ||
		strings.Index(config, "server_name alt.example.com one.example.com;") >= strings.Index(config, "server_name two.example.com;") {
		t.Fatalf("unexpected listeners or server order: %s", config)
	}
	for _, fragment := range []string{
		"server_name alt.example.com one.example.com;", "server_name two.example.com;",
		"root " + NginxDockerStaticRoot + "/1-first;", "disable_symlinks on;",
		"proxy_pass http://backend:9000/api/;", "proxy_set_header Upgrade $http_upgrade;",
		"proxy_set_header X-App-Version \"1\";", "location = /old {", "return 301 https://new.example.com/;",
	} {
		if !strings.Contains(config, fragment) {
			t.Errorf("missing %q in %s", fragment, config)
		}
	}
	if first.NginxManagedSite.Names[0] != "ONE.example.com" || first.NginxManagedSite.Routes[0].Path != "/" {
		t.Fatal("renderer modified caller-owned fields")
	}
	slices.Reverse(first.NginxManagedSite.Names)
	slices.Reverse(first.NginxManagedSite.Routes)
	second.NginxManagedSite.Listeners = nil
	draft := NginxDockerSite{ID: "draft", NginxManagedSite: NginxManagedSite{Names: []string{"two.example.com"}}}
	got, rev, body, err := RenderNginxDockerConfig([]NginxDockerSite{draft, first, second})
	if err != nil || got != config || rev != revision || body != health {
		t.Fatalf("non-semantic changes affected rendered config: %v", err)
	}
	first.NginxManagedSite.Routes[0].Target = "https://other.example.com/"
	got, rev, body, err = RenderNginxDockerConfig([]NginxDockerSite{first, second})
	if err != nil || got == config || rev == revision || body == health || !strings.Contains(got, "return 200 \""+body+"\";") {
		t.Fatalf("route change not reflected in config, revision and HTTP probe: %v", err)
	}
}

func TestNginxDockerSiteDoesNotExposeTheLegacyRenderer(t *testing.T) {
	if _, ok := reflect.TypeFor[NginxDockerSite]().MethodByName("Render"); ok {
		t.Fatal("Docker sites must be rendered through RenderNginxDockerConfig")
	}
}

func TestRenderNginxDockerConfigRejectsConflictsAndUnsupportedOptions(t *testing.T) {
	for name, mutate := range map[string]func(*NginxDockerSite){
		"missing ID":            func(s *NginxDockerSite) { s.ID = "" },
		"unsafe ID":             func(s *NginxDockerSite) { s.ID = "../site" },
		"disabled duplicate ID": func(s *NginxDockerSite) { s.ID, s.Enabled = "other", false },
		"duplicate virtual host": func(s *NginxDockerSite) {
			s.NginxManagedSite.Names = append(s.NginxManagedSite.Names, "OTHER.example.com")
		},
		"reserved health host":  func(s *NginxDockerSite) { s.NginxManagedSite.Names[0] = strings.ToUpper(NginxDockerHealthHost) },
		"wildcard virtual host": func(s *NginxDockerSite) { s.NginxManagedSite.Names[0] = "*.example.com" },
		"Unicode virtual host":  func(s *NginxDockerSite) { s.NginxManagedSite.Names[0] = "K.example.com" },
		"reserved exact health": func(s *NginxDockerSite) {
			s.NginxManagedSite.Routes[0].Path, s.NginxManagedSite.Routes[0].Exact = NginxDockerHealthPath, true
		},
		"reserved prefix health": func(s *NginxDockerSite) { s.NginxManagedSite.Routes[0].Path = NginxDockerHealthPath + "/" },
		"other port":             func(s *NginxDockerSite) { s.NginxManagedSite.Listeners = []NginxManagedListen{{Port: 80}} },
		"extra listener": func(s *NginxDockerSite) {
			s.NginxManagedSite.Listeners = []NginxManagedListen{{Port: 8080}, {Port: 8081}}
		},
		"other listen address": func(s *NginxDockerSite) {
			s.NginxManagedSite.Listeners = []NginxManagedListen{{Port: 8080, Address: "127.0.0.1"}}
		},
		"TLS listener":          func(s *NginxDockerSite) { s.NginxManagedSite.Listeners = []NginxManagedListen{{Port: 8080, TLS: true}} },
		"TLS certificate":       func(s *NginxDockerSite) { s.NginxManagedSite.Certificate = "/cert.pem" },
		"TLS key":               func(s *NginxDockerSite) { s.NginxManagedSite.Key = "/key.pem" },
		"outside static root":   func(s *NginxDockerSite) { s.NginxManagedSite.Routes[0].Target = "/etc/nginx" },
		"lookalike static root": func(s *NginxDockerSite) { s.NginxManagedSite.Routes[0].Target = NginxDockerStaticRoot + "-other/a" },
		"static root traversal": func(s *NginxDockerSite) { s.NginxManagedSite.Routes[0].Target = NginxDockerStaticRoot + "/../other" },
		"static root injection": func(s *NginxDockerSite) {
			s.NginxManagedSite.Routes[0].Target = NginxDockerStaticRoot + "/a; listen 80;"
		},
		"raw route":       func(s *NginxDockerSite) { s.NginxManagedSite.Routes[0].Kind = "include" },
		"proxy injection": func(s *NginxDockerSite) { s.NginxManagedSite.Routes[1].Target = "http://backend; listen 80" },
		"secret header":   func(s *NginxDockerSite) { s.NginxManagedSite.Routes[1].Headers[0].Name = "Authorization" },
	} {
		t.Run(name, func(t *testing.T) {
			site := nginxDockerTestSite("test", "test.example.com")
			mutate(&site)
			config, revision, health, err := RenderNginxDockerConfig([]NginxDockerSite{site, nginxDockerTestSite("other", "other.example.com")})
			if err == nil || config != "" || revision != "" || health != "" {
				t.Fatalf("invalid input returned %q, %q, %q, %v", config, revision, health, err)
			}
		})
	}
}
