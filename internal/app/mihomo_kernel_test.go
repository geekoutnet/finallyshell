package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/locales"
)

func TestMihomoDelayResultsAndConcurrency(t *testing.T) {
	fakeMihomoValidation(t)
	var active, peak atomic.Int32
	started := make(chan string, 12)
	ready := make(chan struct{}, 12)
	replaceMihomoTestFunc(t, &mihomoRuntimeDelay, func(_ *mihomo.Runtime, ctx context.Context, id string) (time.Duration, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		started <- id
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-ready:
		}
		if id == "n11" {
			return 0, context.DeadlineExceeded
		}
		return 62 * time.Millisecond, nil
	})
	a, p, tt := openMihomoTestWindow(t)
	for i := range 12 {
		n := mihomoTestNode(fmt.Sprintf("n%d", i), "", fmt.Sprintf("Sample %02d", i), "vless", "node.example.org", 443)
		a.mihomo.store.Nodes = append(a.mihomo.store.Nodes, n)
	}
	mihomoClick(t, tt, locales.MihomoTestDelay())
	if !tt.HasText(locales.MihomoTesting()) {
		t.Fatal("running tests were not shown")
	}
	for range 8 {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("delay worker did not start")
		}
	}
	if len(started) > 0 || peak.Load() != 8 || a.mihomo.mgr.delayActive != 8 || len(a.mihomo.mgr.delayQueue) != 4 {
		t.Fatal("delay test concurrency was not limited to eight")
	}
	for range 12 {
		ready <- struct{}{}
	}
	p.until(t, "delay tests complete", func() bool { return a.mihomo.mgr.delayActive == 0 })
	tt.Frame()
	if !tt.HasText("62 ms") || !tt.HasText(locales.MihomoDelayTimeout()) || a.mihomo.mgr.delays["n0"].at.IsZero() || peak.Load() > 8 {
		t.Fatal("timing and timeout results were not kept and shown")
	}
}

func TestMihomoLocalExecutableRecheckedAfterReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kernel.exe")
	if err := os.WriteFile(path, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	checks := 0
	replaceMihomoTestFunc(t, &mihomoCheckVersion, func(context.Context, string) error {
		checks++
		if checks > 1 {
			return mihomo.ErrWrongVersion
		}
		return nil
	})
	check := mihomoLocalKernelCheck(context.Background(), path)
	if check() != nil || check() != nil || checks != 1 {
		t.Fatal("the same local file was not reused after validation")
	}
	if err := os.WriteFile(path, []byte("replacement fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(check(), mihomo.ErrWrongVersion) || checks != 2 {
		t.Fatal("replacement was not checked before use")
	}
}

func TestMihomoMissingKernelDownload(t *testing.T) {
	replaceMihomoTestFunc(t, &mihomoKernelPath, func(*mihomo.Kernel) (string, error) { return "", mihomo.ErrNotInstalled })
	progress := make(chan struct{}, 1)
	stopped := make(chan struct{}, 1)
	failChecksum := false
	replaceMihomoTestFunc(t, &mihomoKernelInstall, func(_ *mihomo.Kernel, ctx context.Context, _ *http.Client, update func(mihomo.Progress)) error {
		if failChecksum {
			return mihomo.ErrChecksum
		}
		update(mihomo.Progress{Done: 5 << 20, Total: 20 << 20})
		progress <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return ctx.Err()
	})
	a, p, tt := openMihomoTestWindow(t)
	a.mihomo.store = mihomoTestStore()
	mihomoClick(t, tt, locales.MihomoTestDelay())
	button := locales.MihomoDownloadKernel(mihomo.Version)
	if !tt.HasText(button) || len(a.mihomo.mgr.delays) != 0 {
		t.Fatal("missing kernel did not offer the pinned download before testing")
	}
	mihomoClick(t, tt, button)
	p.until(t, "kernel download progress", func() bool {
		job := a.mihomo.mgr.kernelJob
		return job != nil && job.progress.Done > 0
	})
	<-progress
	if !tt.HasText("5.0 MB / 20.0 MB") {
		t.Fatal("download progress was not shown")
	}
	mihomoClick(t, tt, locales.MihomoCancelDownload())
	p.until(t, "canceled download", func() bool { return a.mihomo.mgr.kernelJob == nil })
	if len(stopped) != 1 || a.mihomo.mgr.kernelMessage != "" {
		t.Fatal("cancel did not stop the download")
	}
	failChecksum = true
	mihomoClick(t, tt, button)
	p.until(t, "checksum failure", func() bool { return a.mihomo.mgr.kernelJob == nil })
	tt.Frame()
	if !tt.HasText(locales.MihomoChecksumFailed()) {
		t.Fatal("checksum mismatch did not explain the refused download")
	}
}

func TestMihomoLocalExecutableAndSettings(t *testing.T) {
	wrong := filepath.Join(t.TempDir(), "wrong-version.exe")
	correct := filepath.Join(t.TempDir(), "pinned-version.exe")
	replaceMihomoTestFunc(t, &mihomoKernelPath, func(k *mihomo.Kernel) (string, error) {
		if k.Local == "" {
			return "", mihomo.ErrNotInstalled
		}
		return k.Local, nil
	})
	replaceMihomoTestFunc(t, &mihomoCheckVersion, func(_ context.Context, path string) error {
		if path != correct {
			return mihomo.ErrWrongVersion
		}
		return nil
	})
	a, p, tt := openMihomoTestWindow(t)
	p.pick(wrong)
	mihomoClick(t, tt, locales.MihomoChooseKernel())
	p.until(t, "version refusal", func() bool { return a.mihomo.mgr.kernelJob == nil })
	if a.mihomo.store.Settings.LocalKernel != "" || !tt.HasText(locales.MihomoWrongVersion(mihomo.Version)) {
		t.Fatal("incorrect executable was not refused with the required version")
	}
	p.pick(correct)
	mihomoClick(t, tt, locales.MihomoChooseKernel())
	p.until(t, "selected local executable", func() bool { return a.mihomo.mgr.kernelJob == nil })
	if a.mihomo.kernel.Local != correct {
		t.Fatal("the validated executable was not applied")
	}
	mihomoClick(t, tt, locales.MihomoSettings())
	form := a.mihomo.mgr.settings
	form.url, form.timeout = "https://test.example.org/generate_204", "2500"
	tt.Frame()
	mihomoClick(t, tt, locales.Save())
	store, err := config.LoadMihomo()
	if err != nil || store.Settings.LocalKernel != correct || store.Settings.TestURL != form.url || store.Settings.TestTimeout != 2500 {
		t.Fatal("the executable and delay settings were not persisted")
	}
}

func TestMihomoKernelExitBanner(t *testing.T) {
	fakeMihomoValidation(t)
	a, _, tt := openMihomoTestWindow(t)
	a.mihomo.store = mihomoTestStore()
	const sensitive = "test-only-value"
	a.mihomo.store.Nodes[0].Proxy["uuid"] = sensitive
	exit := &mihomo.ExitError{Code: 1, Log: "kernel diagnostic\ninfo " + sensitive + "\nsource https://fixture.invalid/?key=hidden"}
	if !errors.Is(exit, mihomo.ErrExited) {
		t.Fatal("incorrect exit fixture")
	}
	a.mihomoExited(exit)
	tt.Frame()
	if !tt.HasText(locales.MihomoExited()) {
		t.Fatal("unexpected exit was not shown")
	}
	mihomoClick(t, tt, locales.MihomoShowLog())
	if !tt.HasText(locales.MihomoKernelLog()) || mihomoLogText(exit.Log, a.mihomo.store.Nodes) != "kernel diagnostic\ninfo [redacted]" {
		t.Fatal("kernel log was not available with masked values")
	}
	mihomoClick(t, tt, locales.Close())
	mihomoClick(t, tt, locales.MihomoDismiss())
	if a.mihomo.mgr.exitErr != nil || tt.HasText(locales.MihomoExited()) {
		t.Fatal("kernel exit banner was not dismissed")
	}
}
