package monitor

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

var nginxSystemdHintProcess = NginxProcess{PID: 501, StartTicks: 123, Executable: "/opt/nginx/sbin/nginx", MountNamespace: "mnt:[42]"}

const nginxSystemdHintTestPath = "/opt/nginx/conf/site's nginx.conf"

func TestReadNginxSystemdConfigHintResponse(t *testing.T) {
	secret := errors.New("private transport details")
	for _, tc := range []struct {
		name, stdout, stderr string
		err                  error
		want                 string
	}{
		{name: "explicit path", stdout: nginxSystemdHintTestPath + "\n", want: nginxSystemdHintTestPath},
		{name: "partial on error", stdout: nginxSystemdHintTestPath + "\n", err: secret},
		{name: "partial with diagnostic", stdout: nginxSystemdHintTestPath + "\n", stderr: "private diagnostics"},
		{name: "empty"},
		{name: "relative", stdout: "nginx.conf\n"},
		{name: "multiple lines", stdout: "/opt/nginx.conf\n/private\n"},
		{name: "unclean", stdout: "/opt/../nginx.conf\n"},
		{name: "invalid UTF-8", stdout: "/opt/\xff\n"},
		{name: "too long", stdout: "/" + strings.Repeat("a", 4095) + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadNginxSystemdConfigHint(t.Context(), func(_ context.Context, script string) (string, string, error) {
				if !strings.Contains(script, "'/usr/bin/env' '-i' 'LC_ALL=C' '/usr/bin/python3' '-I' '-S' '-c'") ||
					!strings.Contains(script, "'501' '123' '/opt/nginx/sbin/nginx' 'mnt:[42]'") {
					t.Fatal("probe does not isolate its environment or pass the selected identity")
				}
				return tc.stdout, tc.stderr, tc.err
			}, nginxSystemdHintProcess)
			checkNginxSystemdHintResult(t, got, err, tc.want)
		})
	}
}

func TestReadNginxSystemdConfigHintRequiresIdentity(t *testing.T) {
	for _, p := range []NginxProcess{
		{},
		{PID: 501, Executable: nginxSystemdHintProcess.Executable, MountNamespace: "mnt:[42]"},
		{PID: 501, StartTicks: 123, Executable: nginxSystemdHintProcess.Executable},
		{PID: 501, StartTicks: 123, Executable: "./nginx", MountNamespace: "mnt:[42]"},
	} {
		path, err := ReadNginxSystemdConfigHint(t.Context(), func(context.Context, string) (string, string, error) {
			t.Fatal("incomplete process identity must not run a remote command")
			return "", "", nil
		}, p)
		checkNginxSystemdHintResult(t, path, err, "")
	}
}

func TestReadNginxSystemdConfigHintOffline(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("requires Linux procfs and subprocess semantics")
	}
	if _, err := os.Stat("/usr/bin/python3"); err != nil {
		t.Skip("requires /usr/bin/python3")
	}
	fixture, err := filepath.Abs("testdata/nginx_systemd_hint_bus.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		want string
	}{
		{name: "explicit", want: nginxSystemdHintTestPath},
		{name: "wrongUnitType"},
		{name: "wrongPID"},
		{name: "pidChanged"},
		{name: "exited"},
		{name: "differentExe"},
		{name: "differentMount"},
		{name: "differentPIDNamespace"},
		{name: "differentRoot"},
		{name: "wrongBusView"},
		{name: "wrongBusOwner"},
		{name: "changedUnit"},
		{name: "changedExecStart"},
		{name: "wrapper"},
		{name: "argv0Override"},
		{name: "relative"},
		{name: "unclean"},
		{name: "variable"},
		{name: "specifier"},
		{name: "prefix"},
		{name: "global"},
		{name: "attached"},
		{name: "duplicate"},
		{name: "noConfig"},
		{name: "multipleCommands"},
		{name: "ignoreFailure"},
		{name: "oldBusctl"},
		{name: "denied"},
		{name: "partialError"},
		{name: "diagnostic"},
		{name: "incompatible"},
		{name: "tooLarge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proc := t.TempDir()
			writeNginxSystemdHintProc(t, proc, tc.name)
			busSocket := filepath.Join(proc, "b")
			listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: busSocket, Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { listener.Close() })
			peer := filepath.Join(proc, strconv.Itoa(os.Getpid()), "ns")
			if err := os.MkdirAll(peer, 0700); err != nil {
				t.Fatal(err)
			}
			if os.Getpid() == 1 || os.Getpid() == nginxSystemdHintProcess.PID {
				t.Skip("listener PID overlaps with synthetic process fixture")
			}
			ns := "pid:[10]"
			if tc.name == "wrongBusView" {
				ns = "pid:[42]"
			}
			if err := os.Symlink(ns, filepath.Join(peer, "pid")); err != nil {
				t.Fatal(err)
			}
			out, err := ReadNginxSystemdConfigHint(t.Context(), func(ctx context.Context, script string) (string, string, error) {
				const procRoot = `PROC = "/proc"`
				const bus = `BUS = ["/usr/bin/busctl"]`
				const socket = `BUS_SOCKET = "/run/dbus/system_bus_socket"`
				if !strings.Contains(script, procRoot) || !strings.Contains(script, bus) || !strings.Contains(script, socket) {
					t.Fatal("probe injection points not found; refusing to use the real procfs or bus")
				}
				procLiteral, fixtureLiteral, socketLiteral := nginxSystemdHintQuote(proc), nginxSystemdHintQuote(fixture), nginxSystemdHintQuote(busSocket)
				script = strings.Replace(script, procRoot, `PROC = `+procLiteral, 1)
				script = strings.Replace(script, socket, `BUS_SOCKET = `+socketLiteral, 1)
				script = strings.Replace(script, bus, `BUS = ["/usr/bin/python3", "-I", "-S", `+fixtureLiteral+`, `+strconv.Quote(tc.name)+`, PROC]`, 1)
				cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
				cmd.Env = append(os.Environ(), "DBUS_SYSTEM_BUS_ADDRESS=must-not-be-used")
				var stderr strings.Builder
				cmd.Stderr = &stderr
				stdout, err := cmd.Output()
				if stderr.Len() != 0 || (tc.want == "" && len(stdout) != 0) {
					t.Fatal("probe exposed a diagnostic or unverified output")
				}
				return string(stdout), stderr.String(), err
			}, nginxSystemdHintProcess)
			checkNginxSystemdHintResult(t, out, err, tc.want)
		})
	}
}

func nginxSystemdHintQuote(s string) string {
	quoted := privilegeQuote(strconv.Quote(s))
	return quoted[1 : len(quoted)-1]
}

func writeNginxSystemdHintProc(t *testing.T, proc, mode string) {
	t.Helper()
	for _, dir := range []string{"1/ns", "self/ns", "501/ns", "session-root", "other-root"} {
		if err := os.MkdirAll(filepath.Join(proc, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	exe := nginxSystemdHintProcess.Executable
	mnt, pid, root := "mnt:[42]", "pid:[10]", "session-root"
	switch mode {
	case "differentExe":
		exe = "/opt/other/nginx"
	case "differentMount":
		mnt = "mnt:[43]"
	case "differentPIDNamespace":
		pid = "pid:[11]"
	case "differentRoot":
		root = "other-root"
	}
	for name, target := range map[string]string{
		"1/ns/pid": "pid:[10]", "self/ns/pid": "pid:[10]", "501/ns/pid": pid,
		"self/ns/mnt": mnt, "501/ns/mnt": mnt, "501/exe": exe,
		"self/root": "../session-root", "501/root": "../" + root,
	} {
		if err := os.Symlink(target, filepath.Join(proc, name)); err != nil {
			t.Fatal(err)
		}
	}
	for name, text := range map[string]string{
		"501/stat":    "501 (name ) with spaces) S" + strings.Repeat(" 0", 18) + " 123 0\n",
		"501/cmdline": "nginx: master process a flattened title that must not be interpreted\x00",
	} {
		if err := os.WriteFile(filepath.Join(proc, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func checkNginxSystemdHintResult(t *testing.T, got string, err error, want string) {
	t.Helper()
	if want != "" {
		if got != want || err != nil {
			t.Fatalf("hint = %q, %v; want %q, nil", got, err, want)
		}
	} else if got != "" || err != ErrNginxSystemdConfigHintUnavailable {
		t.Fatalf("unavailable hint = %q, %v; want empty and fixed reason", got, err)
	}
}
