package appstore

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"finallyshell/internal/appstore/baota"
)

const (
	importTestCompose = "services:\n  demo:\n    image: example.invalid/demo:1\n"
	importTestApps    = `[ {"appid":1,"appname":"demo","apptitle":"Demo","apptype":"sample","appstatus":1},
		{"appid":2,"appname":"missing","appstatus":1},
		{"appid":3,"appname":"broken","appstatus":1},
		{"appid":4,"appname":"case_only","appstatus":1},
		{"appid":5,"appname":"Mixed","appstatus":1} ]`
	importTestTags = `[{"type":"sample","desc":"Sample","sort":2}]`
)

func TestImportGenericCatalog(t *testing.T) {
	for _, zipped := range []bool{false, true} {
		t.Run(fmt.Sprintf("zip=%t", zipped), func(t *testing.T) {
			dir := t.TempDir()
			source := importTestSource(t, "My Catalog", zipped, importTestGenericFiles())
			catalog, err := Import(dir, source, zipped)
			if err != nil {
				t.Fatal(err)
			}
			app := catalog.App("demo")
			if catalog.Baota != nil || catalog.Version != "2026.11.01" || app == nil || app.DefaultVersion() != "1" || app.Compose != importTestCompose || string(app.Files["sample.txt"]) != "sample" {
				t.Fatalf("generic catalog was changed: %+v, app: %+v", catalog, app)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != app.Source || catalog.Source != app.Source || !strings.HasPrefix(app.Source, "my-catalog-") {
				t.Fatalf("wrong persisted source for %q: %v (%v)", app.Source, entries, err)
			}
			reopened, err := Imports(dir)
			if err != nil || len(reopened) != 1 || reopened[0].App("demo") == nil || reopened[0].App("demo").Source != app.Source || reopened[0].Source != app.Source {
				t.Fatalf("generic catalog did not reopen with its original source: %v (%v)", reopened, err)
			}
		})
	}
}

func TestImportAcceptsRelativeFolderSelection(t *testing.T) {
	dir := t.TempDir()
	source := importTestSource(t, "input", false, importTestGenericFiles())
	t.Chdir(filepath.Join(source, "demo"))
	catalog, err := Import(dir, "..", false)
	if err != nil || catalog == nil || catalog.App("demo") == nil || !strings.HasPrefix(catalog.Source, "catalog-") {
		t.Fatalf("relative import = (%v, %v)", catalog, err)
	}
}

func TestImportBaotaCatalogFromFolderAndZIP(t *testing.T) {
	valid := string(baotaTestZIP(t, "", "", baotaTestMember{"demo/docker-compose.yml", importTestCompose}))
	wrongCase := string(baotaTestZIP(t, "", "", baotaTestMember{"case_only/docker-compose.yml", importTestCompose}))
	mixed := string(baotaTestZIP(t, "", "", baotaTestMember{"mixed/docker-compose.yml", importTestCompose}))
	for _, zipped := range []bool{false, true} {
		t.Run(fmt.Sprintf("zip=%t", zipped), func(t *testing.T) {
			dir := t.TempDir()
			source := importTestSource(t, "BaoTa Sample", zipped, map[string]string{
				"apps.json":               importTestApps,
				"apptags.json":            importTestTags,
				"templates/demo.zip":      valid,
				"templates/broken.zip":    "synthetic invalid ZIP bytes",
				"templates/CASE_ONLY.zip": wrongCase,
				"templates/mixed.zip":     mixed,
			})
			catalog, err := Import(dir, source, zipped)
			if err != nil {
				t.Fatal(err)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != catalog.Source || !strings.HasPrefix(catalog.Source, "baota-sample-") {
				t.Fatalf("wrong persisted BaoTa source %q: %v (%v)", catalog.Source, entries, err)
			}
			// The original selection can disappear after the import.
			if !zipped {
				if err := os.Remove(filepath.Join(source, "templates", "demo.zip")); err != nil {
					t.Fatal(err)
				}
				source = filepath.Join(source, "apps.json")
			}
			if err := os.Remove(source); err != nil {
				t.Fatal(err)
			}
			reopened, err := Imports(dir)
			if err != nil || len(reopened) != 1 || reopened[0].Source != catalog.Source {
				t.Fatalf("BaoTa catalog did not reopen: %v (%v)", reopened, err)
			}
			for _, opened := range []*Catalog{catalog, reopened[0]} {
				assertBaotaBrowseCatalog(t, opened)
				if got := readImportTestCompose(t, opened); got != importTestCompose {
					t.Errorf("unexpected Compose from snapshot: %q", got)
				}
				for name, want := range map[string]error{
					"missing": fs.ErrNotExist, "case_only": fs.ErrNotExist,
					"broken": baota.ErrInvalid, "Mixed": baota.ErrInvalid, "../demo": baota.ErrInvalid,
				} {
					archive, err := opened.OpenBaotaArchive(name)
					if archive != nil || !errors.Is(err, want) {
						t.Errorf("archive %q = (%v, %v), want %v", name, archive, err, want)
					}
				}
			}
		})
	}
}

func TestImportBaotaSourcesStayIsolated(t *testing.T) {
	dir := t.TempDir()
	makeSource := func(compose string) *Catalog {
		files := map[string]string{"apps.json": importTestApps}
		if compose != "" {
			files["templates/demo.zip"] = string(baotaTestZIP(t, "", "", baotaTestMember{"demo/docker-compose.yml", compose}))
		}
		source := importTestSource(t, "Same Label", false, files)
		catalog, err := Import(dir, source, false)
		if err != nil {
			t.Fatal(err)
		}
		return catalog
	}
	const otherCompose = "services:\n  demo:\n    image: example.invalid/demo:2\n"
	first, second, missing := makeSource(importTestCompose), makeSource(otherCompose), makeSource("")
	want := map[string]string{first.Source: importTestCompose, second.Source: otherCompose, missing.Source: ""}
	if len(want) != 3 {
		t.Fatalf("repeated import reused a source: %v", want)
	}
	if missing.Baota == nil || len(missing.Baota.Catalog.Categories) != 0 || len(missing.Baota.Catalog.Apps) != 5 || len(missing.Baota.Templates) != 0 {
		t.Fatalf("optional categories and templates prevented browsing: %v", missing.Baota)
	}
	reopened, err := Imports(dir)
	if err != nil || len(reopened) != 3 {
		t.Fatalf("expected three persisted sources: %v (%v)", reopened, err)
	}
	for _, catalog := range reopened {
		compose, ok := want[catalog.Source]
		if !ok {
			t.Fatalf("unrecognized source %q", catalog.Source)
		}
		delete(want, catalog.Source)
		if compose == "" {
			if _, err := catalog.OpenBaotaArchive("demo"); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("missing template resolved from another source: %v", err)
			}
		} else if got := readImportTestCompose(t, catalog); got != compose {
			t.Errorf("source %q returned Compose from another import: %q", catalog.Source, got)
		}
	}
	firstID := first.Source
	first.Source = second.Source
	if got := readImportTestCompose(t, first); got != importTestCompose {
		t.Errorf("changing the public source ID changed the snapshot: %q", got)
	}
	// A differently spelled source must not match on case-insensitive filesystems.
	oldPath := filepath.Join(dir, firstID)
	caseVariant := filepath.Join(dir, strings.ToUpper(firstID))
	moving := filepath.Join(dir, ".moving")
	if err := os.Rename(oldPath, moving); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(moving, caseVariant); err != nil {
		t.Fatal(err)
	}
	if _, err := first.OpenBaotaArchive("demo"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("differently spelled source was opened: %v", err)
	}
	t.Run("replacement-link", func(t *testing.T) {
		if err := os.Rename(caseVariant, moving); err != nil {
			t.Fatal(err)
		}
		importTestSymlink(t, filepath.Join(dir, second.Source), oldPath)
		if _, err := first.OpenBaotaArchive("demo"); !errors.Is(err, baota.ErrInvalid) {
			t.Errorf("a source link was opened or got the wrong error class: %v", err)
		}
	})
}

func TestOpenBaotaArchivePreservesLimitError(t *testing.T) {
	dir := t.TempDir()
	members := []baotaTestMember{{"demo/docker-compose.yml", importTestCompose}}
	for i := range 512 {
		members = append(members, baotaTestMember{fmt.Sprintf("demo/files/%03d", i), "x"})
	}
	source := importTestSource(t, "large-template", false, map[string]string{
		"apps.json":          importTestApps,
		"templates/demo.zip": string(baotaTestZIP(t, "", "", members...)),
	})
	catalog, err := Import(dir, source, false)
	if err != nil {
		t.Fatalf("inner ZIP should remain unopened during import: %v", err)
	}
	if _, err := catalog.OpenBaotaArchive("demo"); !errors.Is(err, baota.ErrLimit) {
		t.Errorf("want archive limit error, got %v", err)
	}
}

func TestOpenBaotaArchiveRejectsReplacedTemplatesDirectory(t *testing.T) {
	store := t.TempDir()
	archive := baotaTestZIP(t, "", "", baotaTestMember{"demo/docker-compose.yml", importTestCompose})
	source := importTestSource(t, "local", false, map[string]string{
		"apps.json": importTestApps, "templates/demo.zip": string(archive),
	})
	catalog, err := Import(store, source, false)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(store, catalog.Source)
	alternate := filepath.Join(root, "alternate")
	if err := os.Rename(filepath.Join(root, "templates"), alternate); err != nil {
		t.Fatal(err)
	}
	importTestSymlink(t, alternate, filepath.Join(root, "templates"))
	if _, err := catalog.OpenBaotaArchive("demo"); !errors.Is(err, baota.ErrInvalid) {
		t.Fatal("a linked templates directory was accepted")
	}
}

func TestImportRejectsInvalidCatalogWithoutPublishing(t *testing.T) {
	ambiguous := importTestGenericFiles()
	ambiguous["apps.json"] = `broken JSON`
	wrongCaseIndex := importTestGenericFiles()
	wrongCaseIndex["INDEX.JSON"] = wrongCaseIndex["index.json"]
	delete(wrongCaseIndex, "index.json")
	for _, test := range []struct {
		name  string
		files map[string]string
		kind  error
	}{
		{"ambiguous", ambiguous, nil},
		{"wrong-case-apps", map[string]string{"Apps.json": importTestApps}, nil},
		{"wrong-case-index", wrongCaseIndex, nil},
		{"aliased-root", map[string]string{"apps.json.": importTestApps}, nil},
		{"nested-apps", map[string]string{"nested/apps.json": importTestApps}, nil},
		{"broken-apps", map[string]string{"apps.json": `broken JSON`}, baota.ErrInvalid},
		{"broken-tags", map[string]string{"apps.json": importTestApps, "apptags.json": `[`}, baota.ErrInvalid},
		{"duplicate-tags", map[string]string{"apps.json": importTestApps, "apptags.json": `[{"type":"x"},{"type":"x"}]`}, baota.ErrDuplicate},
		{"oversize-apps", map[string]string{"apps.json": importTestApps + strings.Repeat(" ", 4<<20)}, baota.ErrLimit},
		{"private-catalog-value", map[string]string{"apps.json": importTestApps, "apptags.json": `[{"type":"synth-category-marker-001"},{"type":"synth-category-marker-001"}]`}, baota.ErrDuplicate},
		{"invalid-generic-app", map[string]string{"index.json": `{}`, "demo/app.json": `{"id":"demo"}`, "demo/compose.yaml": importTestCompose}, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			zipped := test.name == "aliased-root"
			source := importTestSource(t, "input", zipped, test.files)
			catalog, err := Import(dir, source, zipped)
			if catalog != nil || err == nil || test.kind != nil && !errors.Is(err, test.kind) {
				t.Errorf("import = (%v, %v), want rejection of class %v", catalog, err, test.kind)
			}
			if test.name == "ambiguous" && (err == nil || !strings.Contains(err.Error(), "ambiguous")) {
				t.Errorf("want an ambiguous format error, got %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "synth-category-marker-001") {
				t.Error("catalog import error exposed external content")
			}
			assertNoCatalogPublished(t, dir)
		})
	}
}

func TestImportSourceErrorsDoNotExposePath(t *testing.T) {
	for _, zipped := range []bool{false, true} {
		dir := t.TempDir()
		source := filepath.Join(t.TempDir(), "private-catalog-input")
		catalog, err := Import(dir, source, zipped)
		if catalog != nil || !errors.Is(err, fs.ErrNotExist) || strings.Contains(err.Error(), "private-catalog-input") {
			t.Errorf("zip=%t: want a missing source error without the input path, got (%v, %v)", zipped, catalog, err)
		}
		assertNoCatalogPublished(t, dir)
	}
}

func TestImportRejectsLinkedSource(t *testing.T) {
	for _, zipped := range []bool{false, true} {
		t.Run(fmt.Sprintf("zip=%t", zipped), func(t *testing.T) {
			dir := t.TempDir()
			source := importTestSource(t, "target", zipped, importTestGenericFiles())
			link := filepath.Join(t.TempDir(), "private-source-link")
			importTestSymlink(t, source, link)
			if catalog, err := Import(dir, link, zipped); catalog != nil || err == nil || strings.Contains(err.Error(), "private-source-link") {
				t.Errorf("linked source import = (%v, %v)", catalog, err)
			}
			assertNoCatalogPublished(t, dir)
		})
	}
}

func TestImportRejectsNonRegularEntries(t *testing.T) {
	t.Run("folder", func(t *testing.T) {
		dir := t.TempDir()
		source := importTestSource(t, "input", false, map[string]string{"apps.json": importTestApps})
		if err := os.Mkdir(filepath.Join(source, "templates"), 0o700); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "outside.zip")
		writeImportTestFile(t, outside, "sample")
		importTestSymlink(t, outside, filepath.Join(source, "templates", "demo.zip"))
		if catalog, err := Import(dir, source, false); catalog != nil || err == nil {
			t.Errorf("linked folder entry import = (%v, %v)", catalog, err)
		}
		assertNoCatalogPublished(t, dir)
	})
	t.Run("zip", func(t *testing.T) {
		dir := t.TempDir()
		for _, mode := range []fs.FileMode{fs.ModeSymlink, fs.ModeDevice, fs.ModeNamedPipe} {
			t.Run(mode.String(), func(t *testing.T) {
				var data bytes.Buffer
				writer := zip.NewWriter(&data)
				apps, err := writer.Create("apps.json")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := apps.Write([]byte(importTestApps)); err != nil {
					t.Fatal(err)
				}
				entry := zip.FileHeader{Name: "templates/demo.zip"}
				entry.SetMode(mode | 0o600)
				if _, err := writer.CreateHeader(&entry); err != nil {
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				source := filepath.Join(t.TempDir(), "input.zip")
				writeImportTestFile(t, source, data.String())
				if catalog, err := Import(dir, source, true); catalog != nil || err == nil {
					t.Errorf("non-regular ZIP entry import = (%v, %v)", catalog, err)
				}
				assertNoCatalogPublished(t, dir)
			})
		}
	})
}

func TestImportsRejectsLinkedGenericFiles(t *testing.T) {
	for _, location := range []string{"internal", "external"} {
		t.Run(location, func(t *testing.T) {
			dir := t.TempDir()
			valid := filepath.Join(dir, "valid-source")
			broken := filepath.Join(dir, "broken-source")
			for name, content := range importTestGenericFiles() {
				writeImportTestFile(t, filepath.Join(valid, filepath.FromSlash(name)), content)
				if name != "demo/compose.yaml" {
					writeImportTestFile(t, filepath.Join(broken, filepath.FromSlash(name)), content)
				}
			}
			targetDir := filepath.Join(broken, "demo")
			target := "target.yaml"
			if location == "external" {
				target = filepath.Join(t.TempDir(), target)
				writeImportTestFile(t, target, importTestCompose)
			} else {
				writeImportTestFile(t, filepath.Join(targetDir, target), importTestCompose)
			}
			importTestSymlink(t, target, filepath.Join(targetDir, "compose.yaml"))
			if catalogs, err := Imports(dir); len(catalogs) != 1 || catalogs[0].Source != "valid-source" || err == nil {
				t.Fatalf("expected only the intact source to load: %v (%v)", catalogs, err)
			}
		})
	}
}

func assertBaotaBrowseCatalog(t *testing.T, catalog *Catalog) {
	t.Helper()
	if len(catalog.Apps) != 0 || catalog.Version != "" || catalog.Baota == nil {
		t.Fatalf("expected browse-only metadata: %+v", catalog)
	}
	local := catalog.Baota
	if apps := local.Catalog.Apps; len(apps) != 5 || apps[0].Title != "Demo" || apps[0].ID != "baota-64656d6f" {
		t.Fatalf("unexpected BaoTa apps: %+v", apps)
	}
	if tags := local.Catalog.Categories; len(tags) != 1 || tags[0].Name != "sample" || tags[0].Title != "Sample" {
		t.Fatalf("unexpected BaoTa categories: %+v", tags)
	}
	for _, app := range local.Catalog.Apps {
		if got, want := local.Templates[app.ID], app.Name == "demo" || app.Name == "broken"; got != want {
			t.Errorf("template availability for %q: got %t, want %t", app.Name, got, want)
		}
	}
}

func readImportTestCompose(t *testing.T, catalog *Catalog) string {
	t.Helper()
	archive, err := catalog.OpenBaotaArchive("demo")
	if err != nil {
		t.Fatal(err)
	}
	compose, err := archive.ReadFile("docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	return string(compose)
}

func TestImportKeepsSnapshotLimits(t *testing.T) {
	t.Run("bytes", func(t *testing.T) {
		dir := t.TempDir()
		source := importTestSource(t, "large", false, map[string]string{"apps.json": importTestApps, "extra": "x"})
		if err := os.Truncate(filepath.Join(source, "extra"), 32<<20); err != nil {
			t.Fatal(err)
		}
		if catalog, err := Import(dir, source, false); catalog != nil || err == nil || !strings.Contains(err.Error(), "32 MiB") {
			t.Errorf("oversize snapshot import = (%v, %v)", catalog, err)
		}
		assertNoCatalogPublished(t, dir)
	})
	t.Run("entries", func(t *testing.T) {
		dir := t.TempDir()
		files := map[string]string{"apps.json": importTestApps}
		for i := range 4096 {
			files[fmt.Sprintf("extra/%04d", i)] = "x"
		}
		source := importTestSource(t, "large", true, files)
		if catalog, err := Import(dir, source, true); catalog != nil || err == nil || !strings.Contains(err.Error(), "too many entries") {
			t.Errorf("snapshot with too many entries = (%v, %v)", catalog, err)
		}
		assertNoCatalogPublished(t, dir)
	})
}

func importTestGenericFiles() map[string]string {
	return map[string]string{
		"index.json": `{"version":"2026.11.01","categories":[{"key":"sample","name":{"en":"Sample","zh-Hans":"Sample"}}]}`,
		"demo/app.json": `{"id":"demo","name":"Demo","category":"sample","description":{"en":"Demo","zh-Hans":"Demo"},
			"homepage":"https://example.invalid/demo","license":"MIT","icon":{"lucide":"box","color":"#000000"},"versions":[{"tag":"1"}]}`,
		"demo/compose.yaml":     importTestCompose,
		"demo/files/sample.txt": "sample",
	}
}

func importTestSource(t *testing.T, label string, zipped bool, files map[string]string) string {
	t.Helper()
	source := filepath.Join(t.TempDir(), label)
	if zipped {
		members := make([]baotaTestMember, 0, len(files))
		for name, content := range files {
			members = append(members, baotaTestMember{name, content})
		}
		source += ".zip"
		writeImportTestFile(t, source, string(baotaTestZIP(t, "", "", members...)))
	} else {
		for name, content := range files {
			writeImportTestFile(t, filepath.Join(source, filepath.FromSlash(name)), content)
		}
	}
	return source
}

func writeImportTestFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func importTestSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("Windows symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

func assertNoCatalogPublished(t *testing.T, dir string) {
	t.Helper()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("import left entries in the catalog store: %v (%v)", entries, err)
	}
}
