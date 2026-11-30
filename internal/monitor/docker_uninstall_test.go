package monitor

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockerUninstallPackageSafety(t *testing.T) {
	for _, manager := range []struct {
		detect, query, remove, preview, engine string
	}{
		{"apt-get", "dpkg-query", "dpkg", "--no-act", "docker.io"},
		{"dnf", "rpm", "rpm", "--test", "moby-engine"},
		{"yum", "rpm", "rpm", "--test", "docker"},
	} {
		for _, scenario := range []struct {
			name, host, endpoint, checkExit string
			wantPreview, wantRemove         bool
		}{
			{"docker only", "testbox", "unix:///run/docker.sock", "0", true, true},
			{"external reverse dependency", "testbox", "unix:///run/docker.sock", "1", true, false},
			{"preview unavailable", "testbox", "unix:///run/docker.sock", "2", true, false},
			{"wrong host", "other", "unix:///run/docker.sock", "0", false, false},
			{"remote engine", "testbox", "tcp://remote:2375", "0", false, false},
		} {
			t.Run(manager.detect+"/"+scenario.name, func(t *testing.T) {
				shell, dir, root := caddyFixtureShell(t)
				if err := os.Mkdir(filepath.Join(dir, "systemd"), 0700); err != nil {
					t.Fatal(err)
				}
				script, err := (DockerCmd{Tool: "docker"}).UninstallScript("testbox", false)
				if err != nil {
					t.Fatal(err)
				}
				// Only fixture functions can run, including on a Linux host that has Docker.
				setup := "export PATH=" + dockerQuote(root+"/tools") + `
unset DOCKER_CONTEXT
export DOCKER_HOST=` + dockerQuote(scenario.endpoint) + `
uname() { echo Linux; }
id() { echo 0; }
hostname() { echo ` + dockerQuote(scenario.host) + `; }
systemctl() {
  case "$1" in
    show) echo loaded ;;
    *) printf 'systemctl %s\n' "$*" >> calls ;;
  esac
}
`
				caddyFixtureWrite(t, dir, "tools/"+manager.detect, `#!/bin/sh
printf 'unexpected resolver call: %s\n' "$*" >> calls
`, 0700)
				packageFixture := `#!/bin/sh
installed() {
  case "$1" in ` + manager.engine + `|docker-compose-plugin|containerd|containerd.io|runc) return 0 ;; *) return 1 ;; esac
}
erase() {
  printf '%s %s\n' ` + manager.remove + ` "$*" >> calls
  if [ "$1" = ` + manager.preview + ` ]; then return ` + scenario.checkExit + `; fi
}
`
				var arguments string
				if manager.query == "dpkg-query" {
					caddyFixtureWrite(t, dir, "tools/dpkg-query", packageFixture+`if installed "$3"; then echo installed; else exit 1; fi`+"\n", 0700)
					caddyFixtureWrite(t, dir, "tools/dpkg", packageFixture+"erase \"$@\"\n", 0700)
					arguments = "--no-force-all --remove "
				} else {
					caddyFixtureWrite(t, dir, "tools/rpm", packageFixture+`if [ "$1" = '-q' ]; then installed "$2"; else erase "$@"; fi`+"\n", 0700)
					arguments = "--erase "
				}
				arguments += "docker-compose-plugin " + manager.engine
				command := exec.CommandContext(t.Context(), shell, "-s")
				command.Dir = dir
				command.Stdin = strings.NewReader(setup + strings.ReplaceAll(script, "/run/systemd/system", "./systemd"))
				out, err := command.CombinedOutput()
				calls, readErr := os.ReadFile(filepath.Join(dir, "calls"))
				if readErr != nil && !os.IsNotExist(readErr) {
					t.Fatal(readErr)
				}
				var want string
				if scenario.wantPreview {
					want = manager.remove + " " + manager.preview + " " + arguments + "\n"
				}
				if scenario.wantRemove {
					want += "systemctl stop docker.socket docker.service\n" + manager.remove + " " + arguments + "\n"
				}
				if got := strings.ReplaceAll(string(calls), "\r\n", "\n"); got != want || (err == nil) != scenario.wantRemove {
					t.Fatalf("calls = %q, want %q\nexit: %v\n%s", got, want, err, out)
				}
				if scenario.wantPreview && !scenario.wantRemove && !strings.Contains(string(out), "Could not verify Docker package removal") {
					t.Fatalf("missing removal refusal: %s", out)
				}
			})
		}
	}
}
