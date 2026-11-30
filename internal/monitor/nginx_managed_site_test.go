package monitor

import (
	"errors"
	"strings"
	"testing"
)

func managedNginxSite() NginxManagedSite {
	return NginxManagedSite{
		Names:       []string{"example.test", "www.example.test"},
		Listeners:   []NginxManagedListen{{Port: 8080}, {Address: "::1", Port: 8443, TLS: true}},
		Certificate: "/etc/ssl/site/fullchain.pem",
		Key:         "/etc/ssl/site/privkey.pem",
		Routes: []NginxManagedRoute{
			{Path: "/old", Kind: "redirect", Exact: true, Target: "https://www.example.test/new"},
			{Path: "/api/", Kind: "proxy", Target: "http://127.0.0.1:9000/api/", WebSocket: true, Headers: []NginxManagedHeader{{Name: "X-App", Value: "first choice"}}},
			{Path: "/", Kind: "static", Target: "/srv/example"},
		},
	}
}

func TestNginxManagedSiteRendersRoutes(t *testing.T) {
	body, err := managedNginxSite().Render()
	if err != nil {
		t.Fatal(err)
	}
	want := "server {\n" +
		"    listen 8080;\n" +
		"    listen [::1]:8443 ssl;\n" +
		"    server_name example.test www.example.test;\n" +
		"    ssl_certificate /etc/ssl/site/fullchain.pem;\n" +
		"    ssl_certificate_key /etc/ssl/site/privkey.pem;\n" +
		"    location = /old {\n" +
		"        return 301 https://www.example.test/new;\n" +
		"    }\n" +
		"    location /api/ {\n" +
		"        proxy_pass http://127.0.0.1:9000/api/;\n" +
		"        proxy_set_header Host $host;\n" +
		"        proxy_set_header X-Real-IP $remote_addr;\n" +
		"        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;\n" +
		"        proxy_set_header X-Forwarded-Proto $scheme;\n" +
		"        proxy_http_version 1.1;\n" +
		"        proxy_set_header Upgrade $http_upgrade;\n" +
		"        proxy_set_header Connection \"upgrade\";\n" +
		"        proxy_set_header X-App \"first choice\";\n" +
		"    }\n" +
		"    location / {\n" +
		"        root /srv/example;\n" +
		"        try_files $uri $uri/ =404;\n" +
		"    }\n" +
		"}\n"
	if body != want {
		t.Fatalf("rendered config:\n%s\nwant:\n%s", body, want)
	}
	if tree, err := ParseNginx("# configuration file /etc/nginx/nginx.conf:\nhttp {\n" + body + "}\n"); err != nil || len(tree.Sites) != 1 {
		t.Fatalf("generated config did not parse into one site: %v, %+v", err, tree.Sites)
	}
}

func TestNginxManagedSiteRejectsInvalidInput(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*NginxManagedSite)
	}{
		{"no names", func(s *NginxManagedSite) { s.Names = nil }},
		{"duplicate name", func(s *NginxManagedSite) { s.Names[1] = "EXAMPLE.TEST" }},
		{"broken listener", func(s *NginxManagedSite) { s.Listeners[0].Port = 65536 }},
		{"duplicate listener", func(s *NginxManagedSite) { s.Listeners = append(s.Listeners, s.Listeners[0]) }},
		{"duplicate default listener", func(s *NginxManagedSite) {
			s.Listeners = append(s.Listeners, NginxManagedListen{Address: "0.0.0.0", Port: 8080})
		}},
		{"scoped address", func(s *NginxManagedSite) { s.Listeners[1].Address = "fe80::1%eth0" }},
		{"mapped IPv6 listener", func(s *NginxManagedSite) { s.Listeners[1].Address = "::ffff:192.0.2.1" }},
		{"missing key", func(s *NginxManagedSite) { s.Key = "" }},
		{"unused certificate", func(s *NginxManagedSite) { s.Listeners[1].TLS = false }},
		{"no routes", func(s *NginxManagedSite) { s.Routes = nil }},
		{"duplicate route", func(s *NginxManagedSite) { s.Routes = append(s.Routes, s.Routes[1]) }},
		{"regular expression", func(s *NginxManagedSite) { s.Routes[1].Path = "~ /api" }},
		{"fragment in location", func(s *NginxManagedSite) { s.Routes[1].Path = "/api#one" }},
		{"dot segment in location", func(s *NginxManagedSite) { s.Routes[0].Path = "/api/../old" }},
		{"repeated slash in location", func(s *NginxManagedSite) { s.Routes[0].Path = "/api//old" }},
		{"repeated root slash in location", func(s *NginxManagedSite) { s.Routes[0].Path = "//" }},
		{"unknown kind", func(s *NginxManagedSite) { s.Routes[1].Kind = "smtp" }},
		{"path not clean", func(s *NginxManagedSite) { s.Routes[2].Target = "/srv/../other" }},
		{"credentials in URL", func(s *NginxManagedSite) { s.Routes[1].Target = "http://demo-user@example.test" }},
		{"unchecked upstream TLS", func(s *NginxManagedSite) { s.Routes[1].Target = "https://example.test/" }},
		{"query in URL", func(s *NginxManagedSite) { s.Routes[1].Target = "http://example.test/?id=1" }},
		{"fragment in URL", func(s *NginxManagedSite) { s.Routes[1].Target = "http://example.test/#here" }},
		{"ambiguous escape", func(s *NginxManagedSite) { s.Routes[1].Target = "http://example.test/a%2Fb" }},
		{"invalid upstream port", func(s *NginxManagedSite) { s.Routes[1].Target = "http://example.test:65536/" }},
		{"bracketed DNS", func(s *NginxManagedSite) { s.Routes[1].Target = "http://[example.test]/" }},
		{"bracketed IPv4", func(s *NginxManagedSite) { s.Routes[1].Target = "http://[127.0.0.1]:9000/" }},
		{"unbracketed IPv6", func(s *NginxManagedSite) { s.Routes[1].Target = "http://2001:db8::1:9000/api/" }},
		{"injected delimiter", func(s *NginxManagedSite) { s.Routes[1].Target = "http://example.test/a;b" }},
		{"WebSocket on static", func(s *NginxManagedSite) { s.Routes[2].WebSocket = true }},
		{"header on redirect", func(s *NginxManagedSite) { s.Routes[0].Headers = s.Routes[1].Headers }},
		{"override Host", func(s *NginxManagedSite) { s.Routes[1].Headers[0].Name = "HOST" }},
		{"override Expect", func(s *NginxManagedSite) { s.Routes[1].Headers[0].Name = "Expect" }},
		{"override Keep-Alive", func(s *NginxManagedSite) { s.Routes[1].Headers[0].Name = "Keep-Alive" }},
		{"credential header", func(s *NginxManagedSite) { s.Routes[1].Headers[0].Name = "Authorization" }},
		{"subscription credential header", func(s *NginxManagedSite) { s.Routes[1].Headers[0].Name = "Ocp-Apim-Subscription-Key" }},
		{"authentication key header", func(s *NginxManagedSite) { s.Routes[1].Headers[0].Name = "X-Auth-Key" }},
		{"function key header", func(s *NginxManagedSite) { s.Routes[1].Headers[0].Name = "X-Functions-Key" }},
		{"custom token header", func(s *NginxManagedSite) { s.Routes[1].Headers[0].Name = "X-Access-Token" }},
		{"duplicate header", func(s *NginxManagedSite) {
			s.Routes[1].Headers = append(s.Routes[1].Headers, NginxManagedHeader{Name: "x-app", Value: "other"})
		}},
		{"header control", func(s *NginxManagedSite) { s.Routes[1].Headers[0].Value = "one\nother" }},
		{"empty header removes existing value", func(s *NginxManagedSite) { s.Routes[1].Headers[0].Value = "" }},
		{"header variable", func(s *NginxManagedSite) { s.Routes[1].Headers[0].Value = "$arg_code" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			site := managedNginxSite()
			tt.change(&site)
			if body, err := site.Render(); body != "" || !errors.Is(err, errNginxInput) {
				t.Fatalf("invalid configuration accepted: %q, %v", body, err)
			}
		})
	}
}

func TestNginxManagedSiteRejectsUnbracketedIPv6InCompatibilityMode(t *testing.T) {
	t.Setenv("GODEBUG", "urlstrictcolons=0")
	site := managedNginxSite()
	site.Routes[1].Target = "http://2001:db8::1:9000/api/"
	if body, err := site.Render(); body != "" || !errors.Is(err, errNginxInput) {
		t.Fatalf("unbracketed IPv6 accepted: %v", err)
	}
}

func TestNginxManagedSiteKeepsBracketedIPv6Targets(t *testing.T) {
	site := managedNginxSite()
	site.Routes[0].Target = "https://[2001:db8::1]/new"
	site.Routes[1].Target = "http://[::1]:9000/api/"
	body, err := site.Render()
	if err != nil || !strings.Contains(body, "return 301 https://[2001:db8::1]/new;") || !strings.Contains(body, "proxy_pass http://[::1]:9000/api/;") {
		t.Fatalf("IPv6 route changed semantics: %v\n%s", err, body)
	}
}

func TestNginxManagedSiteKeepsLocationTypesAndProxyPath(t *testing.T) {
	site := managedNginxSite()
	site.Routes[0].Path = "/api/"
	site.Routes[1].WebSocket = false
	site.Routes[1].Target = "http://example_pool"
	site.Routes[1].Headers = nil
	body, err := site.Render()
	if err != nil || !strings.Contains(body, "location = /api/ {") || !strings.Contains(body, "location /api/ {") || !strings.Contains(body, "proxy_pass http://example_pool;") || strings.Contains(body, "$http_upgrade") {
		t.Fatalf("proxy route changed semantics: %v\n%s", err, body)
	}
}
