package appstore

import (
	"maps"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/monitor"
	"github.com/goccy/go-yaml"
)

func TestRenderBuiltinDefaults(t *testing.T) {
	catalog, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	app := catalog.App("redis")
	value := "cash" + "$literal"
	r, err := Render(app, Install{Name: "test-redis", Values: map[string]string{"REDIS_PASSWORD": value}})
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"BIND_IP='127.0.0.1'", "CPUS='0'", "MEM_LIMIT='0'", "REDIS_PASSWORD='" + value + "'"} {
		if !strings.Contains(r.Env, line+"\n") {
			t.Error("missing expected dotenv assignment")
		}
	}
	for _, unsafe := range []string{"'", "a\r\nb", "\x00", `a\`} {
		if _, err := Render(app, Install{Name: "test-redis", Values: map[string]string{"REDIS_PASSWORD": unsafe}}); err == nil {
			t.Errorf("accepted %q", unsafe)
		}
	}
	for range 10 {
		if p := RandomPassword(20); len(p) != 20 || strings.ContainsAny(p, "+/=-_") {
			t.Errorf("invalid generated password")
		}
	}
}

func TestRenderBuiltinCatalogInstall(t *testing.T) {
	catalog, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	for _, app := range catalog.Apps {
		t.Run(app.ID, func(t *testing.T) {
			const project = "catalog-fixture"
			_, values, _ := catalogLiveFiles(t, app, project, "/srv/catalog-fixture", 28000)
			in := Install{Name: project, Server: "example.test", Values: values, GPU: app.GPU}
			for _, version := range app.Versions {
				in.Version = version.Tag
				out, err := Render(app, in)
				if err != nil {
					t.Fatalf("%s: render: %v", version.Tag, err)
				}
				want := []string{ComposeFile}
				if app.GPU {
					want = append(want, GPUFile)
				}
				if !slices.Equal(out.Compose, want) {
					t.Fatalf("%s: compose files: %v", version.Tag, out.Compose)
				}
				for name, file := range app.Files {
					if !slices.Equal(out.Files[path.Join("files", name)], file) {
						t.Errorf("%s: did not carry %s", version.Tag, name)
					}
				}
				data, err := NewInstalled(app, out, catalog.Version, "", "test-marker", time.Unix(0, 0)).Encode()
				if err != nil {
					t.Fatal(err)
				}
				info, err := ParseInstalled(data)
				if err != nil || info.ID != app.ID || info.Name != project || info.Version != version.Tag || info.GPU != app.GPU {
					t.Fatalf("%s: invalid install identity: %v", version.Tag, err)
				}
				for _, key := range out.Secrets {
					if _, ok := info.Params[key]; ok {
						t.Errorf("%s: manifest includes secret %s", version.Tag, key)
					}
				}
			}
		})
	}
}

func TestRenderBuiltinDatabaseSharing(t *testing.T) {
	catalog, err := Builtin()
	if err != nil {
		t.Fatal(err)
	}
	app := catalog.App("nextcloud")
	in := Install{Name: "nextcloud-fixture", Server: "example.test"}
	redisPassword := RandomPassword(20)
	services := func(result Rendered) map[string]struct {
		Labels    map[string]string `yaml:"labels"`
		DependsOn map[string]any    `yaml:"depends_on"`
	} {
		t.Helper()
		var doc struct {
			Services map[string]struct {
				Labels    map[string]string `yaml:"labels"`
				DependsOn map[string]any    `yaml:"depends_on"`
			} `yaml:"services"`
		}
		if err := yaml.Unmarshal(result.Files[ComposeFile], &doc); err != nil {
			t.Fatal(err)
		}
		return doc.Services
	}
	for _, test := range []struct {
		name           string
		targets        map[int]DatabaseTarget
		wantedServices []string
	}{
		{"bundled", nil, []string{"cache", "db", "nextcloud"}},
		{"redis", map[int]DatabaseTarget{1: {Kind: "redis", Host: "running-cache", Project: "redis-shared", Port: 6379, AdminPassword: redisPassword}}, []string{"db", "nextcloud"}},
		{"sql", map[int]DatabaseTarget{0: {Kind: "mariadb", Host: "running-db", Project: "sql-shared", Port: 3306}}, []string{"cache", "nextcloud"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			in.Databases = test.targets
			result, err := Render(app, in)
			if err != nil {
				t.Fatal(err)
			}
			got := services(result)
			if !slices.Equal(slices.Sorted(maps.Keys(got)), test.wantedServices) {
				t.Fatalf("services: %v", slices.Sorted(maps.Keys(got)))
			}
			for i, target := range test.targets {
				use := app.Uses[i]
				for _, service := range use.Drop {
					if _, ok := got["nextcloud"].DependsOn[service]; ok {
						t.Errorf("dependency on bundled %s was kept", service)
					}
				}
				if result.Values[use.Host] != target.Host || !slices.Contains(result.Secrets, use.Password) {
					t.Fatal("shared target or credential was not wired")
				}
				if target.Kind == "redis" && result.Values[use.Password] != target.AdminPassword {
					t.Fatal("shared Redis credential was not carried")
				}
				if target.Kind != "redis" && (!strings.HasPrefix(result.Values[use.Database], "fs_") || result.Values[use.Database] != result.Values[use.User]) {
					t.Fatal("shared SQL was not assigned a dedicated role and database")
				}
			}
			if got["nextcloud"].Labels[LabelApp] != "nextcloud" || !monitor.ValidComposeProject(result.Values["APP_NAME"]) {
				t.Fatal("rendered application identity is invalid")
			}
		})
	}
}
