package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
	"finallyshell/internal/remotefs"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

type composeBackupDialog struct {
	dir, archive string
	stop, listed bool
	archives     []string
	mode         string
	file         string
}

func composeBackupReason(s *Session, project monitor.ComposeProject) string {
	if reason := composeUnavailable(s); reason != "" {
		return reason
	}
	if s.docker.compose.cli.Flavor != monitor.ComposeV2 || s.overview.docker.d.Tool != "docker" {
		return locales.DockerComposeXBackupDocker()
	}
	if monitor.CheckComposeProject(project.Compose) != nil || !monitor.ValidComposeDirectory(project.Dir) {
		return locales.DockerCmpMetadata()
	}
	return ""
}

func (a *App) composeBackupMenu(menu *ui.Menu, s *Session, project monitor.ComposeProject) {
	reason := composeBackupReason(s, project)
	if menu.Item(locales.DockerComposeXBackups()).Disabled(reason != "").Subtitle(reason).Chosen() {
		p := &s.docker.compose
		folder := s.files.cwd
		if !monitor.ValidComposeSourcePath(folder) || folder == project.Dir || strings.HasPrefix(folder, project.Dir+"/") {
			folder = "/var/backups"
		}
		p.dialog = &composeDialog{client: s.client, project: project, title: locales.DockerComposeXBackups(),
			backup: &composeBackupDialog{dir: path.Join(folder, "finallyshell", "compose", project.Project), stop: true}}
	}
}

func (a *App) composeBackupView(c *ui.Context, s *Session, d *composeDialog, height float32, open *bool) {
	b := d.backup
	if b.mode != "" {
		a.composeBackupConfirm(c, s, d, open)
		return
	}
	widgets.Muted(c, locales.DockerComposeXBackupHelp())
	ui.Row(c).Gap(8).FillWidth().Children(func() {
		label := locales.DockerComposeXBackupFolder()
		ui.TextInput(c, &b.dir).Label(label).Placeholder(label).Grow(1).MinWidth(0).Disabled(d.checking)
		if ui.Button(c, locales.DockerComposeXBrowseBackups()).Disabled(d.checking).Clicked() {
			a.listComposeBackups(s, d)
		}
	})
	ui.Checkbox(c, &b.stop, locales.DockerComposeXBackupStop()).Disabled(d.checking)
	ui.Row(c).Gap(8).FillWidth().Children(func() {
		label := locales.DockerComposeXArchivePath()
		ui.TextInput(c, &b.archive).Label(label).Placeholder(label).Grow(1).MinWidth(0).Disabled(d.checking)
		if len(b.archives) > 0 {
			ui.MenuButton(c, locales.DockerComposeXBackups(), func(menu *ui.Menu) {
				for _, file := range b.archives {
					if menu.Item(path.Base(file)).Chosen() {
						b.archive = file
					}
				}
			}).Shrink(0)
		}
	})
	if b.listed && len(b.archives) == 0 {
		widgets.Muted(c, locales.DockerComposeXNoBackups())
	}
	if d.validation != "" {
		ui.Text(c, d.validation).TextColor(theme.Danger).SingleLine().Tooltip(d.validation).Selectable()
	}
	ui.Row(c).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		if d.checking {
			ui.Spinner(c).Label(locales.DockerReading())
		}
		reason := composeBackupReason(s, d.project)
		if d.checking {
			reason = locales.DockerReading()
		}
		dirReason := reason
		if dirReason == "" && !monitor.ValidComposeSourcePath(strings.TrimSpace(b.dir)) {
			dirReason = locales.DockerComposeXInvalidPath()
		}
		if ui.PrimaryButton(c, locales.DockerComposeXBackup()).Disabled(dirReason != "").Tooltip(dirReason).Clicked() {
			b.file = path.Join(strings.TrimSpace(b.dir), d.project.Project+"-"+time.Now().UTC().Format("20060102T150405.000Z")+".tar.gz")
			b.mode, d.validation = "backup", ""
		}
		if ui.Button(c, locales.DockerComposeXUpload()).Disabled(dirReason != "" || s.sftp == nil).Tooltip(composeBackupSFTPReason(s, dirReason)).Clicked() {
			a.pickComposeBackupUpload(s, d, b)
		}
		archive := strings.TrimSpace(b.archive)
		if reason == "" && !monitor.ValidComposeBackupPath(archive) {
			reason = locales.DockerComposeXInvalidArchive()
		}
		if ui.Button(c, locales.DockerComposeXRestore()).Disabled(reason != "").Tooltip(reason).Clicked() {
			b.mode, b.file, d.typed, d.validation = "restore", archive, "", ""
		}
		if ui.Button(c, locales.DockerComposeXDownload()).Disabled(reason != "" || s.sftp == nil).Tooltip(composeBackupSFTPReason(s, reason)).Clicked() {
			a.pickComposeBackupDownload(s, d, archive)
		}
		if ui.Button(c, locales.DockerComposeXDeleteBackup()).Disabled(reason != "").Tooltip(reason).Clicked() {
			b.mode, b.file, d.validation = "delete", archive, ""
		}
		if ui.Button(c, locales.Close()).Clicked() {
			*open = false
		}
	})
}

func composeBackupSFTPReason(s *Session, reason string) string {
	if reason == "" && s.sftp == nil {
		return locales.DockerCmpSftpRequired()
	}
	return reason
}

func (a *App) composeBackupConfirm(c *ui.Context, s *Session, d *composeDialog, open *bool) {
	b := d.backup
	ui.Text(c, b.file).Selectable().SingleLine().Tooltip(b.file)
	label := locales.DockerComposeXBackup()
	reason := composeBackupReason(s, d.project)
	switch b.mode {
	case "backup":
		ui.Text(c, locales.DockerComposeXBackupHelp())
		if b.stop {
			ui.Text(c, locales.DockerComposeXBackupStop())
		}
	case "restore":
		label = locales.DockerComposeXRestore()
		ui.Text(c, locales.DockerComposeXRestoreHelp()).TextColor(theme.Danger)
		prompt := locales.DockerCmpDeleteType(d.project.Project)
		ui.TextInput(c, &d.typed).Label(prompt).Placeholder(prompt).FillWidth()
		if reason == "" && d.typed != d.project.Project {
			reason = prompt
		}
	case "delete":
		label = locales.DockerComposeXDeleteBackup()
		ui.Text(c, locales.DockerComposeXDeleteArchive()).TextColor(theme.Danger)
	}
	if d.validation != "" {
		ui.Text(c, d.validation).TextColor(theme.Danger)
	}
	back := true
	if composeExtraButtons(c, &back, label, reason) {
		a.runComposeBackup(s, d, label)
	}
	if !back {
		b.mode, d.validation = "", ""
	}
}

func (a *App) listComposeBackups(s *Session, d *composeDialog) {
	dir := strings.TrimSpace(d.backup.dir)
	script, err := monitor.ComposeBackupListScript(dir)
	if err != nil {
		d.validation = locales.DockerComposeXInvalidPath()
		return
	}
	client, run := s.client, a.composeArchiveRunner(s, dir)
	ctx, cancel := context.WithTimeout(composeContext(s), dockerTimeout)
	d.checking, d.validation = true, ""
	go func() {
		defer cancel()
		out, err := run(ctx, client, script, nil)
		archives := monitor.ParseComposeBackupList(dir, out)
		a.post(func() {
			if s.docker.compose.dialog != d || d.client != s.client {
				return
			}
			d.checking = false
			if err != nil {
				d.validation = composeOutputError(err)
				return
			}
			d.backup.listed, d.backup.archives = true, archives
		})
	}()
}

func (a *App) runComposeBackup(s *Session, d *composeDialog, label string) {
	b := d.backup
	if composeBackupReason(s, d.project) != "" {
		return
	}
	cli := s.docker.compose.cli
	client, run := s.client, a.composeArchiveRunner(s, b.file)
	var script string
	var err error
	switch b.mode {
	case "backup":
		owner := s.Host.User
		if client != nil {
			owner = client.User()
		}
		script, err = cli.BackupScript(d.project.Compose, b.file, b.stop, owner)
	case "delete":
		script, err = monitor.ComposeBackupDeleteScript(b.file)
	case "restore":
		if d.typed == d.project.Project {
			a.restoreComposeBackup(s, d, d.project, b.file, true, true)
		}
		return
	}
	if err != nil || script == "" {
		d.validation = locales.DockerComposeXInvalidArchive()
		return
	}
	d.title = label
	a.startComposeWork(s, d, true, func(ctx context.Context, report func(string)) (string, error, bool, bool) {
		out, err := run(ctx, client, script, report)
		return out, err, false, false
	})
}

func (a *App) createComposeFromBackup(s *Session, d *composeDialog, project monitor.ComposeProject) {
	a.restoreComposeBackup(s, d, project, strings.TrimSpace(d.sourceFile), false, d.deploy)
}

func (a *App) restoreComposeBackup(s *Session, d *composeDialog, project monitor.ComposeProject, file string, replace, deploy bool) {
	script, err := monitor.ComposeBackupReadScript(file)
	if err != nil {
		d.validation = locales.DockerComposeXInvalidArchive()
		return
	}
	if composeBackupReason(s, project) != "" {
		d.validation = composeBackupReason(s, project)
		return
	}
	d.title, d.project = locales.DockerComposeXRestore(), project
	cli, client, run := s.docker.compose.cli, s.client, a.composeArchiveRunner(s, file)
	marker, registry := config.NewHostID(), composeRegistryPath(s)
	registration := s.docker.compose.registration(project)
	a.startComposeWork(s, d, true, func(ctx context.Context, report func(string)) (string, error, bool, bool) {
		out, err := run(ctx, client, script, nil)
		if err != nil {
			return out, err, false, false
		}
		manifest, err := monitor.ParseComposeBackup(out)
		if err != nil {
			return "", err, false, false
		}
		target := project.Compose
		target.Files = manifest.Files
		var old monitor.Compose
		if replace {
			old = project.Compose
		}
		restore, err := cli.RestoreScript(target, old, file, manifest, marker, deploy)
		if err != nil {
			return "", err, false, false
		}
		out, err = run(ctx, client, restore, report)
		if err != nil {
			return out, err, false, false
		}
		registration.Dir, registration.Project, registration.Files, registration.NoteOnly = target.Dir, target.Project, target.Files, false
		if !replace && len(target.Files) == 1 && target.Files[0] == "compose.yaml" {
			registration.Marker = marker
		} else if registration.Marker != "" {
			registration.Marker = ""
		}
		err = updateComposeRegistry(registry, registration, false)
		return out, err, false, true
	})
}

func (a *App) composeArchiveRunner(s *Session, file string) dockerRunner {
	if strings.HasPrefix(file, "/var/backups/") {
		return a.dockerExec(s, monitor.RunComposeStream, nil, true).command
	}
	return a.composeRunner(s)
}

func (a *App) pickComposeBackupUpload(s *Session, d *composeDialog, b *composeBackupDialog) {
	dir := path.Join("/tmp", "finallyshell-compose-"+config.NewHostID())
	if b != nil {
		dir = strings.TrimSpace(b.dir)
	}
	if !monitor.ValidComposeSourcePath(dir) {
		d.validation = locales.DockerComposeXInvalidPath()
		return
	}
	d.checking = true
	title, kind := locales.DockerComposeXUpload(), locales.DockerComposeXTar()
	go func() {
		local, err := a.plat.OpenFileOfType(WindowMain, title, kind, []string{"tar.gz"})
		a.post(func() {
			if s.docker.compose.dialog != d || d.client != s.client {
				return
			}
			d.checking = false
			if err != nil {
				d.validation = err.Error()
			} else if local != "" {
				remote := path.Join(dir, filepath.Base(local))
				if !monitor.ValidComposeBackupPath(remote) {
					d.validation = locales.DockerComposeXInvalidArchive()
					return
				}
				d.uploadLocal, d.uploadRemote = local, remote
			}
		})
	}()
}

func (a *App) pickComposeBackupDownload(s *Session, d *composeDialog, archive string) {
	d.checking = true
	title, kind := locales.DockerComposeXDownload(), locales.DockerComposeXTar()
	go func() {
		local, err := a.plat.SaveFile(WindowMain, title, filepath.Join(a.plat.DownloadsDir(), path.Base(archive)), kind, []string{"tar.gz"})
		a.post(func() {
			if s.docker.compose.dialog != d || d.client != s.client {
				return
			}
			d.checking = false
			if err != nil {
				d.validation = err.Error()
			} else if local != "" {
				a.transferComposeBackup(s, d, local, archive, false)
			}
		})
	}()
}

func (a *App) composeUploadConfirm(c *ui.Context, s *Session, d *composeDialog) {
	ui.Text(c, locales.DockerComposeXUpload()).Bold()
	ui.Text(c, filepath.Base(d.uploadLocal)).SingleLine().Tooltip(d.uploadLocal)
	ui.Text(c, d.uploadRemote).SingleLine().Tooltip(d.uploadRemote).Selectable()
	back := true
	if composeExtraButtons(c, &back, locales.DockerComposeXUpload(), composeBackupSFTPReason(s, "")) {
		a.transferComposeBackup(s, d, d.uploadLocal, d.uploadRemote, true)
		back = false
	}
	if !back {
		d.uploadLocal, d.uploadRemote = "", ""
	}
}

func (a *App) transferComposeBackup(s *Session, d *composeDialog, local, remote string, upload bool) {
	client := s.client
	title := locales.DockerComposeXDownload()
	if upload {
		title = locales.DockerComposeXUpload()
	}
	// Keep the form open after the transfer so its uploaded archive can be used.
	ctx, cancel := context.WithTimeout(composeContext(s), 30*time.Minute)
	work := &composeWork{cancel: cancel}
	d.transfer, d.transferTitle, d.validation = work, title, ""
	report := a.composeProgress(&work.view)
	go func() {
		defer cancel()
		err := copyComposeBackup(ctx, client, local, remote, upload, report)
		a.post(func() {
			if s.docker.compose.dialog != d || d.client != s.client {
				return
			}
			work.view.done, work.view.err = true, err
			d.transfer = nil
			if err != nil {
				d.validation = composeOutputError(err)
				return
			}
			if upload {
				if d.backup != nil {
					d.backup.archive = remote
					a.listComposeBackups(s, d)
				} else {
					d.sourceFile = remote
				}
			}
			a.notify(title + " · " + locales.DockerActionDone())
		})
	}()
}

func copyComposeBackup(ctx context.Context, client *ssh.Client, local, remote string, upload bool, report func(string)) error {
	if !monitor.ValidComposeBackupPath(remote) {
		return errors.New("invalid Compose backup path")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if client == nil {
		return errNotConnected
	}
	sftp, err := remotefs.NewClient(client)
	if err != nil {
		return err
	}
	defer sftp.Close()
	stop := context.AfterFunc(ctx, func() { sftp.Close() })
	defer stop()
	if upload {
		if err := sftp.MkdirAll(path.Dir(remote)); err != nil {
			return err
		}
		real, err := sftp.RealPath(path.Dir(remote))
		if err != nil || real != path.Dir(remote) {
			return errComposeDirectoryChanged
		}
		src, err := os.Open(local)
		if err != nil {
			return err
		}
		defer src.Close()
		info, err := src.Stat()
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("expected a regular archive file")
		}
		tmp := remote + ".partial-" + config.NewHostID()
		dst, err := sftp.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err != nil {
			return err
		}
		defer func() {
			if ctx.Err() != nil {
				cleanup, err := remotefs.NewClient(client)
				if err == nil {
					defer cleanup.Close()
					_ = cleanup.Remove(tmp)
				}
			} else {
				_ = sftp.Remove(tmp)
			}
		}()
		err = dst.Chmod(0o600)
		if err == nil {
			err = streamComposeBackup(ctx, dst, src, info.Size(), report)
		}
		if err := errors.Join(err, dst.Close()); err != nil {
			return err
		}
		if _, ok := sftp.HasExtension("hardlink@openssh.com"); ok {
			return sftp.Link(tmp, remote)
		}
		if _, err := sftp.Lstat(remote); !os.IsNotExist(err) {
			if err == nil {
				return os.ErrExist
			}
			return err
		}
		return sftp.Rename(tmp, remote)
	}
	info, err := sftp.Lstat(remote)
	if err != nil || !info.Mode().IsRegular() {
		return errors.Join(err, errors.New("expected a regular archive file"))
	}
	src, err := sftp.Open(remote)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.CreateTemp(filepath.Dir(local), ".compose-archive-")
	if err != nil {
		return err
	}
	defer os.Remove(dst.Name())
	err = streamComposeBackup(ctx, dst, src, info.Size(), report)
	if err := errors.Join(err, dst.Close()); err != nil {
		return err
	}
	return os.Rename(dst.Name(), local)
}

func streamComposeBackup(ctx context.Context, dst io.Writer, src io.Reader, size int64, report func(string)) error {
	var done int64
	var last time.Time
	buf := make([]byte, 128<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := src.Read(buf)
		if n > 0 {
			w, err := dst.Write(buf[:n])
			if err != nil {
				return err
			}
			if w != n {
				return io.ErrShortWrite
			}
			done += int64(n)
			if time.Since(last) >= 500*time.Millisecond || done >= size {
				last = time.Now()
				report(formatSize(done) + " / " + formatSize(size) + "\n")
			}
		}
		if err != nil {
			if err == io.EOF && done == size {
				return nil
			}
			return err
		}
	}
}
