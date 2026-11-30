package app

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/remotefs"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

type ctrBackupView struct {
	dir, loaded, errorText string
	mounts                 []monitor.Mount
	checked                []bool
	directories            []bool
	files                  []monitor.CtrBackup
	loading, stop, picking bool
	probed                 bool
	section                int
	cancel                 context.CancelFunc
}

func (a *App) openCtrBackup(target dockerTarget, ct *monitor.Container) {
	view := &ctrBackupView{dir: path.Join("/var/backups/finallyshell/docker", ct.Name), mounts: slices.Clone(ct.Mounts)}
	view.checked = make([]bool, len(view.mounts))
	modal := &ctrModal{target: target, backup: view}
	a.setCtrModal(modal)
	a.ctrReadBackups(modal)
}

func (a *App) ctrBackupRunner(s *Session) dockerRunner {
	if fake := s.overview.docker.run; fake != nil {
		return fake
	}
	return a.dockerExec(s, monitor.RunDockerProgress, nil, true).command
}

func (a *App) ctrReadBackups(modal *ctrModal) {
	view, target := modal.backup, modal.target
	dir := strings.TrimSpace(view.dir)
	script, err := monitor.CtrBackupList(dir)
	if view.loading || err != nil {
		return
	}
	_, ctx, cancel := a.ctrRunner(target, dockerTimeout)
	view.cancel, view.loading, view.errorText = cancel, true, ""
	run := a.ctrBackupRunner(target.session)
	mounts := slices.Clone(view.mounts)
	go func() {
		defer cancel()
		out, err := run(ctx, target.client, script, nil)
		var files []monitor.CtrBackup
		if err == nil {
			files, err = monitor.ParseCtrBackups(out)
		}
		var directories []bool
		if len(mounts) != 0 && err == nil {
			if result, probeErr := run(ctx, target.client, monitor.CtrBackupProbe(mounts), nil); probeErr == nil {
				for _, line := range strings.Fields(result) {
					directories = append(directories, line == "yes")
				}
			} else {
				out, err = result, probeErr
			}
		}
		a.post(func() {
			if a.ctrDlg == nil || a.ctrDlg.ctr != modal {
				return
			}
			view.loading, view.cancel, view.files = false, nil, files
			if !view.probed && len(directories) == len(view.checked) {
				view.checked = slices.Clone(directories)
				view.probed = true
			}
			view.directories = directories
			for i := range view.checked {
				view.checked[i] = view.checked[i] && i < len(directories) && directories[i]
			}
			view.loaded = dir
			if err != nil {
				view.errorText = ctrReadError(err, out)
			}
		})
	}()
}

func (a *App) ctrBackupDialog(c *ui.Context, modal *ctrModal, height float32, open *bool) {
	view, target := modal.backup, modal.target
	s := target.session
	ct := dockerContainer(s, target.id)
	ui.Text(c, locales.DockerCtrFBackup()).FontSize(16).Bold()
	ui.Text(c, target.name).Selectable()
	ctrField(c, locales.DockerCtrFBackupDir(), &view.dir, "/var/backups/finallyshell/docker", nil)
	dir := strings.TrimSpace(view.dir)
	ready := !view.loading && !view.picking && ct != nil && ct.Name == target.name && slices.Equal(ct.Mounts, view.mounts) &&
		s.overview.docker.work == nil && monitor.CtrBackupDir(dir)
	canStop := ct != nil && !ct.AutoRemove && !ct.Paused && ct.Status != "paused"
	ui.Segmented(c, &view.section, locales.DockerCtrFBackupMounts(), locales.DockerCtrFBackupFiles())
	ui.Scroll(c).MaxHeight(min(260, max(125, height-365))).FillWidth().Children(func() {
		if view.section == 0 {
			widgets.Muted(c, locales.DockerCtrFBackupHint()).FontSize(12)
			for i, mount := range view.mounts {
				label := mount.Source + " → " + mount.Destination
				ui.Checkbox(c.Key(i), &view.checked[i], label).Disabled(view.loading || i >= len(view.directories) || !view.directories[i]).Tooltip(label)
			}
			ui.Checkbox(c, &view.stop, locales.DockerCtrFBackupStop()).Disabled(!canStop).Tooltip(locales.DockerCtrFBackupStopReason())
			return
		}
		if view.loaded != dir || len(view.files) == 0 {
			widgets.Muted(c, locales.DockerCtrFBackupEmpty())
			return
		}
		for _, backup := range view.files {
			ui.Row(c.Key(backup.Name)).Gap(8).AlignItems(ui.Center).FillWidth().Menu(func(menu *ui.Menu) {
				a.ctrBackupArchiveMenu(menu, modal, backup, ready, canStop)
			}).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, backup.Name).SingleLine().Tooltip(backup.Name)
					widgets.Muted(c, formatSize(int64(backup.Size))+" · "+localTime(backup.Time)).FontSize(12)
				})
				dockerMoreButton(c, backup.Name, func(menu *ui.Menu) { a.ctrBackupArchiveMenu(menu, modal, backup, ready, canStop) })
			})
		}
	})
	if view.errorText != "" {
		dockerOutput(c, view.errorText, true, 70, nil)
	}
	if view.loading {
		widgets.Muted(c, locales.DockerCtrFBackupLoading())
	}
	ui.Row(c).Gap(8).Wrap().Justify(ui.End).Children(func() {
		if ui.Button(c, locales.Refresh()).Disabled(view.loading || !monitor.CtrBackupDir(dir)).Clicked() {
			a.ctrReadBackups(modal)
		}
		if ui.Button(c, locales.Close()).Clicked() {
			*open = false
		}
		if ui.PrimaryButton(c, locales.DockerCtrFBackupCreate()).Disabled(!ready || !slices.Contains(view.checked, true)).Clicked() {
			var mounts []monitor.Mount
			names := []string{target.name, dir}
			for i, mount := range view.mounts {
				if view.checked[i] {
					mounts = append(mounts, mount)
					names = append(names, mount.Source)
				}
			}
			cmd := monitor.CmdOf(&s.overview.docker.d)
			script, err := cmd.CtrBackupCreate(target.id, dir, mounts, view.stop && canStop)
			if err != nil {
				view.errorText = ctrErrorText(err)
				return
			}
			message := locales.DockerCtrFBackupCreateHint()
			if view.stop && canStop {
				message += " " + locales.DockerCtrFBackupStop()
			}
			a.ctrBackupTask(modal, locales.DockerCtrFBackupCreate(), message, script, names)
		}
	})
}

func (a *App) ctrBackupTask(modal *ctrModal, title, message, script string, names []string) {
	modal.task = &ctrTask{target: modal.target, kind: "backup", title: strings.TrimSuffix(title, "…"), message: message,
		customScript: script, names: names, forceRoot: true, refreshBackup: true}
}

func (a *App) ctrBackupArchiveMenu(menu *ui.Menu, modal *ctrModal, backup monitor.CtrBackup, ready, canStop bool) {
	view, target := modal.backup, modal.target
	dir := strings.TrimSpace(view.dir)
	reason := ""
	if !ready {
		reason = locales.DockerUnavailable()
	}
	if menu.Item(locales.DockerCtrFBackupDownload()).Disabled(reason != "").Subtitle(reason).Chosen() {
		a.ctrBackupTask(modal, locales.DockerCtrFBackupDownload(), locales.DockerCtrFBackupDownloadHint(), "", []string{path.Join(dir, backup.Name)})
		modal.task.archive, modal.task.value = dir, backup.Name
		modal.task.backupDownload, modal.task.refreshBackup = true, false
	}
	if menu.Item(locales.DockerCtrFBackupDelete()).Disabled(reason != "").Subtitle(reason).Chosen() {
		script, err := monitor.CtrBackupDelete(dir, backup.Name)
		if err == nil {
			a.ctrBackupTask(modal, locales.DockerCtrFBackupDelete(), locales.DockerCtrFBackupDeleteHint(), script, []string{path.Join(dir, backup.Name)})
		}
	}
	index := slices.IndexFunc(view.mounts, backup.Matches)
	if reason == "" && index < 0 {
		reason = locales.DockerCtrFBackupMissingMount()
	} else if reason == "" && !canStop {
		reason = locales.DockerCtrFBackupStopReason()
	}
	if menu.Item(locales.DockerCtrFBackupRestore()).Disabled(reason != "").Subtitle(reason).Chosen() {
		mount := view.mounts[index]
		cmd := monitor.CmdOf(&target.session.overview.docker.d)
		script, err := cmd.CtrBackupRestore(target.id, dir, backup, mount)
		if err == nil {
			a.ctrBackupTask(modal, locales.DockerCtrFBackupRestore(), locales.DockerCtrFBackupRestoreHint(), script, []string{target.name, path.Join(dir, backup.Name), mount.Source})
		} else {
			view.errorText = ctrErrorText(err)
		}
	}
}

func (a *App) ctrBackupDownload(modal *ctrModal, task *ctrTask) {
	target, view := task.target, modal.backup
	s := target.session
	view.picking = true
	work := &dockerWork{target: target, label: task.title}
	task.work = work
	_, ctx, cancel := a.ctrRunner(target, 30*time.Minute)
	work.cancel = cancel
	run, report := a.ctrBackupRunner(s), a.dockerProgress(work)
	go func() {
		defer cancel()
		local, err := a.plat.SaveFile(WindowMain, task.title, task.value, "TAR.GZ", []string{"gz"})
		if err == nil && local != "" && ctx.Err() == nil {
			err = ctrDownloadArchive(ctx, target.client, run, task.archive, task.value, local, report)
		}
		a.post(func() {
			view.picking = false
			work.done, work.err, work.cancel = true, err, nil
			if local == "" && err == nil {
				modal.task = nil
			}
		})
	}()
}

func ctrDownloadArchive(ctx context.Context, client *ssh.Client, run dockerRunner, dir, name, local string, report func(string)) (err error) {
	if client == nil {
		return monitor.ErrDockerResourceInput
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	stage := fmt.Sprintf("/tmp/finallyshell-ctr-%x", nonce)
	script, err := monitor.CtrBackupStage(dir, name, stage, client.User())
	if err != nil {
		return err
	}
	if out, stageErr := run(ctx, client, script, report); stageErr != nil {
		return fmt.Errorf("%w: %s", stageErr, strings.TrimSpace(out))
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		script, _ := monitor.CtrBackupUnstage(stage)
		if out, cleanupErr := run(cleanup, client, script, nil); cleanupErr != nil && err == nil {
			err = fmt.Errorf("%w: %s", cleanupErr, strings.TrimSpace(out))
		}
	}()
	sftp, err := remotefs.NewClient(client)
	if err != nil {
		return err
	}
	defer sftp.Close()
	stop := context.AfterFunc(ctx, func() { sftp.Close() })
	defer stop()
	remote, err := sftp.Open(path.Join(stage, "archive.tar.gz"))
	if err != nil {
		return err
	}
	defer remote.Close()
	temp, err := os.CreateTemp(filepath.Dir(local), ".container-backup-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	total, err := remote.Stat()
	if err != nil {
		temp.Close()
		return err
	}
	progress := &ctrBackupProgress{writer: temp, total: total.Size(), report: report}
	_, err = io.Copy(progress, remote)
	closeErr := temp.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temp.Name(), local)
}

type ctrBackupProgress struct {
	writer      io.Writer
	done, total int64
	last        time.Time
	report      func(string)
}

func (p *ctrBackupProgress) Write(data []byte) (int, error) {
	n, err := p.writer.Write(data)
	p.done += int64(n)
	if p.report != nil && (time.Since(p.last) > 500*time.Millisecond || p.done == p.total) {
		p.report(fmt.Sprintf("%s / %s\n", formatSize(p.done), formatSize(p.total)))
		p.last = time.Now()
	}
	return n, err
}
