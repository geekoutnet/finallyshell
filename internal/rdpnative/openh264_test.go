package rdpnative

import (
	"bytes"
	"compress/bzip2"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"
)

// The download is unpacked and kept only with the SHA-256 of Cisco's build;
// another file is refused. testdata/hello.txt.bz2 is "hello\n" packed, as
// Go's package only unpacks.
func TestFetchOpenH264(t *testing.T) {
	key := runtime.GOOS + "-" + runtime.GOARCH
	if _, ok := openH264Builds[key]; !ok {
		t.Skip("H.264 on", key, "takes no OpenH264")
	}
	packed, err := os.ReadFile("testdata/hello.txt.bz2")
	if err != nil {
		t.Fatal(err)
	}
	unpacked, err := io.ReadAll(bzip2.NewReader(bytes.NewReader(packed)))
	if err != nil || string(unpacked) != "hello\n" {
		t.Fatalf("the test's bzip2: %q %v", unpacked, err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(packed) }))
	defer srv.Close()
	oldURL, oldBuild := openH264URL, openH264Builds[key]
	t.Cleanup(func() {
		openH264URL, openH264Builds[key] = oldURL, oldBuild
		openH264.path = ""
	})
	openH264URL = srv.URL + "/"
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("LocalAppData", t.TempDir())
	openH264.path = ""

	// Not Cisco's: refused, and nothing kept.
	if _, err := FetchOpenH264(context.Background()); err == nil {
		t.Fatal("a library of another SHA-256 was kept")
	}
	if OpenH264Path() != "" {
		t.Fatal("OpenH264Path names a refused download")
	}

	openH264Builds[key] = openH264Build{oldBuild.file, hexSHA256(unpacked)}
	p, err := FetchOpenH264(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(p); string(data) != "hello\n" || OpenH264Path() != p {
		t.Errorf("kept %q at %s; OpenH264Path %q", data, p, OpenH264Path())
	}
}

// Every build names a file of Cisco's and a SHA-256.
func TestOpenH264Builds(t *testing.T) {
	for k, b := range openH264Builds {
		if len(b.sha256) != 64 || b.file == "" {
			t.Errorf("%s: %+v", k, b)
		}
	}
}
