package app

import (
	"context"
	"errors"
	"io"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"finallyshell/internal/appstore"
	"finallyshell/internal/monitor"

	"golang.org/x/crypto/ssh"
)

var dockerAppOwner = regexp.MustCompile(`^\d+:\d+$`)

type dockerAppRemote struct {
	client *ssh.Client
	cli    monitor.ComposeCLI
	run    dockerRunner
	files  composeFileStore
	ssh    composeSSHFiles
	root   dockerRunner
}

func (a *App) appRemote(s *Session) dockerAppRemote {
	files := a.composeFilesOf(s)
	sshFiles, _ := files.(composeSSHFiles)
	return dockerAppRemote{s.client, s.docker.compose.cli, a.composeRunner(s), files, sshFiles,
		a.dockerExec(s, monitor.RunDockerProgress, nil, true).command}
}

func (r dockerAppRemote) action(ctx context.Context, project monitor.Compose, action monitor.ComposeAction, opts monitor.ComposeOptions, report func(string)) (string, error) {
	script, err := r.cli.Script(project, action, opts)
	if err != nil {
		return "", err
	}
	return r.run(ctx, r.client, script, report)
}

func (r dockerAppRemote) command(ctx context.Context, script string, report func(string)) (string, error) {
	return r.run(ctx, r.client, "exec 2>&1\n"+script+"\n", report)
}

func (r dockerAppRemote) fileCommand(ctx context.Context, script string, report func(string)) (string, error) {
	if r.cli.Engine.Tool == "docker" && r.ssh.client != nil && r.ssh.user != "root" && !r.cli.Engine.Root {
		return r.root(ctx, r.client, "exec 2>&1\n"+script+"\n", report)
	}
	return r.command(ctx, script, report)
}

func (r dockerAppRemote) backupOwner() string {
	if r.ssh.user == "" || r.ssh.user == "root" {
		return ""
	}
	return "FS_APP_BACKUP_USER=" + composeShellArg(r.ssh.user) + "\nexport FS_APP_BACKUP_USER\n"
}

func (r dockerAppRemote) network(ctx context.Context) error {
	return r.ensureNetwork(ctx, appstore.AppNetwork)
}

func (r dockerAppRemote) ensureNetwork(ctx context.Context, name string) error {
	if !monitor.ValidName(name) {
		return errComposeDirectoryChanged
	}
	cmd := r.cli.Engine
	inspect := cmd.Line("network", "inspect", name) + " >/dev/null 2>&1"
	create := cmd.Line("network", "create", name)
	_, err := r.command(ctx, inspect+" || "+create+" || "+inspect, nil)
	return err
}

func (r dockerAppRemote) readFile(ctx context.Context, file string) (string, error) {
	if !monitor.ValidComposeDirectory(path.Dir(file)) {
		return "", errComposeDirectoryChanged
	}
	script := `dir=${1%/*}
[ "$(cd "$dir" && pwd -P)" = "$dir" ] && [ -f "$1" ] && [ ! -L "$1" ] || exit 40
[ "$(wc -c <"$1")" -le 1048576 ] || exit 40
cat -- "$1"`
	if r.ssh.client == nil {
		return r.command(ctx, "sh -c "+appstore.ShellArgs(script, "app-file", file), nil)
	}
	if r.ssh.sftp != nil {
		if info, err := r.ssh.sftp.Lstat(file); err == nil && info.Mode().IsRegular() && info.Size() <= 1<<20 {
			if dir, err := r.ssh.sftp.RealPath(path.Dir(file)); err == nil && dir == path.Dir(file) {
				if handle, err := r.ssh.sftp.Open(file); err == nil {
					defer handle.Close()
					stop := context.AfterFunc(ctx, func() { _ = handle.Close() })
					defer stop()
					data, err := io.ReadAll(io.LimitReader(handle, (1<<20)+1))
					if err == nil && len(data) <= 1<<20 {
						return string(data), ctx.Err()
					}
				}
			}
		}
	}
	out, err := r.ssh.exec(ctx, false, script, file, nil)
	if err != nil && !errors.Is(err, errComposeDirectoryChanged) && r.cli.Engine.Root && ctx.Err() == nil {
		return r.ssh.exec(ctx, true, script, file, nil)
	}
	if err == nil {
		out += "\n"
	}
	return out, err
}

func (r dockerAppRemote) replace(ctx context.Context, file string, data []byte) error {
	if !monitor.ValidComposeDirectory(path.Dir(file)) {
		return errComposeDirectoryChanged
	}
	script := `set -e
dir=${1%/*}
[ "$(cd "$dir" && pwd -P)" = "$dir" ] && [ -f "$1" ] && [ ! -L "$1" ] || exit 40
umask 077
tmp=$(mktemp -- "$dir/.app-XXXXXXXX")
trap 'rm -f -- "$tmp"' EXIT
cat >"$tmp"
if [ "$(id -u)" = 0 ]; then chown --reference="$1" -- "$tmp"; fi
mv -T -- "$tmp" "$1"`
	_, err := r.ssh.exec(ctx, false, script, file, data)
	if err != nil && !errors.Is(err, errComposeDirectoryChanged) && r.cli.Engine.Root && ctx.Err() == nil {
		_, err = r.ssh.exec(ctx, true, script, file, data)
	}
	return err
}

func (r dockerAppRemote) write(ctx context.Context, project monitor.Compose, app *appstore.App, rendered appstore.Rendered, manifest appstore.Installed) (bool, error) {
	if err := monitor.CheckComposeProject(project); err != nil {
		return false, err
	}
	state, err := r.files.inspect(ctx, project.Dir)
	if err != nil {
		return false, err
	}
	if state.nonEmpty || state.occupied {
		return false, errComposeFileExists
	}
	data, err := manifest.Encode()
	if err != nil {
		return false, err
	}
	privileged, _, err := createComposeFiles(ctx, r.files, project.Dir, manifest.Marker, state, rendered.Files[appstore.ComposeFile], []byte(rendered.Env))
	if err != nil {
		return privileged, err
	}
	dirs := map[string]bool{".": true}
	for _, file := range slices.Sorted(maps.Keys(rendered.Files)) {
		if file == appstore.ComposeFile {
			continue
		}
		if !appstore.ValidRelative(file) {
			return privileged, errComposeDirectoryChanged
		}
		dir := path.Dir(file)
		if !dirs[dir] {
			used, err := r.files.mkdir(ctx, path.Join(project.Dir, dir), privileged)
			privileged = privileged || used
			if err != nil {
				return privileged, err
			}
			for parent := dir; !dirs[parent]; parent = path.Dir(parent) {
				dirs[parent] = true
			}
		}
		used, err := r.files.create(ctx, path.Join(project.Dir, file), rendered.Files[file], privileged)
		privileged = privileged || used
		if err != nil {
			return privileged, err
		}
		// Template assets may be read by unprivileged container users.
		if strings.HasPrefix(file, "files/") {
			asset := path.Join(project.Dir, file)
			script := "set -e\nasset=" + composeShellArg(asset) + `
[ "$(cd "${asset%/*}" && pwd -P)" = "${asset%/*}" ] && [ -f "$asset" ] && [ ! -L "$asset" ] || exit 40
chmod 644 -- "$asset"`
			var err error
			if privileged {
				_, err = r.root(ctx, r.client, script, nil)
			} else {
				_, err = r.command(ctx, script, nil)
			}
			if err != nil {
				return privileged, err
			}
		}
	}
	// BaoTa templates get the modes the BaoTa panel gives them: readable
	// assets, and data directories written by container users of any UID.
	if rendered.Baota != nil {
		var script strings.Builder
		script.WriteString("set -e\n")
		for _, file := range slices.Sorted(maps.Keys(rendered.Files)) {
			if file == appstore.ComposeFile {
				continue
			}
			script.WriteString("f=" + composeShellArg(path.Join(project.Dir, file)) + `
[ "$(cd "${f%/*}" && pwd -P)" = "${f%/*}" ] && [ -f "$f" ] && [ ! -L "$f" ] || exit 40
chmod 755 -- "$f"
`)
		}
		for _, dir := range rendered.Dirs {
			if !appstore.ValidRelative(dir) {
				return privileged, errComposeDirectoryChanged
			}
			script.WriteString("d=" + composeShellArg(path.Join(project.Dir, dir)) + `
mkdir -p -- "$d"
[ "$(cd "$d" && pwd -P)" = "$d" ] || exit 40
chmod 777 -- "$d"
`)
		}
		var err error
		if privileged {
			_, err = r.root(ctx, r.client, script.String(), nil)
		} else {
			_, err = r.command(ctx, script.String(), nil)
		}
		if err != nil {
			return privileged, err
		}
	}
	for _, dir := range slices.Sorted(maps.Keys(app.Chown)) {
		owner := app.Chown[dir]
		if !appstore.ValidRelative(dir) || !dockerAppOwner.MatchString(owner) {
			return privileged, errComposeDirectoryChanged
		}
		absolute := composeShellArg(path.Join(project.Dir, dir))
		ownerCommand, needsRoot := appstore.DataOwnerCommand(r.cli.Engine)
		runner := r.root
		if !needsRoot {
			runner = r.run
		}
		script := "set -e\nd=" + absolute + `
mkdir -p -- "$d"
[ "$(cd "$d" && pwd -P)" = "$d" ]
` + ownerCommand + " -- " + composeShellArg(owner) + ` "$d"`
		if _, err := runner(ctx, r.client, script, nil); err != nil {
			return privileged, err
		}
	}
	used, err := r.files.create(ctx, path.Join(project.Dir, appstore.ManifestFile), data, privileged)
	return privileged || used, err
}

func (r dockerAppRemote) backup(ctx context.Context, row dockerInstalledApp, stop bool, dump *appstore.Dump, report func(string)) (string, error) {
	ext := "tar.gz"
	if dump != nil {
		ext = dump.Ext
	}
	name := dockerAppBackupName(row.project.Project, ext)
	script, err := appstore.BackupScript(r.cli, row.project.Compose, name, stop, dockerAppRunningServices(row), dump)
	if err != nil {
		return "", err
	}
	out, err := r.fileCommand(ctx, r.backupOwner()+script, report)
	if err == nil {
		out = strings.TrimSpace(out + "\n" + name)
	}
	return out, err
}

func dockerAppBackupName(project, extension string) string {
	return project + "_" + time.Now().UTC().Format("20060102T150405.000000000Z") + "." + extension
}

func dockerAppRunningServices(row dockerInstalledApp) []string {
	return composeNames(slices.DeleteFunc(slices.Clone(row.project.Services), func(ct monitor.Container) bool { return ct.Status != "running" || ct.Paused }))
}
