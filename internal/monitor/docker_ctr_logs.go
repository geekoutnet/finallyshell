package monitor

import (
	"context"
	_ "embed"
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

//go:embed docker_ctr_log_sizes.py
var ctrLogSizeProgram string

var (
	errCtrLogFilesDockerOnly = errors.New("container log files require Docker")

	// ErrCtrLogClearDisabled means Docker has no safe operation for clearing its active log.
	ErrCtrLogClearDisabled = errors.New("clearing is disabled because the active Docker log cannot be safely truncated during rotation")
)

// Exit statuses from the log size script, including the embedded helper.
const (
	CtrLogEngineUnverified = 67
	CtrLogHelperMissing    = 68
	CtrLogDataUnverified   = 69
)

func (cmd DockerCmd) CtrLogSizesScript(ids ...string) (string, error) {
	if err := checkRefs(ids); err != nil {
		return "", err
	}
	if cmd.Tool == "podman" {
		return "", errCtrLogFilesDockerOnly
	}
	return scriptHead + "command -v python3 >/dev/null 2>&1 || exit " + strconv.Itoa(CtrLogHelperMissing) + "\n" +
		"exec python3 -I -c " + dockerQuote(ctrLogSizeProgram) + " " + cmd.Line(append([]string{"--"}, ids...)...) + "\n", nil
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

// CtrClearLogScript refuses to modify files owned and rotated by Docker.
func (cmd DockerCmd) CtrClearLogScript(id string) (string, error) {
	if err := checkRefs([]string{id}); err != nil {
		return "", err
	}
	if cmd.Tool == "podman" {
		return "", errCtrLogFilesDockerOnly
	}
	return "", ErrCtrLogClearDisabled
}
