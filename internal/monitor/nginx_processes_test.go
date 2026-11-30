package monitor

import (
	"bytes"
	"fmt"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestParseNginxProcessesKeepsDistinctInstances(t *testing.T) {
	text := "nginx-master\t14\t24\t/www/server/nginx/sbin/nginx\tmnt:[1]\n" +
		"nginx-master\t12\t23\t/usr/sbin/nginx\tmnt:[1]\n" +
		"nginx-master\t13\t18446744073709551615\t/opt/nginx builds/edge\tmnt:[4294967295]"
	want := []NginxProcess{
		{PID: 12, StartTicks: 23, Executable: "/usr/sbin/nginx", MountNamespace: "mnt:[1]"},
		{PID: 13, StartTicks: 18446744073709551615, Executable: "/opt/nginx builds/edge", MountNamespace: "mnt:[4294967295]"},
		{PID: 14, StartTicks: 24, Executable: "/www/server/nginx/sbin/nginx", MountNamespace: "mnt:[1]"},
	}
	if got := ParseNginxProcesses(text); !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestParseNginxProcessesRejectsMalformedEvidence(t *testing.T) {
	row := func(pid, ticks, exe, ns string) string {
		return strings.Join([]string{"nginx-master", pid, ticks, exe, ns}, "\t")
	}
	for _, test := range []struct{ name, text string }{
		{"wrong tag", "nginx-worker\t12\t23\t/usr/sbin/nginx\tmnt:[1]"},
		{"missing field", "nginx-master\t12\t23\t/usr/sbin/nginx"},
		{"extra field", row("12", "23", "/usr/sbin/nginx", "mnt:[1]") + "\t"},
		{"zero PID", row("0", "23", "/usr/sbin/nginx", "mnt:[1]")},
		{"negative PID", row("-12", "23", "/usr/sbin/nginx", "mnt:[1]")},
		{"signed PID", row("+12", "23", "/usr/sbin/nginx", "mnt:[1]")},
		{"PID overflow", row("9223372036854775808", "23", "/usr/sbin/nginx", "mnt:[1]")},
		{"zero start", row("12", "0", "/usr/sbin/nginx", "mnt:[1]")},
		{"nondecimal start", row("12", "0x23", "/usr/sbin/nginx", "mnt:[1]")},
		{"start overflow", row("12", "18446744073709551616", "/usr/sbin/nginx", "mnt:[1]")},
		{"relative executable", row("12", "23", "usr/sbin/nginx", "mnt:[1]")},
		{"root executable", row("12", "23", "/", "mnt:[1]")},
		{"unclean executable", row("12", "23", "/usr/sbin/../nginx", "mnt:[1]")},
		{"repeated separator", row("12", "23", "/usr//sbin/nginx", "mnt:[1]")},
		{"deleted executable", row("12", "23", "/usr/sbin/nginx (deleted)", "mnt:[1]")},
		{"control character", row("12", "23", "/usr/sbin/nginx\x00", "mnt:[1]")},
		{"unicode control character", row("12", "23", "/usr/sbin/nginx\u0085", "mnt:[1]")},
		{"invalid UTF-8", row("12", "23", "/usr/sbin/nginx\xff", "mnt:[1]")},
		{"other namespace", row("12", "23", "/usr/sbin/nginx", "pid:[1]")},
		{"nonnumeric namespace", row("12", "23", "/usr/sbin/nginx", "mnt:[x]")},
		{"signed namespace", row("12", "23", "/usr/sbin/nginx", "mnt:[+1]")},
		{"namespace overflow", row("12", "23", "/usr/sbin/nginx", "mnt:[18446744073709551616]")},
		{"namespace trailing data", row("12", "23", "/usr/sbin/nginx", "mnt:[1] junk")},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := ParseNginxProcesses(test.text); len(got) != 0 {
				t.Fatalf("accepted %q: %+v", test.text, got)
			}
		})
	}
}

func TestParseNginxProcessesDropsRepeatedPIDs(t *testing.T) {
	const first = "nginx-master\t12\t23\t/usr/sbin/nginx\tmnt:[1]\n"
	const other = "nginx-master\t14\t25\t/www/server/nginx/sbin/nginx\tmnt:[1]\n"
	text := first + other + "nginx-master\t12\t24\t/usr/sbin/nginx\tmnt:[1]\n" + first +
		"nginx-master\t20\t25\t/usr/sbin/nginx\tmnt:[1]\n" +
		"nginx-master\t20\t25\t/usr/sbin/nginx\tmnt:[1]\n"
	if got := ParseNginxProcesses(text); len(got) != 1 || got[0].PID != 14 {
		t.Fatalf("repeated PID accepted or unrelated instance lost: %+v", got)
	}
}

func TestParseNginxProcessScanReportsObservedGaps(t *testing.T) {
	const valid = "nginx-master\t14\t24\t/www/server/nginx/sbin/nginx\tmnt:[1]\n"
	const other = "nginx-master\t12\t23\t/usr/sbin/nginx\tmnt:[1]\n"
	candidate := []NginxProcess{{PID: 14, StartTicks: 24, Executable: "/www/server/nginx/sbin/nginx", MountNamespace: "mnt:[1]"}}
	for _, test := range []struct {
		name, stdout, stderr string
		processes            []NginxProcess
		incomplete           bool
	}{
		{name: "empty output"},
		{name: "valid evidence", stdout: valid, processes: candidate},
		{name: "diagnostic only", stderr: "nginx process evidence incomplete\n", incomplete: true},
		{name: "diagnostic with evidence", stdout: valid, stderr: "nginx process evidence incomplete\n", processes: candidate, incomplete: true},
		{name: "non UTF-8 path", stdout: "nginx-master\t12\t23\t/usr/sbin/nginx\xff\tmnt:[1]\n" + valid, processes: candidate, incomplete: true},
		{name: "conflicting PID", stdout: other + valid + "nginx-master\t12\t24\t/usr/sbin/nginx\tmnt:[1]\n", processes: candidate, incomplete: true},
		{name: "malformed duplicate after valid", stdout: other + "nginx-master\t12\t23\t/usr/sbin/nginx\xff\tmnt:[1]\n" + valid, processes: candidate, incomplete: true},
		{name: "malformed duplicate before valid", stdout: "nginx-master\t12\n" + valid + other, processes: candidate, incomplete: true},
		{name: "other tag is not process evidence", stdout: valid + "notice\t14\t24\t/usr/sbin/nginx\tmnt:[1]\n", processes: candidate, incomplete: true},
		{name: "empty record", stdout: valid + "\n", processes: candidate, incomplete: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := ParseNginxProcessScan(test.stdout, test.stderr)
			if got.Incomplete != test.incomplete || !slices.Equal(got.Processes, test.processes) {
				t.Fatalf("got %+v, want processes %+v and incomplete=%v", got, test.processes, test.incomplete)
			}
		})
	}
}

func TestNginxProcessesCommandReadsSyntheticProc(t *testing.T) {
	shell, dir, root := caddyFixtureShell(t)
	write := func(name, value string) { caddyFixtureWrite(t, dir, name, value, 0600) }
	write("self/stat", "fixture sentinel")
	process := func(pid, ticks int, title, exe, ns string) {
		writeNginxProcessFixture(t, dir, pid, ticks, "S", title, exe, ns)
	}
	process(12, 23, "nginx: master process /not/the/exe --never-print-this", "/usr/sbin/nginx", "mnt:[1]")
	process(14, 24, "openresty: master process /bin/ignored", "/www/server/nginx/sbin/nginx", "mnt:[2]")
	process(16, 25, "Tengine: master process /bin/ignored", "/opt/tengine/nginx", "mnt:[3]")
	process(17, 26, "nginx:\x00master process /bin/not-the-title", "/usr/sbin/nginx", "mnt:[1]")
	process(28, 26, "nginx: worker process", "/usr/sbin/nginx", "mnt:[1]")
	process(29, 26, "launcher\x00nginx: master process /usr/sbin/nginx", "/usr/sbin/nginx", "mnt:[1]")
	process(30, 26, "nginx: master process /bin/ignored", "", "mnt:[1]")
	process(31, 26, "nginx: master process /bin/ignored", "/usr/sbin/nginx\n", "mnt:[1]")
	process(32, 26, "nginx: master process /bin/ignored", "/usr/sbin/nginx (deleted)", "mnt:[1]")

	stdout, stderr := runNginxProcessesFixture(t, shell, dir, root, nginxFixtureReadlink)
	const want = "nginx-master\t12\t23\t/usr/sbin/nginx\tmnt:[1]\n" +
		"nginx-master\t14\t24\t/www/server/nginx/sbin/nginx\tmnt:[2]\n" +
		"nginx-master\t16\t25\t/opt/tengine/nginx\tmnt:[3]\n"
	if stdout != want || !strings.Contains(stderr, "incomplete") {
		t.Fatalf("stdout %q, want %q; stderr %q", stdout, want, stderr)
	}
}

func TestNginxProcessesCommandDistinguishesEmptyTitleFromReadFailure(t *testing.T) {
	for _, test := range []struct {
		name, title, preamble, diagnostic string
	}{
		{name: "empty title"},
		{name: "worker title", title: "nginx: worker process\x00"},
		{name: "dd failure", preamble: "dd() { return 1; }\n", diagnostic: "nginx process evidence incomplete\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			shell, dir, root := caddyFixtureShell(t)
			caddyFixtureWrite(t, dir, "self/stat", "fixture sentinel", 0600)
			caddyFixtureWrite(t, dir, "12/cmdline", test.title, 0600)
			stdout, stderr := runNginxProcessesFixture(t, shell, dir, root, test.preamble)
			if stdout != "" || stderr != test.diagnostic {
				t.Fatalf("stdout %q, want empty; stderr %q, want %q", stdout, stderr, test.diagnostic)
			}
		})
	}
}

func TestNginxProcessesCommandDropsDeadMasters(t *testing.T) {
	shell, dir, root := caddyFixtureShell(t)
	caddyFixtureWrite(t, dir, "self/stat", "fixture sentinel", 0600)
	for i, state := range []string{"Z", "X", "x"} {
		writeNginxProcessFixture(t, dir, 12+i, 23, state, "nginx: master process nginx", "/usr/sbin/nginx", "mnt:[1]")
	}
	stdout, stderr := runNginxProcessesFixture(t, shell, dir, root, nginxFixtureReadlink)
	if stdout != "" || stderr != "nginx process evidence incomplete\n" {
		t.Fatalf("dead processes should be excluded with a diagnostic; stdout %q, stderr %q", stdout, stderr)
	}
}

// Fake readlink on Windows as well as Unix: the fixture stores link text in files.
const nginxFixtureReadlink = `readlink() { [ "$1" = '-n' ] && cat "$2"; }
`

func writeNginxProcessFixture(t *testing.T, dir string, pid, ticks int, state, title, exe, ns string) {
	t.Helper()
	prefix := fmt.Sprintf("%d/", pid)
	caddyFixtureWrite(t, dir, prefix+"cmdline", title+"\x00", 0600)
	if exe != "" {
		caddyFixtureWrite(t, dir, prefix+"exe", exe, 0600)
	}
	caddyFixtureWrite(t, dir, prefix+"ns/mnt", ns, 0600)
	stat := fmt.Sprintf("%d (name ) with spaces) %s%s %d 0 0\n", pid, state, strings.Repeat(" 0", 18), ticks)
	caddyFixtureWrite(t, dir, prefix+"stat", stat, 0600)
}

func runNginxProcessesFixture(t *testing.T, shell, dir, root, preamble string) (string, string) {
	t.Helper()
	const rootSetting = "proc_root=/proc\n"
	if !strings.Contains(NginxProcessesCommand, rootSetting) {
		t.Fatal("refusing to execute the command without replacing the proc root")
	}
	script := preamble + strings.Replace(NginxProcessesCommand, rootSetting, "proc_root=$1\n", 1)
	cmd := exec.CommandContext(t.Context(), shell, "-s", "--", root)
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("collector: %v, stderr %q", err, stderr.String())
	}
	return stdout.String(), stderr.String()
}
