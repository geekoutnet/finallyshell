package rdpnative

import (
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
)

// OpenH264 is a build of Cisco's OpenH264 for a platform: Cisco's license
// covers the H.264 patents for its own builds, downloaded by each user
// from Cisco, which is why the app downloads it rather than ship it. The
// SHA-256 is that of the library unpacked, as the openh264 crate's list
// of Cisco's builds has it: the library refuses any other.
type openH264Build struct {
	file   string // at https://ciscobinary.openh264.org/<file>.bz2
	sha256 string
}

// openH264Builds are OpenH264 2.7.0's, by GOOS-GOARCH. Windows has its own
// H.264 decoder (Media Foundation).
var openH264Builds = map[string]openH264Build{
	"darwin-arm64": {"libopenh264-2.7.0-mac-arm64.dylib", "2e1ae3cd10c08328ca03a1f304fd2a1a2a7e5658c6d5a8582101a963f7995ef0"},
	"darwin-amd64": {"libopenh264-2.7.0-mac-x64.dylib", "31d38bcbe9348e9b44ca38dd08fa1e2af79ffce6521276449ef05e3cd39136f4"},
	"linux-amd64":  {"libopenh264-2.7.0-linux64.8.so", "1522f873a482923c5ec018a4415e1866898197528828c50f90fd300c94620df3"},
	"linux-arm64":  {"libopenh264-2.7.0-linux-arm64.8.so", "9ac664b0154fd0868491c2a904397b8a05779874c0603b8b1f16ad15de1ffd82"},
}

// OpenH264Attribution is the notice Cisco's license asks the app to show
// where it offers the codec.
const OpenH264Attribution = "OpenH264 Video Codec provided by Cisco Systems, Inc."

// openH264URL is where Cisco serves its builds; tests replace it.
var openH264URL = "https://ciscobinary.openh264.org/"

// NeedsOpenH264 tells whether H.264 on this platform takes OpenH264, which
// FetchOpenH264 downloads; Windows decodes it itself.
func NeedsOpenH264() bool {
	_, ok := openH264Builds[runtime.GOOS+"-"+runtime.GOARCH]
	return ok
}

var openH264 struct {
	mu   sync.Mutex
	path string // checked, once
}

// openH264Path is where the app keeps the library.
func openH264Path(b openH264Build) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "finallyshell", "openh264", b.file), nil
}

// OpenH264Path is the library downloaded before, checked, or "" when there
// is none.
func OpenH264Path() string {
	b, ok := openH264Builds[runtime.GOOS+"-"+runtime.GOARCH]
	if !ok {
		return ""
	}
	openH264.mu.Lock()
	defer openH264.mu.Unlock()
	if openH264.path != "" {
		return openH264.path
	}
	p, err := openH264Path(b)
	if err != nil {
		return ""
	}
	data, err := os.ReadFile(p)
	if err != nil || hexSHA256(data) != b.sha256 {
		return ""
	}
	openH264.path = p
	return p
}

// FetchOpenH264 downloads Cisco's OpenH264 for this platform, unless it
// is there, and returns its path. It checks the library's SHA-256 before
// keeping it.
func FetchOpenH264(ctx context.Context) (string, error) {
	if p := OpenH264Path(); p != "" {
		return p, nil
	}
	b, ok := openH264Builds[runtime.GOOS+"-"+runtime.GOARCH]
	if !ok {
		return "", errors.ErrUnsupported
	}
	p, err := openH264Path(b)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, openH264URL+b.file+".bz2", nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading OpenH264: %s", resp.Status)
	}
	// About 1 MB packed, 2 unpacked: 32 MB is far beyond either.
	data, err := io.ReadAll(io.LimitReader(bzip2.NewReader(io.LimitReader(resp.Body, 32<<20)), 32<<20))
	if err != nil {
		return "", fmt.Errorf("downloading OpenH264: %w", err)
	}
	if got := hexSHA256(data); got != b.sha256 {
		return "", fmt.Errorf("downloading OpenH264: SHA-256 %s is not that of Cisco's %s", got, b.file)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".openh264-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return "", err
	}
	openH264.mu.Lock()
	openH264.path = p
	openH264.mu.Unlock()
	return p, nil
}

func hexSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
