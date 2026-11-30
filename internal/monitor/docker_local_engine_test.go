package monitor

import (
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockerLocalEngine(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell")
	}
	// Only shell functions stand in for the CLIs and sudo. The Docker CLI
	// resolves the effective endpoint when context inspect omits the name.
	const fakes = `
docker() {
  [ "$#" = 4 ] && [ "$1 $2 $3 $4" = 'context inspect --format {{.Endpoints.docker.Host}}' ] || return 97
  case "$FIXTURE" in
    host) printf '%s\n' "$DOCKER_HOST" ;;
    context) [ "$DOCKER_CONTEXT" = 'office' ] || return 98; printf '%s\n' 'ssh://office' ;;
    remote) printf '%s\n' 'tcp://192.0.2.1:2376' ;;
    missing) printf '%s\n' 'unix:///no-fixture-socket' ;;
    invalid) printf '%s\n' '<no value>' ;;
    local) printf '%s\n' "$FIXTURE_ENDPOINT" ;;
    failed) return 1 ;;
  esac
}
podman() {
  [ "$#" = 3 ] && [ "$1 $2 $3" = 'info --format {{.Host.ServiceIsRemote}}' ] || return 97
  case "$FIXTURE" in
    local) printf '%s\n' 'false' ;;
    remote) printf '%s\n' 'true' ;;
    invalid) printf '%s\n' '<no value>' ;;
    failed) return 1 ;;
  esac
}
sudo() {
  [ "$1" = '-n' ] || return 97
  shift
  CONTAINER_HOST= CONTAINER_CONNECTION= DOCKER_HOST= DOCKER_CONTEXT= "$@"
}
`
	for _, test := range []struct {
		name, tool, fixture, want string
		sudo                      bool
		env                       string
	}{
		{"docker host overrides saved context", "docker", "host", "remote", false, "DOCKER_HOST=tcp://192.0.2.1:2376; export DOCKER_HOST"},
		{"docker context override", "docker", "context", "remote", false, "DOCKER_CONTEXT=office; export DOCKER_CONTEXT"},
		{"docker saved remote context", "docker", "remote", "remote", false, ""},
		{"docker unix endpoint", "docker", "local", "local", false, "FIXTURE_ENDPOINT=unix:///fixture/docker.sock\ntest() { [ \"$1\" = -S ] && [ \"$2\" = /fixture/docker.sock ]; }"},
		{"docker missing socket", "docker", "missing", "unknown", false, ""},
		{"docker invalid endpoint", "docker", "invalid", "unknown", false, ""},
		{"docker failed inspect", "docker", "failed", "", false, ""},
		{"podman mode from config", "podman", "remote", "remote", false, ""},
		{"podman remote connection override", "podman", "remote", "remote", false, "CONTAINER_CONNECTION=office; export CONTAINER_CONNECTION"},
		{"podman local", "podman", "local", "local", false, ""},
		{"podman sudo mode", "podman", "local", "local", true, "CONTAINER_HOST=ssh://office; export CONTAINER_HOST"},
		{"podman unknown mode", "podman", "invalid", "unknown", false, ""},
		{"podman failed info", "podman", "failed", "", false, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), sh, "-s")
			cmd.Stdin = strings.NewReader(fakes + "\nunset DOCKER_HOST DOCKER_CONTEXT CONTAINER_HOST CONTAINER_CONNECTION\n" +
				"FIXTURE=" + dockerQuote(test.fixture) + "\n" + test.env + "\n" + (DockerCmd{Tool: test.tool, Sudo: test.sudo}).LocalEngine())
			out, err := cmd.CombinedOutput()
			if (err != nil) != (test.want == "") || strings.TrimSpace(string(out)) != test.want {
				t.Fatalf("engine check = %q, %v; want %q", out, err, test.want)
			}
		})
	}
	t.Run("docker unix socket", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "docker.sock")
		if filepath.VolumeName(path) != "" {
			t.Skip("POSIX shell requires a Unix filesystem socket")
		}
		socket, err := net.Listen("unix", path)
		if err != nil {
			t.Skipf("Unix socket unavailable: %v", err)
		}
		defer socket.Close()
		cmd := exec.CommandContext(t.Context(), sh, "-s")
		cmd.Stdin = strings.NewReader(fakes + "\nFIXTURE=local\nFIXTURE_ENDPOINT=" + dockerQuote("unix://"+filepath.ToSlash(path)) + "\n" +
			(DockerCmd{Tool: "docker"}).LocalEngine())
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != "local" {
			t.Fatalf("engine check = %q, %v; want local", out, err)
		}
	})
}
