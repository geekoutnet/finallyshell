package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

const (
	ctrLogTail = iota
	ctrLogThreeDays
	ctrLogSevenDays
	ctrLogAll
	ctrLogCustom
)

func (d *dockerLogsDialog) logRange(now time.Time) (since, until int64, valid bool) {
	switch d.rangeMode {
	case ctrLogThreeDays:
		return now.AddDate(0, 0, -3).Unix(), 0, true
	case ctrLogSevenDays:
		return now.AddDate(0, 0, -7).Unix(), 0, true
	case ctrLogAll:
		return 0, 0, d.allConfirmed
	case ctrLogCustom:
		start, startErr := time.ParseInLocation(time.DateOnly, strings.TrimSpace(d.startDate), now.Location())
		end, endErr := time.ParseInLocation(time.DateOnly, strings.TrimSpace(d.endDate), now.Location())
		return start.Unix(), end.AddDate(0, 0, 1).Unix(), startErr == nil && endErr == nil && start.Unix() > 0 && !end.Before(start) && !end.After(now)
	}
	return 0, 0, true
}

func (a *App) ctrLogSpecialView(c *ui.Context, d *dockerLogsDialog, height float32) bool {
	if d.confirmAll {
		ui.Text(c, locales.DockerCtrLAllWarning()).FillWidth()
		if ctrLogConfirmButtons(c, locales.DockerCtrLAll(), &d.confirmAll) {
			d.confirmAll, d.allConfirmed, d.rangeMode = false, true, ctrLogAll
			a.refreshCtrLogs(d)
		}
		return true
	}
	if d.clear {
		ui.Text(c, locales.DockerCtrLClearWarning(d.target.name)).FillWidth()
		reason := ctrClearLogReason(d.target)
		ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
			if ui.Button(c, locales.Cancel()).Clicked() {
				d.clear = false
			}
			if ui.PrimaryButton(c, locales.DockerCtrLClear()).Disabled(reason != "").Tooltip(reason).Clicked() {
				d.clear = false
				a.clearCtrLog(d.target, &d.clearWork, func() {
					d.output = ""
					a.refreshCtrLogs(d)
					if d.size != nil {
						a.readCtrLogSizes(d.target, d.size, true, []string{d.target.id})
					}
					if d.returnTo != nil && d.returnTo.logManager != nil {
						a.refreshCtrLogManager(d.returnTo.logManager, true)
					}
				})
			}
		})
		return true
	}
	if d.clearWork != nil {
		show := true
		dockerWorkView(c, d.clearWork, height, &show)
		if !show {
			d.clearWork = nil
		}
		return true
	}
	labels := []string{locales.DockerCtrLRangeTail(), locales.DockerCtrLThreeDays(), locales.DockerCtrLSevenDays(), locales.DockerCtrLAll(), locales.DockerCtrLCustom()}
	mode := d.rangeMode
	ui.Segmented(c, &mode, labels...).Label(locales.DockerCtrLRange())
	if mode != d.rangeMode {
		if mode == ctrLogAll {
			d.confirmAll = true
		} else {
			d.rangeMode, d.allConfirmed = mode, false
			a.refreshCtrLogs(d)
		}
		c.Invalidate()
	}
	if d.rangeMode == ctrLogCustom {
		ctrFieldRow(c, ctrFormField{locales.DockerCtrLFrom(), &d.startDate, "YYYY-MM-DD"}, ctrFormField{locales.DockerCtrLUntil(), &d.endDate, "YYYY-MM-DD"})
		if _, _, valid := d.logRange(time.Now()); !valid && (d.startDate != "" || d.endDate != "") {
			widgets.Muted(c, locales.DockerCtrLDateError()).FontSize(12)
		}
	}
	a.ctrLogSizeLine(c, d)
	if transfer := d.transfer; transfer != nil {
		if transfer.err != "" {
			ui.Text(c, transfer.err).TextColor(theme.Danger).MaxLines(2).Selectable()
		} else if transfer.done {
			widgets.Muted(c, locales.DockerCtrLDownloaded()).FontSize(12)
		} else {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Label(locales.DockerCtrLDownloading())
				widgets.Muted(c, locales.DockerCtrLDownloading()).FontSize(12)
				if transfer.cancel != nil && ui.Button(c, locales.Cancel()).Clicked() {
					transfer.cancel()
				}
			})
		}
	}
	return false
}

func ctrLogConfirmButtons(c *ui.Context, label string, pending *bool) (confirmed bool) {
	ui.Row(c).Justify(ui.End).Gap(8).Children(func() {
		if ui.Button(c, locales.Cancel()).Clicked() {
			*pending = false
		}
		confirmed = ui.PrimaryButton(c, label).Clicked()
	})
	return confirmed
}

func (a *App) refreshCtrLogs(d *dockerLogsDialog) {
	if d.busy {
		d.reload = true
		return
	}
	tail, err := strconv.Atoi(d.tail)
	if err == nil && tail >= 1 && tail <= 10000 {
		a.loadDockerLogs(d, tail)
	}
}

func (a *App) ctrLogButtons(c *ui.Context, d *dockerLogsDialog, validRange bool) {
	tail, err := strconv.Atoi(d.tail)
	validTail := d.rangeMode != ctrLogTail || err == nil && tail >= 1 && tail <= 10000
	if ui.Button(c, locales.DockerCtrLDownload()).Disabled(!validRange || !validTail || d.transfer != nil && !d.transfer.done).Clicked() {
		a.downloadCtrLogs(d)
	}
	reason := ctrClearLogReason(d.target)
	if ui.Button(c, locales.DockerCtrLClear()).Disabled(reason != "").Tooltip(reason).Clicked() {
		d.clear = true
	}
}

func (a *App) ctrLogSizeLine(c *ui.Context, d *dockerLogsDialog) {
	ui.Row(c).Gap(8).AlignItems(ui.Center).Wrap().Children(func() {
		value := "-"
		if d.size != nil {
			if size := d.size.rows[d.target.id]; size.Known {
				value = dockerSize(size.Bytes)
			}
		}
		widgets.Muted(c, locales.DockerCtrLLogSize()+"  "+value).FontSize(12)
		if d.size == nil {
			widgets.Muted(c, locales.DockerCtrLLogDockerOnly()).FontSize(12)
			return
		}
		if d.size.busy {
			ui.Spinner(c).Label(locales.DockerReading())
		} else if d.size.err != "" || !d.size.rows[d.target.id].Known {
			if ui.Button(c, locales.DockerCtrLReadSizes()).Tooltip(d.size.err).Clicked() {
				a.readCtrLogSizes(d.target, d.size, true, []string{d.target.id})
			}
			if d.size.err != "" {
				widgets.Muted(c, d.size.err).FontSize(12).SingleLine().Grow(1).MinWidth(0).Tooltip(d.size.err)
			}
		}
	})
}

type ctrLogTransfer struct {
	done   bool
	err    string
	cancel context.CancelFunc
}

func (a *App) downloadCtrLogs(d *dockerLogsDialog) {
	target := d.target
	since, until, valid := d.logRange(time.Now())
	if !valid || !target.available() {
		return
	}
	cmd := monitor.CmdOf(&target.session.overview.docker.d)
	tail := 0
	if d.rangeMode == ctrLogTail {
		tail, _ = strconv.Atoi(d.tail)
		if tail < 1 || tail > 10000 {
			return
		}
	}
	script, err := cmd.CtrLogsScript(target.id, tail, since, until)
	if err != nil {
		d.transfer = &ctrLogTransfer{done: true, err: ctrErrorText(err)}
		return
	}
	state := &target.session.overview.docker
	run := a.dockerExec(target.session, monitor.RunComposeStream, nil, false).command
	if state.d.Root {
		root := a.sessionPrivilege(target.session).runner.RunCached
		run = func(ctx context.Context, _ *ssh.Client, script string, report func(string)) (string, error) {
			return monitor.RunCtrLogStreamRoot(ctx, root, script, report)
		}
	}
	ctx, cancel := context.WithCancel(resourceContext(target.session))
	transfer := &ctrLogTransfer{cancel: cancel}
	d.transfer = transfer
	title := locales.DockerCtrLDownload()
	name := target.name
	if !monitor.ValidName(name) {
		name = target.id
	}
	go func() {
		defer cancel()
		path, err := a.plat.SaveFile(WindowMain, title, name+".log", title, []string{"log", "txt"})
		if err == nil && path != "" {
			err = saveCtrLogStream(ctx, path, func(report func(string)) (string, error) {
				return run(ctx, target.client, script, report)
			})
		}
		a.post(func() {
			if d.transfer != transfer {
				return
			}
			if path == "" && err == nil || errors.Is(err, context.Canceled) {
				d.transfer = nil
				return
			}
			transfer.done, transfer.cancel = true, nil
			if err != nil {
				transfer.err = locales.DockerCtrLDownloadError(err.Error())
			}
		})
	}()
}

func saveCtrLogStream(ctx context.Context, path string, stream func(func(string)) (string, error)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".finallyshell-log-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	var writeErr error
	out, runErr := stream(func(chunk string) {
		if writeErr == nil && ctx.Err() == nil {
			_, writeErr = file.WriteString(chunk)
		}
	})
	closeErr := file.Close()
	if err := errors.Join(ctx.Err(), writeErr, closeErr); err != nil {
		return err
	}
	if runErr != nil {
		return errors.New(ctrReadError(runErr, out))
	}
	return os.Rename(file.Name(), path)
}
