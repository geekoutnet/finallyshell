package monitor

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestNginxDockerInFlightDisconnectLive(t *testing.T) {
	if os.Getenv("FINALLYSHELL_TEST_NGINX_DOCKER_DISCONNECT") != "1" {
		t.Skip("requires an exclusive testbox with a running managed deployment and disconnect opt-in")
	}
	dial := nginxDockerLiveDial(t)
	writer, observer := dial(), dial()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	read := func(box liveSystem, stage string, args ...string) string {
		t.Helper()
		out, _, err := box.read(ctx, SystemCommand(args...))
		if err != nil {
			t.Fatalf("%s failed", stage)
		}
		return strings.TrimSpace(out)
	}
	dockerArgs := func(args []string) []string {
		return append([]string{"docker", "--config", "/dev/null", "--host", "unix:///var/run/docker.sock"}, args...)
	}
	docker := func(stage string, args ...string) string {
		t.Helper()
		return read(observer, stage, dockerArgs(args)...)
	}
	cleanupDocker := func(stage string, args ...string) string {
		t.Helper()
		return strings.TrimSpace(nginxFixtureCommand(t, observer, stage, dockerArgs(args)...))
	}
	inspect := func(box liveSystem) NginxDockerOverview {
		t.Helper()
		v, err := InspectNginxDocker(ctx, box.read)
		if err != nil {
			t.Fatal("could not inspect managed deployment through SSH")
		}
		return v
	}
	initial := inspect(observer)
	if initial.Code != "ok" || initial.Binding == nil || !initial.Binding.Running || initial.Pending != "" {
		t.Fatal("requires a running managed deployment left by the lifecycle test")
	}
	b := *initial.Binding
	state := func() string {
		return docker("inspect managed process", "container", "inspect", "--format", "{{.State.Pid}} {{.State.StartedAt}} {{.Config.StopSignal}} {{.State.Running}} {{.State.Paused}}", b.ContainerID)
	}
	before := strings.Fields(state())
	if len(before) != 5 || before[2] != "SIGQUIT" || before[3] != "true" || before[4] != "false" {
		t.Fatal("requires an unpaused managed nginx master with the official graceful stop signal")
	}
	if pid, err := strconv.Atoi(before[0]); err != nil || pid <= 1 {
		t.Fatal("managed nginx master has no valid process ID")
	}

	outside := docker("create unrelated nginx control", "container", "run", "--detach", "--pull=never", "--network", "none", b.ImageID)
	if !nginxDockerHex(outside, 64) || outside == b.ContainerID {
		t.Fatal("unexpected unrelated container identity")
	}
	t.Cleanup(func() {
		cleanupDocker("remove unrelated nginx control", "container", "rm", "-f", outside)
	})
	outsideSnapshot := func() [2]string {
		return [2]string{
			docker("inspect unrelated control", "container", "inspect", "--format", "{{.Id}} {{.Image}} {{json .State}} {{json .HostConfig}}", outside),
			docker("hash unrelated nginx config", "container", "exec", outside, "sha256sum", "/etc/nginx/nginx.conf", "/etc/nginx/conf.d/default.conf"),
		}
	}
	untouched := outsideSnapshot()
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		t.Fatal("could not create operation ID")
	}
	initial = inspect(observer)
	if initial.Binding == nil || *initial.Binding != b || initial.Pending != "" {
		t.Fatal("managed deployment changed during fixture setup")
	}
	req := NginxDockerRequest{ID: fmt.Sprintf("%x", id), Action: NginxDockerRestart, EngineID: b.EngineID,
		DeploymentID: b.DeploymentID, ContainerID: b.ContainerID, ImageID: b.ImageID, Revision: b.Revision,
		Running: b.Running, Generation: initial.Generation, NotAfter: initial.ServerTime + 60}
	digest, err := NginxDockerRequestDigest(req)
	if err != nil {
		t.Fatal("invalid test restart request")
	}
	receipt := func(box liveSystem) NginxDockerReceipt {
		t.Helper()
		r, err := ReadNginxDockerReceipt(ctx, box.read, req.EngineID, req.ID, fmt.Sprintf("%x", digest))
		if err != nil {
			t.Fatal("could not read the original operation receipt")
		}
		return r
	}
	waiting := func(r NginxDockerReceipt) bool {
		return r.State == "pending" && r.Code == "pending" && r.Phase == "restart"
	}
	// The exact managed master is the barrier. Once stopped, it cannot handle
	// Docker's real SIGQUIT until released. Check the pending kernel signal,
	// not a fixed delay or a dropped reply from an already-completed command.
	resumed := false
	t.Cleanup(func() {
		if !resumed && cleanupDocker("check managed master for cleanup", "container", "inspect", "--format", "{{.State.Pid}}", b.ContainerID) == before[0] {
			cleanupDocker("resume managed master for cleanup", "container", "kill", "--signal=CONT", b.ContainerID)
		}
	})
	docker("hold managed master", "container", "kill", "--signal=STOP", b.ContainerID)
	signalState := func() string {
		return read(observer, "observe managed master signal", "python3", "-I", "-c", `import signal, sys
try:
    with open('/proc/' + sys.argv[1] + '/status', encoding='ascii') as stream:
        fields = dict(line.split(':', 1) for line in stream)
except FileNotFoundError:
    print('gone')
else:
    pending = int(fields['SigPnd'], 16) | int(fields['ShdPnd'], 16)
    if fields['State'].split()[0] != 'T':
        print('not-stopped')
    else:
        print('quitting' if pending & (1 << (signal.SIGQUIT - 1)) else 'held')`, before[0])
	}
	wait := func(stage string, limit time.Duration, check func() bool) {
		t.Helper()
		timer, tick := time.NewTimer(limit), time.NewTicker(25*time.Millisecond)
		defer timer.Stop()
		defer tick.Stop()
		for !check() {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", stage)
			case <-timer.C:
				t.Fatalf("timed out waiting for %s", stage)
			case <-tick.C:
			}
		}
	}
	wait("the managed master to enter the barrier", 2*time.Second, func() bool { return signalState() == "held" })
	since := read(observer, "sample start of event window", "date", "+%s.%N")
	done := make(chan error, 1)
	go func() {
		_, err := ExecuteNginxDocker(ctx, func(ctx context.Context, script string) (string, string, error) {
			return RunScriptTracked(ctx, writer.client, script)
		}, req)
		done <- err
	}()
	wait("Docker's graceful stop signal at the barrier", 5*time.Second, func() bool { return signalState() == "quitting" })
	v := inspect(observer)
	if !waiting(receipt(observer)) || v.Code != "blocked" || v.Pending != req.ID || v.Generation != req.Generation+1 || signalState() != "quitting" {
		t.Fatal("the original restart was not durably admitted and still in flight")
	}
	select {
	case <-done:
		t.Fatal("the original client returned before disconnect")
	default:
	}
	if err := writer.client.Close(); err != nil {
		t.Fatal("could not close the original SSH transport")
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrNginxDockerReply) {
			t.Fatal("the dispatched call did not lose its reply with the SSH transport")
		}
	case <-ctx.Done():
		t.Fatal("the dispatched call did not return after transport close")
	}

	reconnected := dial()
	if !waiting(receipt(reconnected)) || signalState() != "quitting" {
		t.Fatal("reconnect did not read the admitted operation while still in flight")
	}
	docker("release managed master", "container", "kill", "--signal=CONT", b.ContainerID)
	resumed = true
	wait("the original restart to reach a terminal receipt", 15*time.Second, func() bool {
		r := receipt(reconnected)
		if waiting(r) {
			return false
		}
		if r.State != "succeeded" || r.Code != "ok" || r.Phase != "restart" {
			t.Fatalf("unexpected original receipt: %s/%s/%s", r.State, r.Code, r.Phase)
		}
		return true
	})
	after := inspect(reconnected)
	actual := strings.Fields(state())
	if after.Code != "ok" || after.Binding == nil || *after.Binding != b || after.Generation != req.Generation+1 ||
		after.Pending != "" || len(actual) != 5 || actual[1] == before[1] || actual[3] != "true" || actual[4] != "false" {
		t.Fatal("the terminal receipt did not match an actual restart of the same managed container")
	}
	_, _, health, err := RenderNginxDockerConfig(after.Sites)
	if err != nil || read(reconnected, "probe restarted nginx", "curl", "--fail", "--silent", "--max-time", "3",
		"--header", "Host: "+NginxDockerHealthHost, "http://"+b.Bind.String()+NginxDockerHealthPath) != health {
		t.Fatal("the original service did not return the expected health response")
	}
	until := read(observer, "sample end of event window", "date", "+%s.%N")
	events := func(id string, filters ...string) string {
		args := []string{"events", "--since", since, "--until", until, "--filter", "type=container", "--filter", "container=" + id, "--format", "{{.Action}}"}
		for _, filter := range filters {
			args = append(args, "--filter", "event="+filter)
		}
		return docker("verify container events", args...)
	}
	if got := strings.Fields(events(b.ContainerID, "stop", "start")); len(got) != 2 || got[0] != "stop" || got[1] != "start" {
		t.Fatal("the managed container did not have exactly one stop and one start")
	}
	if events(outside) != "" || outsideSnapshot() != untouched {
		t.Fatal("the operation affected the unrelated nginx control")
	}
}
