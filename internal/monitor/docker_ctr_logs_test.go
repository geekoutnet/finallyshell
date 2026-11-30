package monitor

import (
	_ "embed"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

func TestCtrLogsCommands(t *testing.T) {
	cmd := DockerCmd{Tool: "docker"}
	got, err := cmd.CtrLogsScript("my-ctr", 200, 100, 200)
	if err != nil || got != scriptHead+"exec docker 'logs' '--timestamps' '--tail' '200' '--since' '100' '--until' '200' '--' 'my-ctr'\n" {
		t.Fatalf("script = %q, %v", got, err)
	}
	for _, opts := range [][3]int64{{-1, 0, 0}, {10001, 0, 0}, {0, -1, 0}, {0, 200, 100}} {
		if _, err := cmd.CtrLogsScript("my-ctr", int(opts[0]), opts[1], opts[2]); err == nil {
			t.Errorf("accepted %v", opts)
		}
	}
	for _, build := range []func() (string, error){
		func() (string, error) { return cmd.CtrLogsScript("--bad", 0, 0, 0) },
		func() (string, error) { return cmd.CtrLogSizesScript("good", "bad;id") },
		func() (string, error) { return cmd.CtrClearLogScript("--bad") },
		func() (string, error) { return (DockerCmd{Tool: "podman"}).CtrClearLogScript("good") },
	} {
		if _, err := build(); err == nil {
			t.Error("unsafe or unsupported command accepted")
		}
	}
	script, err := cmd.CtrClearLogScript("my-ctr")
	if !errors.Is(err, ErrCtrLogClearDisabled) || script != "" {
		t.Fatalf("clear = %q, %v", script, err)
	}
	sizes, err := cmd.CtrLogSizesScript("my-ctr", "another")
	if err != nil || !strings.HasSuffix(sizes, " docker '--' 'my-ctr' 'another'\n") || !strings.Contains(sizes, "python3 -I") {
		t.Fatalf("sizes = %q, %v", sizes, err)
	}
	sizes, err = (DockerCmd{Tool: "docker", Sudo: true}).CtrLogSizesScript("my-ctr")
	if err != nil || !strings.HasSuffix(sizes, " sudo -n docker '--' 'my-ctr'\n") {
		t.Fatalf("size probe lost the Docker execution prefix: %v", err)
	}
}

//go:embed testdata/docker_ctr_log_sizes_fixture.py
var ctrLogSizeFixture string

func TestCtrLogSizesFailClosed(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil || strings.Contains(strings.ToLower(python), "microsoft\\windowsapps") {
		python, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("Python 3 is required for this fixture")
	}
	cmd := exec.CommandContext(t.Context(), python, "-I", "-c", ctrLogSizeFixture)
	cmd.Stdin = strings.NewReader(ctrLogSizeProgram)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("log size fixture: %v\n%s", err, output)
	}
}

func TestParseCtrLogSizes(t *testing.T) {
	sizes := ParseCtrLogSizes("a\tjson-file\t0\r\nb\tlocal\t42\nbad\nc\tjournald\t-\nd\tjson-file\t-1\n")
	if len(sizes) != 4 || !sizes["a"].Known || sizes["b"].Bytes != 42 || sizes["c"].Known || sizes["d"].Known {
		t.Fatalf("sizes = %#v", sizes)
	}
}

func TestCtrTopCommandAndParser(t *testing.T) {
	for _, tc := range []struct{ tool, suffix, output string }{
		{"docker", "'top' 'my-ctr' '-eo' 'pid,user,pcpu,pmem,etime,args'", "PID USER %CPU %MEM ELAPSED COMMAND\n42 root 0.5 1.0 10:01 sh  -c 'echo hi'"},
		{"podman", "'top' 'my-ctr' 'pid' 'user' 'pcpu' 'etime' 'args'", "PID USER %CPU ELAPSED COMMAND\n42 root 0.5 10:01 sh  -c 'echo hi'"},
	} {
		cmd := DockerCmd{Tool: tc.tool}
		script, err := cmd.CtrTopScript("my-ctr")
		if err != nil || !strings.Contains(script, tc.suffix) {
			t.Fatalf("%s: %q, %v", tc.tool, script, err)
		}
		if _, err := cmd.CtrTopScript("--bad"); err == nil {
			t.Fatal("accepted invalid id")
		}
		procs, err := ParseCtrTop(tc.output, tc.tool == "podman")
		if err != nil || len(procs) != 1 || procs[0].PID != "42" || procs[0].Elapsed != "10:01" || procs[0].Command != "sh  -c 'echo hi'" || (procs[0].Memory == "1.0") != (tc.tool == "docker") {
			t.Fatalf("%s: %#v, %v", tc.tool, procs, err)
		}
	}
	if _, err := ParseCtrTop("PID USER %CPU %MEM ELAPSED COMMAND\ntruncated", false); err == nil {
		t.Fatal("accepted truncated row")
	}
}

func TestCtrStatsWithCache(t *testing.T) {
	cmd := DockerCmd{Tool: "docker", Sudo: true}
	script, err := cmd.CtrStatsWithCacheScript("my-ctr")
	if err != nil || !strings.Contains(script, "sudo -n curl --silent") || !strings.Contains(script, "'http://localhost/containers/my-ctr/stats?stream=false&one-shot=true'") {
		t.Fatalf("script = %q, %v", script, err)
	}
	if _, err := cmd.CtrStatsWithCacheScript("../../x"); err == nil {
		t.Fatal("accepted invalid id")
	}
	for _, tc := range []struct {
		data string
		want uint64
		ok   bool
	}{
		{`{"memory_stats":{"stats":{"cache":55,"inactive_file":44}}}`, 55, true},
		{`{"memory_stats":{"stats":{"inactive_file":0}}}`, 0, true},
		{`{"memory_stats":{"stats":{"active_file":44}}}`, 0, false},
		{`bad`, 0, false},
	} {
		got, ok := ParseCtrMemoryCache(`{"Name":"my-ctr"}` + "\nFS_CTR_CACHE " + tc.data + "\n")
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: (%d, %v)", tc.data, got, ok)
		}
	}
}

func TestCtrStatsPodmanJSON(t *testing.T) {
	cmd := DockerCmd{Tool: "podman"}
	script, err := cmd.CtrStatsScript("abcd")
	if err != nil || !strings.Contains(script, "'--format' 'json'") {
		t.Fatalf("Podman script: %q, %v", script, err)
	}
	const output = `[
 {"id":"abcd","name":"demo","cpu_percent":"3.32%","mem_usage":"1MB / 2MB","mem_percent":"50.00%","net_io":"14B / 2kB","block_io":"30B / 1kB","pids":"1"}
]`
	sample, ok := ParseCtrStats([]Container{{ID: "abcdef", Name: "demo"}}, output)["abcdef"]
	if !ok || sample.CPU != 3.32 || sample.MemUsed != 1000000 || sample.MemPercent != 50 || sample.NetTx != 2000 || sample.BlockRead != 30 || sample.PIDs != 1 {
		t.Fatalf("Podman sample: %#v (%v)", sample, ok)
	}
}
