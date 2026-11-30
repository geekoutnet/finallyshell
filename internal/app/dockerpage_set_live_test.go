package app

import (
	"context"
	"net"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/monitor"
)

func dockerSettingsLive(t *testing.T) func(string) (string, error) {
	t.Helper()
	spec := os.Getenv("FINALLYSHELL_TEST_SSH")
	_, address, _ := strings.Cut(spec, "@")
	host, _, err := net.SplitHostPort(address)
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" || !strings.HasPrefix(spec, "root:") || err != nil || host != "127.0.0.1" {
		t.Skip("requires mutation opt-in and a local root testbox clone")
	}
	a, _, s := connectTestServer(t)
	t.Cleanup(a.CloseAll)
	run := func(script string) (string, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Minute)
		defer cancel()
		return monitor.RunDocker(ctx, s.client, script)
	}
	name, err := run("hostname")
	if err != nil || !regexp.MustCompile(`^fs-testbox-[0-9]+$`).MatchString(strings.TrimSpace(name)) {
		t.Fatal("expected a dedicated testbox clone")
	}
	return run
}

func requireSettingsCommand(t *testing.T, run func(string) (string, error), script string) string {
	t.Helper()
	out, err := run(script)
	if err != nil {
		t.Fatalf("command failed: %v\n%s", err, composeTail(out))
	}
	return out
}

func TestDockerSettingsLiveService(t *testing.T) {
	cmd := monitor.DockerCmd{Tool: "docker"}
	run := dockerSettingsLive(t)
	status := func() monitor.DockerSettingsStatus {
		status, err := monitor.ParseDockerSettingsStatus(requireSettingsCommand(t, run, cmd.SettingsStatus()))
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	if previous := status(); previous.Active != "active" || previous.Compose == "" || previous.Manager != "systemd" {
		t.Fatalf("unexpected initial state: %+v", previous)
	}
	for _, action := range []string{"stop", "start", "restart", "disable", "enable"} {
		script, _ := cmd.ServiceScript(action)
		requireSettingsCommand(t, run, script)
		state := status()
		switch action {
		case "stop":
			if state.Active != "inactive" {
				t.Fatalf("state after stop: %+v", state)
			}
			if got := strings.TrimSpace(requireSettingsCommand(t, run, "systemctl show --value -p ActiveState docker.socket")); got != "inactive" {
				t.Fatalf("socket after stop: %q", got)
			}
		case "start", "restart":
			if state.Active != "active" {
				t.Fatalf("state after %s: %+v", action, state)
			}
		case "enable":
			if state.Boot != "enabled" || state.SocketBoot != "enabled" {
				t.Fatalf("boot state after enable: %+v", state)
			}
		case "disable":
			if state.Boot != "disabled" || state.SocketBoot != "disabled" {
				t.Fatalf("boot state after disable: %+v", state)
			}
		}
	}
	before := requireSettingsCommand(t, run, cmd.DaemonRead())
	form, err := monitor.ParseDaemonSettings(before)
	if err != nil {
		t.Fatal(err)
	}
	form.LogDriver = "local"
	form.MaxSize, form.MaxFile = "12m", "3"
	updated, err := monitor.WithDaemonSettings(before, form)
	if err != nil {
		t.Fatal(err)
	}
	input, err := cmd.DaemonSave(before, updated, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// Send the data on stdin, as the editor does.
	if out := requireSettingsCommand(t, run, "printf %s "+composeShellArg(updated)+" | sh -c "+composeShellArg(input.Script())); !strings.Contains(out, "daemon.json.bak-") {
		t.Fatalf("backup missing: %q", out)
	}
	script, _ := cmd.DaemonRestart(updated)
	requireSettingsCommand(t, run, script)
	if driver := strings.TrimSpace(requireSettingsCommand(t, run, "docker info --format '{{.LoggingDriver}}'")); driver != "local" {
		t.Fatalf("driver: %q", driver)
	}
	baseline, _ := cmd.BaselineScript()
	if _, err := monitor.ParseDockerBaseline(requireSettingsCommand(t, run, baseline)); err != nil {
		t.Fatal(err)
	}
	probe, _ := monitor.MirrorCheckScript([]string{"https://registry-1.docker.io"})
	if rows, err := monitor.ParseMirrorProbes(requireSettingsCommand(t, run, probe)); err != nil || len(rows) != 1 {
		t.Fatalf("probe: %+v %v", rows, err)
	} else {
		t.Logf("mirror: %s (%d ms)", rows[0].Status, rows[0].Millis)
	}
}

func TestDockerSettingsLiveInstall(t *testing.T) {
	if os.Getenv("FINALLYSHELL_TEST_DOCKER_INSTALL") != "1" {
		t.Skip("requires a clean clone")
	}
	run := dockerSettingsLive(t)
	if _, err := run("command -v docker"); err == nil {
		t.Fatal("expected no Docker on this clone")
	}
	method := os.Getenv("FINALLYSHELL_TEST_DOCKER_INSTALL_METHOD")
	if method == "" {
		method = "distribution"
	}
	script, err := monitor.DockerInstallScript(method, os.Getenv("FINALLYSHELL_TEST_DOCKER_INSTALL_MIRROR"))
	if err != nil {
		t.Fatal(err)
	}
	requireSettingsCommand(t, run, script)
	cmd := monitor.DockerCmd{Tool: "docker"}
	status, err := monitor.ParseDockerSettingsStatus(requireSettingsCommand(t, run, cmd.SettingsStatus()))
	if err != nil || status.Active != "active" || status.Compose == "" {
		t.Fatalf("installed status: %+v %v", status, err)
	}
	script, _ = cmd.ComposeUpgradeScript("distribution")
	requireSettingsCommand(t, run, script)
	if os.Getenv("FINALLYSHELL_TEST_DOCKER_GITHUB") == "1" {
		script, _ = cmd.ComposeUpgradeScript("official")
		requireSettingsCommand(t, run, script)
	}
	requireSettingsCommand(t, run, "mkdir -p /var/lib/docker; touch /var/lib/docker/fs-test-preserve")
	removeData := os.Getenv("FINALLYSHELL_TEST_DOCKER_DELETE_DATA") == "1"
	script, _ = cmd.UninstallScript(status.Host, removeData)
	requireSettingsCommand(t, run, script)
	if removeData {
		requireSettingsCommand(t, run, "test ! -e /var/lib/docker")
	} else {
		requireSettingsCommand(t, run, "test -f /var/lib/docker/fs-test-preserve")
	}
	if _, err := run("command -v docker"); err == nil {
		t.Fatal("Docker remains after uninstall")
	}
}

func TestDockerSettingsLiveUninstall(t *testing.T) {
	host := os.Getenv("FINALLYSHELL_TEST_DOCKER_UNINSTALL_HOST")
	if host == "" {
		t.Skip("requires the named Debian clone with Docker and its runtimes installed")
	}
	run := dockerSettingsLive(t)
	if got := strings.TrimSpace(requireSettingsCommand(t, run, "hostname")); got != host {
		t.Fatalf("expected the named testbox %q, got %q", host, got)
	}
	requireSettingsCommand(t, run, `set -eu
systemctl is-active docker.service containerd.service
apt-mark showauto | grep -Fx containerd
apt-mark showauto | grep -Fx runc
t=$(mktemp -d)
trap 'rm -rf -- "$t"' EXIT
mkdir -p "$t/pkg/DEBIAN"
printf '%s\n' 'Package: fs-docker-uninstall-fixture' 'Version: 1' 'Architecture: all' \
  'Maintainer: Test Fixture <test@example.invalid>' 'Depends: docker.io' \
  'Description: Test Docker uninstall reverse-dependency protection' > "$t/pkg/DEBIAN/control"
dpkg-deb --build "$t/pkg" "$t/fixture.deb"
dpkg --install "$t/fixture.deb"
touch /var/lib/docker/fs-test-preserve
`)
	script, err := (monitor.DockerCmd{Tool: "docker"}).UninstallScript(host, false)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := run(script); err == nil || !strings.Contains(out, "fs-docker-uninstall-fixture depends on docker.io") {
		t.Fatalf("expected reverse-dependency refusal: %v\n%s", err, out)
	}
	requireSettingsCommand(t, run, "set -e\nsystemctl is-active --quiet docker.service\ndpkg --remove fs-docker-uninstall-fixture")
	requireSettingsCommand(t, run, script)
	requireSettingsCommand(t, run, `set -eu
test -z "$(command -v docker)"
test -z "$(command -v docker-compose)"
test -f /var/lib/docker/fs-test-preserve
test "$(dpkg-query -W -f='${db:Status-Status}' containerd)" = installed
test "$(dpkg-query -W -f='${db:Status-Status}' runc)" = installed
systemctl is-active --quiet containerd.service
`)
}

func TestDockerSettingsLivePodman(t *testing.T) {
	if os.Getenv("FINALLYSHELL_TEST_DOCKER_PODMAN") != "1" {
		t.Skip("requires the isolated Podman fixture")
	}
	run := dockerSettingsLive(t)
	cmd := monitor.DockerCmd{Tool: "podman"}
	for _, action := range []string{"start", "restart", "enable", "disable", "stop"} {
		script, err := cmd.ServiceScript(action)
		if err != nil {
			t.Fatal(err)
		}
		requireSettingsCommand(t, run, script)
		status, err := monitor.ParseDockerSettingsStatus(requireSettingsCommand(t, run, cmd.SettingsStatus()))
		if err != nil || status.DowntimeUnit != "podman.socket" || status.Manager != "systemd" {
			t.Fatalf("Podman status: %+v %v", status, err)
		}
		if (action == "stop") != (status.Active == "inactive") || action == "enable" && status.Boot != "enabled" || action == "disable" && status.Boot != "disabled" {
			t.Fatalf("Podman state after %s: %+v", action, status)
		}
	}
}

func TestDockerSettingsLiveTrivy(t *testing.T) {
	run := dockerSettingsLive(t)
	requireSettingsCommand(t, run, "docker pull alpine:3.22")
	script, err := (monitor.DockerCmd{Tool: "docker"}).TrivyScanScript("alpine:3.22")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := monitor.ParseTrivyScan(requireSettingsCommand(t, run, script))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("scanned alpine:3.22, %d vulnerabilities", len(rows))
	requireSettingsCommand(t, run, "docker volume inspect finallyshell-trivy-cache")
}
