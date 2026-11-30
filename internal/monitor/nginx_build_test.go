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
			build, err := ParseNginxBuild(tc.text + "\nconfigure arguments: --with-stream --with-stream_ssl_module --with-http_gzip_static_module\n")
			if err == nil || strings.Contains(err.Error(), private) {
				t.Fatalf("got error %v; want a sanitized rejection", err)
			}
			if build.Product != "" || build.Version != "" {
				t.Fatalf("invalid version yielded a build: %v", build)
			}
			for _, name := range []string{"stream", "stream_tls", "gzip_static"} {
				if got := build.Support(name); got != NginxBuildUnknown {
					t.Errorf("Support(%q) = %q after an invalid version", name, got)
				}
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
			text: `configure arguments: "--with-stream" --with-mail='dynamic' '--with-http_v2_module'` + "\n",
			want: map[string]NginxBuildSupport{"stream": NginxBuildStatic, "mail": NginxBuildDynamic, "http2": NginxBuildStatic},
		},
		{
			name: "quoted or escaped payload is not a top-level switch",
			text: `configure arguments: --with-cc-opt='-O2 --with-http_v3_module ' --with-ld-opt="a \" --with-mail b" --prefix=some\ --with-http_v2_module --add-module='x'\ --with-stream --with-http_ssl_module` + "\n",
			want: map[string]NginxBuildSupport{"tls": NginxBuildStatic},
		},
		{
			name: "partial matches and non-whitelisted switches are ignored",
			text: "configure arguments: prefix--with-http_ssl_module --with-http_v2_module_extra --with-http_v3_module=dynamic --with-streaming --with-mail=static --with-http_stub_status_module=no --with-http_proxy_module --with-http_gzip_static_module=dynamic\n",
		},
		{
			name: "gzip filter and precompressed files have separate switches",
			text: "configure arguments: --without-http_gzip_module --with-http_gzip_static_module\n",
			want: map[string]NginxBuildSupport{"gzip": NginxBuildDisabled, "gzip_static": NginxBuildStatic},
		},
		{
			name: "contradictory static and dynamic switches stay unknown in either order",
			text: "configure arguments: --with-stream --with-stream=dynamic --with-stream --with-mail=dynamic --with-mail --with-http_ssl_module --with-http_ssl_module\n",
			want: map[string]NginxBuildSupport{"tls": NginxBuildStatic},
		},
		{
			name: "separate configure rows must agree on evidence",
			text: "configure arguments: --with-stream --with-mail --with-http_ssl_module\nconfigure arguments: --with-stream=dynamic --with-http_ssl_module\n",
			want: map[string]NginxBuildSupport{"tls": NginxBuildStatic},
		},
		{name: "missing configure row", text: "built with --with-stream --with-http_ssl_module\na warning: configure arguments: --with-http_v2_module\n"},
		{name: "empty configure row", text: "configure arguments:\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, err := ParseNginxBuild(version + tc.text)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"tls", "http2", "http3", "stream", "mail", "stub_status", "proxy", "gzip", "gzip_static", "--with-stream"} {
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

func TestParseNginxBuildWithoutHTTP(t *testing.T) {
	const version = "nginx version: nginx/1.27.1\n"
	const moduleSwitches = "--with-http_ssl_module --with-http_v2_module --with-http_v3_module --with-http_stub_status_module"
	const otherSwitches = "--with-stream --with-mail=dynamic"
	const configure = "configure arguments: "
	for _, tc := range []struct {
		name, text string
		http       NginxBuildSupport
	}{
		{"veto before modules", configure + "--without-http " + otherSwitches + " " + moduleSwitches + "\n", NginxBuildDisabled},
		{"veto after modules", configure + moduleSwitches + " " + otherSwitches + " --without-http\n", NginxBuildDisabled},
		{"veto alone", configure + "--without-http " + otherSwitches + "\n", NginxBuildDisabled},
		{"mixed configure rows", configure + "--without-http " + otherSwitches + "\n" + configure + moduleSwitches + " " + otherSwitches + "\n", NginxBuildUnknown},
		{"matching configure rows", configure + "--without-http " + otherSwitches + "\n" + configure + moduleSwitches + " " + otherSwitches + " --without-http\n", NginxBuildDisabled},
		{"ignored lookalikes", configure + `--with-cc-opt='-O2 --without-http ' --without-http_extra ` + moduleSwitches + " " + otherSwitches + "\n", NginxBuildStatic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, err := ParseNginxBuild(version + tc.text)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"tls", "http2", "http3", "stub_status", "proxy"} {
				want := tc.http
				if name == "proxy" && want == NginxBuildStatic {
					want = NginxBuildUnknown
				}
				if got := build.Support(name); got != want {
					t.Errorf("Support(%q) = %q, want %q", name, got, want)
				}
			}
			if got := build.Support("stream"); got != NginxBuildStatic {
				t.Errorf("Support(stream) = %q, want static", got)
			}
			if got := build.Support("mail"); got != NginxBuildDynamic {
				t.Errorf("Support(mail) = %q, want dynamic", got)
			}
		})
	}
}

func TestParseNginxBuildCoreSwitches(t *testing.T) {
	const version = "nginx version: nginx/1.28.0\n"
	for _, tc := range []struct {
		name, flag string
		want       NginxBuildSupport
	}{
		{"fastcgi", "--without-http_fastcgi_module", NginxBuildDisabled},
		{"uwsgi", "--without-http_uwsgi_module", NginxBuildDisabled},
		{"scgi", "--without-http_scgi_module", NginxBuildDisabled},
		{"grpc", "--without-http_grpc_module", NginxBuildDisabled},
		{"gzip", "--without-http_gzip_module", NginxBuildDisabled},
		{"gzip_static", "--with-http_gzip_static_module", NginxBuildStatic},
		{"gunzip", "--with-http_gunzip_module", NginxBuildStatic},
		{"cache", "--without-http-cache", NginxBuildDisabled},
		{"access", "--without-http_access_module", NginxBuildDisabled},
		{"auth_basic", "--without-http_auth_basic_module", NginxBuildDisabled},
		{"auth_request", "--with-http_auth_request_module", NginxBuildStatic},
		{"realip", "--with-http_realip_module", NginxBuildStatic},
		{"limit_conn", "--without-http_limit_conn_module", NginxBuildDisabled},
		{"limit_req", "--without-http_limit_req_module", NginxBuildDisabled},
		{"flv", "--with-http_flv_module", NginxBuildStatic},
		{"mp4", "--with-http_mp4_module", NginxBuildStatic},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, args := range []struct {
				flags string
				want  NginxBuildSupport
			}{
				{tc.flag, tc.want},
				{"", NginxBuildUnknown},
				{"--without-http", NginxBuildDisabled},
				{"--without-http " + tc.flag, NginxBuildDisabled},
				{tc.flag + " --without-http", NginxBuildDisabled},
			} {
				build, err := ParseNginxBuild(version + "configure arguments: " + args.flags + "\n")
				if err != nil || build.Support(tc.name) != args.want {
					t.Errorf("with %q: Support(%q) = %q, err = %v; want %q", args.flags, tc.name, build.Support(tc.name), err, args.want)
				}
			}
		})
	}
}

func TestParseNginxBuildStreamAndMailSwitches(t *testing.T) {
	const version = "nginx version: nginx/1.28.0\n"
	const configure = "configure arguments: "
	const streamModules = "--with-stream_ssl_module --with-stream_ssl_preread_module --with-stream_realip_module"
	const mailTLS = "--with-mail_ssl_module"
	for _, tc := range []struct {
		name, args                  string
		streamTLS, mailTLS, httpTLS NginxBuildSupport
	}{
		{"static stream and dynamic mail", streamModules + " --with-stream --with-mail=dynamic " + mailTLS, NginxBuildStatic, NginxBuildDynamic, NginxBuildUnknown},
		{"dynamic stream and static mail with HTTP disabled", "--without-http --with-stream=dynamic --with-mail " + mailTLS + " " + streamModules, NginxBuildDynamic, NginxBuildStatic, NginxBuildDisabled},
		{"children without parents", streamModules + " " + mailTLS, NginxBuildUnknown, NginxBuildUnknown, NginxBuildUnknown},
		{"parents without children", "--with-stream --with-mail=dynamic", NginxBuildUnknown, NginxBuildUnknown, NginxBuildUnknown},
		{"conflicting stream parent", "--with-stream --with-stream=dynamic " + streamModules + " --with-stream --with-mail " + mailTLS, NginxBuildUnknown, NginxBuildStatic, NginxBuildUnknown},
		{"conflicting mail rows", "--with-mail " + mailTLS + "\n" + configure + "--with-mail=dynamic " + mailTLS, NginxBuildUnknown, NginxBuildUnknown, NginxBuildUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, err := ParseNginxBuild(version + configure + tc.args + "\n")
			if err != nil {
				t.Fatal(err)
			}
			for name, want := range map[string]NginxBuildSupport{"stream_tls": tc.streamTLS, "stream_ssl_preread": tc.streamTLS, "stream_realip": tc.streamTLS, "mail_tls": tc.mailTLS, "tls": tc.httpTLS} {
				if got := build.Support(name); got != want {
					t.Errorf("Support(%q) = %q, want %q", name, got, want)
				}
			}
		})
	}
}

func TestParseNginxBuildKeepsStreamAndHTTPAccessSeparate(t *testing.T) {
	const version = "nginx version: nginx/1.28.0\n"
	const configure = "configure arguments: "
	for _, tc := range []struct {
		args         string
		http, stream NginxBuildSupport
	}{
		{"--with-stream=dynamic --without-http_access_module --without-http_limit_conn_module", NginxBuildDisabled, NginxBuildUnknown},
		{"--with-stream --without-stream_access_module --without-stream_limit_conn_module", NginxBuildUnknown, NginxBuildDisabled},
		{"--without-http --with-stream --without-stream_access_module --without-stream_limit_conn_module", NginxBuildDisabled, NginxBuildDisabled},
	} {
		build, err := ParseNginxBuild(version + configure + tc.args + "\n")
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]NginxBuildSupport{"access": tc.http, "limit_conn": tc.http, "stream_access": tc.stream, "stream_limit_conn": tc.stream} {
			if got := build.Support(name); got != want {
				t.Errorf("with %q: Support(%q) = %q, want %q", tc.args, name, got, want)
			}
		}
	}
}

func TestParseNginxBuildIgnoresUnofficialSwitchesAndValues(t *testing.T) {
	const text = "nginx version: nginx/1.28.0\n" +
		`configure arguments: --with-stream --with-mail --with-stream_ssl_module=dynamic --without-stream_access_module_extra --with-mail_ssl_module=yes --with-http_fastcgi_module --without-http_grpc_module=off --without-http_cache_module --without-http_static_module --with-http_limit_conn_module --with-cc-opt='-O2 --without-http_access_module --without-http-cache' --add-dynamic-module='/vendor/--with-http_gzip_static_module'` + "\n"
	build, err := ParseNginxBuild(text)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"stream_tls", "stream_access", "mail_tls", "fastcgi", "grpc", "cache", "static", "limit_conn", "access", "gzip_static"} {
		if got := build.Support(name); got != NginxBuildUnknown {
			t.Errorf("Support(%q) = %q, want unknown", name, got)
		}
	}
}

func TestParseNginxBuildUnterminatedArguments(t *testing.T) {
	const version = "nginx version: nginx/1.26.2\r\n"
	const configure = "configure arguments: --with-http_ssl_module "
	for _, tc := range []struct{ name, before, tail string }{
		{"static prefix", "", "--with-stream"},
		{"dynamic prefix", configure + "--with-stream=dynamic\n", "--with-stream=dyna"},
		{"complete dynamic word", "", "--with-stream=dynamic"},
		{"bare CR", configure + "--with-stream\r\n", "--with-stream\r"},
		{"global veto", "", "--without-http"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, err := ParseNginxBuild(version + tc.before + configure + tc.tail)
			if err != errNginxBuildArgs {
				t.Errorf("got error %v; want fixed configure error", err)
			}
			if build.Product != "nginx" || build.Version != "1.26.2" {
				t.Errorf("got %q/%q, want nginx/1.26.2", build.Product, build.Version)
			}
			for _, name := range []string{"tls", "stream", "proxy"} {
				if got := build.Support(name); got != NginxBuildUnknown {
					t.Errorf("Support(%q) = %q after an unterminated configure row", name, got)
				}
			}
		})
	}
}

func TestParseNginxBuildTruncatedConfigureLabel(t *testing.T) {
	const complete = "nginx version: nginx/1.26.2\nconfigure arguments: --without-http --with-stream=dynamic --with-mail\n"
	for _, tc := range []struct {
		name, tail string
		truncated  bool
	}{
		{"first byte", "c", true},
		{"partial label", "configure argume", true},
		{"missing colon", "configure arguments", true},
		{"empty tail", "", false},
		{"unrelated tail", "configuration complete", false},
		{"not a strict prefix", "configure arguments pending", false},
		{"terminated prefix", "configure argume\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			build, err := ParseNginxBuild(complete + tc.tail)
			var wantErr error
			if tc.truncated {
				wantErr = errNginxBuildArgs
			}
			if err != wantErr {
				t.Errorf("got error %v, want %v", err, wantErr)
			}
			if build.Product != "nginx" || build.Version != "1.26.2" {
				t.Errorf("got %q/%q, want nginx/1.26.2", build.Product, build.Version)
			}
			for name, want := range map[string]NginxBuildSupport{"tls": NginxBuildDisabled, "stream": NginxBuildDynamic, "mail": NginxBuildStatic} {
				if tc.truncated {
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
