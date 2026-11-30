package app

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"finallyshell/internal/appstore"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

type dockerOnlineTransport func(*http.Request) (*http.Response, error)

func (fn dockerOnlineTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

type dockerOnlineFixture struct {
	catalog, archive atomic.Int32
	fail             atomic.Bool
}

func setupDockerOnlineFixture(t *testing.T, a *App, root, appName string) *dockerOnlineFixture {
	t.Helper()
	fixture := &dockerOnlineFixture{}
	const prefix = "/src/dk_app/apps/"
	template := "templates/" + appName + ".zip"
	files := make(map[string][]byte)
	for _, name := range []string{"apps.json", "apptags.json", template} {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err == nil {
			files[name] = data
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	transport := dockerOnlineTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.URL.Scheme != "https" || r.URL.Host != "download.bt.cn" || r.URL.RawQuery != "" {
			return nil, errors.New("unexpected fixture request")
		}
		name, status := r.URL.Path, http.StatusOK
		switch name {
		case prefix + "apps.json":
			fixture.catalog.Add(1)
		case prefix + template:
			fixture.archive.Add(1)
		case prefix + "apptags.json":
		default:
			return nil, errors.New("unexpected fixture resource")
		}
		data, ok := files[name[len(prefix):]]
		if fixture.fail.Load() {
			status, data = http.StatusServiceUnavailable, nil
		} else if !ok {
			status = http.StatusNotFound
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(data))}, nil
	})
	a.dockerOnline.transport = transport
	return fixture
}

func TestDockerAppOnlineSourcesEntry(t *testing.T) {
	_, s, p, tt, _ := dockerAppsTest(t)
	s.docker.apps.imports = nil
	tt.Frame()
	p.until(t, "initial online sources action", func() bool { return tt.HasText("Enable and sync BaoTa") })
	clickNamed(t, tt, "Manage store sources")
	wantTexts(t, tt, "disabled preset", "BaoTa App Store", "https://download.bt.cn/src/dk_app/apps/", "Disabled")
	saveShot(t, tt, "docker-store-sources-en.png")
	p.SetLocale("zh-Hans")
	tt.Frame()
	wantTexts(t, tt, "localized disabled preset", "商店源管理", "宝塔应用商店", "未启用")
	saveShot(t, tt, "docker-store-sources-zh-CN.png")
	p.SetLocale("en")
	tt.Frame()
	clickNamed(t, tt, "Add source")
	wantTexts(t, tt, "source form", "Directory address", "Save")
	typeInto(t, tt, locales.FieldName(), "Synthetic Catalog")
	typeInto(t, tt, locales.DockerAppOnlineAddress(), "https://example.org/catalog")
	clickNamed(t, tt, locales.Save())
	p.until(t, "saved custom source", func() bool { return tt.HasText("https://example.org/catalog/") })
	wantTexts(t, tt, "custom source row", "Synthetic Catalog")
}

func TestDockerAppOnlineSyncKeepsLastCatalog(t *testing.T) {
	const title = "Synthetic Online Store"
	var fixture *dockerOnlineFixture
	a, s, p, tt, calls := dockerAppsTest(t, func(a *App) {
		fixture = setupDockerOnlineFixture(t, a, dockerBaotaTestFolder(t, title, nil), dockerBaotaTestName)
	})
	p.until(t, "initial online configuration", func() bool { return a.dockerOnline.loaded })
	s.docker.apps.imports = nil
	tt.Frame()
	if fixture.catalog.Load() != 0 || fixture.archive.Load() != 0 {
		t.Fatal("opening the disabled store requested network data")
	}
	clickNamed(t, tt, locales.DockerAppOnlineEnableBaota())
	p.until(t, "online catalog", func() bool { return !a.dockerOnline.busy && tt.HasText(title) })
	if fixture.catalog.Load() != 1 || fixture.archive.Load() != 0 || len(calls) != 0 {
		t.Fatal("catalog sync must not fetch a ZIP or deploy anything")
	}
	fixture.fail.Store(true)
	clickNamed(t, tt, locales.DockerAppOnlineManage())
	clickNamed(t, tt, locales.DockerAppOnlineSync())
	p.until(t, "failed refresh", func() bool {
		return !a.dockerOnline.busy && tt.HasText(locales.DockerAppOnlineFailed())
	})
	clickNamed(t, tt, locales.Close())
	wantTexts(t, tt, "retained online catalog", title)
	if fixture.catalog.Load() != 2 || fixture.archive.Load() != 0 {
		t.Fatal("failed refresh unexpectedly made other requests")
	}
	clickNamed(t, tt, locales.DockerAppOnlineManage())
	clickNamed(t, tt, locales.Edit())
	clickNamed(t, tt, locales.DockerAppOnlineDisable())
	p.until(t, "source disabled", func() bool { return !a.dockerOnline.busy && !a.dockerOnline.rows[0].Enabled })
	typeInto(t, tt, locales.FieldName(), "Renamed while disabled")
	clickNamed(t, tt, locales.Save())
	p.until(t, "source renamed", func() bool { return !a.dockerOnline.busy && a.dockerOnline.editor == nil })
	if row := a.dockerOnline.rows[0]; row.Enabled || row.Name != "Renamed while disabled" {
		t.Fatalf("name edit overwrote the enabled state: %+v", row.OnlineSource)
	}
}

func TestDockerAppOnlinePendingRemovalBlocksInstall(t *testing.T) {
	const title = "Synthetic Source Pending Removal"
	var fixture *dockerOnlineFixture
	a, s, p, tt, calls := dockerAppsTest(t, func(a *App) {
		fixture = setupDockerOnlineFixture(t, a, dockerBaotaTestFolder(t, title, nil), dockerBaotaTestName)
	})
	p.until(t, "initial online configuration", func() bool { return a.dockerOnline.loaded })
	s.docker.apps.imports = nil
	tt.Frame()
	clickNamed(t, tt, locales.DockerAppOnlineEnableBaota())
	p.until(t, "online catalog", func() bool { return !a.dockerOnline.busy && tt.HasText(title) })
	row := a.dockerOnline.rows[0]
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	defer release()
	a.runDockerOnline(row.URL, func(store *appstore.OnlineSources) error {
		<-gate
		return store.Delete(row.URL)
	}, func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	})
	tt.Frame()
	if button, ok := tt.AccessByRole(ui.RoleButton, locales.DockerAppInstall()); !ok || !button.Disabled {
		t.Fatal("the old snapshot is actionable while removal is pending")
	}
	a.dockerBaotaOpenInstall(s, row.Catalog, dockerBaotaTestID)
	if s.docker.apps.baotaCheck != nil || fixture.archive.Load() != 0 || len(calls) != 0 {
		t.Fatal("a stale online source could begin installation")
	}
	release()
	p.until(t, "online source removed", func() bool { return !a.dockerOnline.busy })
	if tt.HasText(title) || len(a.dockerOnline.rows) != 0 {
		t.Fatal("removed source was still displayed")
	}
}
