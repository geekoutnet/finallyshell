package monitor

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func checkNginxLogDirectives(t *testing.T, tree NginxTree, want []NginxLogDirective) {
	t.Helper()
	if got := tree.LogDirectives; !slices.Equal(got, want) {
		t.Fatalf("log directives:\n got %+v\nwant %+v", got, want)
	}
}

func checkNginxLogIncomplete(t *testing.T, tree NginxTree, want bool) {
	t.Helper()
	if got := tree.LogDirectivesIncomplete; got != want {
		t.Fatalf("LogDirectivesIncomplete = %t, want %t", got, want)
	}
}

func TestNginxLogDirectivesOrderAndSource(t *testing.T) {
	const dump = `# configuration file /etc/nginx/nginx.conf:
http {
 access_log /tmp/one;
 access_log /tmp/two;
 include site.conf;
 access_log /tmp/three;
}
error_log /tmp/main.err;
stream { server { access_log /tmp/stream; } }
mail { server { error_log stderr; } }
# configuration file /etc/nginx/snippet.conf:
# The directive starts on the next line, not on its argument line.
error_log
 /tmp/local.err warn;
# configuration file /etc/nginx/site.conf:
server {
 location /private { include snippet.conf; }
}
include snippet.conf;
`
	tree, err := ParseNginx(dump)
	if err != nil {
		t.Fatal(err)
	}
	const main = "/etc/nginx/nginx.conf"
	const snippet = "/etc/nginx/snippet.conf"
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"access_log", "/tmp/one", main, "http", 2},
		{"access_log", "/tmp/two", main, "http", 3},
		{"error_log", "/tmp/local.err", snippet, "http/server/location", 2},
		{"error_log", "/tmp/local.err", snippet, "http", 2},
		{"access_log", "/tmp/three", main, "http", 5},
		{"error_log", "/tmp/main.err", main, "main", 7},
		{"access_log", "/tmp/stream", main, "stream/server", 8},
		{"error_log", "stderr", main, "mail/server", 9},
	})
	if len(tree.Sites) != 1 || tree.Sites[0].AccessLog != "/tmp/three" || tree.Sites[0].ErrorLog != "/tmp/local.err" {
		t.Fatalf("site settings changed: %+v", tree.Sites)
	}
}

func TestNginxLogDirectivesFollowOnlyReachableFilesInIncludeOrder(t *testing.T) {
	const dump = `# configuration file /etc/nginx/nginx.conf:
http { include conf.d/*.conf; }
# configuration file /etc/nginx/conf.d/a.conf:
access_log /tmp/a;
# configuration file /etc/nginx/unreferenced.conf:
access_log /tmp/unreferenced;
# configuration file /etc/nginx/conf.d/bad.conf:
access_log /tmp/bad;
server {
# configuration file /etc/nginx/conf.d/z.conf:
access_log /tmp/z;
`
	tree, err := ParseNginx(dump)
	if err != nil || !slices.Equal(tree.Unparsed, []string{"/etc/nginx/conf.d/bad.conf"}) {
		t.Fatalf("unparsed files=%v, err=%v", tree.Unparsed, err)
	}
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"access_log", "/tmp/a", "/etc/nginx/conf.d/a.conf", "http", 1},
		{"access_log", "/tmp/z", "/etc/nginx/conf.d/z.conf", "http", 1},
	})
}

func TestNginxLogDirectivesSortEachGlobIndependently(t *testing.T) {
	const dump = `# configuration file /etc/nginx/main:
http { include z.conf; include *.conf; server {} }
# configuration file /etc/nginx/z.conf:
access_log /tmp/z;
# configuration file /etc/nginx/a.conf:
access_log /tmp/a;
`
	tree, err := ParseNginx(dump)
	if err != nil {
		t.Fatal(err)
	}
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"access_log", "/tmp/z", "/etc/nginx/z.conf", "http", 1},
		{"access_log", "/tmp/a", "/etc/nginx/a.conf", "http", 1},
		{"access_log", "/tmp/z", "/etc/nginx/z.conf", "http", 1},
	})
	if len(tree.Sites) != 1 || tree.Sites[0].AccessLog != "/tmp/a" {
		t.Fatalf("site expansion order changed: %+v", tree.Sites)
	}
}

func TestNginxLogDirectivesIgnoreDataBlocks(t *testing.T) {
	const dump = `# configuration file /etc/nginx/nginx.conf:
http {
 map $host $target { access_log /tmp/map; include entries; }
 geo $near { include entries; }
 types { access_log txt; }
 upstream api { include entries; }
 custom_data { server { include entries; } }
 server {
  location / {
   if ($arg_debug) { access_log /tmp/conditional; }
   limit_except GET { include location-access; }
  }
 }
}
# configuration file /etc/nginx/entries:
error_log /tmp/not-a-log;
# configuration file /etc/nginx/location-access:
access_log /tmp/limited;
`
	tree, err := ParseNginx(dump)
	if err != nil {
		t.Fatal(err)
	}
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"access_log", "/tmp/conditional", "/etc/nginx/nginx.conf", "http/server/location/if", 9},
		{"access_log", "/tmp/limited", "/etc/nginx/location-access", "http/server/location/limit_except", 1},
	})
}

func TestNginxLogDirectivesRespectDirectiveScope(t *testing.T) {
	const dump = `# configuration file /etc/nginx/nginx.conf:
access_log /tmp/main-access;
http {
 server {
  if ($arg_debug) { access_log /tmp/server-if; }
  location / {
   if ($arg_debug) { error_log /tmp/location-if; }
   limit_except GET { error_log /tmp/limit; }
  }
 }
}
stream { error_log /tmp/stream; server { access_log /tmp/stream-access; } }
mail { access_log /tmp/mail-access; server { error_log /tmp/mail-error; } }
`
	tree, err := ParseNginx(dump)
	if err != nil {
		t.Fatal(err)
	}
	const file = "/etc/nginx/nginx.conf"
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"error_log", "/tmp/stream", file, "stream", 11},
		{"access_log", "/tmp/stream-access", file, "stream/server", 11},
		{"error_log", "/tmp/mail-error", file, "mail/server", 12},
	})
}

func TestNginxLogDirectivesKeepTargets(t *testing.T) {
	const dump = `# configuration file /etc/nginx/nginx.conf:
http {
 server {}
 server {
  access_log off;
  access_log /logs/${host}.log combined;
  access_log syslog:server=unix:/dev/log,severity=info combined;
  access_log logs/access.log combined;
  access_log "logs/with space.log" combined;
  location /private {
   error_log stderr warn;
  }
 }
}
`
	tree, err := ParseNginx(dump)
	if err != nil {
		t.Fatal(err)
	}
	const main = "/etc/nginx/nginx.conf"
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"access_log", "off", main, "http/server", 4},
		{"access_log", "/logs/${host}.log", main, "http/server", 5},
		{"access_log", "syslog:server=unix:/dev/log,severity=info", main, "http/server", 6},
		{"access_log", "logs/access.log", main, "http/server", 7},
		{"access_log", "logs/with space.log", main, "http/server", 8},
		{"error_log", "stderr", main, "http/server/location", 10},
	})
	if len(tree.Sites) != 2 || tree.Sites[0].AccessLog != "logs/access.log" || tree.Sites[0].ErrorLog != "logs/error.log" || tree.Sites[1].ErrorLog != "logs/error.log" {
		t.Fatalf("site defaults or location inheritance changed: %+v", tree.Sites)
	}
}

func TestNginxLogDirectivesSkipIncludeCycleAcrossBlocks(t *testing.T) {
	const dump = `# configuration file /etc/nginx/nginx.conf:
stream {
 include a.conf;
 access_log /tmp/after;
}
# configuration file /etc/nginx/a.conf:
server {
 error_log /tmp/a;
 include b.conf;
}
# configuration file /etc/nginx/b.conf:
include a.conf;
error_log /tmp/b;
`
	tree, err := ParseNginx(dump)
	if err != nil {
		t.Fatal(err)
	}
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"error_log", "/tmp/a", "/etc/nginx/a.conf", "stream/server", 2},
		{"error_log", "/tmp/b", "/etc/nginx/b.conf", "stream/server", 2},
		{"access_log", "/tmp/after", "/etc/nginx/nginx.conf", "stream", 3},
	})
	checkNginxLogIncomplete(t, tree, true)
}

func TestNginxLogDirectivesLimitIncludeDepth(t *testing.T) {
	var dump strings.Builder
	dump.WriteString("# configuration file /etc/nginx/nginx.conf:\nstream { include 1.conf; access_log /tmp/after; }\n")
	for i := 1; i <= 33; i++ {
		fmt.Fprintf(&dump, "# configuration file /etc/nginx/%d.conf:\n", i)
		if i >= 32 {
			fmt.Fprintf(&dump, "access_log /tmp/%d;\n", i)
		}
		if i < 33 {
			fmt.Fprintf(&dump, "include %d.conf;\n", i+1)
		}
	}
	tree, err := ParseNginx(dump.String())
	if err != nil {
		t.Fatal(err)
	}
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"access_log", "/tmp/32", "/etc/nginx/32.conf", "stream", 1},
		{"access_log", "/tmp/after", "/etc/nginx/nginx.conf", "stream", 1},
	})
	checkNginxLogIncomplete(t, tree, true)
}

func TestNginxLogDirectivesLimitExpandedBlockDepth(t *testing.T) {
	const main = "/etc/nginx/main"
	const depth = nginxMaxBlockDepth / 2
	dump := "# configuration file " + main + ":\nhttp { server { " +
		strings.Repeat("location / { ", depth) + "include deep.conf;" + strings.Repeat(" }", depth) +
		" access_log /tmp/after; } }\n# configuration file /etc/nginx/deep.conf:\n" +
		strings.Repeat("location / { ", depth) + "access_log /tmp/too-deep;" + strings.Repeat(" }", depth) + "\n"
	tree, err := ParseNginx(dump)
	if err != nil || len(tree.Sites) != 1 {
		t.Fatalf("site parsing changed: sites=%+v, err=%v", tree.Sites, err)
	}
	checkNginxLogDirectives(t, tree, []NginxLogDirective{{"access_log", "/tmp/after", main, "http/server", 1}})
	checkNginxLogIncomplete(t, tree, true)
}

func TestNginxLogDirectivesMatchHiddenFilesExplicitly(t *testing.T) {
	const dump = `# configuration file /etc/nginx/main:
http {
 include conf.d/.exact;
 include conf.d/*.conf;
 include conf.d/.*.conf;
 include conf.d/*/logs;
 include conf.d/.private/*;
}
# configuration file /etc/nginx/conf.d/.exact:
access_log /tmp/exact;
# configuration file /etc/nginx/conf.d/.hidden.conf:
access_log /tmp/hidden;
# configuration file /etc/nginx/conf.d/visible.conf:
access_log /tmp/visible;
# configuration file /etc/nginx/conf.d/.private/logs:
access_log /tmp/private;
# configuration file /etc/nginx/conf.d/.private/.extra:
access_log /tmp/extra;
# configuration file /etc/nginx/conf.d/public/logs:
access_log /tmp/public;
`
	tree, err := ParseNginx(dump)
	if err != nil {
		t.Fatal(err)
	}
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"access_log", "/tmp/exact", "/etc/nginx/conf.d/.exact", "http", 1},
		{"access_log", "/tmp/visible", "/etc/nginx/conf.d/visible.conf", "http", 1},
		{"access_log", "/tmp/hidden", "/etc/nginx/conf.d/.hidden.conf", "http", 1},
		{"access_log", "/tmp/public", "/etc/nginx/conf.d/public/logs", "http", 1},
		{"access_log", "/tmp/private", "/etc/nginx/conf.d/.private/logs", "http", 1},
	})
	checkNginxLogIncomplete(t, tree, false)
}

func TestNginxLogDirectivesGlobUnixClassNegation(t *testing.T) {
	const dump = `# configuration file /etc/nginx/main:
stream {
 include [!a].conf;
 include literal-[a!x].conf;
 include escaped-\[!a*.conf;
 include nested-[a[!x].conf;
}
# configuration file /etc/nginx/a.conf:
access_log /tmp/excluded;
# configuration file /etc/nginx/b.conf:
access_log /tmp/negation;
# configuration file /etc/nginx/!.conf:
access_log /tmp/negated-exclamation;
# configuration file /etc/nginx/literal-!.conf:
access_log /tmp/literal;
# configuration file /etc/nginx/escaped-[!a-suffix.conf:
access_log /tmp/escaped;
# configuration file /etc/nginx/nested-!.conf:
access_log /tmp/nested-literal;
`
	tree, err := ParseNginx(dump)
	if err != nil {
		t.Fatal(err)
	}
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"access_log", "/tmp/negated-exclamation", "/etc/nginx/!.conf", "stream", 1},
		{"access_log", "/tmp/negation", "/etc/nginx/b.conf", "stream", 1},
		{"access_log", "/tmp/literal", "/etc/nginx/literal-!.conf", "stream", 1},
		{"access_log", "/tmp/escaped", "/etc/nginx/escaped-[!a-suffix.conf", "stream", 1},
		{"access_log", "/tmp/nested-literal", "/etc/nginx/nested-!.conf", "stream", 1},
	})
	checkNginxLogIncomplete(t, tree, false)
}

func TestNginxLogDirectivesGlobClassesDoNotCrossSlashes(t *testing.T) {
	const main = "/etc/nginx/main"
	const dump = `# configuration file ` + main + `:
stream {
 include a[.-0]b.conf;
 access_log /tmp/middle;
 include a/b.conf;
}
# configuration file /etc/nginx/a/b.conf:
access_log /tmp/nested;
# configuration file /etc/nginx/a0b.conf:
access_log /tmp/zero;
# configuration file /etc/nginx/a.b.conf:
access_log /tmp/dot;
`
	tree, err := ParseNginx(dump)
	if err != nil {
		t.Fatal(err)
	}
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"access_log", "/tmp/dot", "/etc/nginx/a.b.conf", "stream", 1},
		{"access_log", "/tmp/zero", "/etc/nginx/a0b.conf", "stream", 1},
		{"access_log", "/tmp/middle", main, "stream", 3},
		{"access_log", "/tmp/nested", "/etc/nginx/a/b.conf", "stream", 1},
	})
	checkNginxLogIncomplete(t, tree, false)
}

func TestNginxLogDirectivesGlobRejectsParentSegments(t *testing.T) {
	const main = "/etc/nginx/main"
	const file = "/etc/nginx/logs.conf"
	for _, pattern := range []string{"*/../logs.conf", "../nginx/log*.conf"} {
		t.Run(pattern, func(t *testing.T) {
			dump := "# configuration file " + main + ":\nstream {\n include " + pattern + ";\n" +
				" access_log /tmp/middle;\n include ../nginx/logs.conf;\n include log?.conf;\n}\n" +
				"# configuration file " + file + ":\naccess_log /tmp/file;\n"
			tree, err := ParseNginx(dump)
			if err != nil {
				t.Fatal(err)
			}
			checkNginxLogDirectives(t, tree, []NginxLogDirective{
				{"access_log", "/tmp/middle", main, "stream", 3},
				{"access_log", "/tmp/file", file, "stream", 1},
				{"access_log", "/tmp/file", file, "stream", 1},
			})
			checkNginxLogIncomplete(t, tree, true)
		})
	}
}

func TestNginxLogDirectivesGlobRejectsLeadingCaret(t *testing.T) {
	const main = "/etc/nginx/main"
	const dump = `# configuration file ` + main + `:
stream {
 include [^a].conf;
 access_log /tmp/middle;
 include [!a].conf;
 include literal-[a^].conf;
 include literal-[\^a].conf;
}
# configuration file /etc/nginx/b.conf:
access_log /tmp/negation;
# configuration file /etc/nginx/literal-^.conf:
access_log /tmp/literal;
`
	tree, err := ParseNginx(dump)
	if err != nil {
		t.Fatal(err)
	}
	checkNginxLogDirectives(t, tree, []NginxLogDirective{
		{"access_log", "/tmp/middle", main, "stream", 3},
		{"access_log", "/tmp/negation", "/etc/nginx/b.conf", "stream", 1},
		{"access_log", "/tmp/literal", "/etc/nginx/literal-^.conf", "stream", 1},
		{"access_log", "/tmp/literal", "/etc/nginx/literal-^.conf", "stream", 1},
	})
	checkNginxLogIncomplete(t, tree, true)
}

func TestNginxLogDirectivesGlobUncertainClasses(t *testing.T) {
	for _, pattern := range []string{"[[:digit:]].conf", "[[=a=]].conf", "[[.a.]].conf"} {
		t.Run(pattern, func(t *testing.T) {
			const main = "/etc/nginx/main"
			dump := "# configuration file " + main + ":\nstream { include " + pattern + "; access_log /tmp/after; }\n" +
				"# configuration file /etc/nginx/1.conf:\naccess_log /tmp/not-proven;\n"
			tree, err := ParseNginx(dump)
			if err != nil {
				t.Fatal(err)
			}
			checkNginxLogDirectives(t, tree, []NginxLogDirective{{"access_log", "/tmp/after", main, "stream", 1}})
			checkNginxLogIncomplete(t, tree, true)
		})
	}
}

func TestNginxLogDirectivesGlobLocaleSensitiveNames(t *testing.T) {
	const main = "/etc/nginx/main"
	const file = "/etc/nginx/é.conf"
	for _, tc := range []struct {
		pattern    string
		incomplete bool
	}{
		{"?.conf", true},
		{"??.conf", true},
		{"*.conf", false},
	} {
		t.Run(tc.pattern, func(t *testing.T) {
			dump := "# configuration file " + main + ":\nstream { include " + tc.pattern + "; }\n" +
				"# configuration file " + file + ":\naccess_log /tmp/non-ascii;\n"
			tree, err := ParseNginx(dump)
			if err != nil {
				t.Fatal(err)
			}
			var want []NginxLogDirective
			if !tc.incomplete {
				want = []NginxLogDirective{{"access_log", "/tmp/non-ascii", file, "stream", 1}}
			}
			checkNginxLogDirectives(t, tree, want)
			checkNginxLogIncomplete(t, tree, tc.incomplete)
		})
	}
}

func TestNginxLogDirectivesReportOmittedIncludes(t *testing.T) {
	for _, tc := range []struct {
		name, include string
		incomplete    bool
	}{
		{"missing exact", "missing.conf", true},
		{"unparsed exact", "bad.conf", true},
		{"unparsed glob match", "b*.conf", true},
		{"unmatched glob", "missing*.conf", false},
		{"empty exact", "empty.conf", false},
		{"empty glob match", "e*.conf", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const main = "/etc/nginx/main"
			dump := "# configuration file " + main + ":\nstream { include " + tc.include + "; access_log /tmp/after; }\n" +
				"# configuration file /etc/nginx/bad.conf:\nserver {\n" +
				"# configuration file /etc/nginx/empty.conf:\n"
			tree, err := ParseNginx(dump)
			if err != nil || !slices.Equal(tree.Unparsed, []string{"/etc/nginx/bad.conf"}) {
				t.Fatalf("legacy parse result changed: unparsed=%v, err=%v", tree.Unparsed, err)
			}
			checkNginxLogDirectives(t, tree, []NginxLogDirective{{"access_log", "/tmp/after", main, "stream", 1}})
			checkNginxLogIncomplete(t, tree, tc.incomplete)
		})
	}
}

func TestNginxLogDirectivesBoundGlobCandidates(t *testing.T) {
	const files = 4000
	const main = "/etc/nginx/main"
	var dump strings.Builder
	dump.WriteString("# configuration file " + main + ":\nstream { access_log /tmp/before;\n")
	dump.WriteString(strings.Repeat("include absent*.conf;\n", nginxMaxExpandSteps/files+1))
	dump.WriteString("access_log /tmp/after; }\n")
	for i := range files {
		fmt.Fprintf(&dump, "# configuration file /etc/nginx/empty-%04d.conf:\n", i)
	}
	tree, err := ParseNginx(dump.String())
	if err != nil {
		t.Fatal(err)
	}
	checkNginxLogDirectives(t, tree, []NginxLogDirective{{"access_log", "/tmp/before", main, "stream", 1}})
	checkNginxLogIncomplete(t, tree, true)
}

func TestNginxLogDirectivesBoundRepeatedEmptyIncludes(t *testing.T) {
	const main = "/etc/nginx/main"
	for _, tc := range []struct {
		name        string
		count       int
		tailPresent bool
	}{
		{"one edge and one entry per directive fit", (nginxMaxExpandSteps - 4) / 3, true},
		{"matched edges and empty entries exhaust budget", nginxMaxExpandSteps / 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dump := "# configuration file " + main + ":\nstream { access_log /tmp/before;\n" +
				strings.Repeat("include empty.conf;\n", tc.count) +
				"access_log /tmp/after; }\n# configuration file /etc/nginx/empty.conf:\n"
			tree, err := ParseNginx(dump)
			if err != nil {
				t.Fatal(err)
			}
			want := []NginxLogDirective{{"access_log", "/tmp/before", main, "stream", 1}}
			if tc.tailPresent {
				want = append(want, NginxLogDirective{"access_log", "/tmp/after", main, "stream", tc.count + 2})
			}
			checkNginxLogDirectives(t, tree, want)
			checkNginxLogIncomplete(t, tree, !tc.tailPresent)
		})
	}
}

func TestNginxLogDirectivesMaintainSeparateStepBudget(t *testing.T) {
	const includes, directives = 128, 1024 // One walk fits; two exceed 200,000 nodes.
	const fragment = "# configuration file /etc/nginx/logs.conf:\n"
	dump := "# configuration file /etc/nginx/nginx.conf:\nhttp {\n" +
		strings.Repeat("include logs.conf;\n", includes) + "server { listen 8080; }\n}\n" +
		fragment + strings.Repeat("access_log /tmp/http;\n", directives)
	tree, err := ParseNginx(dump)
	if err != nil || len(tree.Sites) != 1 || tree.Sites[0].Listen[0].Port != 8080 || tree.Sites[0].AccessLog != "/tmp/http" {
		t.Fatalf("site parsing lost its expansion budget: sites=%+v, err=%v", tree.Sites, err)
	}
	if got, want := len(tree.LogDirectives), includes*directives; got != want {
		t.Fatalf("log declaration expansion did not retain its own step budget: got %d, want %d", got, want)
	}
}
