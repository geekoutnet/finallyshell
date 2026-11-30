package monitor

import "testing"

func TestNginxOwnershipFor(t *testing.T) {
	const dir = "/www/server/panel/vhost/nginx/"
	const site = dir + "example.conf"
	tests := []struct {
		name          string
		panelVerified bool
		activeFiles   []string
		want          NginxOwnership
	}{
		{"system config includes panel site", true, []string{"/etc/nginx/nginx.conf", site}, NginxOwnershipBaoTa},
		{"nested panel fragment", true, []string{dir + "well-known/example.conf"}, NginxOwnershipBaoTa},
		{"panel not verified", false, []string{site}, NginxOwnershipUnknown},
		{"neither source of evidence", false, nil, NginxOwnershipUnknown},
		{"no configuration tree evidence", true, nil, NginxOwnershipUnknown},
		{"same filename outside the panel directory", true, []string{"/etc/nginx/conf.d/example.conf"}, NginxOwnershipUnknown},
		{"lookalike directory", true, []string{"/www/server/panel/vhost/nginx-extra/example.conf"}, NginxOwnershipUnknown},
		{"traversal out of panel directory", true, []string{dir + "../example.conf"}, NginxOwnershipUnknown},
		{"traversal within panel directory", true, []string{dir + "nested/../example.conf"}, NginxOwnershipUnknown},
		{"redundant path segment", true, []string{dir + "./example.conf"}, NginxOwnershipUnknown},
		{"repeated separator", true, []string{dir + "/example.conf"}, NginxOwnershipUnknown},
		{"relative path", true, []string{"www/server/panel/vhost/nginx/example.conf"}, NginxOwnershipUnknown},
		{"directory without a file", true, []string{dir}, NginxOwnershipUnknown},
		{"configuration file with a trailing separator", true, []string{site + "/"}, NginxOwnershipUnknown},
		{"backup file", true, []string{site + ".bak"}, NginxOwnershipUnknown},
		{"nonconfiguration file", true, []string{dir + "example.log"}, NginxOwnershipUnknown},
		{"unexpanded include pattern", true, []string{dir + "*.conf"}, NginxOwnershipUnknown},
		{"invalid path byte", true, []string{dir + "example\x00.conf"}, NginxOwnershipUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NginxOwnershipFor(tt.panelVerified, tt.activeFiles); got != tt.want {
				t.Errorf("NginxOwnershipFor(%t, %q) = %q, want %q", tt.panelVerified, tt.activeFiles, got, tt.want)
			}
		})
	}
}

func TestNginxOwnershipFromSelectedConfigDump(t *testing.T) {
	const main = "/etc/nginx/nginx.conf"
	const panel = "/www/server/panel/vhost/nginx/"
	const fragment = panel + "./example.conf"
	dump := "# configuration file " + main + ":\nhttp { include " + fragment + "; }\n" +
		"# configuration file " + fragment + ":\nserver { listen 80; server_name example.test; }\n"
	tree, err := ParseNginx(dump)
	if err != nil || tree.Main != main || len(tree.Sites) != 1 || len(tree.Files) != 2 || tree.Files[1] != panel+"example.conf" {
		t.Fatalf("did not parse the included panel fixture: %v", err)
	}
	// The dump's names have been lexically normalized, not verified on disk.
	// This fixture supplies independent panel evidence and an actual include.
	if got := NginxOwnershipFor(true, tree.Files); got != NginxOwnershipBaoTa {
		t.Errorf("classified the system Nginx config with a panel fragment as %q", got)
	}
	if got := NginxOwnershipFor(false, tree.Files); got != NginxOwnershipUnknown {
		t.Errorf("classified the path alone as %q", got)
	}
}
