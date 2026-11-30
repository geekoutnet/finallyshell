package monitor

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// RunCtrLogStreamRoot relays the full output while retaining a bounded
// diagnostic prefix for errors, as with the unprivileged streaming runner.
func RunCtrLogStreamRoot(ctx context.Context, run DockerRootRunner, script string, report func(string)) (string, error) {
	return runDockerRoot(ctx, run, script, PrivilegeOptions{Progress: report, ScriptStdin: true, Interrupt: true, StreamOnly: true})
}

// CtrLogsScript reads timestamped stdout and stderr. A zero tail requests
// the whole selected range, for streaming downloads.
func (cmd DockerCmd) CtrLogsScript(id string, tail int, since, until int64) (string, error) {
	if err := checkRefs([]string{id}); err != nil {
		return "", err
	}
	if tail < 0 || tail > 10000 || since < 0 || until < 0 || until != 0 && since > until {
		return "", errors.New("invalid container log range")
	}
	args := []string{"logs", "--timestamps"}
	if tail > 0 {
		args = append(args, "--tail", strconv.Itoa(tail))
	}
	if since > 0 {
		args = append(args, "--since", strconv.FormatInt(since, 10))
	}
	if until > 0 {
		args = append(args, "--until", strconv.FormatInt(until, 10))
	}
	return scriptHead + "exec " + cmd.Line(append(args, "--", id)...) + "\n", nil
}

type CtrLogSize struct {
	Driver string
	Bytes  uint64
	Known  bool
}

const ctrLogInspect = `{{.Id}}{{printf "\t"}}{{.HostConfig.LogConfig.Type}}{{printf "\t"}}{{.LogPath}}`

var errCtrLogFilesDockerOnly = errors.New("container log files require Docker")

func (cmd DockerCmd) CtrLogSizesScript(ids ...string) (string, error) {
	if err := checkRefs(ids); err != nil {
		return "", err
	}
	if cmd.Tool == "podman" {
		return "", errCtrLogFilesDockerOnly
	}
	inspect := cmd.Line(append([]string{"container", "inspect", "--format", ctrLogInspect, "--"}, ids...)...)
	return scriptHead + "rows=$(" + inspect + `) || { printf '%s\n' "$rows"; exit 1; }
while IFS="$(printf '\t')" read -r id driver log; do
  [ -n "$id" ] || continue
  size=-
  case "$log" in
    /*) if [ -f "$log" ] && [ ! -L "$log" ]; then size=$(stat -c %s -- "$log" 2>/dev/null) || size=-; fi ;;
  esac
  printf '%s\t%s\t%s\n' "$id" "$driver" "$size"
done <<FS_DOCKER_LOGS
$rows
FS_DOCKER_LOGS
`, nil
}

func ParseCtrLogSizes(output string) map[string]CtrLogSize {
	sizes := map[string]CtrLogSize{}
	for line := range strings.SplitSeq(output, "\n") {
		parts := strings.Split(strings.TrimSuffix(line, "\r"), "\t")
		if len(parts) != 3 || !ValidName(parts[0]) {
			continue
		}
		size, err := strconv.ParseUint(parts[2], 10, 64)
		sizes[parts[0]] = CtrLogSize{Driver: parts[1], Bytes: size, Known: err == nil}
	}
	return sizes
}

// CtrClearLogScript rechecks the current driver and path on the server.
// Only the active json-file log is truncated, even if Docker rotates it.
func (cmd DockerCmd) CtrClearLogScript(id string) (string, error) {
	if err := checkRefs([]string{id}); err != nil {
		return "", err
	}
	if cmd.Tool == "podman" {
		return "", errCtrLogFilesDockerOnly
	}
	return scriptHead + "row=$(" + cmd.Line("container", "inspect", "--format", ctrLogInspect, "--", id) + `) || { printf '%s\n' "$row"; exit 1; }
IFS="$(printf '\t')" read -r id driver log <<FS_DOCKER_LOG
$row
FS_DOCKER_LOG
[ "$driver" = json-file ] || exit 65
case "$id" in ''|*[!0-9a-f]*) exit 66 ;; esac
[ "${#id}" -eq 64 ] || exit 66
case "$log" in /*/"$id"/"$id"-json.log) ;; *) exit 66 ;; esac
[ -f "$log" ] && [ ! -L "$log" ] || exit 66
exec truncate -s 0 -- "$log"
`, nil
}
