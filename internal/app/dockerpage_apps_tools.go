package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/appstore"
	"finallyshell/internal/config"
	"finallyshell/internal/dbclient"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

func (a *App) dockerAppReadList(s *Session, d *dockerAppDialog) {
	remote := a.appRemote(s)
	var script string
	var err error
	models := d.mode == "models"
	if models {
		script, err = appstore.ModelCommand(remote.cli, d.row.project.Compose, "list", "")
	} else {
		script, err = appstore.BackupList(d.row.project.Project)
	}
	if err != nil {
		d.err = err
		return
	}
	d.reading = true
	ctx, cancel := context.WithTimeout(composeContext(s), dockerTimeout)
	go func() {
		defer cancel()
		out, err := remote.command(ctx, script, nil)
		a.post(func() {
			if s.client != remote.client || s.docker.apps.dialog != d {
				return
			}
			d.err, d.reading = err, false
			if models {
				d.models = appstore.ParseModels(out)
			} else {
				d.backups = appstore.ParseBackups(out)
				slices.SortStableFunc(d.backups, func(a, b appstore.Backup) int { return b.Time.Compare(a.Time) })
			}
		})
	}()
}

func (a *App) dockerAppDetails(c *ui.Context, s *Session, d *dockerAppDialog) {
	row := d.row
	if target := a.dockerAppURL(s, row); target != "" {
		if ui.Button(c, target).AlignSelf(ui.Start).Tooltip(locales.DockerAppVisit()).Clicked() {
			a.dockerAppVisit(s, target)
		}
	}
	ui.Text(c, row.project.Dir).Selectable()
	for _, key := range []string{"VERSION", "BIND_IP", "CPUS", "MEM_LIMIT", "TZ"} {
		if value := row.info.Params[key]; value != "" {
			widgets.Muted(c, key+"  "+value).Selectable()
		}
	}
	if row.app != nil {
		for _, p := range row.app.Params {
			if value := row.info.Params[p.Key]; value != "" {
				ui.Text(c, p.Label.In(dockerAppLang())+"  "+value).Selectable()
			}
		}
		for _, note := range row.app.Notes {
			widgets.Muted(c, note.In(dockerAppLang()))
		}
		var commands []appstore.Post
		if row.builtinTemplate() {
			commands = row.app.Post
		}
		for _, post := range commands {
			label := post.Label.In(dockerAppLang())
			why := dockerAppEngineReason(s)
			if why == "" && !row.running() {
				why = locales.DockerAppNeedsRunning()
			}
			if ui.Button(c, label).AlignSelf(ui.Start).Disabled(why != "").Tooltip(why).Clicked() {
				remote := a.appRemote(s)
				line, err := appstore.ExecLine(remote.cli, row.project.Compose, post.Service, post.Exec...)
				if err != nil {
					d.err = err
					continue
				}
				a.dockerAppStartJob(s, row.project, label, false, false, func(ctx context.Context, _ func(string)) (string, error) {
					return remote.command(ctx, line, nil)
				}, nil)
			}
		}
	}
	if len(row.info.Secrets) == 0 {
		return
	}
	if ui.Checkbox(c, &d.reveal, locales.DockerAppReveal()).Changed() && d.reveal && d.values == nil {
		a.dockerAppReadEnv(s, d, nil)
	}
	for _, key := range row.info.Secrets {
		value := "••••••••"
		if d.reveal && d.values != nil {
			value = d.values[key]
		}
		ui.Row(c.Key(key)).Gap(8).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Text(c, key+"  "+value).Grow(1).MinWidth(0).Selectable()
			if d.reveal && d.values != nil && ui.Button(c, locales.CopyAll()).Shrink(0).Clicked() {
				c.WriteClipboard(value)
			}
		})
	}
}

func (a *App) dockerAppReadEnv(s *Session, d *dockerAppDialog, done func(map[string]string)) {
	d.reading = true
	remote := a.appRemote(s)
	file := path.Join(d.row.project.Dir, appstore.EnvFile)
	ctx, cancel := context.WithTimeout(composeContext(s), dockerTimeout)
	go func() {
		defer cancel()
		out, err := remote.readFile(ctx, file)
		var values map[string]string
		if err == nil {
			values, err = appstore.ParseEnv(out)
		}
		a.post(func() {
			if s.docker.apps.dialog != d || s.client != remote.client {
				return
			}
			d.err, d.reading, d.values = err, false, values
			if err == nil && done != nil {
				done(values)
			}
		})
	}()
}

func dockerAppProfile(row dockerInstalledApp) (dbclient.Profile, *appstore.Database, bool) {
	var empty dbclient.Profile
	if row.app == nil {
		return empty, nil, false
	}
	db := row.app.DatabaseInfo()
	if db == nil {
		return empty, nil, false
	}
	engine := dbclient.Engine(row.app.Provides)
	user := row.info.Params[db.User]
	switch row.app.Provides {
	case "mysql", "mariadb":
		engine, user = dbclient.MySQL, "root"
	case "postgres":
		if user == "" {
			user = "postgres"
		}
	case "redis":
	default:
		return empty, nil, false
	}
	port, _ := strconv.Atoi(row.info.Params[db.Port])
	profile := dbclient.Profile{ID: "docker-app-" + row.project.Project, Name: row.project.Project, Engine: engine, Host: "127.0.0.1", Port: port, User: user, Database: row.info.Params[db.Name], TLS: "disable"}
	return profile, db, profile.Validate() == nil
}

func (a *App) dockerAppProfileNames(s *Session, row dockerInstalledApp) []string {
	a.dbPageOf(s)
	var names []string
	for _, p := range a.db.profiles[s.Host.ID] {
		if p.ID == "docker-app-"+row.project.Project {
			names = append(names, p.Name)
		}
	}
	return names
}

func (a *App) dockerAppRemoveProfile(s *Session, row dockerInstalledApp) {
	page := a.dbPageOf(s)
	for _, p := range a.db.profiles[s.Host.ID] {
		if p.ID != "docker-app-"+row.project.Project {
			continue
		}
		if err := a.dbSaveProfile(page, p, true); err != nil {
			a.notify(locales.DockerAppFailure(err.Error()))
			return
		}
		if conn := page.connections[p.ID]; conn != nil {
			conn.disconnect()
			delete(page.connections, p.ID)
		}
		a.deleteSecret(dbSecretKey(s.Host.ID, p.ID))
	}
}

func (a *App) dockerAppDatabaseDialog(c *ui.Context, s *Session, d *dockerAppDialog) (string, func()) {
	profile, db, ok := dockerAppProfile(d.row)
	if !ok {
		widgets.Muted(c, locales.DockerAppDatabaseUnavailable())
		return "", nil
	}
	if d.mode == "password" {
		if !d.row.builtinTemplate() {
			widgets.Muted(c, locales.DockerAppDatabaseUnavailable())
			return "", nil
		}
		dockerAppField(c, locales.DockerAppNewPassword(), &d.password, true)
		ui.Text(c, locales.DockerAppPasswordHelp(d.row.project.Project))
		sql, err := appstore.PasswordSQL(d.row.app.Provides, profile.User, d.password)
		if err != nil {
			return "", nil
		}
		return locales.DockerAppChangePassword(), func() { a.dockerAppChangePassword(s, d, db, profile, sql) }
	}
	ui.Text(c, locales.DockerAppDatabaseConnect(d.row.project.Project, profile.Port))
	ui.Checkbox(c, &d.remember, locales.RememberPassword())
	return locales.DockerAppOpenDatabase(), func() {
		a.dockerAppReadEnv(s, d, func(values map[string]string) {
			page := a.dbPageOf(s)
			profile.Remember = d.remember
			if err := a.dbSaveProfile(page, profile, false); err != nil {
				d.err = err
				return
			}
			if !profile.Remember {
				a.deleteSecret(dbSecretKey(s.Host.ID, profile.ID))
			}
			s.docker.apps.dialog = nil
			a.openBottomTab(tabDatabase)
			a.dbConnect(page, profile, values[db.Password], profile.Remember)
		})
	}
}

func (a *App) dockerAppChangePassword(s *Session, d *dockerAppDialog, db *appstore.Database, profile dbclient.Profile, sql string) {
	remote, row, password := a.appRemote(s), d.row, d.password
	line, err := appstore.AdminLine(remote.cli, row.project.Compose, row.app)
	if err != nil {
		d.err = err
		return
	}
	s.docker.apps.dialog = nil
	a.dockerAppStartJob(s, row.project, locales.DockerAppChangePassword()+" · "+row.project.Project, true, false,
		func(ctx context.Context, report func(string)) (string, error) {
			file := path.Join(row.project.Dir, appstore.EnvFile)
			old, err := remote.readFile(ctx, file)
			if err != nil {
				return "", err
			}
			values, err := appstore.ParseEnv(old)
			if err != nil {
				return "", err
			}
			undo, err := appstore.PasswordSQL(row.app.Provides, profile.User, values[db.Password])
			if err != nil {
				return "", err
			}
			values[db.Password] = password
			updated, err := appstore.EncodeEnv(values)
			if err != nil {
				return "", err
			}
			if err := remote.sql(ctx, line, sql); err != nil {
				return "", err
			}
			if err := remote.replace(ctx, file, []byte(updated)); err != nil {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), dockerTimeout)
				defer cancel()
				return "", errors.Join(err, remote.sql(cleanup, line, undo))
			}
			out, err := remote.action(ctx, row.project.Compose, monitor.ComposeUp, monitor.ComposeOptions{}, report)
			if err != nil {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), dockerTimeout)
				defer cancel()
				_, retryErr := remote.action(cleanup, row.project.Compose, monitor.ComposeUp, monitor.ComposeOptions{}, nil)
				if retryErr == nil {
					err = nil
				} else {
					err = errors.Join(err, retryErr)
				}
			}
			return out, err
		}, func() {
			page := a.dbPageOf(s)
			if conn := page.connections[profile.ID]; conn != nil {
				conn.disconnect()
			}
			for _, p := range a.db.profiles[s.Host.ID] {
				if p.ID == profile.ID && p.Remember {
					a.setSecret(dbSecretKey(s.Host.ID, p.ID), password)
				}
			}
		})
}

func (a *App) dockerAppBackupDialog(c *ui.Context, s *Session, d *dockerAppDialog) (string, func()) {
	row := d.row
	backupDir := path.Join(appstore.BackupRoot, row.project.Project)
	switch d.mode {
	case "backups":
		ui.Text(c, backupDir).Selectable()
		ui.Row(c).Wrap().Gap(6).Children(func() {
			if ui.Button(c, locales.DockerAppBackup()).Clicked() {
				a.dockerAppOpenDialog(s, row, "backup")
			}
			why := ""
			if s.sftp == nil {
				why = locales.DockerCmpSftpRequired()
			}
			if ui.Button(c, locales.DockerAppUpload()).Disabled(why != "").Tooltip(why).Clicked() {
				a.dockerAppPickBackup(s, d)
			}
			if ui.Button(c, locales.Refresh()).Disabled(d.reading).Clicked() {
				a.dockerAppReadList(s, d)
			}
		})
		if len(d.backups) == 0 && !d.reading {
			widgets.Muted(c, locales.DockerAppNoBackups())
		}
		for _, backup := range d.backups {
			ui.Row(c.Key(backup.Name)).Gap(8).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Children(func() {
					ui.Text(c, backup.Name).SingleLine().Tooltip(backup.Name)
					widgets.Muted(c, formatBytes(float64(backup.Size))+" · "+backup.Time.Local().Format("2006-01-02 15:04")).FontSize(12)
				})
				ui.MenuButton(c, locales.DockerCmpActions(), func(menu *ui.Menu) {
					why := ""
					if !strings.HasSuffix(backup.Name, ".tar.gz") && !dockerAppCanRestoreLogical(row, backup.Name) {
						why = locales.DockerAppRestoreUnavailable()
					}
					if menu.Item(locales.DockerAppRestore()).Disabled(why != "").Subtitle(why).Chosen() {
						a.dockerAppOpenDialog(s, row, "restore")
						s.docker.apps.dialog.file = backup.Name
					}
					downloadWhy := ""
					if s.sftp == nil {
						downloadWhy = locales.DockerCmpSftpRequired()
					}
					if menu.Item(locales.Download()).Disabled(downloadWhy != "").Subtitle(downloadWhy).Chosen() {
						a.downloadFrom(s, backupDir, []string{backup.Name}, "", false)
					}
					if menu.Item(locales.Delete()).Chosen() {
						a.dockerAppOpenDialog(s, row, "delete-backup")
						s.docker.apps.dialog.file = backup.Name
					}
				}).Shrink(0)
			})
		}
	case "backup":
		ui.Text(c, locales.DockerAppBackupText(row.project.Project, backupDir))
		if row.builtinTemplate() && row.app.Dump != nil {
			composeCheckbox(c, &d.logical, locales.DockerAppLogical(), !row.running(), locales.DockerAppNeedsRunning())
		}
		composeCheckbox(c, &d.stop, locales.DockerAppBackupStop(), d.logical, locales.DockerAppLogical())
		if !d.stop && !d.logical {
			ui.Text(c, locales.DockerAppBackupWarning()).TextColor(colors.warningText)
		}
		return locales.DockerAppBackup(), func() { a.dockerAppBackupJob(s, d) }
	case "restore":
		ui.Text(c, locales.DockerAppRestoreText(d.file, row.project.Project))
		warning := locales.DockerAppLogicalRestoreWarning()
		if strings.HasSuffix(d.file, ".tar.gz") {
			warning = locales.DockerAppArchiveRestoreWarning()
		} else if !dockerAppCanRestoreLogical(row, d.file) {
			widgets.Muted(c, locales.DockerAppRestoreUnavailable())
			return "", nil
		}
		ui.Text(c, warning).TextColor(colors.warningText)
		ui.Checkbox(c, &d.backup, locales.DockerAppBackupFirst())
		ui.Checkbox(c, &d.trustBackup, locales.DockerAppTrustRestore())
		if !d.trustBackup {
			return "", nil
		}
		return locales.DockerAppRestore(), func() { a.dockerAppBackupJob(s, d) }
	case "delete-backup":
		ui.Text(c, locales.DockerAppDeleteBackup(d.file))
		return locales.Delete(), func() { a.dockerAppBackupJob(s, d) }
	case "upload-backup":
		ui.Text(c, locales.DockerAppUploadText(filepath.Base(d.file), backupDir))
		return locales.DockerAppUpload(), func() { a.dockerAppBackupJob(s, d) }
	}
	return "", nil
}

func (a *App) dockerAppPickBackup(s *Session, d *dockerAppDialog) {
	go func() {
		file, err := a.plat.OpenFileOfType(WindowMain, locales.DockerAppUpload(), locales.DockerAppBackups(), []string{"gz", "sql", "archive"})
		a.post(func() {
			if s.docker.apps.dialog != d {
				return
			}
			if err != nil || file == "" {
				d.err = err
				return
			}
			if _, err := appstore.BackupPath(d.row.project.Project, filepath.Base(file)); err != nil {
				d.err = err
				return
			}
			a.dockerAppOpenDialog(s, d.row, "upload-backup")
			s.docker.apps.dialog.file = file
		})
	}()
}

func (a *App) dockerAppBackupJob(s *Session, d *dockerAppDialog) {
	if d.mode == "restore" && (!d.trustBackup || !strings.HasSuffix(d.file, ".tar.gz") && !dockerAppCanRestoreLogical(d.row, d.file)) {
		return
	}
	remote, row := a.appRemote(s), d.row
	sc := s.sftp
	s.docker.apps.dialog = nil
	a.dockerAppStartJob(s, row.project, locales.DockerAppBackups()+" · "+row.project.Project, true, false,
		func(ctx context.Context, report func(string)) (string, error) {
			switch d.mode {
			case "backup":
				return remote.backup(ctx, row, d.stop, d.logical, report)
			case "delete-backup":
				script, err := appstore.BackupDelete(row.project.Project, d.file)
				if err != nil {
					return "", err
				}
				return remote.fileCommand(ctx, script, report)
			case "restore":
				if strings.HasSuffix(d.file, ".tar.gz") {
					project, suffix := row.project.Compose, config.NewHostID()
					var backup, builtinID string
					if d.backup {
						backup = dockerAppBackupName(project.Project, "tar.gz")
					}
					if row.builtinTemplate() {
						builtinID = row.app.ID
					}
					script, err := appstore.RestoreApplicationScript(remote.cli, project, d.file, suffix, backup, dockerAppRunningServices(row), builtinID)
					if err != nil {
						return "", err
					}
					if builtinID != "" && len(row.app.Chown) != 0 {
						if _, needsRoot := appstore.DataOwnerCommand(remote.cli.Engine); needsRoot {
							return remote.root(ctx, remote.client, remote.backupOwner()+script, report)
						}
					}
					return remote.fileCommand(ctx, remote.backupOwner()+script, report)
				}
				file, err := appstore.BackupPath(row.project.Project, d.file)
				if err != nil {
					return "", err
				}
				if d.backup {
					if _, err := remote.backup(ctx, row, true, false, report); err != nil {
						return "", err
					}
				}
				line, err := appstore.ExecLine(remote.cli, row.project.Compose, row.app.Dump.Service, row.app.Dump.Restore...)
				if err != nil {
					return "", err
				}
				return remote.command(ctx, "("+line+") < "+composeShellArg(file), report)
			case "upload-backup":
				file, err := appstore.BackupPath(row.project.Project, filepath.Base(d.file))
				if err != nil || sc == nil {
					return "", errors.New("invalid backup upload")
				}
				local, err := os.Open(d.file)
				if err != nil {
					return "", err
				}
				defer local.Close()
				prepare, err := appstore.BackupUploadDirectoryScript(row.project.Project)
				if err != nil {
					return "", err
				}
				out, err := remote.fileCommand(ctx, remote.backupOwner()+prepare, nil)
				if err != nil {
					return out, err
				}
				if actual, err := sc.RealPath(path.Dir(file)); err != nil || actual != path.Dir(file) {
					return "", errComposeDirectoryChanged
				}
				tmp := file + ".upload-" + config.NewHostID()
				handle, err := sc.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
				if err != nil {
					return "", err
				}
				defer func() {
					if actual, err := sc.RealPath(path.Dir(tmp)); err == nil && actual == path.Dir(tmp) {
						_ = sc.Remove(tmp)
					}
				}()
				stop := context.AfterFunc(ctx, func() { _ = handle.Close() })
				defer stop()
				if err := handle.Chmod(0o600); err != nil {
					_ = handle.Close()
					return "", err
				}
				_, err = io.Copy(handle, local)
				if err := errors.Join(err, handle.Close(), ctx.Err()); err != nil {
					return "", err
				}
				return "", sc.Link(tmp, file)
			}
			return "", nil
		}, func() { a.dockerAppOpenDialog(s, row, "backups") })
}

func dockerAppCanRestoreLogical(row dockerInstalledApp, file string) bool {
	return row.builtinTemplate() && row.app.Dump != nil && len(row.app.Dump.Restore) != 0 && path.Ext(file) == "."+row.app.Dump.Ext
}

func (a *App) dockerAppModelDialog(c *ui.Context, s *Session, d *dockerAppDialog) (string, func()) {
	if d.mode != "models" {
		label, verb := locales.DockerAppModelPull(), "pull"
		if d.mode == "model-rm" {
			label, verb = locales.Delete(), "rm"
		}
		ui.Text(c, locales.DockerAppConfirm(label, d.value+" · "+d.row.project.Project))
		return label, func() { a.dockerAppModelJob(s, d, verb, d.value) }
	}
	dockerAppField(c, locales.DockerAppModelName(), &d.value, false)
	ui.Row(c).Wrap().Gap(6).Children(func() {
		ui.MenuButton(c, locales.DockerAppModelSuggestions(), func(menu *ui.Menu) {
			for _, model := range appstore.ModelSuggestions() {
				if menu.Item(model.Name).Subtitle(model.Scale).Chosen() {
					d.value = model.Name
				}
			}
		})
		if ui.Button(c, locales.DockerAppModelLibrary()).Clicked() {
			a.dockerAppVisit(s, "https://ollama.com/library")
		}
		if ui.Button(c, locales.DockerAppModelPull()).Disabled(!appstore.ValidModel(d.value)).Clicked() {
			d.mode = "model-pull"
		}
	})
	for _, model := range d.models {
		ui.Row(c.Key(model.Name)).Gap(8).FillWidth().AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, model.Name).SingleLine().Tooltip(model.Name)
				widgets.Muted(c, model.ID+" · "+model.Size+" · "+model.Modified).FontSize(12)
			})
			if ui.Button(c, locales.DockerAppDetails()).Clicked() {
				a.dockerAppModelJob(s, d, "show", model.Name)
			}
			if ui.Button(c, locales.Delete()).Clicked() {
				d.mode, d.value = "model-rm", model.Name
			}
		})
	}
	if len(d.models) == 0 && !d.reading {
		widgets.Muted(c, locales.DockerAppNoModels())
	}
	return "", nil
}

func (a *App) dockerAppModelJob(s *Session, d *dockerAppDialog, verb, name string) {
	remote, row := a.appRemote(s), d.row
	script, err := appstore.ModelCommand(remote.cli, row.project.Compose, verb, name)
	if err != nil {
		d.err = err
		return
	}
	s.docker.apps.dialog = nil
	a.dockerAppStartJob(s, row.project, locales.DockerAppModels()+" · "+name, verb != "show", false,
		func(ctx context.Context, report func(string)) (string, error) {
			return remote.command(ctx, script, report)
		}, func() { a.dockerAppOpenDialog(s, row, "models") })
}
