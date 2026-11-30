package appstore

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/appstore/baota"
)

const (
	onlineTestURL  = "https://mirror.test/apps/"
	onlineTestApps = `[
		{"appid":1,"appname":"demo_app","appstatus":1,"apptitle":"Synthetic App","apptype":"web"},
		{"appid":2,"appname":"../outside","appstatus":1},
		{"appid":3,"appname":"hidden","appstatus":0},
		{"appid":4,"appname":"Uppercase","appstatus":1}
	]`
	onlineTestTags    = `[{"type":"web","desc":"Synthetic category","sort":2}]`
	onlineTestCompose = "services:\n  demo:\n    image: example.test/demo:1\n"
	onlineTestRaw     = "untrusted-response-marker"
	onlineTestZIPPath = "templates/demo_app.zip"
)

type onlineTestTransport func(*http.Request) (*http.Response, error)

func (f onlineTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func onlineTestResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Header:        make(http.Header),
		ContentLength: int64(len(body)),
		Body:          io.NopCloser(strings.NewReader(body)),
	}
}

func onlineTestOpen(t *testing.T, dir string, transport onlineTestTransport) *OnlineSources {
	t.Helper()
	sources, err := OpenOnlineSources(dir, transport)
	if err != nil {
		t.Fatal(err)
	}
	return sources
}

func onlineTestSet(t *testing.T, sources *OnlineSources, previous string, source OnlineSource) {
	t.Helper()
	if err := sources.Set(previous, source); err != nil {
		t.Fatal(err)
	}
}

func onlineTestAdd(t *testing.T, sources *OnlineSources) {
	t.Helper()
	onlineTestSet(t, sources, "", OnlineSource{Name: "Mirror", URL: onlineTestURL, Enabled: true})
}

func onlineTestView(t *testing.T, sources *OnlineSources, url string) OnlineSourceView {
	t.Helper()
	for _, view := range sources.List() {
		if view.URL == url {
			return view
		}
	}
	t.Fatalf("missing online source %q", url)
	return OnlineSourceView{}
}

func onlineTestCatalog(t *testing.T, sources *OnlineSources) *Catalog {
	t.Helper()
	if err := sources.Sync(t.Context(), onlineTestURL); err != nil {
		t.Fatal(err)
	}
	catalog := onlineTestView(t, sources, onlineTestURL).Catalog
	if catalog == nil || catalog.Baota == nil {
		t.Fatal("successful sync did not publish catalog metadata")
	}
	return catalog
}

func onlineTestMetadata(t *testing.T, req *http.Request, apps string) (*http.Response, error) {
	t.Helper()
	switch req.URL.String() {
	case onlineTestURL + "apps.json":
		return onlineTestResponse(http.StatusOK, apps), nil
	case onlineTestURL + "apptags.json":
		return onlineTestResponse(http.StatusNotFound, ""), nil
	default:
		t.Errorf("unexpected request %s", req.URL)
		return nil, errors.New("unexpected request")
	}
}

func TestOnlinePresetRequiresExplicitSync(t *testing.T) {
	dir := t.TempDir()
	calls := 0
	transport := func(r *http.Request) (*http.Response, error) {
		calls++
		t.Errorf("unexpected request %s", r.URL)
		return nil, errors.New("unexpected request")
	}
	sources := onlineTestOpen(t, dir, transport)
	views := sources.List()
	if len(views) != 1 || views[0].URL != "https://download.bt.cn/src/dk_app/apps/" ||
		views[0].Enabled || views[0].Catalog != nil || !views[0].Updated.IsZero() {
		t.Fatalf("initial sources = %+v", views)
	}
	preset := views[0].OnlineSource
	if err := sources.Sync(t.Context(), preset.URL); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("disabled sync = %v", err)
	}
	preset.Enabled = true
	onlineTestSet(t, sources, preset.URL, preset)
	sources = onlineTestOpen(t, dir, transport)
	if enabled := onlineTestView(t, sources, preset.URL); !enabled.Enabled || enabled.Catalog != nil {
		t.Fatalf("reopened preset = %+v", enabled)
	}
	if err := sources.Delete(preset.URL); err != nil {
		t.Fatal(err)
	}
	if views := onlineTestOpen(t, dir, transport).List(); len(views) != 0 || calls != 0 {
		t.Fatalf("reopen after deletion = %+v, network calls = %d", views, calls)
	}
}

func TestOnlineSourceEditAndLookupUseCanonicalURL(t *testing.T) {
	sources := onlineTestOpen(t, t.TempDir(), func(*http.Request) (*http.Response, error) {
		t.Error("source edits must not make requests")
		return nil, errors.New("unexpected request")
	})
	input := OnlineSource{Name: "Mirror", URL: " HTTPS://MIRROR.TEST:443/apps ", Enabled: true}
	onlineTestSet(t, sources, "", input)
	if got := onlineTestView(t, sources, onlineTestURL); got.Name != "Mirror" || !got.Enabled {
		t.Fatalf("added source = %+v", got)
	}
	if err := sources.Set("", OnlineSource{Name: "Duplicate", URL: onlineTestURL}); err == nil {
		t.Fatal("duplicate normalized URL accepted")
	}
	if err := sources.Set(DefaultOnlineStoreURL, input); err == nil {
		t.Fatal("edit replaced another source with a duplicate URL")
	}
	missingSlash := "https://mirror.test/apps"
	for operation, err := range map[string]error{
		"edit": sources.Set(missingSlash, input), "delete": sources.Delete(missingSlash),
		"sync": sources.Sync(t.Context(), missingSlash),
	} {
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s with nonexact URL = %v", operation, err)
		}
	}
	views := sources.List()
	for i := range views {
		if views[i].URL == onlineTestURL {
			views[i].Name = "caller edit"
		}
	}
	if got := onlineTestView(t, sources, onlineTestURL).Name; got != "Mirror" {
		t.Fatalf("List changed stored name to %q", got)
	}
	if err := sources.Delete(onlineTestURL); err != nil {
		t.Fatal(err)
	}
	if views := sources.List(); len(views) != 1 || views[0].URL != DefaultOnlineStoreURL {
		t.Fatalf("remaining sources = %+v", views)
	}
}

func TestOnlineSourceRejectsUnsafeURLs(t *testing.T) {
	sources := onlineTestOpen(t, t.TempDir(), func(*http.Request) (*http.Response, error) {
		t.Error("rejected source must not make requests")
		return nil, errors.New("unexpected request")
	})
	for _, input := range []string{
		"http://mirror.test/" + onlineTestRaw,
		"https://user:" + onlineTestRaw + "@mirror.test/apps/",
		"https://mirror.test/apps/?key=" + onlineTestRaw,
		"https://mirror.test/apps/#" + onlineTestRaw,
		"https://mirror.test/%2F" + onlineTestRaw,
		"https:///" + onlineTestRaw,
		"https://127.0.0.1:443:443/" + onlineTestRaw,
		"https://[::1]:443:443/" + onlineTestRaw,
		"https://mirror.test:70000/" + onlineTestRaw,
	} {
		err := sources.Set("", OnlineSource{Name: "Unsafe", URL: input, Enabled: true})
		if err == nil || strings.Contains(err.Error(), onlineTestRaw) {
			t.Errorf("invalid URL was accepted or exposed in error: %v", err)
		}
	}
	if len(sources.List()) != 1 {
		t.Fatal("invalid URL modified the list of sources")
	}
}

func TestOnlineSyncRetainsLastGoodSnapshot(t *testing.T) {
	dir := t.TempDir()
	apps, tags := onlineTestApps, onlineTestTags
	transport := func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == onlineTestURL+"apptags.json" {
			return onlineTestResponse(http.StatusOK, tags), nil
		}
		return onlineTestMetadata(t, req, apps)
	}
	sources := onlineTestOpen(t, dir, transport)
	onlineTestAdd(t, sources)
	first := onlineTestCatalog(t, sources)
	saved := onlineTestView(t, sources, onlineTestURL)
	if !first.Online() || first.Source != "online:https://mirror.test/apps/" || saved.Updated.IsZero() {
		t.Fatalf("online metadata = %+v, updated = %v", first, saved.Updated)
	}
	metadata := first.Baota.Catalog
	if len(metadata.Apps) != 3 || len(metadata.Categories) != 1 || metadata.Categories[0].Title != "Synthetic category" {
		t.Fatalf("catalog data = %+v", metadata)
	}
	if !first.OnlineTemplate("demo_app") || first.OnlineTemplate("../outside") ||
		first.OnlineTemplate("hidden") || first.OnlineTemplate("Uppercase") || (&Catalog{}).OnlineTemplate("demo_app") {
		t.Fatal("template eligibility did not follow safe visible app names")
	}
	assertFallback := func() {
		t.Helper()
		err := sources.Sync(t.Context(), onlineTestURL)
		if !errors.Is(err, baota.ErrInvalid) || strings.Contains(err.Error(), onlineTestRaw) {
			t.Fatalf("invalid snapshot error = %v", err)
		}
		view := onlineTestView(t, sources, onlineTestURL)
		if view.Catalog != first || !view.Updated.Equal(saved.Updated) {
			t.Fatalf("failed sync replaced cached view: %+v", view)
		}
	}
	apps = onlineTestRaw
	assertFallback()
	apps, tags = `[]`, onlineTestRaw
	assertFallback()
	reopened := onlineTestView(t, onlineTestOpen(t, dir, transport), onlineTestURL)
	if reopened.Catalog == nil || len(reopened.Catalog.Baota.Catalog.Apps) != 3 ||
		reopened.Catalog.Baota.Catalog.Apps[0].Title != "Synthetic App" || !reopened.Updated.Equal(saved.Updated) {
		t.Fatalf("reopened cache = %+v", reopened)
	}
}

func TestOnlineCachePreservesMetadataWithinDownloadLimit(t *testing.T) {
	dir := t.TempDir()
	apps := `[{"appid":1,"appname":"demo_app","appstatus":1,"appdesc":"` +
		strings.Repeat("<", baota.MaxJSONBytes/4) + `"}]`
	calls := 0
	transport := func(req *http.Request) (*http.Response, error) {
		calls++
		return onlineTestMetadata(t, req, apps)
	}
	sources := onlineTestOpen(t, dir, transport)
	onlineTestAdd(t, sources)
	first := onlineTestCatalog(t, sources)
	reopened := onlineTestView(t, onlineTestOpen(t, dir, transport), onlineTestURL).Catalog
	if calls != 2 || reopened == nil || reopened.Baota.Catalog.Apps[0].Description != first.Baota.Catalog.Apps[0].Description {
		t.Fatalf("metadata did not survive reopening, network calls = %d", calls)
	}
}

func TestOnlineOpenRejectsTrailingConfigurationData(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, onlineStateFile), []byte("[] "+onlineTestRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := OpenOnlineSources(dir, onlineTestTransport(func(*http.Request) (*http.Response, error) {
		t.Error("loading configuration must not make requests")
		return nil, errors.New("unexpected request")
	}))
	if !errors.Is(err, baota.ErrInvalid) || strings.Contains(err.Error(), onlineTestRaw) {
		t.Fatalf("invalid configuration error = %v", err)
	}
}

func TestOnlineFailedSaveDoesNotPublish(t *testing.T) {
	dir := t.TempDir()
	transport := func(req *http.Request) (*http.Response, error) {
		return onlineTestMetadata(t, req, onlineTestApps)
	}
	sources := onlineTestOpen(t, dir, transport)
	config := filepath.Join(dir, onlineStateFile)
	if err := os.Mkdir(config, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := sources.Set("", OnlineSource{Name: "Mirror", URL: onlineTestURL, Enabled: true}); err == nil {
		t.Fatal("saved source over a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || len(sources.List()) != 1 {
		t.Fatalf("failed save left files or sources: %v, %v, %+v", entries, err, sources.List())
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	onlineTestAdd(t, sources)
	onlineTestView(t, onlineTestOpen(t, dir, transport), onlineTestURL)
}

func TestOnlineSourceEditsInvalidateOnlyChangedAssociation(t *testing.T) {
	dir := t.TempDir()
	transport := func(req *http.Request) (*http.Response, error) {
		return onlineTestMetadata(t, req, onlineTestApps)
	}
	sources := onlineTestOpen(t, dir, transport)
	onlineTestAdd(t, sources)
	catalog := onlineTestCatalog(t, sources)
	source := OnlineSource{Name: "Renamed", URL: onlineTestURL, Enabled: false}
	onlineTestSet(t, sources, onlineTestURL, source)
	if got := onlineTestView(t, sources, onlineTestURL); got.Catalog != catalog || got.Enabled || got.Name != "Renamed" {
		t.Fatalf("rename and disable = %+v", got)
	}
	if catalog.Baota.Catalog.Apps[0].Title != "Synthetic App" || !catalog.OnlineTemplate("demo_app") {
		t.Fatal("source edit modified an already published snapshot")
	}
	if _, err := sources.OpenArchive(t.Context(), catalog, "demo_app"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("archive from disabled source = %v", err)
	}
	sources = onlineTestOpen(t, dir, transport)
	got := onlineTestView(t, sources, onlineTestURL)
	if got.Catalog == nil || got.Enabled || got.Name != "Renamed" || got.Updated.IsZero() {
		t.Fatalf("reopened disabled cache = %+v", got)
	}
	source.URL, source.Enabled = "https://other.test/apps/", true
	onlineTestSet(t, sources, onlineTestURL, source)
	if got := onlineTestView(t, sources, source.URL); got.Catalog != nil || !got.Updated.IsZero() {
		t.Fatalf("URL edit retained cache: %+v", got)
	}
	onlineTestAdd(t, sources)
	if got := onlineTestView(t, sources, onlineTestURL); got.Catalog != nil {
		t.Fatalf("re-added URL revived old snapshot: %+v", got)
	}
	catalog = onlineTestCatalog(t, sources)
	if err := sources.Delete(onlineTestURL); err != nil {
		t.Fatal(err)
	}
	sources = onlineTestOpen(t, dir, transport)
	onlineTestAdd(t, sources)
	if got := onlineTestView(t, sources, onlineTestURL); got.Catalog != nil || !got.Updated.IsZero() {
		t.Fatalf("deleted URL revived old snapshot: %+v", got)
	}
	if _, err := sources.OpenArchive(t.Context(), catalog, "demo_app"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("archive from deleted snapshot = %v", err)
	}
}

func TestOnlineArchiveIsDiscardedIfSourceIsRemovedDuringRead(t *testing.T) {
	data := baotaTestZIP(t, "", "", baotaTestMember{"demo_app/docker-compose.yml", onlineTestCompose})
	var sources *OnlineSources
	transport := func(req *http.Request) (*http.Response, error) {
		if req.URL.String() == onlineTestURL+onlineTestZIPPath {
			if err := sources.Delete(onlineTestURL); err != nil {
				return nil, err
			}
			return onlineTestResponse(http.StatusOK, string(data)), nil
		}
		return onlineTestMetadata(t, req, onlineTestApps)
	}
	sources = onlineTestOpen(t, t.TempDir(), transport)
	onlineTestAdd(t, sources)
	catalog := onlineTestCatalog(t, sources)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := sources.OpenArchive(ctx, catalog, "demo_app")
		result <- err
	}()
	select {
	case err := <-result:
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("archive after source removal = %v", err)
		}
	case <-ctx.Done():
		t.Fatal("archive request blocked source removal")
	}
}

func TestOnlineSyncCannotPublishObsoleteResult(t *testing.T) {
	for _, change := range []string{"new sync", "delete and re-add", "disable and re-enable"} {
		t.Run(change, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			started, release := make(chan struct{}), make(chan struct{})
			const fresh = `[{"appid":9,"appname":"fresh","appstatus":1}]`
			transport := func(req *http.Request) (*http.Response, error) {
				if req.URL.String() == onlineTestURL+"apps.json" {
					select {
					case <-started:
						return onlineTestResponse(http.StatusOK, fresh), nil
					default:
						close(started)
					}
					select {
					case <-release:
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
				}
				return onlineTestMetadata(t, req, onlineTestApps)
			}
			dir := t.TempDir()
			sources := onlineTestOpen(t, dir, transport)
			onlineTestAdd(t, sources)
			result := make(chan error, 1)
			go func() { result <- sources.Sync(ctx, onlineTestURL) }()
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal("sync did not start")
			}
			switch change {
			case "new sync":
				if err := sources.Sync(ctx, onlineTestURL); err != nil {
					t.Fatal(err)
				}
			case "delete and re-add":
				if err := sources.Delete(onlineTestURL); err != nil {
					t.Fatal(err)
				}
				onlineTestAdd(t, sources)
			case "disable and re-enable":
				onlineTestSet(t, sources, onlineTestURL, OnlineSource{Name: "Mirror", URL: onlineTestURL})
				onlineTestSet(t, sources, onlineTestURL, OnlineSource{Name: "Mirror", URL: onlineTestURL, Enabled: true})
			}
			close(release)
			select {
			case err := <-result:
				if err == nil {
					t.Fatal("obsolete sync reported success")
				}
			case <-ctx.Done():
				t.Fatal("obsolete sync did not finish")
			}
			for _, store := range []*OnlineSources{sources, onlineTestOpen(t, dir, transport)} {
				catalog := onlineTestView(t, store, onlineTestURL).Catalog
				if change == "new sync" {
					if catalog == nil || !catalog.OnlineTemplate("fresh") || catalog.OnlineTemplate("demo_app") {
						t.Fatalf("old sync overwrote the new catalog: %+v", catalog)
					}
				} else if catalog != nil {
					t.Fatalf("old sync published after source changed: %+v", catalog)
				}
			}
		})
	}
}

func TestOnlineArchiveIsFetchedOnlyForTheCurrentCatalog(t *testing.T) {
	zipData := baotaTestZIP(t, "", "", baotaTestMember{"demo_app/docker-compose.yml", onlineTestCompose})
	var paths []string
	transport := func(req *http.Request) (*http.Response, error) {
		paths = append(paths, req.URL.Path)
		if req.URL.String() == onlineTestURL+onlineTestZIPPath {
			return onlineTestResponse(http.StatusOK, string(zipData)), nil
		}
		return onlineTestMetadata(t, req, onlineTestApps)
	}
	sources := onlineTestOpen(t, t.TempDir(), transport)
	onlineTestAdd(t, sources)
	first := onlineTestCatalog(t, sources)
	if want := []string{"/apps/apps.json", "/apps/apptags.json"}; !slices.Equal(paths, want) {
		t.Fatalf("requests during sync = %v, want %v", paths, want)
	}
	current := onlineTestCatalog(t, sources)
	checks := []struct {
		catalog *Catalog
		name    string
		want    error
	}{
		{first, "demo_app", fs.ErrNotExist},
		{&Catalog{Source: current.Source, Baota: current.Baota}, "demo_app", fs.ErrNotExist},
		{current, "absent", fs.ErrNotExist},
		{current, "../outside", baota.ErrInvalid},
	}
	paths = nil
	for _, check := range checks {
		if _, err := sources.OpenArchive(t.Context(), check.catalog, check.name); !errors.Is(err, check.want) {
			t.Errorf("archive lookup for %q = %v, want %v", check.name, err, check.want)
		}
	}
	if len(paths) != 0 {
		t.Fatalf("invalid archive requests = %v", paths)
	}
	archive, err := sources.OpenArchive(t.Context(), current, "demo_app")
	if err != nil {
		t.Fatal(err)
	}
	compose, err := archive.ReadFile("docker-compose.yml")
	if err != nil || string(compose) != onlineTestCompose || !slices.Equal(paths, []string{"/apps/templates/demo_app.zip"}) {
		t.Fatalf("downloaded archive = %q, %v, requests = %v", compose, err, paths)
	}
}

func TestOnlineArchivePreservesErrorsWithoutResponseDetails(t *testing.T) {
	badZIP := baotaTestZIP(t, "", "", baotaTestMember{"../" + onlineTestRaw, onlineTestCompose})
	wrongRoot := baotaTestZIP(t, onlineTestCompose, "")
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"not found", http.StatusNotFound, onlineTestRaw, fs.ErrNotExist},
		{"missing compose root", http.StatusOK, string(wrongRoot), fs.ErrNotExist},
		{"invalid ZIP member", http.StatusOK, string(badZIP), baota.ErrInvalid},
		{"malformed ZIP", http.StatusOK, onlineTestRaw, baota.ErrInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			sources := onlineTestOpen(t, t.TempDir(), func(req *http.Request) (*http.Response, error) {
				if req.URL.String() == onlineTestURL+onlineTestZIPPath {
					return onlineTestResponse(test.status, test.body), nil
				}
				return onlineTestMetadata(t, req, onlineTestApps)
			})
			onlineTestAdd(t, sources)
			catalog := onlineTestCatalog(t, sources)
			_, err := sources.OpenArchive(t.Context(), catalog, "demo_app")
			if !errors.Is(err, test.want) || strings.Contains(err.Error(), onlineTestRaw) {
				t.Fatalf("archive error = %v, want %v without response details", err, test.want)
			}
		})
	}
}

type onlineTestFill struct{}

func (onlineTestFill) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestOnlineDownloadLimits(t *testing.T) {
	for _, test := range []struct {
		file  string
		limit int64
	}{
		{"apps.json", baota.MaxJSONBytes},
		{"apptags.json", baota.MaxJSONBytes},
		{onlineTestZIPPath, baota.MaxArchiveBytes},
	} {
		t.Run(test.file, func(t *testing.T) {
			sources := onlineTestOpen(t, t.TempDir(), func(req *http.Request) (*http.Response, error) {
				if req.URL.String() == onlineTestURL+test.file {
					response := onlineTestResponse(http.StatusOK, "")
					response.ContentLength = -1
					response.Body = io.NopCloser(io.LimitReader(onlineTestFill{}, test.limit+1))
					return response, nil
				}
				return onlineTestMetadata(t, req, onlineTestApps)
			})
			onlineTestAdd(t, sources)
			var err error
			if test.file == onlineTestZIPPath {
				catalog := onlineTestCatalog(t, sources)
				_, err = sources.OpenArchive(t.Context(), catalog, "demo_app")
			} else {
				err = sources.Sync(t.Context(), onlineTestURL)
			}
			if !errors.Is(err, baota.ErrLimit) {
				t.Fatalf("over-limit %s = %v", test.file, err)
			}
		})
	}
}

func TestOnlineRedirectRequiresSameCredentialFreeHTTPSOrigin(t *testing.T) {
	for _, redirect := range []struct {
		label, location string
		allowed         bool
	}{
		{"relative", "/mirror/apps.json", true},
		{"canonical origin", "https://MIRROR.TEST:443/mirror/apps.json", true},
		{"fragment", "/mirror/apps.json#" + onlineTestRaw, false},
		{"cross origin", "https://elsewhere.test/" + onlineTestRaw, false},
		{"different port", "https://mirror.test:444/" + onlineTestRaw, false},
		{"HTTPS downgrade", "http://mirror.test/" + onlineTestRaw, false},
		{"userinfo", "https://user:" + onlineTestRaw + "@mirror.test/mirror/apps.json", false},
		{"query credentials", "/mirror/apps.json?key=" + onlineTestRaw, false},
		{"malformed", "https://mirror.test/%xx" + onlineTestRaw, false},
	} {
		t.Run(redirect.label, func(t *testing.T) {
			followed := false
			sources := onlineTestOpen(t, t.TempDir(), func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodGet || req.URL.Scheme != "https" || req.URL.User != nil ||
					req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || req.Header.Get("Proxy-Authorization") != "" {
					t.Errorf("request used an unsafe method, URL, or credentials: %s", req.URL)
				}
				switch req.URL.String() {
				case onlineTestURL + "apps.json":
					resp := onlineTestResponse(http.StatusFound, onlineTestRaw)
					resp.Header.Set("Location", redirect.location)
					resp.Header.Set("Set-Cookie", "state="+onlineTestRaw+"; Path=/")
					return resp, nil
				case onlineTestURL + "apptags.json":
					return onlineTestResponse(http.StatusNotFound, ""), nil
				default:
					followed = true
					return onlineTestResponse(http.StatusOK, onlineTestApps), nil
				}
			})
			onlineTestAdd(t, sources)
			err := sources.Sync(t.Context(), onlineTestURL)
			if redirect.allowed {
				if err != nil || !followed {
					t.Fatalf("allowed redirect: followed=%v, err=%v", followed, err)
				}
			} else if err == nil || followed || strings.Contains(err.Error(), onlineTestRaw) || strings.Contains(err.Error(), "mirror.test") {
				t.Fatalf("unsafe redirect: followed=%v, err=%v", followed, err)
			}
		})
	}
}

func TestOnlineRequestPreservesContextDeadline(t *testing.T) {
	sources := onlineTestOpen(t, t.TempDir(), func(req *http.Request) (*http.Response, error) {
		<-req.Context().Done()
		return nil, errors.Join(req.Context().Err(), errors.New(onlineTestRaw))
	})
	onlineTestAdd(t, sources)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	err := sources.Sync(ctx, onlineTestURL)
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), onlineTestRaw) {
		t.Fatalf("deadline error = %v", err)
	}
}
