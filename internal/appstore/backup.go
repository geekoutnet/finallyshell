package appstore

import (
	_ "embed"
	"errors"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/monitor"
)

const BackupRoot = "/opt/compose-backups"

//go:embed unpack_application_archive.py
var unpackApplicationArchive string

var backupName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,190}\.(tar\.gz|sql|archive|rdb)$`)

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
	return `set -e
executor=$(id -u)
dir=` + ShellArgs(path.Dir(file)) + `
` + controlledDirectory + `base=${dir%/*}
controlled_backup_base || exit 40
cd "$dir" && [ "$(pwd -P)" = "$dir" ] || exit 40
[ -f ` + ShellArgs(name) + ` ] && [ ! -L ` + ShellArgs(name) + ` ] || exit 40
rm -- ` + ShellArgs(name), nil
}

// The callers create private temporary directories only below an executor-
// controlled parent. A sticky directory like /tmp also protects its children
// owned by root or the executor. Projects themselves may have other owners.
const controlledDirectory = `
CDPATH=
unset CDPATH
controlled_dir() (
  d=$1
  if [ "$d" != / ]; then
    ancestor=${d%/*}
    controlled_dir "${ancestor:-/}" || exit 1
  fi
  attrs=$(LC_ALL=C stat -c '%F %u %a' -- "$d") || exit 1
  case $attrs in 'directory '*) attrs=${attrs#directory } ;; *) exit 1 ;; esac
  owner=${attrs% *}
  mode=$((0${attrs#* }))
  [ "$owner" = 0 ] || [ "$owner" = "$executor" ] || exit 1
  [ "$((mode & 022))" = 0 ] || [ "$((mode & 01000))" != 0 ]
)
controlled_backup_base() (
  controlled_dir "$base" || exit 1
  # Protect the project directory's name even when the SSH account owns it.
  mode=$(stat -c '%a' -- "$base") || exit 1
  [ "$((0$mode & 022))" = 0 ]
)
`

const openBackupDirectory = `
base=${dir%/*}
if [ ! -e "$base" ] && [ ! -L "$base" ]; then
  controlled_dir "${base%/*}" || exit 40
  mkdir -m 755 -- "$base" || [ -d "$base" ]
fi
controlled_backup_base || exit 40
uid=$executor
gid=$(id -g)
if [ "$executor" = 0 ] && [ -n "${FS_APP_BACKUP_USER:-}" ]; then
  uid=$(id -u -- "$FS_APP_BACKUP_USER")
  gid=$(id -g -- "$FS_APP_BACKUP_USER")
fi
if mkdir -m 700 -- "$dir" 2>/dev/null; then
  if [ "$uid" != "$executor" ]; then chown -h -- "$uid:$gid" "$dir"; fi
fi
cd "$dir" && [ "$(pwd -P)" = "$dir" ] && [ "$(stat -c '%u' -- .)" = "$uid" ] || exit 40
chmod 00700 -- .
`

// BackupUploadDirectoryScript prepares the same private, SSH-owned location
// used by backups so a first-time upload also works for a non-root login.
func BackupUploadDirectoryScript(project string) (string, error) {
	if !monitor.ValidComposeProject(project) {
		return "", errors.New("invalid application name")
	}
	return `set -e
umask 077
executor=$(id -u)
dir=` + ShellArgs(path.Join(BackupRoot, project)) + "\n" + controlledDirectory + openBackupDirectory, nil
}

func validBackupProjectDirectory(dir string) bool {
	return monitor.ValidComposeDirectory(dir) && dir != BackupRoot &&
		!strings.HasPrefix(dir, BackupRoot+"/") && !strings.HasPrefix(BackupRoot, dir+"/")
}

func BackupScript(cli monitor.ComposeCLI, project monitor.Compose, name string, stop bool, resume []string, dump *Dump) (string, error) {
	file, err := BackupPath(project.Project, name)
	if err != nil || !validBackupProjectDirectory(project.Dir) {
		return "", errors.New("invalid application backup location")
	}
	write := `env -u TAR_OPTIONS tar -czf "$temp" -C "$project" -- .`
	if dump != nil {
		line, err := ExecLine(cli, project, dump.Service, dump.Exec...)
		if err != nil {
			return "", err
		}
		write = "(" + line + ") >\"$temp\""
	}
	script := `set -e
umask 077
executor=$(id -u)
dir=` + ShellArgs(path.Dir(file)) + `
project=` + ShellArgs(project.Dir) + `
` + controlledDirectory + `[ "$(cd "$project" && pwd -P)" = "$project" ] || exit 40
` + openBackupDirectory + `
# Pin the destination as the working directory and stage outside the
# upload directory, before handing ownership of the completed file over.
scratch=$(mktemp -d -- "$base/.backup-XXXXXXXX")
temp=$scratch/archive
cleanup_backup() { rm -f -- "$temp" && rmdir -- "$scratch"; }
trap cleanup_backup EXIT
trap 'exit 130' HUP INT TERM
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
		script += "trap " + ShellArgs(`rc=$?; cleanup_backup || rc=1; (`+start+`) || rc=1; exit "$rc"`) + " EXIT\n( " + stopLine + " )\n"
	}
	return script + write + `
chmod 600 -- "$temp"
if [ "$uid" != "$executor" ]; then chown -h -- "$uid:$gid" "$temp"; fi
ln -T -- "$temp" ` + ShellArgs(name) + "\n", nil
}

func RestoreScript(cli monitor.ComposeCLI, project monitor.Compose, name, suffix string) (string, error) {
	return RestoreApplicationScript(cli, project, name, suffix, "", nil, "")
}

// RestoreWithBackupScript stops services for the optional backup only after
// the incoming archive has been staged and fully checked.
func RestoreWithBackupScript(cli monitor.ComposeCLI, project monitor.Compose, name, suffix, backup string, resume []string) (string, error) {
	return RestoreApplicationScript(cli, project, name, suffix, backup, resume, "")
}

// RestoreApplicationScript can apply data ownership declared by an embedded
// template. Pass an empty built-in ID for other projects.
func RestoreApplicationScript(cli monitor.ComposeCLI, project monitor.Compose, name, suffix, backup string, resume []string, builtinID string) (string, error) {
	var beforeSwitch string
	if backup != "" {
		script, err := BackupScript(cli, project, backup, true, resume, nil)
		if err != nil {
			return "", err
		}
		beforeSwitch = "(\n" + script + ")\n"
	}
	if builtinID != "" {
		catalog, err := Builtin()
		if err != nil {
			return "", err
		}
		app := catalog.App(builtinID)
		if app == nil {
			return "", errors.New("unknown built-in application")
		}
		ownerCommand, _ := DataOwnerCommand(cli.Engine)
		var ownership strings.Builder
		for _, dir := range slices.Sorted(maps.Keys(app.Chown)) {
			ownership.WriteString(`data="$stage/tree/"` + ShellArgs(dir) + `
if [ -e "$data" ]; then
  [ -d "$data" ] && [ ! -L "$data" ] || exit 40
  ` + ownerCommand + ` -hR -- ` + ShellArgs(app.Chown[dir]) + ` "$data"
fi
`)
		}
		beforeSwitch = ownership.String() + beforeSwitch
	}
	file, err := BackupPath(project.Project, name)
	if err != nil || !strings.HasSuffix(name, ".tar.gz") || !validBackupProjectDirectory(project.Dir) || !monitor.ValidName(suffix) {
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
	var files []string
	for _, file := range project.Files {
		if path.IsAbs(file) {
			file = strings.TrimPrefix(file, project.Dir+"/")
		}
		if !ValidRelative(file) {
			return "", errors.New("application Compose file is outside the project directory")
		}
		files = append(files, file)
	}
	return `set -e
umask 077
executor=$(id -u)
dir=` + ShellArgs(project.Dir) + `
archive=` + ShellArgs(file) + `
old=` + ShellArgs(project.Dir+".restore-"+suffix) + `
failed=` + ShellArgs(project.Dir+".failed-"+suffix) + `
` + controlledDirectory + `parent=${dir%/*}
controlled_dir "$parent" || { echo 'Application restore requires a controlled project parent directory.'; exit 40; }
exec 9<"$parent"
command -v flock >/dev/null || { echo 'Application restore requires flock on the server.'; exit 43; }
flock -n 9 || { echo 'Could not lock the project parent directory for restore.'; exit 40; }
[ "$(cd "$dir" && pwd -P)" = "$dir" ] || exit 40
parent_mode=$(stat -c '%a' -- "$parent")
if [ "$((0$parent_mode & 022))" != 0 ]; then
  owner=$(stat -c '%u' -- "$dir")
  [ "$owner" = 0 ] || [ "$owner" = "$executor" ] || exit 40
fi
[ ! -e "$old" ] && [ ! -L "$old" ] && [ ! -e "$failed" ] && [ ! -L "$failed" ] || exit 40
stage=$(mktemp -d -- "$parent/.restore-XXXXXXXX")
switching=
move_new() {
  mv -nT -- "$1" "$2" && [ ! -e "$1" ]
}
rollback() {
  rc=$?
  trap - EXIT HUP INT TERM
  rm -rf --one-file-system -- "$stage" || echo 'Could not remove the private restore staging directory.'
  if [ "$rc" -ne 0 ] && [ -n "$switching" ]; then
    if [ -d "$old" ]; then
      if [ -d "$dir" ]; then
        ( ` + down + ` ) || true
        move_new "$dir" "$failed" || { echo 'Could not move the failed application aside.'; exit "$rc"; }
      fi
      move_new "$old" "$dir" || { echo 'Could not return the previous application to its directory.'; exit "$rc"; }
    fi
    ( ` + up + ` ) || echo 'Could not restart the previous application after restore failure.'
  fi
  exit "$rc"
}
trap rollback EXIT
trap 'exit 130' HUP INT TERM
command -v python3 >/dev/null || { echo 'Application restore requires Python 3 on the server.'; exit 43; }
python3 -I - "$archive" "$stage" ` + ShellArgs(append([]string{project.Project}, files...)...) + ` <<'FS_APP_RESTORE'
` + strings.ReplaceAll(unpackApplicationArchive, "\r\n", "\n") + `FS_APP_RESTORE
` + beforeSwitch + `switching=1
( ` + down + ` )
move_new "$dir" "$old"
move_new "$stage/tree" "$dir"
( ` + up + ` )
`, nil
}
