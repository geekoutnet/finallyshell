package monitor

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

type CtrBackup struct {
	Name string
	Size uint64
	Time time.Time
}

var ErrCtrBackupRestoreDisabled = errors.New("mount backup restore is disabled")

func CtrBackupDir(dir string) bool {
	return ctrPath(dir) && path.Clean(dir) == dir && dir != "/" && !strings.ContainsAny(dir, "\r\n\t")
}

func ctrBackupName(name string) bool { return ValidName(name) && strings.HasSuffix(name, ".tar.gz") }

func CtrBackupMount(mount Mount) bool {
	return (mount.Type == "volume" || mount.Type == "bind") && CtrBackupDir(mount.Source)
}

func CtrBackupProbe(mounts []Mount) string {
	var script strings.Builder
	for _, mount := range mounts {
		if CtrBackupMount(mount) {
			fmt.Fprintf(&script, "if [ -d %s ] && [ ! -L %s ]; then echo yes; else echo no; fi\n", dockerQuote(mount.Source), dockerQuote(mount.Source))
		} else {
			script.WriteString("echo no\n")
		}
	}
	return script.String()
}

func ctrBackupPrefix(mount Mount) string {
	sum := sha256.Sum256([]byte(mount.Source + "\x00" + mount.Destination))
	return fmt.Sprintf("mount-%x-", sum[:8])
}

// Matches checks the filename's mount prefix. Archive authenticity is a
// separate property.
func (backup CtrBackup) Matches(mount Mount) bool {
	return ctrBackupName(backup.Name) && strings.HasPrefix(backup.Name, ctrBackupPrefix(mount))
}

func CtrBackupList(dir string) (string, error) {
	if !CtrBackupDir(dir) {
		return "", CtrConfigError("path")
	}
	return fmt.Sprintf(`export LC_ALL=C
dir=%s
[ -e "$dir" ] || exit 0
[ -d "$dir" ] && [ ! -L "$dir" ] || exit 1
find "$dir" -maxdepth 1 -type f -name '*.tar.gz' -exec stat -c '%%n	%%s	%%Y' -- {} +
`, dockerQuote(dir)), nil
}

func ParseCtrBackups(output string) ([]CtrBackup, error) {
	var files []CtrBackup
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			return nil, CtrConfigError("path")
		}
		name := path.Base(fields[0])
		if !ctrBackupName(name) {
			continue
		}
		size, sizeErr := strconv.ParseUint(fields[1], 10, 64)
		stamp, timeErr := strconv.ParseInt(fields[2], 10, 64)
		if sizeErr != nil || timeErr != nil || size > 1<<63-1 {
			return nil, CtrConfigError("path")
		}
		files = append(files, CtrBackup{name, size, time.Unix(stamp, 0)})
	}
	slices.SortFunc(files, func(a, b CtrBackup) int { return b.Time.Compare(a.Time) })
	return files, nil
}

func (cmd DockerCmd) CtrBackupCreate(id, dir string, mounts []Mount, stop bool) (string, error) {
	if !ValidName(id) || !CtrBackupDir(dir) || len(mounts) == 0 {
		return "", CtrConfigError("path")
	}
	for _, mount := range mounts {
		if !CtrBackupMount(mount) || dir == mount.Source || strings.HasPrefix(dir, mount.Source+"/") {
			return "", CtrConfigError("path")
		}
	}
	var script strings.Builder
	script.WriteString(scriptHead + "set -eu\numask 077\n")
	script.WriteString(cmd.ctrBackupEngine())
	script.WriteString(ctrBackupGuard(id, mounts))
	fmt.Fprintf(&script, `dir=%s
[ ! -L "$dir" ]
mkdir -p -- "$dir"
stamp=$(date -u +%%Y%%m%%dT%%H%%M%%SZ)
`, dockerQuote(dir))
	for _, mount := range mounts {
		fmt.Fprintf(&script, "[ -d %s ] && [ ! -L %s ] || { echo %s; exit 1; }\n", dockerQuote(mount.Source), dockerQuote(mount.Source), dockerQuote("Backup requires a directory: "+mount.Source))
		fmt.Fprintf(&script, "case \"$(realpath -- \"$dir\")/\" in %s*) echo 'The backup directory is inside the mount'; exit 1 ;; esac\n", dockerQuote(mount.Source+"/"))
	}
	script.WriteString(ctrBackupCleanup(id, stop))
	for _, mount := range mounts {
		fmt.Fprintf(&script, `printf '%%s\n' %s
tmp=$(mktemp -- "$dir/.mount.XXXXXXXX")
suffix=${tmp##*.}
tar -czf "$tmp" -C %s -- .
ln -T -- "$tmp" "$dir/"%s"$stamp-$suffix.tar.gz"
rm -f -- "$tmp"
tmp=
`, dockerQuote(mount.Source), dockerQuote(mount.Source), dockerQuote(ctrBackupPrefix(mount)))
	}
	return script.String(), nil
}

// Resolve the endpoint once. Inspect, stop and cleanup must all use the same
// local engine even if the active Docker context changes during the backup.
func (cmd DockerCmd) ctrBackupEngine() string {
	if cmd.Tool == "podman" {
		return `[ -z "${CONTAINER_HOST:-}${CONTAINER_CONNECTION:-}" ] || { echo 'Mount backups require a local container engine'; exit 1; }
backup_engine() { ` + cmd.prefix() + ` --remote=false "$@"; }
`
	}
	return `if [ -n "${DOCKER_HOST:-}" ] && [ -z "${DOCKER_CONTEXT:-}" ]; then
  endpoint=$DOCKER_HOST
else
  endpoint=$(` + cmd.Line("context", "inspect", "--format", "{{.Endpoints.docker.Host}}") + `) || { echo 'Could not resolve the Docker endpoint'; exit 1; }
fi
case "$endpoint" in
  unix:///*) [ -S "${endpoint#unix://}" ] || { echo 'Mount backups require a local container engine'; exit 1; } ;;
  *) echo 'Mount backups require a local container engine'; exit 1 ;;
esac
unset DOCKER_HOST DOCKER_CONTEXT
backup_engine() { ` + cmd.prefix() + ` --host "$endpoint" "$@"; }
`
}

func ctrBackupGuard(id string, mounts []Mount) string {
	var script strings.Builder
	// Compare JSON strings so shell syntax and whitespace in inspected paths
	// do not change their meaning.
	format := `{{range .Mounts}}{{json .Source}} {{json .Destination}}{{println}}{{end}}`
	fmt.Fprintf(&script, "mounts=$(backup_engine 'inspect' '--format' %s '--' %s)\n", dockerQuote(format), dockerQuote(id))
	for _, mount := range mounts {
		source, _ := json.Marshal(mount.Source)
		destination, _ := json.Marshal(mount.Destination)
		fmt.Fprintf(&script, "printf '%%s\\n' \"$mounts\" | grep -Fxq -- %s || { echo 'The container mount changed'; exit 1; }\n",
			dockerQuote(string(source)+" "+string(destination)))
	}
	return script.String()
}

func ctrBackupCleanup(id string, stop bool) string {
	var script strings.Builder
	script.WriteString("tmp= restart=0\ncleanup() {\n  result=$?\n  trap - EXIT HUP INT TERM\n  if [ -n \"$tmp\" ]; then rm -f -- \"$tmp\" || result=1; fi\n")
	fmt.Fprintf(&script, "  if [ \"$restart\" = 1 ]; then backup_engine 'start' '--' %s || result=1; fi\n  exit \"$result\"\n}\ntrap cleanup EXIT\ntrap 'exit 1' HUP INT TERM\n", dockerQuote(id))
	if stop {
		fmt.Fprintf(&script, `state=$(backup_engine 'inspect' '--format' '{{.State.Running}} {{.State.Paused}} {{.HostConfig.AutoRemove}}' '--' %s)
case "$state" in
  'true false false') backup_engine 'stop' '--' %s; restart=1 ;;
  'false false false') ;;
  *) echo 'Cannot stop a paused or auto-remove container'; exit 1 ;;
esac
`, dockerQuote(id), dockerQuote(id))
	}
	return script.String()
}

// CtrBackupRestore is disabled until the remote runner can verify provenance
// and safely publish staged files into a mount even when other writers exist.
func (DockerCmd) CtrBackupRestore(string, string, CtrBackup, Mount) (string, error) {
	return "", ErrCtrBackupRestoreDisabled
}

func CtrBackupDelete(dir, name string) (string, error) {
	if !CtrBackupDir(dir) || !ctrBackupName(name) {
		return "", CtrConfigError("path")
	}
	return scriptHead + fmt.Sprintf("[ -d %s ] && [ ! -L %s ] && rm -- %s\n", dockerQuote(dir), dockerQuote(dir), dockerQuote(path.Join(dir, name))), nil
}

// CtrBackupStage copies a root-owned archive for SFTP. The directory is
// root-owned and traversable only by users who know the temporary name.
func CtrBackupStage(dir, name, stage, user string) (string, error) {
	if !CtrBackupDir(dir) || !ctrBackupName(name) || !validCtrBackupStage(stage) || !ValidName(user) {
		return "", CtrConfigError("path")
	}
	return scriptHead + fmt.Sprintf(`set -eu
dir=%s archive=%s stage=%s user=%s
[ -d "$dir" ] && [ ! -L "$dir" ] && [ -f "$archive" ] && [ ! -L "$archive" ]
umask 077
mkdir -- "$stage"
trap 'rm -f -- "$stage/archive.tar.gz"; rmdir -- "$stage"' EXIT
trap 'exit 1' HUP INT TERM
install -m 600 -o "$user" -T -- "$archive" "$stage/archive.tar.gz"
chmod 711 -- "$stage"
trap - EXIT HUP INT TERM
`, dockerQuote(dir), dockerQuote(path.Join(dir, name)), dockerQuote(stage), dockerQuote(user)), nil
}

func validCtrBackupStage(stage string) bool {
	nonce, ok := strings.CutPrefix(stage, "/tmp/finallyshell-ctr-")
	return ok && len(nonce) == 32 && isCtrHex(nonce)
}

func CtrBackupUnstage(stage string) (string, error) {
	if !validCtrBackupStage(stage) {
		return "", CtrConfigError("path")
	}
	return scriptHead + fmt.Sprintf("rm -- %s && rmdir -- %s\n", dockerQuote(path.Join(stage, "archive.tar.gz")), dockerQuote(stage)), nil
}
