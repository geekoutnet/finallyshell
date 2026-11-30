package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func TestDockerOverviewLive(t *testing.T) {
	name := os.Getenv("TESTBOX_NAME")
	if !regexp.MustCompile(`^fs-testbox-[1-9][0-9]*$`).MatchString(name) || os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" {
		t.Skip("requires mutation opt-in and an explicit testbox clone")
	}
	spec := os.Getenv("FINALLYSHELL_TEST_SSH")
	user, addr, ok := strings.Cut(spec, "@")
	host, port, err := net.SplitHostPort(addr)
	n, portErr := strconv.Atoi(port)
	if !ok || !strings.HasPrefix(user, "root:") || err != nil || host != "127.0.0.1" || portErr != nil || n <= 2222 || n > 65535 {
		t.Skip("requires the clone's loopback SSH endpoint and root account")
	}
	a, p, s := connectTestServer(t)
	defer a.CloseAll()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	if got, _, err := monitor.RunScript(ctx, s.client, "hostname"); err != nil || strings.TrimSpace(got) != name {
		t.Fatal("SSH endpoint is not the requested testbox clone")
	}
	cmd := monitor.DockerCmd{Tool: "docker"}
	run := func(script string) string {
		t.Helper()
		out, err := monitor.RunDocker(ctx, s.client, script)
		if err != nil {
			t.Fatalf("%s: %v: %s", script, err, out)
		}
		return out
	}

	// Use a unique Compose label so the existing project discovery and the
	// new dashboard event and stats queries all have the same live fixture.
	fixture := fmt.Sprintf("fs-overview-%x", time.Now().UnixNano())
	if !monitor.ValidName(fixture) {
		t.Fatal("invalid fixture name")
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if out, err := monitor.RunDocker(cleanup, s.client, cmd.Line("rm", "-f", "--", fixture)); err != nil && !strings.Contains(out, "No such container") {
			t.Errorf("cleaning fixture: %v: %s", err, out)
		}
	}()
	run(cmd.Line("run", "-d", "--pull=never", "--name", fixture, "--label", "com.docker.compose.project="+fixture, "alpine:3.20", "sleep", "120"))

	d, err := monitor.ReadDocker(ctx, s.client)
	if err != nil || d.State != monitor.DockerOK || d.Running == 0 || len(d.Disk) == 0 {
		t.Fatalf("shared engine reads did not find the running fixture and disk usage: %v", err)
	}
	info, err := parseDockerOverviewInfo(run(dockerOverviewInfoScript(cmd)))
	if err != nil || info.Kernel == "" || info.Registries < 1 {
		t.Fatalf("overview engine info = %+v, %v", info, err)
	}
	stats, err := parseDockerOverviewStats(run(dockerOverviewStatsScript(cmd)))
	if err != nil || len(stats.rows) == 0 || stats.rows[0].name != fixture || stats.memory == 0 {
		t.Fatalf("overview stats = %+v, %v", stats, err)
	}
	events, err := parseDockerOverviewEvents(run(dockerOverviewEventsScript(cmd)))
	found := false
	for _, event := range events {
		found = found || event.Name == fixture && event.Action == "start"
	}
	if err != nil || !found {
		t.Fatalf("overview start event missing: %+v, %v", events, err)
	}
	cli, err := monitor.DetectCompose(ctx, cmd, func(ctx context.Context, script string) (string, error) {
		return monitor.RunDocker(ctx, s.client, script)
	})
	if err != nil || cli.Flavor != monitor.ComposeV2 {
		t.Fatalf("Compose discovery = %+v, %v", cli, err)
	}
	if _, err := monitor.ParseComposeProjects(run(cli.ListScript())); err != nil {
		t.Fatalf("Compose list: %v", err)
	}
	gpu, err := monitor.ParseGPU(run(cmd.GPUScript()))
	if err != nil || len(gpu.GPUs) != 0 || gpu.Toolkit {
		t.Fatalf("hardware-free testbox GPU state = %+v, %v", gpu, err)
	}
	for _, script := range []string{dockerGPUApt, dockerGPUDnf} {
		// Parse the guide's exact terminal input without installing anything.
		out, _, err := monitor.RunScript(ctx, s.client, "bash -n <<'GPU_TOOLKIT_SYNTAX'\n"+dockerGPUPaste(script)+"\nGPU_TOOLKIT_SYNTAX\n")
		if err != nil {
			t.Fatalf("Toolkit guide syntax: %v: %s", err, out)
		}
	}
	if _, _, err := monitor.RunScript(ctx, s.client, "command -v podman >/dev/null 2>&1"); err == nil {
		t.Run("podman", func(t *testing.T) {
			podman := monitor.DockerCmd{Tool: "podman"}
			if info, err := parseDockerOverviewInfo(run(dockerOverviewInfoScript(podman))); err != nil || info.Kernel == "" {
				t.Fatalf("Podman engine info = %+v, %v", info, err)
			}
			if _, err := parseDockerOverviewEvents(run(dockerOverviewEventsScript(podman))); err != nil {
				t.Fatal(err)
			}
			if _, err := parseDockerOverviewStats(run(dockerOverviewStatsScript(podman))); err != nil {
				t.Fatal(err)
			}
			if gpu, err := monitor.ParseGPU(run(podman.GPUScript())); err != nil || len(gpu.GPUs) != 0 {
				t.Fatalf("Podman GPU state = %+v, %v", gpu, err)
			}
		})
	}

	// Replace the displayed GPU reading with a fixture for the guide. Submit
	// a synthetic shell line to the live terminal only after verifying that
	// opening it left the command pending and the marker did not run.
	s.overview.docker.d, s.overview.docker.read = d, true
	s.overview.docker.client, s.overview.docker.dataClient, s.overview.docker.connection = s.client, s.client, s.ctx
	page := a.overviewDockerPage(s)
	page.gpu.load.rows.GPUs = []monitor.GPU{{Name: "fixture"}}
	page.gpu.load.read = true
	page.gpu.view = dockerGPUGuide
	a.openPanelTab(s, tabDocker)
	a.openDockerPage(s, dockerSecOverview)
	tt := ui.NewTester(a.View, 1280, 820)
	p.tt = tt
	tt.Frame()
	clickButton(t, tt, locales.DockerGpuTerminal())
	guideTab := a.current()
	if guideTab == s || guideTab.isPanelTab() || len(a.sessions) != 3 {
		t.Fatal("guide action did not create a new terminal tab")
	}
	p.until(t, "guide commands pasted into terminal", func() bool {
		return guideTab.term() != nil && strings.Contains(guideTab.term().Text(), "restart docker")
	})
	// Cancel the pending setup command in the terminal without submitting it.
	guideTab.term().Send([]byte{3})
	a.requestCloseSession(guideTab)
	tt.Frame()
	clickButton(t, tt, locales.CloseSessionConfirm())
	if len(a.sessions) != 2 {
		t.Fatal("could not close the guide terminal")
	}
	const paste = "printf 'GPU_%s\\n' PASTE_EXECUTED"
	a.openGPUToolkitTerminal(s, paste)
	tab := a.current()
	if tab == s || tab.isPanelTab() || len(a.sessions) != 3 {
		t.Fatal("guide did not create a new terminal tab")
	}
	p.until(t, "terminal with pending input", func() bool {
		return tab.term() != nil && strings.Contains(tab.term().Text(), "PASTE_EXECUTED")
	})
	if strings.Contains(tab.term().Text(), "GPU_PASTE_EXECUTED") {
		t.Fatal("terminal submitted its pasted command")
	}
	tab.term().Send([]byte("\r"))
	p.until(t, "terminal submission by user", func() bool { return strings.Contains(tab.term().Text(), "GPU_PASTE_EXECUTED") })
}
