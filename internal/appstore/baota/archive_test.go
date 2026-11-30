package baota

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"testing"
)

const testCompose = "services:\n  demo:\n    x-sample: ordinary\n"

func TestArchiveRoots(t *testing.T) {
	data := makeZIP(t, []zipEntry{
		{name: "ordinary/", mode: fs.ModeDir | 0755},
		{name: "ordinary/docker-compose.yml", text: testCompose},
		{name: "ordinary/.env", text: "LABEL=ordinary\n"},
		{name: "ordinary/config/example.txt", text: "example\n"},
		{name: "gpu/docker-compose.yml", text: strings.Replace(testCompose, "ordinary", "gpu", 1)},
		{name: "readme.txt", text: "sample"},
	})
	ordinary, err := OpenArchive(bytes.NewReader(data), int64(len(data)), "ordinary")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"docker-compose.yml": testCompose,
		".env":               "LABEL=ordinary\n",
		"config/example.txt": "example\n",
	} {
		content, err := ordinary.ReadFile(name)
		if err != nil || string(content) != want {
			t.Fatalf("%s: got %q, %v", name, content, err)
		}
		content[0] = 'x'
		content, err = ordinary.ReadFile(name)
		if err != nil || string(content) != want {
			t.Fatalf("%s: changed after caller mutation", name)
		}
	}
	gpu, err := OpenArchive(bytes.NewReader(data), int64(len(data)), "gpu")
	if err != nil {
		t.Fatal(err)
	}
	compose, err := gpu.ReadFile("docker-compose.yml")
	if err != nil || !strings.Contains(string(compose), "x-sample: gpu") {
		t.Fatalf("GPU compose: %q, %v", compose, err)
	}
	for _, missing := range []string{".env", "config/example.txt"} {
		if _, err := gpu.ReadFile(missing); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: got %v, want missing", missing, err)
		}
	}
	if _, err := gpu.ReadFile("config//example.txt"); !errors.Is(err, ErrInvalid) {
		t.Errorf("unsafe request: %v", err)
	}
}

func TestArchiveValidation(t *testing.T) {
	base := zipEntry{name: "docker-compose.yml", text: testCompose}
	for _, test := range []struct {
		name    string
		entries []zipEntry
		root    string
		want    error
	}{
		{"missing compose", []zipEntry{{name: "notes.txt"}}, ".", fs.ErrNotExist},
		{"compose directory", []zipEntry{{name: "docker-compose.yml/"}}, ".", ErrInvalid},
		{"missing root", []zipEntry{base}, "gpu", fs.ErrNotExist},
		{"invalid root", []zipEntry{base}, "gpu/.", ErrInvalid},
		{"duplicate file", []zipEntry{base, base}, ".", ErrDuplicate},
		{"file and directory", []zipEntry{base, {name: "config"}, {name: "config/example.txt"}}, ".", ErrInvalid},
		{"non-regular file", []zipEntry{base, {name: "reference", mode: fs.ModeSymlink | 0777, text: "example.txt"}}, ".", ErrInvalid},
		{"noncanonical member", []zipEntry{base, {name: "config//example.txt"}}, ".", ErrInvalid},
		{"nonportable member", []zipEntry{base, {name: "config\\example.txt"}}, ".", ErrInvalid},
		{"oversize member", []zipEntry{base, {name: "oversize", text: strings.Repeat("x", MaxFileBytes+1)}}, ".", ErrLimit},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := makeZIP(t, test.entries)
			if _, err := OpenArchive(bytes.NewReader(data), int64(len(data)), test.root); !errors.Is(err, test.want) {
				t.Fatalf("got %v, want %v", err, test.want)
			}
		})
	}
	entries := []zipEntry{base}
	for i := 0; i < MaxArchiveEntries; i++ {
		entries = append(entries, zipEntry{name: fmt.Sprintf("config/file-%d", i)})
	}
	data := makeZIP(t, entries)
	if _, err := OpenArchive(bytes.NewReader(data), int64(len(data)), "."); !errors.Is(err, ErrLimit) {
		t.Errorf("entry count: %v", err)
	}
	if _, err := OpenArchive(bytes.NewReader(nil), MaxArchiveBytes+1, "."); !errors.Is(err, ErrLimit) {
		t.Errorf("archive size: %v", err)
	}
	if _, err := OpenArchive(strings.NewReader("not a zip"), 9, "."); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad ZIP: %v", err)
	}
	entries = []zipEntry{base}
	text := strings.Repeat("x", MaxFileBytes)
	for i := 0; i < MaxUncompressedZIP/MaxFileBytes; i++ {
		entries = append(entries, zipEntry{name: fmt.Sprintf("config/file-%d", i), text: text})
	}
	data = makeZIP(t, entries)
	if _, err := OpenArchive(bytes.NewReader(data), int64(len(data)), "."); !errors.Is(err, ErrLimit) {
		t.Errorf("total uncompressed size: %v", err)
	}
}

func TestArchiveInvalidContent(t *testing.T) {
	for _, test := range []struct{ name, compose, env, target string }{
		{"bad YAML", "services: [\n", "", "docker-compose.yml"},
		{"missing services", "name: example\n", "", "docker-compose.yml"},
		{"services array", "services: [demo]\n", "", "docker-compose.yml"},
		{"service string", "services: {demo: example}\n", "", "docker-compose.yml"},
		{"multiple documents", testCompose + "---\nname: example\n", "", "docker-compose.yml"},
		{"bad text encoding", testCompose, "LABEL=\xff\n", ".env"},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := makeZIP(t, []zipEntry{{name: "docker-compose.yml", text: test.compose}, {name: ".env", text: test.env}})
			archive, err := OpenArchive(bytes.NewReader(data), int64(len(data)), ".")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := archive.ReadFile(test.target); !errors.Is(err, ErrInvalid) {
				t.Fatalf("got %v, want invalid resource", err)
			}
		})
	}
}

func TestArchiveCorruptionIsReportedOnRead(t *testing.T) {
	const text = "unique synthetic content"
	data := makeZIP(t, []zipEntry{
		{name: "docker-compose.yml", text: testCompose},
		{name: "config/example.txt", text: text, stored: true},
	})
	start := bytes.Index(data, []byte(text))
	if start < 0 {
		t.Fatal("synthetic stored member not found")
	}
	data[start] = 'U'
	archive, err := OpenArchive(bytes.NewReader(data), int64(len(data)), ".")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := archive.ReadFile("docker-compose.yml"); err != nil {
		t.Fatal(err)
	}
	if _, err := archive.ReadFile("config/example.txt"); !errors.Is(err, zip.ErrChecksum) {
		t.Fatalf("got %v, want a checksum error", err)
	}
}

func TestArchiveBackingFailureIsNotMissingMember(t *testing.T) {
	data := makeZIP(t, []zipEntry{{name: "docker-compose.yml", text: testCompose}})
	input := &failingReaderAt{ReaderAt: bytes.NewReader(data)}
	archive, err := OpenArchive(input, int64(len(data)), ".")
	if err != nil {
		t.Fatal(err)
	}
	input.fail = true
	if _, err := archive.ReadFile(composeFile); !errors.Is(err, ErrInvalid) || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("could not distinguish backing read failure from missing member: %v", err)
	}
	if _, err := OpenArchive(input, int64(len(data)), "."); !errors.Is(err, ErrInvalid) || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("could not distinguish backing open failure from missing root: %v", err)
	}
}

type failingReaderAt struct {
	io.ReaderAt
	fail bool
}

func (r *failingReaderAt) ReadAt(p []byte, offset int64) (int, error) {
	if r.fail {
		return 0, fs.ErrNotExist
	}
	return r.ReaderAt.ReadAt(p, offset)
}

func TestComposeLimits(t *testing.T) {
	for name, text := range map[string]string{
		"bytes": testCompose + strings.Repeat("#", maxComposeBytes),
		"flow depth": testCompose + "x-extra: " + strings.Repeat("[", maxComposeDepth+1) +
			"value" + strings.Repeat("]", maxComposeDepth+1) + "\n",
		"tokens": testCompose + "x-extra: [" + strings.Repeat("1, ", maxComposeTokens/2) + "2]\n",
	} {
		t.Run(name, func(t *testing.T) {
			data := makeZIP(t, []zipEntry{{name: "docker-compose.yml", text: text}})
			archive, err := OpenArchive(bytes.NewReader(data), int64(len(data)), ".")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := archive.ReadFile("docker-compose.yml"); !errors.Is(err, ErrLimit) {
				t.Fatalf("got %v, want a size limit error", err)
			}
		})
	}
}

type zipEntry struct {
	name, text string
	mode       fs.FileMode
	stored     bool
}

func makeZIP(t *testing.T, entries []zipEntry) []byte {
	t.Helper()
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		if entry.stored {
			header.Method = zip.Store
		}
		if entry.mode != 0 {
			header.SetMode(entry.mode)
		}
		writer, err := archive.CreateHeader(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(entry.text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}
