package appstore

import (
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func catalogFixture(t *testing.T) *Catalog {
	t.Helper()
	catalog, err := Load(os.DirFS("testdata"), "catalog", "")
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func TestBuiltinCatalog(t *testing.T) {
	catalog := catalogFixture(t)
	if catalog.App("redis") == nil {
		t.Fatal("redis missing")
	}
	for _, app := range catalog.Apps {
		if app.DefaultVersion() == "" {
			t.Errorf("%s: no default version", app.ID)
		}
	}
}

func TestLoadRejects(t *testing.T) {
	index := `{"categories":[{"key":"database","name":{"en":"D","zh-Hans":"D"}}]}`
	app := `{"id":"x","name":"X","category":"database","description":{"en":"x","zh-Hans":"x"},"homepage":"h","license":"l","icon":{"lucide":"box","color":"#000000"},"versions":[{"tag":"1"}],"params":[{"key":"PORT","type":"port","label":{"en":"P","zh-Hans":"P"}}]}`
	for name, tc := range map[string]struct{ app, compose, want string }{
		"undefined ref": {app, "image: x:${VERSION} ${PORT} ${NOPE}", "${NOPE}"},
		"unused param":  {app, "image: x:${VERSION}", "PORT is not used"},
		"bad key":       {strings.Replace(app, `"PORT"`, `"port"`, 1), "${port}", "must match"},
		"common key":    {strings.Replace(app, `"PORT"`, `"TZ"`, 1), "${TZ}", "common parameter"},
		"unknown field": {strings.Replace(app, `"name":"X"`, `"name":"X","nope":1`, 1), "${PORT}", "unknown field"},
	} {
		t.Run(name, func(t *testing.T) {
			fsys := fstest.MapFS{
				"c/index.json":     {Data: []byte(index)},
				"c/x/app.json":     {Data: []byte(tc.app)},
				"c/x/compose.yaml": {Data: []byte(tc.compose)},
			}
			_, err := Load(fsys, "c", "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
