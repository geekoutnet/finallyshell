package monitor

import (
	"context"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Exercise procfs through SSH as the unprivileged owner of two distinct masters.
// Neither fixture uses the system nginx configuration or owns a listening socket.
func TestSystemLiveNginxProcessScan(t *testing.T) {
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" {
		t.Skip("FINALLYSHELL_TEST_MUTATE not set")
	}
	_, endpoint, _ := strings.Cut(os.Getenv("FINALLYSHELL_TEST_SSH"), "@")
	if endpoint == "" {
		t.Skip("FINALLYSHELL_TEST_SSH not set")
	}
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil || host != "127.0.0.1" {
		t.Fatal("requires the loopback testbox SSH endpoint")
	}
	box := newLiveSystem(t)
	box.run(t, false, nil, `test -f /.dockerenv && test -x /usr/sbin/nginx && case "$(hostname)" in fs-testbox|fs-testbox-[0-9]*) :;; *) exit 1;; esac`, nil)
	dir := strings.TrimSpace(box.command(t, false, "mktemp", "-d", "/tmp/fs-nginx-scan.XXXXXXXX"))
	if !strings.HasPrefix(dir, "/tmp/fs-nginx-scan.") || !ValidNginxPath(dir) {
		t.Fatal("invalid fixture directory")
	}
	box.cleanup(t, false, SystemCommand("rm", "-rf", "--", dir))
	type fixture struct {
		pid int
		exe string
	}
	var masters []fixture
	for _, name := range []string{"first", "second"} {
		prefix := dir + "/" + name
		exe, conf, pidfile := prefix+"/nginx", prefix+"/nginx.conf", prefix+"/nginx.pid"
		box.command(t, false, "mkdir", "--", prefix)
		box.command(t, false, "cp", "--", "/usr/sbin/nginx", exe)
		text := "pid " + pidfile + ";\nerror_log " + prefix + "/error.log;\nevents {}\n"
		box.run(t, false, strings.NewReader(text), "cat >"+privilegeQuote(conf), nil)
		box.command(t, false, exe, "-p", prefix+"/", "-c", conf, "-t")
		// The private PID file and unique executable path restrict cleanup to this fixture.
		box.cleanup(t, false, `if [ -r `+privilegeQuote(pidfile)+` ]; then
    IFS= read -r pid <`+privilegeQuote(pidfile)+`
    case "$pid" in ''|*[!0-9]*|0) exit 1;; esac
    if [ "$(readlink "/proc/$pid/exe")" = `+privilegeQuote(exe)+` ]; then kill -QUIT "$pid"; fi
fi`)
		box.command(t, false, exe, "-p", prefix+"/", "-c", conf)
		pid, err := strconv.Atoi(strings.TrimSpace(box.command(t, false, "cat", pidfile)))
		if err != nil || pid < 2 {
			t.Fatal("nginx did not report its master PID")
		}
		masters = append(masters, fixture{pid, exe})
	}
	if masters[0].pid == masters[1].pid {
		t.Fatal("fixture reused the same PID")
	}
	mount := strings.TrimSpace(box.command(t, false, "readlink", "/proc/self/ns/mnt"))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, stderr, err := box.read(ctx, NginxProcessesCommand)
	if err != nil {
		t.Fatal("process evidence command failed:", err)
	}
	scan := ParseNginxProcessScan(out, stderr)
	for _, want := range masters {
		if !slices.ContainsFunc(scan.Processes, func(p NginxProcess) bool {
			return p.PID == want.pid && p.Executable == want.exe && p.StartTicks > 0 && p.MountNamespace == mount
		}) {
			t.Errorf("fixture PID %d missing from scan (incomplete=%v)", want.pid, scan.Incomplete)
		}
	}
}
