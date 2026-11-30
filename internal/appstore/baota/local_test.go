package baota

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	testLocalApps = `[{"appid":1,"appname":"sample_app","apptype":"group","appstatus":1}]`
	testLocalID   = "baota-73616d706c655f617070"
	testLocalZIP  = "templates/sample_app.zip"
)

func TestReadLocalCatalogOptionalCategories(t *testing.T) {
	for _, withTags := range []bool{false, true} {
		t.Run(fmt.Sprintf("withTags=%t", withTags), func(t *testing.T) {
			root := fstest.MapFS{"apps.json": {Data: []byte(testLocalApps)}}
			if withTags {
				root["apptags.json"] = &fstest.MapFile{Data: []byte(`[{"type":"group","desc":"合成分类","sort":2}]`)}
			}
			local, err := ReadLocalCatalog(root)
			if err != nil {
				t.Fatal(err)
			}
			if apps := local.Catalog.Apps; len(apps) != 1 || apps[0].Name != "sample_app" || apps[0].ID != testLocalID || len(apps[0].Unsupported) != 0 {
				t.Fatalf("unexpected apps: %+v", apps)
			}
			if categories := local.Catalog.Categories; withTags {
				if len(categories) != 1 || categories[0] != (Category{Name: "group", Title: "合成分类", Sort: 2}) {
					t.Fatalf("unexpected categories: %+v", categories)
				}
			} else if len(categories) != 0 {
				t.Fatalf("unexpected categories: %+v", categories)
			}
			if local.Templates[testLocalID] {
				t.Fatal("missing template was marked available")
			}
		})
	}
}

func TestReadLocalCatalogDoesNotOpenTemplates(t *testing.T) {
	files := fstest.MapFS{
		"apps.json":  {Data: []byte(testLocalApps)},
		testLocalZIP: {Data: []byte("not a ZIP")},
	}
	root := localOpenFunc(func(name string) (fs.File, error) {
		switch name {
		case ".", "apps.json", "templates":
			return files.Open(name)
		default:
			t.Errorf("unexpected open while browsing: %q", name)
			return nil, fs.ErrPermission
		}
	})
	local, err := ReadLocalCatalog(root)
	if err != nil || !local.Templates[testLocalID] {
		t.Fatalf("regular template entry was not marked available: %v", err)
	}
}

func TestLocalTemplateNamesMatchExactly(t *testing.T) {
	longName := strings.Repeat("a", MaxZIPPathBytes-len("/docker-compose.yml")+1)
	files := fstest.MapFS{
		"apps.json": {Data: []byte(fmt.Sprintf(`[
			{"appid":1,"appname":"sample_app","appstatus":1},
			{"appid":1,"appname":"Sample_app","appstatus":1},
			{"appid":2,"appname":"case_only","appstatus":1},
			{"appid":3,"appname":"gpu_only","appstatus":1},
			{"appid":4,"appname":"nested/app","appstatus":1},
			{"appid":5,"appname":%q,"appstatus":1}
		]`, longName))},
		testLocalZIP:                     {},
		"templates/CASE_ONLY.zip":        {},
		"templates/gpu_only_gpu.zip":     {},
		"templates/nested/app.zip":       {},
		"templates/" + longName + ".zip": {},
	}
	root := localOpenFunc(func(name string) (fs.File, error) {
		file, err := files.Open(name)
		if errors.Is(err, fs.ErrNotExist) {
			for actual := range files {
				if strings.EqualFold(actual, name) {
					return files.Open(actual)
				}
			}
		}
		return file, err
	})
	local, err := ReadLocalCatalog(root)
	if err != nil || len(local.Catalog.Apps) != 6 {
		t.Fatalf("expected all six apps to remain visible: %v", err)
	}
	for _, app := range local.Catalog.Apps {
		if got, want := local.Templates[app.ID], app.Name == "sample_app"; got != want {
			t.Errorf("template availability for %q: got %t, want %t", app.Name, got, want)
		}
	}
	for _, name := range []string{"case_only", "gpu_only"} {
		_, err := ReadLocalArchive(root, name)
		requireLocalError(t, err, fs.ErrNotExist)
	}
}

func TestReadLocalCatalogErrors(t *testing.T) {
	for _, test := range []struct {
		name, file, data string
		want             error
	}{
		{"invalid apps", "apps.json", `{}`, ErrInvalid},
		{"malformed optional tags", "apptags.json", `[`, ErrInvalid},
		{"duplicate tags", "apptags.json", `[{"type":"group"},{"type":"group"}]`, ErrDuplicate},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := fstest.MapFS{"apps.json": {Data: []byte(testLocalApps)}}
			root[test.file] = &fstest.MapFile{Data: []byte(test.data)}
			_, err := ReadLocalCatalog(root)
			requireLocalError(t, err, test.want)
		})
	}
	_, err := ReadLocalCatalog(fstest.MapFS{"Apps.json": {Data: []byte(testLocalApps)}})
	requireLocalError(t, err, fs.ErrNotExist)
}

func TestLocalRejectsNonRegularEntries(t *testing.T) {
	zip := makeZIP(t, []zipEntry{{name: "sample_app/docker-compose.yml", text: testCompose}})
	for _, test := range []struct {
		path, target string
		mode         fs.FileMode
	}{
		{"apps.json", "other-apps.json", fs.ModeSymlink},
		{"apps.json", "", fs.ModeNamedPipe},
		{"apptags.json", "other-tags.json", fs.ModeSymlink},
		{"apptags.json", "", fs.ModeDir},
		{"templates", "other-templates", fs.ModeSymlink},
		{"templates", "", 0},
		{"templates", "", fs.ModeDir | fs.ModeIrregular},
		{testLocalZIP, "../other-templates/sample_app.zip", fs.ModeSymlink},
		{testLocalZIP, "", fs.ModeDir},
		{testLocalZIP, "", fs.ModeNamedPipe},
	} {
		t.Run(test.path+"/"+test.mode.String(), func(t *testing.T) {
			root := fstest.MapFS{
				"apps.json":                      {Data: []byte(testLocalApps)},
				"other-apps.json":                {Data: []byte(testLocalApps)},
				"other-tags.json":                {Data: []byte(`[]`)},
				"other-templates/sample_app.zip": {Data: zip},
			}
			root[test.path] = &fstest.MapFile{Mode: test.mode, Data: []byte(test.target)}
			_, err := ReadLocalCatalog(root)
			requireLocalError(t, err, ErrInvalid)
			if test.path == "templates" || test.path == testLocalZIP {
				_, err := ReadLocalArchive(root, "sample_app")
				requireLocalError(t, err, ErrInvalid)
			}
		})
	}
}

func TestReadLocalCatalogReportsListedPathFailures(t *testing.T) {
	files := fstest.MapFS{
		"apps.json":    {Data: []byte(testLocalApps)},
		"apptags.json": {Data: []byte(`[]`)},
		"templates":    {Mode: fs.ModeDir},
	}
	for _, path := range []string{".", "apptags.json", "templates"} {
		t.Run(path, func(t *testing.T) {
			root := localOpenFunc(func(name string) (fs.File, error) {
				if name == path {
					return nil, fs.ErrNotExist
				}
				return files.Open(name)
			})
			_, err := ReadLocalCatalog(root)
			requireLocalError(t, err, ErrInvalid)
		})
	}
}

func TestReadLocalCatalogAllowsUnrelatedDirectoryEntries(t *testing.T) {
	// On Unix, an unrelated filename may contain bytes that are not UTF-8.
	root := fstest.MapFS{
		"apps.json":             {Data: []byte(testLocalApps)},
		"templates/ignore-\xff": {},
	}
	local, err := ReadLocalCatalog(root)
	if err != nil || len(local.Catalog.Apps) != 1 || local.Templates[testLocalID] {
		t.Fatalf("unrelated directory entry affected the catalog: %v", err)
	}
}

func TestLocalReportsBrokenTemplateEntry(t *testing.T) {
	files := fstest.MapFS{"apps.json": {Data: []byte(testLocalApps)}, testLocalZIP: {}}
	root := localReadDirFS{FS: files, readDir: func(name string) ([]fs.DirEntry, error) {
		entries, err := fs.ReadDir(files, name)
		if err == nil && name == "templates" {
			entries[0] = brokenLocalEntry{entries[0]}
		}
		return entries, err
	}}
	_, err := ReadLocalCatalog(root)
	requireLocalError(t, err, ErrInvalid)
	_, err = ReadLocalArchive(root, "sample_app")
	requireLocalError(t, err, ErrInvalid)
}

func TestLocalRejectsDuplicateTemplateEntries(t *testing.T) {
	files := fstest.MapFS{"apps.json": {Data: []byte(testLocalApps)}, testLocalZIP: {}}
	root := localReadDirFS{FS: files, readDir: func(name string) ([]fs.DirEntry, error) {
		entries, err := fs.ReadDir(files, name)
		if err == nil && name == "templates" {
			entries = append(entries, entries[0])
		}
		return entries, err
	}}
	_, err := ReadLocalCatalog(root)
	requireLocalError(t, err, ErrDuplicate)
	_, err = ReadLocalArchive(root, "sample_app")
	requireLocalError(t, err, ErrDuplicate)
}

func TestReadLocalArchiveKeepsSnapshot(t *testing.T) {
	data := makeZIP(t, []zipEntry{
		{name: "sample_app/docker-compose.yml", text: testCompose, stored: true},
		{name: "sample_app_gpu/docker-compose.yml", text: "services: {demo: {x-sample: gpu}}\n"},
		{name: "sample_app_gpu/gpu-only.txt", text: "synthetic"},
	})
	root := fstest.MapFS{testLocalZIP: {Data: data}}
	archive, err := ReadLocalArchive(root, "sample_app")
	if err != nil {
		t.Fatal(err)
	}
	clear(data)
	delete(root, testLocalZIP)
	compose, err := archive.ReadFile("docker-compose.yml")
	if err != nil || string(compose) != testCompose {
		t.Fatalf("archive did not retain the ordinary ZIP snapshot: %v", err)
	}
	_, err = archive.ReadFile("gpu-only.txt")
	requireLocalError(t, err, fs.ErrNotExist)
}

func TestReadLocalArchiveAcceptsComposePathAtLimit(t *testing.T) {
	name := "9" + strings.Repeat("a", MaxZIPPathBytes-len("/docker-compose.yml")-3) + "-_"
	zip := makeZIP(t, []zipEntry{{name: name + "/docker-compose.yml", text: testCompose}})
	root := fstest.MapFS{"templates/" + name + ".zip": {Data: zip}}
	archive, err := ReadLocalArchive(root, name)
	if err != nil {
		t.Fatal(err)
	}
	compose, err := archive.ReadFile("docker-compose.yml")
	if err != nil || string(compose) != testCompose {
		t.Fatalf("could not read Compose at the ZIP path limit: %v", err)
	}
}

func TestReadLocalArchiveErrors(t *testing.T) {
	entry := zipEntry{name: "sample_app/docker-compose.yml", text: testCompose}
	for _, test := range []struct {
		name string
		root fstest.MapFS
		want error
	}{
		{"no templates directory", fstest.MapFS{}, fs.ErrNotExist},
		{"no matching ZIP", fstest.MapFS{"templates": {Mode: fs.ModeDir}}, fs.ErrNotExist},
		{"damaged ZIP", fstest.MapFS{testLocalZIP: {Data: []byte("synthetic-private-data")}}, ErrInvalid},
		{"only another root", fstest.MapFS{testLocalZIP: {Data: makeZIP(t, []zipEntry{
			{name: "Sample_app/docker-compose.yml", text: testCompose},
			{name: "sample_app_gpu/docker-compose.yml", text: testCompose},
			{name: "docker-compose.yml", text: testCompose},
		})}}, fs.ErrNotExist},
		{"duplicate member", fstest.MapFS{testLocalZIP: {Data: makeZIP(t, []zipEntry{entry, entry})}}, ErrDuplicate},
		{"invalid member", fstest.MapFS{testLocalZIP: {Data: makeZIP(t, []zipEntry{
			entry, {name: "sample_app/synthetic-private-data", mode: fs.ModeSymlink, text: ".env"},
			{name: "sample_app/.env", text: "LABEL=synthetic-private-data\n"},
		})}}, ErrInvalid},
	} {
		t.Run(test.name, func(t *testing.T) {
			archive, err := ReadLocalArchive(test.root, "sample_app")
			requireLocalError(t, err, test.want)
			if archive != nil || strings.Contains(err.Error(), "synthetic-private-data") {
				t.Fatal("archive error exposed source data")
			}
		})
	}
}

func TestReadLocalArchiveRejectsUnsafeNamesBeforeLookup(t *testing.T) {
	root := localOpenFunc(func(name string) (fs.File, error) {
		t.Errorf("unsafe application name caused a lookup: %q", name)
		return nil, fs.ErrNotExist
	})
	for _, name := range []string{
		"", "Sample_app", "_sample", "../sample", "nested/app", `nested\app`, "sample.zip", "sample app", "样例",
		strings.Repeat("a", MaxZIPPathBytes-len("/docker-compose.yml")+1),
	} {
		_, err := ReadLocalArchive(root, name)
		if !errors.Is(err, ErrInvalid) || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("appname %q: %v, want ErrInvalid", name, err)
		}
	}
}

func TestLocalReadsAtMostLimitPlusOne(t *testing.T) {
	for _, test := range []struct {
		path  string
		limit int
	}{
		{"apps.json", MaxJSONBytes},
		{"apptags.json", MaxJSONBytes},
		{testLocalZIP, MaxArchiveBytes},
	} {
		t.Run(test.path, func(t *testing.T) {
			files := fstest.MapFS{"apps.json": {Data: []byte(testLocalApps)}}
			if test.path != "apps.json" {
				files[test.path] = &fstest.MapFile{}
			}
			remaining := test.limit + 2
			root := localOpenFunc(func(name string) (fs.File, error) {
				file, err := files.Open(name)
				if err == nil && name == test.path {
					file = localReaderFile{File: file, read: func(p []byte) (int, error) {
						if remaining == 0 {
							return 0, io.EOF
						}
						n := min(len(p), remaining)
						clear(p[:n])
						remaining -= n
						return n, nil
					}}
				}
				return file, err
			})
			if test.path == testLocalZIP {
				_, err := ReadLocalArchive(root, "sample_app")
				requireLocalError(t, err, ErrLimit)
			} else {
				_, err := ReadLocalCatalog(root)
				requireLocalError(t, err, ErrLimit)
			}
			if remaining != 1 {
				t.Errorf("read %d bytes, want %d", test.limit+2-remaining, test.limit+1)
			}
		})
	}
}

func TestReadLocalArchiveReportsReadFailure(t *testing.T) {
	files := fstest.MapFS{testLocalZIP: {}}
	root := localOpenFunc(func(name string) (fs.File, error) {
		file, err := files.Open(name)
		if err == nil && name == testLocalZIP {
			file = localReaderFile{File: file, read: func([]byte) (int, error) {
				return 0, fmt.Errorf("synthetic-private-data: %w", fs.ErrNotExist)
			}}
		}
		return file, err
	})
	_, err := ReadLocalArchive(root, "sample_app")
	requireLocalError(t, err, ErrInvalid)
	if strings.Contains(err.Error(), "synthetic-private-data") {
		t.Fatal("archive error exposed the raw read error")
	}
}

func TestReadLocalArchiveRejectsNonRegularOpenedFile(t *testing.T) {
	data := makeZIP(t, []zipEntry{{name: "sample_app/docker-compose.yml", text: testCompose}})
	files := fstest.MapFS{testLocalZIP: {}, "pipe": {Mode: fs.ModeNamedPipe, Data: data}}
	root := localOpenFunc(func(name string) (fs.File, error) {
		if name == testLocalZIP {
			return files.Open("pipe")
		}
		return files.Open(name)
	})
	_, err := ReadLocalArchive(root, "sample_app")
	requireLocalError(t, err, ErrInvalid)
}

func requireLocalError(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) || (want != fs.ErrNotExist && errors.Is(err, fs.ErrNotExist)) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

type localOpenFunc func(string) (fs.File, error)

func (open localOpenFunc) Open(name string) (fs.File, error) { return open(name) }

type localReadDirFS struct {
	fs.FS
	readDir func(string) ([]fs.DirEntry, error)
}

func (f localReadDirFS) ReadDir(name string) ([]fs.DirEntry, error) { return f.readDir(name) }

type brokenLocalEntry struct{ fs.DirEntry }

func (brokenLocalEntry) Info() (fs.FileInfo, error) { return nil, fs.ErrNotExist }

type localReaderFile struct {
	fs.File
	read func([]byte) (int, error)
}

func (f localReaderFile) Read(p []byte) (int, error) { return f.read(p) }
