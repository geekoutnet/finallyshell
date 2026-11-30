package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/monitor"
)

func TestDockerCtrListLive(t *testing.T) {
	name := os.Getenv("TESTBOX_NAME")
	if !regexp.MustCompile(`^fs-testbox-[1-9][0-9]*$`).MatchString(name) || os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" {
		t.Skip("requires an explicitly selected, disposable testbox clone and mutation opt-in")
	}
	spec := os.Getenv("FINALLYSHELL_TEST_SSH")
	_, address, ok := strings.Cut(spec, "@")
	host, port, err := net.SplitHostPort(address)
	if !ok || err != nil || host != "127.0.0.1" || port == "2222" || !strings.HasPrefix(spec, "root:") {
		t.Fatal("expected the loopback testbox clone root account")
	}
	a, _, s := connectTestServer(t)
	defer a.CloseAll()
	if remote, _, err := monitor.RunScript(t.Context(), s.client, "hostname"); err != nil || strings.TrimSpace(remote) != name {
		t.Fatal("SSH host did not identify as the selected testbox clone")
	}
	cmd := monitor.DockerCmd{Tool: "docker"}
	container := fmt.Sprintf("fsctralive-%d", time.Now().UnixNano())
	runWith := func(t *testing.T) func(string, error) string {
		return func(script string, err error) string {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			output, err := monitor.RunDocker(ctx, s.client, script)
			if err != nil {
				t.Fatalf("command failed: %v: %s", err, output)
			}
			return output
		}
	}
	run := runWith(t)
	cleanup := func(name string) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		script, _ := cmd.RemoveScript(true, true, name)
		_, _ = monitor.RunDocker(ctx, s.client, script)
	}
	defer cleanup(container)
	defer cleanup(container + "-local")
	id := strings.TrimSpace(run(cmd.CtrRunScript(monitor.CtrConfig{
		Name: container, Image: "alpine:3.20", LogDriver: "json-file",
		Command: []string{"sh", "-c", `echo ctr-log-out; echo ctr-log-err >&2; exec sleep 120`},
	})))
	other := strings.TrimSpace(run(cmd.CtrRunScript(monitor.CtrConfig{
		Name: container + "-local", Image: "alpine:3.20", LogDriver: "local",
		Command: []string{"sh", "-c", `echo ctr-local; exec sleep 120`},
	})))
	if !monitor.ValidName(id) || !monitor.ValidName(other) {
		t.Fatalf("unexpected IDs: %q, %q", id, other)
	}
	from, until := time.Now().Add(-time.Hour).Unix(), time.Now().Add(time.Hour).Unix()
	out := run(cmd.CtrLogsScript(id, 24, from, until))
	if !strings.Contains(out, "ctr-log-out") || !strings.Contains(out, "ctr-log-err") {
		t.Fatalf("missing timestamped logs: %q", out)
	}
	sizes := monitor.ParseCtrLogSizes(run(cmd.CtrLogSizesScript(id, other)))
	if !sizes[id].Known || sizes[id].Bytes == 0 || sizes[other].Driver != "local" {
		t.Fatalf("inventory: %#v", sizes)
	}
	top := run(cmd.CtrTopScript(id))
	processes, topErr := monitor.ParseCtrTop(top, false)
	if topErr != nil || len(processes) == 0 || !strings.Contains(processes[0].Command, "sleep") {
		t.Fatalf("top: %#v, %v, output %q", processes, topErr, top)
	}
	stats := run(cmd.CtrStatsScript(id, other))
	if samples := monitor.ParseCtrStats([]monitor.Container{{ID: id}, {ID: other}}, stats); len(samples) != 2 || samples[id].MemLimit == 0 {
		t.Fatalf("stats: %#v", samples)
	}
	cache := run(cmd.CtrStatsWithCacheScript(id))
	if _, ok := monitor.ParseCtrMemoryCache(cache); !ok {
		t.Fatalf("cache sample missing from %q", cache)
	}
	script, _ := cmd.CtrLogsScript(id, 0, from, until)
	path := filepath.Join(t.TempDir(), "container.log")
	for _, privileged := range []bool{false, true} {
		if err := saveCtrLogStream(t.Context(), path, func(report func(string)) (string, error) {
			if !privileged {
				return monitor.RunComposeStream(t.Context(), s.client, script, report)
			}
			root := a.sessionPrivilege(s).runner
			return monitor.RunCtrLogStreamRoot(t.Context(), root.Run, script, report)
		}); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(path); err != nil || !strings.Contains(string(data), "ctr-log-err") || !strings.Contains(string(data), "ctr-log-out") {
			t.Fatalf("download: %q, %v", data, err)
		}
	}
	blocked, _ := cmd.CtrClearLogScript(other)
	_, err = monitor.RunDocker(t.Context(), s.client, blocked)
	var exit *monitor.DockerExit
	if !errors.As(err, &exit) || exit.Status != 65 {
		t.Fatalf("clearing local log returned %v", err)
	}
	clearScript, err := cmd.CtrClearLogScript(id)
	if err != nil {
		t.Fatal(err)
	}
	if out, err = monitor.RunDockerRoot(t.Context(), a.sessionPrivilege(s).runner.Run, clearScript, nil); err != nil {
		t.Fatalf("clear: %v: %s", err, out)
	}
	size := monitor.ParseCtrLogSizes(run(cmd.CtrLogSizesScript(id)))[id]
	if !size.Known || size.Bytes != 0 {
		t.Fatalf("active log after clear: %s", strconv.FormatUint(size.Bytes, 10))
	}
	if os.Getenv("FINALLYSHELL_TEST_CTR_PODMAN") == "1" {
		t.Run("Podman", func(t *testing.T) {
			run := runWith(t)
			podman := monitor.DockerCmd{Tool: "podman"}
			pod := container + "-podman"
			defer func() {
				script, _ := podman.RemoveScript(true, true, pod)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_, _ = monitor.RunDocker(ctx, s.client, script)
			}()
			id := strings.TrimSpace(run(podman.CtrRunScript(monitor.CtrConfig{
				Name: pod, Image: "alpine:3.20", Network: "none",
				Command: []string{"sh", "-c", `echo ctr-podman-log; exec sleep 120`},
			})))
			if !monitor.ValidName(id) {
				t.Fatalf("unexpected Podman ID: %q", id)
			}
			logs := run(podman.CtrLogsScript(id, 24, from, until))
			if !strings.Contains(logs, "ctr-podman-log") {
				t.Fatalf("Podman logs: %q", logs)
			}
			top := run(podman.CtrTopScript(id))
			rows, err := monitor.ParseCtrTop(top, true)
			if err != nil || len(rows) == 0 || !strings.Contains(rows[0].Command, "sleep") {
				t.Fatalf("Podman top: %#v, %v, output %q", rows, err, top)
			}
			samples := monitor.ParseCtrStats([]monitor.Container{{ID: id, Name: pod}}, run(podman.CtrStatsScript(id)))
			if len(samples) != 1 || samples[id].MemLimit == 0 || samples[id].PIDs != 1 {
				t.Fatalf("Podman stats: %#v", samples)
			}
		})
	}
}
