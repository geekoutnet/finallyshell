package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/mihomo"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

var (
	mihomoKernelPath    = (*mihomo.Kernel).Path
	mihomoKernelInstall = (*mihomo.Kernel).Install
	mihomoKernelRunning = (*mihomo.Runtime).Running
	mihomoCheckVersion  = mihomo.CheckVersion
	mihomoRuntimeUpdate = (*mihomo.Runtime).Update
	mihomoRuntimeClose  = (*mihomo.Runtime).Close
)

type mihomoKernelJob struct {
	progress mihomo.Progress
	cancel   context.CancelFunc
	download bool
}

type mihomoSettingsForm struct {
	url, timeout, problem string
}

// Check the saved executable lazily and recheck if its file changes.
func mihomoLocalKernelCheck(ctx context.Context, path string) func() error {
	if path == "" {
		return nil
	}
	var mu sync.Mutex
	var checked os.FileInfo
	var versionErr error
	return func() error {
		mu.Lock()
		defer mu.Unlock()
		current, err := os.Stat(path)
		if err != nil || !current.Mode().IsRegular() {
			return mihomo.ErrNotInstalled
		}
		if checked == nil || !os.SameFile(current, checked) ||
			current.Size() != checked.Size() || !current.ModTime().Equal(checked.ModTime()) {
			versionErr = mihomoCheckVersion(ctx, path)
			checked = current
		}
		return versionErr
	}
}

func mihomoCheckSelectedKernel(check func() error) error {
	if check == nil {
		return nil
	}
	return check()
}

func (a *App) mihomoKernelAvailable() bool {
	_, err := mihomoKernelPath(a.mihomo.kernel)
	return err == nil
}

func (a *App) mihomoKernelBanner(c *ui.Context, controlsInDialog bool) {
	m := &a.mihomo.mgr
	if a.mihomoKernelAvailable() && m.kernelJob == nil && !m.kernelNotice && m.kernelMessage == "" {
		return
	}
	ui.Column(c).Gap(4).Padding(7, 12).FillWidth().Background(colors.note).Children(func() {
		if controlsInDialog {
			widgets.Muted(c, locales.MihomoKernelNeeded()).FontSize(12)
			return
		}
		a.mihomoKernelControls(c)
	})
}

func (a *App) mihomoKernelControls(c *ui.Context) {
	m := &a.mihomo.mgr
	if m.kernelMessage != "" {
		ui.Text(c, m.kernelMessage).FontSize(12).TextColor(theme.Danger).FillWidth()
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().FillWidth().Children(func() {
		if job := m.kernelJob; job != nil {
			if !job.download {
				widgets.Muted(c, locales.MihomoCheckingKernel()).FontSize(12)
				return
			}
			text := locales.MihomoDownloading(mihomo.Version)
			if job.progress.Done > 0 {
				size := formatSize(job.progress.Done)
				if job.progress.Total > 0 {
					size += " / " + formatSize(job.progress.Total)
				}
				text += " · " + size
			}
			widgets.Muted(c, text).FontSize(12)
			if job.progress.Total > 0 {
				ui.Progress(c, min(1, float64(job.progress.Done)/float64(job.progress.Total))).Width(100)
			}
			if ui.Button(c, locales.MihomoCancelDownload()).Clicked() {
				job.cancel()
			}
			return
		}
		if !a.mihomoKernelAvailable() || m.kernelNotice {
			if ui.PrimaryButton(c, locales.MihomoDownloadKernel(mihomo.Version)).Clicked() {
				a.installMihomoKernel()
			}
		}
		if ui.Button(c, locales.MihomoChooseKernel()).Clicked() {
			a.chooseMihomoKernel()
		}
		if a.mihomo.store.Settings.LocalKernel != "" {
			downloaded := mihomo.NewKernel(a.mihomo.kernel.Dir)
			if _, err := mihomoKernelPath(downloaded); err == nil && ui.Button(c, locales.MihomoUseDownloaded()).Clicked() {
				job := &mihomoKernelJob{cancel: func() {}}
				m.kernelJob = job
				a.useMihomoKernel(job, "")
			}
		}
	})
}

func (a *App) installMihomoKernel() {
	m := &a.mihomo.mgr
	if m.kernelJob != nil || m.life.Err() != nil {
		return
	}
	kernel := a.mihomo.kernel
	runtime := a.mihomo.runtime
	ctx, cancel := context.WithCancel(m.life)
	job := &mihomoKernelJob{cancel: cancel, download: true}
	m.kernelJob, m.kernelMessage = job, ""
	client, _ := a.mihomoHTTPClient(config.MihomoViaSystem, "")
	go func() {
		defer cancel()
		if runtime != nil && mihomoKernelRunning(runtime) {
			a.post(func() { a.finishMihomoKernelJob(job, mihomo.ErrBusy) })
			return
		}
		defer client.CloseIdleConnections()
		var last time.Time
		err := mihomoKernelInstall(kernel, ctx, client, func(progress mihomo.Progress) {
			if time.Since(last) < 100*time.Millisecond && !(progress.Total > 0 && progress.Done >= progress.Total) {
				return
			}
			last = time.Now()
			a.post(func() { job.progress = progress })
		})
		a.post(func() {
			a.finishMihomoKernelJob(job, err)
		})
	}()
}

func (a *App) chooseMihomoKernel() {
	m := &a.mihomo.mgr
	if m.kernelJob != nil || m.life.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(m.life)
	job := &mihomoKernelJob{cancel: cancel}
	m.kernelJob, m.kernelMessage = job, ""
	title := locales.MihomoChooseKernel()
	go func() {
		defer cancel()
		path, err := a.plat.OpenFile(windowMihomo, title, "")
		if err != nil || path == "" || ctx.Err() != nil {
			a.post(func() { a.finishMihomoKernelJob(job, err) })
			return
		}
		err = mihomoCheckVersion(ctx, path)
		a.post(func() {
			if err != nil {
				a.finishMihomoKernelJob(job, err)
				return
			}
			a.useMihomoKernel(job, path)
		})
	}()
}

// Running may wait on the runtime's scheduler. Check it away from the UI
// thread, then change the saved path on the UI thread.
func (a *App) useMihomoKernel(job *mihomoKernelJob, path string) {
	m := &a.mihomo
	if m.mgr.delayActive != 0 || m.mgr.deleting != nil && m.mgr.deleting.busy || !m.kernelUse.TryLock() {
		a.finishMihomoKernelJob(job, mihomo.ErrBusy)
		return
	}
	runtime := m.runtime
	go func() {
		busy := runtime != nil && mihomoKernelRunning(runtime)
		a.post(func() {
			defer m.kernelUse.Unlock()
			if m.mgr.kernelJob != job || m.mgr.life.Err() != nil {
				return
			}
			if busy || runtime != m.runtime {
				a.finishMihomoKernelJob(job, mihomo.ErrBusy)
				return
			}
			next := cloneMihomoStore(a.mihomo.store)
			next.Settings.LocalKernel = path
			if a.saveMihomoStore(next) != nil {
				a.finishMihomoKernelJob(job, errMihomoSaveKernel)
				return
			}
			if runtime != nil && m.runtime != runtime {
				go mihomoRuntimeClose(runtime)
			}
			a.finishMihomoKernelJob(job, nil)
		})
	}()
}

var errMihomoSaveKernel = errors.New("saving the mihomo executable failed")

func (a *App) finishMihomoKernelJob(job *mihomoKernelJob, err error) {
	m := &a.mihomo.mgr
	if m.kernelJob != job || m.life.Err() != nil {
		return
	}
	m.kernelJob = nil
	if err == nil {
		m.kernelNotice, m.kernelMessage = !a.mihomoKernelAvailable(), ""
		if e := m.importing; e != nil {
			e.problem = ""
			a.prepareMihomoPreview(e)
		}
	} else if !errors.Is(err, context.Canceled) {
		m.kernelMessage = mihomoKernelErrorText(err)
	}
	a.runMihomoDelayQueue()
}

func mihomoKernelErrorText(err error) string {
	switch {
	case errors.Is(err, mihomo.ErrChecksum):
		return locales.MihomoChecksumFailed()
	case errors.Is(err, mihomo.ErrNotInstalled):
		return locales.MihomoKernelNeeded()
	case errors.Is(err, mihomo.ErrWrongVersion):
		return locales.MihomoWrongVersion(mihomo.Version)
	case errors.Is(err, mihomo.ErrBusy):
		return locales.MihomoKernelBusy()
	case errors.Is(err, mihomo.ErrUnsupported):
		return locales.MihomoKernelUnsupported()
	case errors.Is(err, errMihomoCheck):
		return locales.MihomoValidationFailed()
	case errors.Is(err, errMihomoSaveKernel):
		return locales.MihomoSaveFailed()
	default:
		return locales.MihomoKernelFailed()
	}
}

func (a *App) openMihomoSettings() {
	s := a.mihomo.store.Settings
	a.mihomo.mgr.settings = &mihomoSettingsForm{url: s.TestURLOrDefault(), timeout: strconv.FormatInt(s.TestTimeoutOrDefault().Milliseconds(), 10)}
}

func (a *App) mihomoSettingsView(c *ui.Context) {
	m := &a.mihomo.mgr
	f := m.settings
	if f == nil {
		return
	}
	open := true
	ui.Modal(c.Key("mihomo-settings"), &open, func() {
		ui.Column(c).Width(500).MaxWidthPercent(95).Gap(10).Children(func() {
			ui.Text(c, locales.MihomoSettings()).FontSize(17).Bold()
			ui.Field(c, locales.MihomoTestURL(), func() {
				ui.TextInput(c, &f.url).Label(locales.MihomoTestURL()).FillWidth()
			})
			ui.Field(c, locales.MihomoTestTimeout(), func() {
				ui.TextInput(c, &f.timeout).Label(locales.MihomoTestTimeout()).Width(110)
			})
			path := a.mihomo.store.Settings.LocalKernel
			text := locales.MihomoManagedKernel(mihomo.Version)
			if path != "" {
				text = locales.MihomoLocalKernel(filepath.Base(path))
			}
			ui.Text(c, text).SingleLine().Tooltip(path).FillWidth()
			a.mihomoKernelControls(c)
			if f.problem != "" {
				ui.Text(c, f.problem).TextColor(theme.Danger).FillWidth()
			}
			ui.Row(c).Gap(8).Justify(ui.End).Children(func() {
				if ui.Button(c, locales.Cancel()).Clicked() {
					open = false
				}
				if ui.PrimaryButton(c, locales.Save()).Clicked() {
					open = !a.saveMihomoSettings(f)
				}
			})
		})
	})
	if !open {
		m.settings = nil
	}
}

func (a *App) saveMihomoSettings(form *mihomoSettingsForm) bool {
	address := strings.TrimSpace(form.url)
	u := mihomoHTTPURL(address)
	if address != "" && (u == nil || u.User != nil) {
		form.problem = locales.MihomoURLInvalid()
		return false
	}
	ms, err := strconv.Atoi(strings.TrimSpace(form.timeout))
	if err != nil || ms <= 0 || ms > 1<<31-1 {
		form.problem = locales.MihomoTimeoutInvalid()
		return false
	}
	next := cloneMihomoStore(a.mihomo.store)
	next.Settings.TestURL, next.Settings.TestTimeout = address, ms
	if a.saveMihomoStore(next) != nil {
		form.problem = locales.MihomoSaveFailed()
		return false
	}
	return true
}

func (a *App) mihomoExitBanner(c *ui.Context) {
	m := &a.mihomo.mgr
	if m.exitErr == nil {
		return
	}
	ui.Row(c).Gap(8).Padding(8, 12).AlignItems(ui.Center).Background(colors.dangerBanner).Children(func() {
		ui.Text(c, locales.MihomoExited()).TextColor(theme.Danger).Grow(1).MinWidth(0)
		var exited *mihomo.ExitError
		if errors.As(m.exitErr, &exited) && exited.Log != "" && ui.Button(c, locales.MihomoShowLog()).Clicked() {
			m.showLog = true
		}
		if ui.Button(c, locales.MihomoDismiss()).Clicked() {
			m.exitErr, m.showLog = nil, false
		}
	})
}

func (a *App) mihomoLogView(c *ui.Context) {
	m := &a.mihomo.mgr
	var exit *mihomo.ExitError
	if !m.showLog || !errors.As(m.exitErr, &exit) {
		return
	}
	log := mihomoLogText(exit.Log, a.mihomo.store.Nodes)
	w, h := c.Size()
	ui.Modal(c.Key("mihomo-log"), &m.showLog, func() {
		ui.Column(c).Width(min(720, w-60)).Height(min(370, h-60)).Gap(8).Children(func() {
			ui.Text(c, locales.MihomoKernelLog()).FontSize(17).Bold()
			ui.TextArea(c, &log).ReadOnly(true).Grow(1).MinHeight(0).FillWidth()
			if ui.Button(c, locales.Close()).AlignSelf(ui.End).Clicked() {
				m.showLog = false
			}
		})
	})
}

func mihomoLogText(text string, nodes []*config.MihomoNode) string {
	// The process already masks its runtime secrets. Mask node credentials
	// as well and omit lines that look like URLs or configuration dumps.
	var secrets []string
	for _, node := range nodes {
		for _, key := range []string{"password", "uuid", "auth", "obfs-password", "username", "token", "private-key", "psk"} {
			if value, ok := node.Proxy[key].(string); ok {
				secrets = append(secrets, value)
			}
		}
	}
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "://") || strings.Contains(lower, "password") || strings.Contains(lower, "secret") || strings.Contains(lower, "token") {
			continue
		}
		lines = append(lines, bulkScrub(line, secrets))
	}
	return strings.Join(lines, "\n")
}
