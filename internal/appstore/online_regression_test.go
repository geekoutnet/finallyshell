package appstore

import (
	"errors"
	"net/http"
	"testing"

	"finallyshell/internal/appstore/baota"
)

func TestOnlineRejectsOnlyInvalidRows(t *testing.T) {
	apps := onlineTestApps
	transport := func(req *http.Request) (*http.Response, error) { return onlineTestMetadata(t, req, apps) }
	sources := onlineTestOpen(t, t.TempDir(), transport)
	onlineTestAdd(t, sources)
	first := onlineTestCatalog(t, sources)
	apps = `[{"appname":"broken","appstatus":1}]`
	if err := sources.Sync(t.Context(), onlineTestURL); !errors.Is(err, baota.ErrInvalid) {
		t.Fatalf("catalog with no valid rows: %v", err)
	}
	if got := onlineTestView(t, sources, onlineTestURL).Catalog; got != first {
		t.Fatal("invalid rows erased the last successful catalog")
	}
	apps = `[]`
	if got := onlineTestCatalog(t, sources); got == first || len(got.Baota.Catalog.Apps) != 0 {
		t.Fatal("a valid, explicitly empty catalog did not replace the old catalog")
	}
}
