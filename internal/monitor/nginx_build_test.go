package monitor

import (
	"strings"
	"testing"
)

func TestParseNginxBuildVersion(t *testing.T) {
	for _, tc := range []struct {
		name, text, product, version string
	}{
		{"nginx distribution", "nginx version: nginx/1.26.2 (Ubuntu)\r\nbuilt with OpenSSL 3.0.2\r\n", "nginx", "1.26.2"},
		{"OpenResty", "nginx version: openresty/1.27.1.2\n", "openresty", "1.27.1.2"},
		{"Tengine", "Tengine version: Tengine/2.3.3\nnginx version: nginx/1.18.0\n", "tengine", "2.3.3"},
		{"Tengine nginx banner", "nginx version: Tengine/3.1.0 (package release)\n", "tengine", "3.1.0"},
		{"same version repeated", "nginx version: nginx/1.26.2\nnginx version: nginx/1.26.2 (Ubuntu)\n", "nginx", "1.26.2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, err := ParseNginxBuild(tc.text)
			if err != nil || build.Product != tc.product || build.Version != tc.version {
				t.Fatalf("got %q/%q, %v; want %s/%s", build.Product, build.Version, err, tc.product, tc.version)
			}
		})
	}
}

func TestParseNginxBuildInvalidVersion(t *testing.T) {
	const private = "private-build-marker"
	for _, tc := range []struct{ name, text string }{
		{"missing", "configure arguments: --with-stream"},
		{"other product", "nginx version: " + private + "/1.26.2"},
		{"too few parts", "nginx version: nginx/1.26"},
		{"too many parts", "nginx version: nginx/1.26.2.1.0"},
		{"extra suffix", "nginx version: nginx/1.26.2-" + private},
		{"embedded banner", "warning: nginx version: nginx/1.26.2"},
		{"conflicting versions", "nginx version: nginx/1.26.2\nnginx version: nginx/1.27.1"},
		{"conflicting products", "nginx version: nginx/1.26.2\nnginx version: openresty/1.26.2"},
		{"conflicting Tengine versions", "Tengine version: Tengine/2.3.3\nTengine version: Tengine/3.1.0\nnginx version: nginx/1.18.0"},
		{"conflicting Tengine base versions", "Tengine version: Tengine/2.3.3\nnginx version: nginx/1.18.0\nnginx version: nginx/1.17.3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, err := ParseNginxBuild(tc.text + "\nconfigure arguments: --with-stream")
			if err == nil || strings.Contains(err.Error(), private) {
				t.Fatalf("got error %v; want a sanitized rejection", err)
			}
			if build.Product != "" || build.Version != "" || build.Support("stream") != NginxBuildUnknown {
				t.Fatalf("invalid version yielded a build: %v", build)
			}
		})
	}
}

func TestParseNginxBuildOutputLimit(t *testing.T) {
	const prefix = "nginx version: nginx/1.26.2\nconfigure arguments: --with-stream\n"
	text := prefix + strings.Repeat(" ", procOutputLimit-len(prefix))
	if build, err := ParseNginxBuild(text[:len(text)-1]); err != nil || build.Support("stream") != NginxBuildStatic {
		t.Fatalf("under the limit got %v, %v; want static evidence", build, err)
	}
	if build, err := ParseNginxBuild(text); err == nil || build.Support("stream") != NginxBuildUnknown {
		t.Fatalf("at the limit got %v, %v; want rejection without evidence", build, err)
	}
}

func TestParseNginxBuildSupport(t *testing.T) {
	const version = "nginx version: nginx/1.27.1\r\n"
	for _, tc := range []struct {
		name, text string
		want       map[string]NginxBuildSupport
	}{
		{
			name: "whitelisted switches",
			text: "configure arguments: --with-http_ssl_module --with-http_v2_module --with-http_v3_module --with-stream=dynamic --with-mail --with-http_stub_status_module --without-http_proxy_module\r\n",
			want: map[string]NginxBuildSupport{"tls": NginxBuildStatic, "http2": NginxBuildStatic, "http3": NginxBuildStatic, "stream": NginxBuildDynamic, "mail": NginxBuildStatic, "stub_status": NginxBuildStatic, "proxy": NginxBuildDisabled},
		},
		{
			name: "top-level quoted words are recognized",
			text: `configure arguments: "--with-stream" --with-mail='dynamic' '--with-http_v2_module'`,
			want: map[string]NginxBuildSupport{"stream": NginxBuildStatic, "mail": NginxBuildDynamic, "http2": NginxBuildStatic},
		},
		{
			name: "quoted or escaped payload is not a top-level switch",
			text: `configure arguments: --with-cc-opt='-O2 --with-http_v3_module ' --with-ld-opt="a \" --with-mail b" --prefix=some\ --with-http_v2_module --add-module='x'\ --with-stream --with-http_ssl_module`,
			want: map[string]NginxBuildSupport{"tls": NginxBuildStatic},
		},
		{
			name: "partial matches and non-whitelisted switches are ignored",
			text: "configure arguments: prefix--with-http_ssl_module --with-http_v2_module_extra --with-http_v3_module=dynamic --with-streaming --with-mail=static --with-http_stub_status_module=no --with-http_proxy_module --with-http_gzip_static_module",
		},
		{
			name: "contradictory static and dynamic switches stay unknown in either order",
			text: "configure arguments: --with-stream --with-stream=dynamic --with-stream --with-mail=dynamic --with-mail --with-http_ssl_module --with-http_ssl_module",
			want: map[string]NginxBuildSupport{"tls": NginxBuildStatic},
		},
		{
			name: "separate configure rows must agree on evidence",
			text: "configure arguments: --with-stream --with-mail --with-http_ssl_module\nconfigure arguments: --with-stream=dynamic --with-http_ssl_module",
			want: map[string]NginxBuildSupport{"tls": NginxBuildStatic},
		},
		{name: "missing configure row", text: "built with --with-stream --with-http_ssl_module\na warning: configure arguments: --with-http_v2_module"},
		{name: "empty configure row", text: "configure arguments:\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, err := ParseNginxBuild(version + tc.text)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"tls", "http2", "http3", "stream", "mail", "stub_status", "proxy", "gzip_static", "--with-stream"} {
				want, ok := tc.want[name]
				if !ok {
					want = NginxBuildUnknown
				}
				if got := build.Support(name); got != want {
					t.Errorf("Support(%q) = %q, want %q", name, got, want)
				}
			}
		})
	}
}

func TestParseNginxBuildMalformedArguments(t *testing.T) {
	const private = "private-build-marker"
	for _, tc := range []struct{ name, args string }{
		{"single quote", "--with-cc-opt='" + private},
		{"double quote", `--with-cc-opt="` + private},
		{"dangling escape", private + `\`},
		{"nul", private + "\x00"},
		{"shell grouping", "--with-cc-opt=$(" + private + " --with-mail)"},
		{"nested shell grouping", `--with-cc-opt="$(printf " --with-mail ` + private + ` ")"`},
		{"nested parameter expansion", `--with-cc-opt="${value:-" --with-mail ` + private + ` "}"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, err := ParseNginxBuild("nginx version: nginx/1.26.2\nconfigure arguments: --with-http_ssl_module\nconfigure arguments: --with-stream " + tc.args + "\r\n")
			if err == nil || strings.Contains(err.Error(), private) {
				t.Fatalf("got error %v; want a sanitized rejection", err)
			}
			for _, name := range []string{"tls", "stream", "mail"} {
				if got := build.Support(name); got != NginxBuildUnknown {
					t.Errorf("Support(%q) = %q after a malformed configure row", name, got)
				}
			}
		})
	}
}

func TestNginxBuildZeroValue(t *testing.T) {
	if got := (NginxBuild{}).Support("tls"); got != NginxBuildUnknown {
		t.Errorf("zero build support = %q, want unknown", got)
	}
}
