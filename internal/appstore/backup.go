package appstore

import (
	"errors"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/monitor"
)

const BackupRoot = "/opt/compose-backups"

var backupName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,190}\.(tar\.gz|sql|archive)$`)

func BackupPath(project, name string) (string, error) {
	if !monitor.ValidComposeProject(project) || !backupName.MatchString(name) {
		return "", errors.New("invalid application backup name")
	}
	return path.Join(BackupRoot, project, name), nil
}

type Backup struct {
	Name string
	Size int64
	Time time.Time
}

func ParseBackups(output string) []Backup {
	var backups []Backup
	for line := range strings.Lines(output) {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if len(fields) != 3 || !backupName.MatchString(fields[0]) {
			continue
		}
		size, sizeErr := strconv.ParseInt(fields[1], 10, 64)
		sec, timeErr := strconv.ParseInt(strings.SplitN(fields[2], ".", 2)[0], 10, 64)
		if sizeErr == nil && timeErr == nil && size >= 0 {
			backups = append(backups, Backup{fields[0], size, time.Unix(sec, 0)})
		}
	}
	return backups
}

func BackupList(project string) (string, error) {
	if !monitor.ValidComposeProject(project) {
		return "", errors.New("invalid application name")
	}
	return `dir=` + ShellArgs(path.Join(BackupRoot, project)) + `
[ ! -e "$dir" ] && exit 0
[ "$(cd "$dir" && pwd -P)" = "$dir" ] || exit 1
find "$dir" -maxdepth 1 -type f -printf '%f\t%s\t%T@\n'`, nil
}

func BackupDelete(project, name string) (string, error) {
	file, err := BackupPath(project, name)
	if err != nil {
		return "", err
	}
	return `dir=` + ShellArgs(path.Dir(file)) + `
[ "$(cd "$dir" && pwd -P)" = "$dir" ] || exit 1
rm -- ` + ShellArgs(file), nil
}

func BackupScript(cli monitor.ComposeCLI, project monitor.Compose, name string, stop bool, resume []string, dump *Dump) (string, error) {
	file, err := BackupPath(project.Project, name)
	if err != nil || !monitor.ValidComposeDirectory(project.Dir) {
		return "", errors.New("invalid application backup location")
	}
	write := "tar -czf \"$temp\" -C " + ShellArgs(project.Dir) + " -- ."
	if dump != nil {
		line, err := ExecLine(cli, project, dump.Service, dump.Exec...)
		if err != nil {
			return "", err
		}
		write = "(" + line + ") >\"$temp\""
	}
	script := `set -e
umask 077
dir=` + ShellArgs(path.Dir(file)) + `
project=` + ShellArgs(project.Dir) + `
[ -d "$project" ] && [ "$(cd "$project" && pwd -P)" = "$project" ] || exit 40
base=${dir%/*}
if [ -e "$base" ] || [ -L "$base" ]; then
  [ "$(cd "$base" && pwd -P)" = "$base" ] || exit 40
else
  [ "$(cd "${base%/*}" && pwd -P)" = "${base%/*}" ] || exit 40
  mkdir -m 755 -p -- "$base"
fi
mkdir -p -- "$dir"
[ "$(cd "$dir" && pwd -P)" = "$dir" ] || exit 40
temp=$(mktemp -- "$dir/.backup-XXXXXXXX")
trap 'rm -f -- "$temp"' EXIT
trap 'exit 130' HUP INT TERM
if [ "$(id -u)" = 0 ] && [ -n "${FS_APP_BACKUP_USER:-}" ]; then
  uid=$(id -u -- "$FS_APP_BACKUP_USER")
  gid=$(id -g -- "$FS_APP_BACKUP_USER")
  chmod 700 -- "$dir"
  chown -- "$uid:$gid" "$dir" "$temp"
fi
`
	if stop && len(resume) > 0 && dump == nil {
		for _, service := range resume {
			if !monitor.ValidName(service) {
				return "", errors.New("invalid application service")
			}
		}
		start, err := ComposeLine(cli, project, append([]string{"start"}, resume...)...)
		if err != nil {
			return "", err
		}
		stopLine, err := ComposeLine(cli, project, append([]string{"stop"}, resume...)...)
		if err != nil {
			return "", err
		}
		script += "trap " + ShellArgs(`rc=$?; rm -f -- "$temp"; (`+start+`) || rc=1; exit "$rc"`) + " EXIT\n" + stopLine + "\n"
	}
	return script + write + "\nln -T -- \"$temp\" " + ShellArgs(file) + "\n", nil
}

func RestoreScript(cli monitor.ComposeCLI, project monitor.Compose, name, suffix string) (string, error) {
	file, err := BackupPath(project.Project, name)
	if err != nil || !strings.HasSuffix(name, ".tar.gz") || !monitor.ValidComposeDirectory(project.Dir) || !monitor.ValidName(suffix) {
		return "", errors.New("invalid application restore location")
	}
	down, err := ComposeLine(cli, project, "down")
	if err != nil {
		return "", err
	}
	up, err := ComposeLine(cli, project, "up", "-d")
	if err != nil {
		return "", err
	}
	return `set -e
umask 077
dir=` + ShellArgs(project.Dir) + `
archive=` + ShellArgs(file) + `
old=` + ShellArgs(project.Dir+".restore-"+suffix) + `
failed=` + ShellArgs(project.Dir+".failed-"+suffix) + `
[ -f "$archive" ] && [ ! -L "$archive" ] && [ "$(cd "${archive%/*}" && pwd -P)" = "${archive%/*}" ] || exit 40
[ -d "$dir" ] && [ "$(cd "$dir" && pwd -P)" = "$dir" ] || exit 40
[ ! -e "$old" ] && [ ! -L "$old" ] && [ ! -e "$failed" ] && [ ! -L "$failed" ] || exit 40
stage=$(mktemp -d -- "${dir%/*}/.restore-XXXXXXXX")
rollback() {
  rc=$?
  trap - EXIT HUP INT TERM
  if [ "$rc" -ne 0 ] && [ -d "$old" ]; then
    if [ -d "$dir" ]; then ( ` + down + ` ) || true; mv -T -- "$dir" "$failed" || exit "$rc"; fi
    mv -T -- "$old" "$dir" || exit "$rc"
    ( ` + up + ` ) || true
  fi
  rm -rf --one-file-system -- "$stage"
  exit "$rc"
}
trap rollback EXIT
trap 'exit 130' HUP INT TERM
LC_ALL=C tar --quoting-style=escape -tvzf "$archive" >"$stage/.entries"
# Regular files and directories only. Links and special files cannot escape staging.
if grep -q '^[^d-]' "$stage/.entries"; then exit 42; fi
rm -- "$stage/.entries"
tar --delay-directory-restore -xzf "$archive" -C "$stage"
[ -f "$stage/compose.yaml" ] && [ -f "$stage/.finallyshell-app.json" ] && [ -f "$stage/.env" ] || exit 42
grep -Fxq -- ` + ShellArgs("APP_NAME='"+project.Project+"'") + ` "$stage/.env" || exit 42
chmod 600 -- "$stage/.env" "$stage/.finallyshell-app.json"
` + down + `
mv -T -- "$dir" "$old"
mv -T -- "$stage" "$dir"
` + up + `
`, nil
}
