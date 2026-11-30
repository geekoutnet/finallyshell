package monitor

import (
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"
)

const composeBackupManifest = "manifest.json"

type ComposeBackup struct {
	Version int      `json:"version"`
	Project string   `json:"project"`
	Files   []string `json:"files"`
}

func ValidComposeBackupPath(file string) bool {
	return ValidComposeSourcePath(file) && strings.HasSuffix(file, ".tar.gz") && path.Base(file) != ".tar.gz"
}

func ParseComposeBackup(text string) (ComposeBackup, error) {
	var m ComposeBackup
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		return m, err
	}
	if m.Version != 1 || !ValidComposeProject(m.Project) || len(m.Files) == 0 || len(m.Files) > 100 {
		return m, errors.New("invalid Compose backup manifest")
	}
	for _, file := range m.Files {
		if file == "." || file == ".." || path.IsAbs(file) || path.Clean(file) != file || strings.HasPrefix(file, "../") || !IsComposeYAML(file) || !composePathText(file) {
			return m, errors.New("backup lists an invalid Compose file")
		}
	}
	return m, nil
}

func (cli ComposeCLI) archiveCommand(project Compose) (func(...string) string, error) {
	if cli.Flavor != ComposeV2 || cli.Engine.Tool != "docker" || !ValidComposeDirectory(project.Dir) || CheckComposeProject(project) != nil {
		return nil, errors.New("project backup requires Docker Compose v2 and a valid project directory")
	}
	args := []string{"-p", project.Project}
	for _, file := range project.Files {
		args = append(args, "-f", file)
	}
	return func(action ...string) string { return cli.line(append(slices.Clone(args), action...)...) }, nil
}

func composeBackupOf(project Compose) (ComposeBackup, error) {
	m := ComposeBackup{Version: 1, Project: project.Project}
	for _, file := range project.Files {
		if !path.IsAbs(file) {
			file = path.Join(project.Dir, file)
		}
		rel, ok := strings.CutPrefix(file, project.Dir+"/")
		if !ok {
			return m, errors.New("all Compose files must be inside the project folder")
		}
		m.Files = append(m.Files, rel)
	}
	raw, _ := json.Marshal(m)
	return ParseComposeBackup(string(raw))
}

func (cli ComposeCLI) BackupScript(project Compose, archive string, stop bool, owner string) (string, error) {
	line, err := cli.archiveCommand(project)
	if err != nil || !ValidComposeBackupPath(archive) || strings.HasPrefix(archive, project.Dir+"/") || !composePathText(owner) {
		return "", errors.New("invalid project directory or backup archive path")
	}
	m, err := composeBackupOf(project)
	if err != nil {
		return "", err
	}
	raw, _ := json.Marshal(m)
	script := scriptHead + "dir=" + dockerQuote(project.Dir) + "\narchive=" + dockerQuote(archive) + "\nuser=" + dockerQuote(owner) + `
cd "$dir" || exit 1
[ "$(pwd -P)" = "$dir" ] || exit 1
backup_dir=${archive%/*}
[ -n "$backup_dir" ] || backup_dir=/
owner=
if [ "$(id -u)" = 0 ] && [ -n "$user" ]; then
  uid=$(id -u -- "$user") && gid=$(id -g -- "$user") || exit 1
  owner="$uid:$gid"
fi
if [ ! -d "$backup_dir" ]; then
  umask 022
  mkdir -p -- "$(dirname -- "$backup_dir")" || exit 1
  [ "$(cd "$(dirname -- "$backup_dir")" && pwd -P)" = "$(dirname -- "$backup_dir")" ] || exit 1
  mkdir -- "$backup_dir" || exit 1
  [ -z "$owner" ] || chown -- "$owner" "$backup_dir" || exit 1
fi
umask 077
[ "$(cd "$backup_dir" && pwd -P)" = "$backup_dir" ] || exit 1
[ ! -e "$archive" ] && [ ! -L "$archive" ] || exit 1
stage=$(mktemp -d -- "$backup_dir/.fs-compose-backup-XXXXXXXX") || exit 1
ids=
cleanup() {
  status=$?
  rm -f -- "$stage/backup.tar.gz" "$stage/manifest.json"
  rmdir -- "$stage"
` + "  for id in $ids; do " + cli.Engine.Line("start") + ` "$id" || status=1; done
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP
` + "printf '%s' " + dockerQuote(string(raw)) + ` >"$stage/manifest.json" || exit 1
`
	for _, file := range m.Files {
		script += "test -f " + dockerQuote(file) + " || exit 1\n"
	}
	if stop {
		script += "running=$(" + line("ps", "-q", "--status", "running") + `) || exit 1
for id in $running; do
  case "$id" in ''|*[!a-f0-9]*) exit 1 ;; esac
  ids="$ids $id"
done
` + "for id in $ids; do " + cli.Engine.Line("stop") + ` "$id" || exit 1; done
`
	}
	return script + `tar --one-file-system -czf "$stage/backup.tar.gz" -C "$stage" manifest.json --transform='flags=rh;s,^\.$,project,;s,^\./,project/,' -C "$dir" . || exit 1
tar -tvzf "$stage/backup.tar.gz" --quoting-style=escape >"$stage/manifest.json" || exit 1
if grep -q '^[^-d]' "$stage/manifest.json"; then printf '%s\n' 'Project contains links or special files.'; exit 1; fi
[ -z "$owner" ] || chown -- "$owner" "$stage/backup.tar.gz" || exit 1
ln -T -- "$stage/backup.tar.gz" "$archive" || exit 1
printf '%s\n' "$archive"
`, nil
}

func ComposeBackupReadScript(archive string) (string, error) {
	if !ValidComposeBackupPath(archive) {
		return "", errors.New("invalid Compose backup archive path")
	}
	return scriptHead + "archive=" + dockerQuote(archive) + `
[ -f "$archive" ] && [ ! -L "$archive" ] || exit 1
tar -xOzf "$archive" -- manifest.json
`, nil
}

func ComposeBackupListScript(dir string) (string, error) {
	if !ValidComposeSourcePath(dir) {
		return "", errors.New("invalid Compose backup directory")
	}
	return scriptHead + "dir=" + dockerQuote(dir) + `
if [ ! -e "$dir" ]; then exit 0; fi
[ "$(cd "$dir" && pwd -P)" = "$dir" ] || exit 1
find "$dir" -maxdepth 1 -type f -name '*.tar.gz' -printf '%p\0' | head -z -n 500
`, nil
}

func ParseComposeBackupList(dir, text string) []string {
	var archives []string
	for file := range strings.SplitSeq(text, "\x00") {
		if ValidComposeBackupPath(file) && path.Dir(file) == dir {
			archives = append(archives, file)
		}
		if len(archives) == 500 {
			break
		}
	}
	slices.Sort(archives)
	slices.Reverse(archives)
	return slices.Compact(archives)
}

func ComposeBackupDeleteScript(archive string) (string, error) {
	if !ValidComposeBackupPath(archive) {
		return "", errors.New("invalid Compose backup archive path")
	}
	return scriptHead + "archive=" + dockerQuote(archive) + `
dir=${archive%/*}
[ "$(cd "$dir" && pwd -P)" = "$dir" ] || exit 1
[ -f "$archive" ] && [ ! -L "$archive" ] || exit 1
rm -- "$archive"
`, nil
}

// RestoreScript extracts beside the project, swaps only a complete archive,
// and retains the old folder after a successful restore.
func (cli ComposeCLI) RestoreScript(target, old Compose, archive string, manifest ComposeBackup, marker string, deploy bool) (string, error) {
	if !ValidComposeBackupPath(archive) || strings.HasPrefix(archive, target.Dir+"/") || !ValidName(marker) {
		return "", errors.New("invalid Compose backup restore target")
	}
	if !slices.Equal(target.Files, manifest.Files) {
		return "", errors.New("Compose backup files changed")
	}
	raw, _ := json.Marshal(manifest)
	if _, err := ParseComposeBackup(string(raw)); err != nil {
		return "", err
	}
	line, err := cli.archiveCommand(target)
	if err != nil {
		return "", err
	}
	replace := old.Project != ""
	var oldLine func(...string) string
	var restartOld string
	if replace {
		oldLine, err = cli.archiveCommand(old)
		if err != nil || old.Dir != target.Dir || old.Project != target.Project || manifest.Project != target.Project {
			return "", errors.New("the archive belongs to another project")
		}
		restartOld = "      (cd \"$dir\" && " + oldLine("up", "-d") + ") || :\n"
	}
	script := scriptHead + "dir=" + dockerQuote(target.Dir) + "\narchive=" + dockerQuote(archive) + "\nprevious=" + dockerQuote(target.Dir+".fs-restore-bak-"+marker) + `
umask 077
parent=${dir%/*}
mkdir -p -- "$parent" || exit 1
[ "$(cd "$parent" && pwd -P)" = "$parent" ] || exit 1
[ -f "$archive" ] && [ ! -L "$archive" ] || exit 1
[ ! -e "$previous" ] && [ ! -L "$previous" ] || exit 1
stage=$(mktemp -d -- "$parent/.fs-compose-restore-XXXXXXXX") || exit 1
swapped=0
deploying=0
installed=0
cleanup() {
  status=$?
  if [ "$status" -ne 0 ] && [ "$swapped" = 1 ]; then
    if [ "$deploying" = 1 ]; then
      (cd "$dir" && ` + line("down") + `) || :
    fi
    if [ "$installed" = 1 ] && [ -d "$dir" ]; then mv -T -- "$dir" "$stage/failed" || { printf '%s\n' "$previous"; exit "$status"; }; fi
    if [ -d "$previous" ]; then
      mv -T -n -- "$previous" "$dir" || { printf '%s\n' "$previous"; exit "$status"; }
      if [ -d "$previous" ]; then printf '%s\n' "$previous"; exit "$status"; fi
` + restartOld + `    fi
  fi
  rm -rf --one-file-system -- "$stage"
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM HUP
# Extract regular files and directories only. Do not restore archive owners,
# permissions, devices, hard links or symlinks supplied by an imported archive.
cp --reflink=auto -- "$archive" "$stage/input.tar.gz" || exit 1
tar -tvzf "$stage/input.tar.gz" --quoting-style=escape >"$stage/members" || exit 1
if grep -q '^[^-d]' "$stage/members"; then printf '%s\n' 'Archive contains links or special files.'; exit 1; fi
tar -xzf "$stage/input.tar.gz" --no-same-owner --no-same-permissions -C "$stage" -- manifest.json project || exit 1
rm -- "$stage/input.tar.gz" || exit 1
expected=` + dockerQuote(string(raw)) + `
[ "$(cat -- "$stage/manifest.json")" = "$expected" ] || { printf '%s\n' 'Archive manifest changed.'; exit 1; }
[ -d "$stage/project" ] || exit 1
`
	for _, file := range manifest.Files {
		script += "[ -f \"$stage/project/\"" + dockerQuote(file) + " ] || exit 1\n"
	}
	// Stage validation uses the extracted paths, including .env and overrides.
	script += "cd \"$stage/project\" || exit 1\n" + line("config", "-q") + " || exit 1\ncd \"$parent\" || exit 1\n"
	if replace {
		script += `[ ! -L "$dir" ] && [ "$(cd "$dir" && pwd -P)" = "$dir" ] || exit 1
cd "$dir" || exit 1
` + oldLine("down") + ` || exit 1
cd "$parent" || exit 1
mv -T -- "$dir" "$previous" || exit 1
swapped=1
`
	} else {
		script += "[ ! -e \"$dir\" ] && [ ! -L \"$dir\" ] || exit 1\n"
	}
	// GNU mv -T -n can report success while doing nothing. Verify the stage
	// entry actually moved before writing any marker or running Compose.
	script += `mv -T -n -- "$stage/project" "$dir" || exit 1
[ ! -d "$stage/project" ] || exit 1
swapped=1
installed=1
cd "$dir" || exit 1
`
	if !replace && len(target.Files) == 1 && target.Files[0] == "compose.yaml" {
		script += "touch -- " + dockerQuote(".finallyshell-compose-"+marker) + " || exit 1\n"
	}
	if deploy {
		script += "deploying=1\n" + line("up", "-d") + " || exit 1\n"
	}
	return script + "printf '%s\\n' \"$dir\"\n[ ! -d \"$previous\" ] || printf '%s\\n' \"$previous\"\n", nil
}
