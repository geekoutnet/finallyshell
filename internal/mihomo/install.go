package mihomo

import (
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Installing the kernel: Dir/<Version>/mihomo[.exe], unpacked from the
// pinned Asset into a temporary folder next to it and moved in whole, so
// it is complete or absent, with kernel.json beside it. Only the pinned
// version is ever installed or run. Model: internal/browserkernel.

// Progress is a download's: Done of Total bytes, Total 0 when unknown.
type Progress struct {
	Done, Total int64
}

// Kernel finds, downloads and checks the kernel.
type Kernel struct {
	// Dir is the kernels' folder: config.MihomoDir()/kernel.
	Dir          string
	GOOS, GOARCH string
	// Local is an executable of the user's own, used instead of the
	// download when set (config.MihomoSettings.LocalKernel).
	Local string

	assetFor func(goos, goarch string) (Asset, error)
}

// NewKernel is a Kernel for dir, for this system.
func NewKernel(dir string) *Kernel {
	return &Kernel{Dir: dir, GOOS: runtime.GOOS, GOARCH: runtime.GOARCH}
}

// Path is the executable to run: Local when set, else the installed
// download; ErrNotInstalled for none. Call CheckVersion before using a
// local executable. Path only checks the file on disk.
func (k *Kernel) Path() (string, error) {
	if k.Local != "" {
		if regularFile(k.Local) {
			return k.Local, nil
		}
	} else if k.Installed() {
		return filepath.Join(k.installDir(), executableName(k.GOOS)), nil
	}
	return "", ErrNotInstalled
}

// Installed reports whether the pinned download is installed.
func (k *Kernel) Installed() bool {
	dir := k.installDir()
	return regularFile(filepath.Join(dir, executableName(k.GOOS))) && regularFile(filepath.Join(dir, manifestName))
}

const manifestName = "kernel.json"

type kernelManifest struct {
	Version     string    `json:"version"`
	Platform    string    `json:"platform"`
	Size        int64     `json:"size"`
	InstalledAt time.Time `json:"installedAt"`
}

func (k *Kernel) installDir() string { return filepath.Join(k.Dir, Version) }

func executableName(goos string) string {
	if goos == "windows" {
		return "mihomo.exe"
	}
	return "mihomo"
}

func regularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// Install downloads the pinned Asset with c, checks its SHA256
// (ErrChecksum), unpacks it and swaps it in, calling progress as it goes.
// It resumes or retries a transient failure, as browserkernel does, and
// gives up when ctx ends. ErrBusy while the download is in use or another
// install or removal is in progress.
func (k *Kernel) Install(ctx context.Context, c *http.Client, progress func(Progress)) error {
	dest, err := filepath.Abs(k.installDir())
	if err != nil {
		return err
	}
	end, err := claimKernel(dest, false)
	if err != nil {
		return err
	}
	defer end()
	if err := ctx.Err(); err != nil {
		return err
	}
	lookup := k.assetFor
	if lookup == nil {
		lookup = AssetFor
	}
	asset, err := lookup(k.GOOS, k.GOARCH)
	if err != nil {
		return err
	}
	root := filepath.Dir(dest)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	work, err := os.MkdirTemp(root, ".mihomo-install-")
	if err != nil {
		return err
	}
	defer removeKernelDir(work)
	archive := filepath.Join(work, "download")
	if err := downloadKernel(ctx, c, asset, archive, progress); err != nil {
		return err
	}
	size, err := unpackKernel(ctx, asset.Format, archive, filepath.Join(work, executableName(k.GOOS)))
	if err != nil {
		return fmt.Errorf("unpack mihomo: %w", err)
	}
	if err := retryKernelFile(ctx, func() error { return os.Remove(archive) }); err != nil {
		return err
	}
	manifest := kernelManifest{
		Version: Version, Platform: k.GOOS + "/" + k.GOARCH,
		Size: size, InstalledAt: time.Now().UTC(),
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(work, manifestName), append(data, '\n'), 0o600); err != nil {
		return err
	}
	return replaceKernelDir(ctx, work, dest)
}

// Remove deletes the installed download; ErrBusy while it runs.
func (k *Kernel) Remove() error {
	dir, err := filepath.Abs(k.installDir())
	if err != nil {
		return err
	}
	end, err := claimKernel(dir, false)
	if err != nil {
		return err
	}
	defer end()
	if _, err := os.Lstat(dir); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	trash, err := os.MkdirTemp(filepath.Dir(dir), ".mihomo-remove-")
	if err != nil {
		return err
	}
	if err := renameKernelDir(context.Background(), dir, filepath.Join(trash, "kernel")); err != nil {
		_ = os.Remove(trash)
		return err
	}
	return removeKernelDir(trash)
}

func replaceKernelDir(ctx context.Context, work, dest string) error {
	if _, err := os.Lstat(dest); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return renameKernelDir(ctx, work, dest)
		}
		return err
	}
	backup, err := os.MkdirTemp(filepath.Dir(dest), ".mihomo-previous-")
	if err != nil {
		return err
	}
	previous := filepath.Join(backup, "kernel")
	if err := renameKernelDir(ctx, dest, previous); err != nil {
		_ = os.Remove(backup)
		return err
	}
	if err := renameKernelDir(ctx, work, dest); err != nil {
		if rollbackErr := renameKernelDir(context.Background(), previous, dest); rollbackErr != nil {
			return errors.Join(err, fmt.Errorf("restore previous mihomo installation: %w", rollbackErr))
		}
		_ = os.Remove(backup)
		return err
	}
	_ = removeKernelDir(backup)
	return nil
}

func renameKernelDir(ctx context.Context, from, to string) error {
	return retryKernelFile(ctx, func() error { return os.Rename(from, to) })
}

func removeKernelDir(dir string) error {
	return retryKernelFile(context.Background(), func() error { return os.RemoveAll(dir) })
}

// Windows can hold newly unpacked files open briefly for virus scanning.
func retryKernelFile(ctx context.Context, operation func() error) error {
	deadline := time.Now().Add(30 * time.Second)
	for delay := 10 * time.Millisecond; ; delay = min(2*delay, 500*time.Millisecond) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := operation()
		if err == nil || !retryKernelFileError(err) || time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

type kernelUse struct {
	busy  bool
	inUse int
}

var (
	kernelUseMu sync.Mutex
	kernelUses  = make(map[string]kernelUse)
)

// acquire is shared by all processes and Kernel values for the same
// installed executable. Start only receives an executable path.
func acquire(exe string) (func(), error) {
	if !managedExecutable(exe) {
		resolved, err := filepath.EvalSymlinks(exe)
		if err != nil || !managedExecutable(resolved) {
			return func() {}, nil
		}
		exe = resolved
	}
	return claimKernel(filepath.Dir(exe), true)
}

func managedExecutable(exe string) bool {
	return strings.EqualFold(filepath.Base(exe), executableName(runtime.GOOS)) && strings.EqualFold(filepath.Base(filepath.Dir(exe)), Version)
}

func claimKernel(dir string, running bool) (func(), error) {
	if parent, err := filepath.EvalSymlinks(filepath.Dir(dir)); err == nil {
		dir = filepath.Join(parent, filepath.Base(dir))
	}
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	kernelUseMu.Lock()
	defer kernelUseMu.Unlock()
	use := kernelUses[dir]
	if use.busy || !running && use.inUse > 0 {
		return nil, ErrBusy
	}
	if running {
		use.inUse++
	} else {
		use.busy = true
	}
	kernelUses[dir] = use
	return func() { release(dir, running) }, nil
}

func release(dir string, running bool) {
	kernelUseMu.Lock()
	defer kernelUseMu.Unlock()
	use := kernelUses[dir]
	if running {
		use.inUse--
	} else {
		use.busy = false
	}
	if use.inUse == 0 && !use.busy {
		delete(kernelUses, dir)
	} else {
		kernelUses[dir] = use
	}
}

const (
	downloadAttempts = 4
	maxKernelArchive = 128 << 20
	maxKernelBinary  = 256 << 20
)

func downloadKernel(ctx context.Context, c *http.Client, asset Asset, dest string, progress func(Progress)) error {
	if c == nil {
		c = http.DefaultClient
	}
	for attempt := 1; ; attempt++ {
		retry, err := fetchKernel(ctx, c, asset, dest, progress)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !retry || attempt == downloadAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond << (attempt - 1)):
		}
	}
}

func fetchKernel(ctx context.Context, client *http.Client, asset Asset, dest string, progress func(Progress)) (retry bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stall := time.AfterFunc(time.Minute, cancel)
	defer stall.Stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return false, errors.New("invalid mihomo download URL")
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return true, errors.New("mihomo download timed out")
		}
		var requestErr *url.Error
		if errors.As(err, &requestErr) {
			err = requestErr.Err
		}
		return true, fmt.Errorf("download mihomo: %s", safeDiagnostic(err.Error()))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		retry := resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return retry, fmt.Errorf("download mihomo: HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxKernelArchive {
		return false, errors.New("mihomo download is too large")
	}
	file, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return false, err
	}
	defer func() {
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
	}()
	digest := sha256.New()
	state := Progress{Total: max(0, resp.ContentLength)}
	if progress != nil {
		progress(state)
	}
	buf := make([]byte, 128<<10)
	lastUpdate := time.Now()
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			stall.Reset(time.Minute)
			state.Done += int64(n)
			if state.Done > maxKernelArchive {
				return false, errors.New("mihomo download is too large")
			}
			if _, err := file.Write(buf[:n]); err != nil {
				return false, err
			}
			_, _ = digest.Write(buf[:n])
			if progress != nil && time.Since(lastUpdate) >= 200*time.Millisecond {
				progress(state)
				lastUpdate = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if ctx.Err() != nil {
				return true, errors.New("mihomo download timed out")
			}
			return true, fmt.Errorf("read mihomo download: %s", safeDiagnostic(readErr.Error()))
		}
	}
	if state.Total > 0 && state.Done != state.Total {
		return true, io.ErrUnexpectedEOF
	}
	if progress != nil {
		progress(state)
	}
	if !strings.EqualFold(hex.EncodeToString(digest.Sum(nil)), asset.SHA256) {
		return false, ErrChecksum
	}
	return false, nil
}

func unpackKernel(ctx context.Context, format, archive, exe string) (int64, error) {
	switch format {
	case "zip":
		zr, err := zip.OpenReader(archive)
		if zr != nil {
			defer zr.Close()
		}
		if errors.Is(err, zip.ErrInsecurePath) {
			return 0, errors.New("invalid archive path")
		}
		if err != nil {
			return 0, err
		}
		var binary *zip.File
		for _, entry := range zr.File {
			name := strings.TrimSuffix(entry.Name, "/")
			if !fs.ValidPath(name) || strings.ContainsAny(name, `\:`) || !filepath.IsLocal(filepath.FromSlash(name)) {
				return 0, errors.New("invalid archive path")
			}
			if entry.FileInfo().IsDir() {
				continue
			}
			if !entry.Mode().IsRegular() {
				return 0, errors.New("non-regular file in mihomo archive")
			}
			base := strings.ToLower(path.Base(name))
			if strings.HasPrefix(base, "mihomo") && strings.HasSuffix(base, ".exe") {
				if binary != nil {
					return 0, errors.New("multiple executables in mihomo archive")
				}
				binary = entry
			}
		}
		if binary == nil {
			return 0, errors.New("no executable in mihomo archive")
		}
		body, err := binary.Open()
		if err != nil {
			return 0, err
		}
		defer body.Close()
		return writeKernelExecutable(ctx, exe, body)
	case "gz":
		file, err := os.Open(archive)
		if err != nil {
			return 0, err
		}
		defer file.Close()
		compressed := bufio.NewReader(file)
		body, err := gzip.NewReader(compressed)
		if err != nil {
			return 0, err
		}
		defer body.Close()
		body.Multistream(false)
		size, err := writeKernelExecutable(ctx, exe, body)
		if err != nil {
			return 0, err
		}
		if _, err := compressed.Peek(1); err != io.EOF {
			return 0, errors.New("unexpected data after mihomo gzip member")
		}
		return size, nil
	default:
		return 0, errors.New("unknown mihomo archive format")
	}
}

type kernelContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r kernelContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func writeKernelExecutable(ctx context.Context, exe string, body io.Reader) (int64, error) {
	file, err := os.OpenFile(exe, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(file, kernelContextReader{ctx, io.LimitReader(body, maxKernelBinary+1)})
	closeErr := file.Close()
	if err != nil {
		return 0, err
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if n == 0 || n > maxKernelBinary {
		return 0, errors.New("invalid size of unpacked mihomo executable")
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(exe, 0o755); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// CheckVersion runs `exe -v` and fails with ErrWrongVersion unless it
// says Version.
func CheckVersion(ctx context.Context, exe string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	code, output, err := runKernelCommand(ctx, exe, "", true, nil, "-v")
	if err != nil {
		return err
	}
	fields := strings.Fields(output)
	if code == 0 && len(fields) >= 3 && fields[0] == "Mihomo" && fields[1] == "Meta" && fields[2] == Version {
		return nil
	}
	if output = shortDiagnostic(output); output != "" {
		return fmt.Errorf("%w: %s", ErrWrongVersion, output)
	}
	return ErrWrongVersion
}

// Check runs `exe -t -d dir -f file`, mihomo's test of a configuration,
// and returns what it says when it fails.
func Check(ctx context.Context, exe, dir, file string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	dir, file, err := kernelConfigPaths(dir, file)
	if err != nil {
		return err
	}
	secrets, usable := configDiagnosticSecrets(file)
	code, output, err := runKernelCommand(ctx, exe, dir, usable, secrets, "-t", "-d", dir, "-f", file)
	if err != nil || code == 0 {
		return err
	}
	if output = shortDiagnostic(output); output != "" {
		return fmt.Errorf("mihomo configuration check failed (exit %d): %s", code, output)
	}
	return fmt.Errorf("mihomo configuration check failed (exit %d)", code)
}
