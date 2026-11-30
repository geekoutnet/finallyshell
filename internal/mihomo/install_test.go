package mihomo

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestKernelPath(t *testing.T) {
	k := NewKernel(t.TempDir())
	if _, err := k.Path(); !errors.Is(err, ErrNotInstalled) || k.Installed() {
		t.Fatal("an empty directory was treated as installed")
	}
	k.Local = filepath.Join(t.TempDir(), "local executable")
	if _, err := k.Path(); !errors.Is(err, ErrNotInstalled) {
		t.Fatal("a missing local executable was accepted")
	}
	writeKernelTestFile(t, k.Local, []byte("a file that cannot be run"))
	if got, err := k.Path(); err != nil || got != k.Local || k.Installed() {
		t.Fatal("Path did not resolve the local file without running it")
	}
}

func TestKernelInstallArchives(t *testing.T) {
	contents := []byte("fixture executable")
	zipped := kernelZip(t, "release/mihomo-test.exe", contents)
	var gzipped bytes.Buffer
	gz := gzip.NewWriter(&gzipped)
	if _, err := gz.Write(contents); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		goos, format, exe string
		archive           []byte
	}{
		{"windows", "zip", "mihomo.exe", zipped},
		{"linux", "gz", "mihomo", gzipped.Bytes()},
	} {
		t.Run(tc.format, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Length", fmt.Sprint(len(tc.archive)))
				_, _ = w.Write(tc.archive)
			}))
			t.Cleanup(server.Close)
			k := newInstallTestKernel(t, tc.goos, tc.format, server.URL, tc.archive)
			var progress Progress
			if err := k.Install(context.Background(), server.Client(), func(p Progress) { progress = p }); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(k.Dir, Version, tc.exe)
			if got, err := k.Path(); err != nil || got != path || !k.Installed() {
				t.Fatal("executable and manifest were not installed together")
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, contents) {
				t.Fatal("installed executable differs from the archive")
			}
			if runtime.GOOS != "windows" {
				if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o755 {
					t.Fatal("installed executable permissions are not 0755")
				}
			}
			data, err := os.ReadFile(filepath.Join(k.Dir, Version, "kernel.json"))
			if err != nil {
				t.Fatal(err)
			}
			var manifest struct {
				Version     string
				Platform    string
				Size        int64
				InstalledAt time.Time
			}
			if err := json.Unmarshal(data, &manifest); err != nil || manifest.Version != Version ||
				manifest.Platform != tc.goos+"/amd64" || manifest.Size != int64(len(contents)) || manifest.InstalledAt.IsZero() {
				t.Fatal("invalid installed manifest")
			}
			if n := int64(len(tc.archive)); progress != (Progress{Done: n, Total: n}) {
				t.Fatal("download did not report completed progress")
			}
			if err := k.Remove(); err != nil || k.Installed() {
				t.Fatal("remove did not delete the installed kernel")
			}
			assertKernelDir(t, k.Dir)
			setInstallTestAsset(k, tc.format, server.URL, []byte("another archive"))
			if err := k.Install(context.Background(), server.Client(), nil); !errors.Is(err, ErrChecksum) {
				t.Fatal("install accepted a mismatched checksum")
			}
			assertKernelDir(t, k.Dir)
		})
	}
}

func TestKernelInstallKeepsPreviousOnFailure(t *testing.T) {
	oldContents := []byte("previous executable")
	oldArchive := kernelZip(t, "mihomo-old.exe", oldContents)
	newContents := []byte("new executable")
	newArchive := kernelZip(t, "mihomo-new.exe", newContents)
	unsafeArchive := kernelZip(t, "../mihomo-outside.exe", newContents)
	current := atomic.Pointer[[]byte]{}
	current.Store(&oldArchive)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(*current.Load())
	}))
	t.Cleanup(server.Close)
	k := newInstallTestKernel(t, "windows", "zip", server.URL, oldArchive)
	ctx := context.Background()
	if err := k.Install(ctx, server.Client(), nil); err != nil {
		t.Fatal(err)
	}
	path, err := k.Path()
	if err != nil {
		t.Fatal(err)
	}
	previousOnly := filepath.Join(k.Dir, Version, "old-file")
	writeKernelTestFile(t, previousOnly, nil)
	current.Store(&newArchive)
	if err := k.Install(ctx, server.Client(), nil); !errors.Is(err, ErrChecksum) {
		t.Fatal("modified download was not rejected by its checksum")
	}
	assertKernelDir(t, k.Dir, Version)
	current.Store(&unsafeArchive)
	setInstallTestAsset(k, "zip", server.URL, unsafeArchive)
	if err := k.Install(ctx, server.Client(), nil); err == nil || !strings.Contains(err.Error(), "archive path") {
		t.Fatal("archive traversal entry was not rejected")
	}
	assertKernelDir(t, k.Dir, Version)
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, oldContents) {
		t.Fatal("failed install changed the installed executable")
	}
	current.Store(&newArchive)
	setInstallTestAsset(k, "zip", server.URL, newArchive)
	if err := k.Install(ctx, server.Client(), nil); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, newContents) {
		t.Fatal("replacement did not install the new executable")
	}
	if _, err := os.Stat(previousOnly); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("replacement preserved a file from the old directory")
	}
	assertKernelDir(t, k.Dir, Version)
}

func TestKernelInstallRetriesPartialDownload(t *testing.T) {
	archive := kernelZip(t, "mihomo-retry.exe", []byte("fixture"))
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(archive)))
		if requests.Add(1) == 1 {
			_, _ = w.Write(archive[:len(archive)/2])
			return
		}
		_, _ = w.Write(archive)
	}))
	t.Cleanup(server.Close)
	k := newInstallTestKernel(t, "windows", "zip", server.URL, archive)
	if err := k.Install(context.Background(), server.Client(), nil); err != nil || !k.Installed() || requests.Load() < 2 {
		t.Fatal("install did not recover from an interrupted download")
	}
}

func TestKernelInstallBusyAndCancel(t *testing.T) {
	request := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(request)
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	k := newInstallTestKernel(t, "windows", "zip", server.URL, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- k.Install(ctx, server.Client(), nil) }()
	select {
	case <-request:
	case <-ctx.Done():
		t.Fatal("installation made no request")
	}
	other := NewKernel(k.Dir)
	other.GOOS = k.GOOS
	if err := k.Install(ctx, server.Client(), nil); !errors.Is(err, ErrBusy) {
		t.Fatal("concurrent installation was not rejected")
	}
	if err := other.Remove(); !errors.Is(err, ErrBusy) {
		t.Fatal("another handle removed the kernel during installation")
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal("installation ignored cancellation")
	}
	assertKernelDir(t, k.Dir)
}

func newInstallTestKernel(t *testing.T, goos, format, url string, archive []byte) *Kernel {
	t.Helper()
	k := NewKernel(t.TempDir())
	k.GOOS, k.GOARCH = goos, "amd64"
	setInstallTestAsset(k, format, url, archive)
	return k
}

func setInstallTestAsset(k *Kernel, format, url string, archive []byte) {
	k.assetFor = func(goos, arch string) (Asset, error) {
		return Asset{GOOS: goos, GOARCH: arch, Format: format, URL: url, SHA256: fmt.Sprintf("%x", sha256.Sum256(archive))}, nil
	}
}

func kernelZip(t *testing.T, name string, contents []byte) []byte {
	t.Helper()
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	w, err := zw.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Write(contents); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func assertKernelDir(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != len(names) {
		t.Fatal("temporary kernel files were left behind")
	}
	for i, entry := range entries {
		if entry.Name() != names[i] {
			t.Fatal("unexpected entry in the kernel directory")
		}
	}
}

func writeKernelTestFile(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.WriteFile(path, contents, 0o600); err != nil {
		t.Fatal(err)
	}
}
