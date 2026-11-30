package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

func TestDockerOverviewReadData(t *testing.T) {
	cmd := monitor.DockerCmd{Tool: "docker", Sudo: true}
	if got := dockerOverviewInfoScript(cmd); !strings.Contains(got, "sudo -n docker 'info' '--format'") || !strings.Contains(got, ".RegistryConfig.IndexConfigs") {
		t.Fatalf("engine script = %q", got)
	}
	if got := dockerOverviewInfoScript(monitor.DockerCmd{Tool: "podman"}); !strings.Contains(got, ".Host.Kernel") {
		t.Fatalf("Podman engine script = %q", got)
	}
	if got := dockerOverviewEventsScript(cmd); !strings.Contains(got, "'events' '--since' '30m' '--until' '0s'") {
		t.Fatalf("events script = %q", got)
	}
	if got := dockerOverviewEventsScript(monitor.DockerCmd{Tool: "podman"}); !strings.Contains(got, "'--stream=false'") {
		t.Fatalf("Podman events script = %q", got)
	}
	if got := dockerOverviewStatsScript(cmd); !strings.Contains(got, "'stats' '--no-stream' '--no-trunc' '--format' '{{json .}}'") {
		t.Fatalf("stats script = %q", got)
	}
	info, err := parseDockerOverviewInfo(`{"kernel":"6.8","registries":3}`)
	if err != nil || info.Kernel != "6.8" || info.Registries != 3 {
		t.Fatalf("engine info = %+v, %v", info, err)
	}
	stats, err := parseDockerOverviewStats(`{"ID":"dcba","Name":"app","CPUPerc":"25.2%","MemUsage":"5MiB / 1GiB"}
{"Container":"abcd","Name":"db","CPU":"1.5%","MemUsage":"1GiB / 2GiB"}
{"ID":"dcba","Name":"app","CPUPerc":"25.2%","MemUsage":"5MiB / 1GiB"}`)
	if err != nil || len(stats.rows) != 2 || stats.cpu != 26.7 || stats.memory != 1029<<20 {
		t.Fatalf("runtime usage = %+v, %v", stats, err)
	}
	if cpu, mem := stats.top(false), stats.top(true); cpu[0].name != "app" || mem[0].name != "db" {
		t.Fatalf("CPU = %+v, memory = %+v", cpu, mem)
	}
	if _, err := parseDockerOverviewStats(`{"ID":`); err == nil {
		t.Fatal("accepted broken stats output")
	}
	podman, err := parseDockerOverviewStats(`[
{"id":"abcd","name":"db","cpu_percent":"1.5%","mem_usage":"1GiB / 2GiB"}
]`)
	if err != nil || podman.cpu != 1.5 || podman.memory != 1<<30 || len(podman.rows) != 1 {
		t.Fatalf("Podman stats = %+v, %v", podman, err)
	}
	if empty, err := parseDockerOverviewStats("[]"); err != nil || len(empty.rows) != 0 {
		t.Fatalf("empty Podman stats = %+v, %v", empty, err)
	}
	events, err := parseDockerOverviewEvents(`{"Type":"image","Action":"pull","time":200,"Actor":{"ID":"demo:latest"}}
{"Type":"container","Action":"start","time":100,"Actor":{"ID":"abcd","Attributes":{"name":"db"}}}`)
	if err != nil || len(events) != 2 || events[0].ID != "demo:latest" || events[1].Name != "db" {
		t.Fatalf("events = %+v, %v", events, err)
	}
}

func TestDockerOverviewNavigation(t *testing.T) {
	a, _, tt, _ := dockerPageApp(t, demoDocker())
	s := a.sessions[0]
	a.openPanelTab(s, tabDocker)
	a.openDockerPage(s, dockerSecOverview)
	tt.SetSize(1280, 820)
	tt.Frame()
	tt.Frame()
	wantTexts(t, tt, "dashboard", locales.DockerOvEngine(), locales.DockerOvUsage(), "overlay2", "3.214GB")
	clickDockerOverviewTile(t, tt, locales.DockerImages())
	if s.docker.section != dockerSecImages {
		t.Fatalf("section = %d, want Images", s.docker.section)
	}
	a.openDockerPage(s, dockerSecOverview)
	tt.Frame()
	b, ok := tt.AccessByRole(ui.RoleButton, locales.DockerVolumes())
	if !ok {
		t.Fatal("no volumes tile")
	}
	tt.RightClickAt(b.Bounds.X+b.Bounds.W/2, b.Bounds.Y+b.Bounds.H/2)
	if err := tt.ChooseMenuItem(locales.DockerVolumes()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if s.docker.section != dockerSecVolumes {
		t.Fatal("volume menu did not open the corresponding section")
	}
	a.openBottomTab(tabOverview)
	tt.Frame()
	tt.Scroll(600, 450, 0, 650)
	tt.Frame()
	clickDockerOverviewTile(t, tt, locales.DockerNetworks())
	if s.docker.section != dockerSecNetworks || *a.shownBottomTab() != tabDocker {
		t.Fatal("server Overview tile did not open Docker networks")
	}
}

func clickDockerOverviewTile(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	b, ok := tt.AccessByRole(ui.RoleButton, name)
	if !ok {
		t.Fatalf("no resource tile %q", name)
	}
	tt.ClickAt(b.Bounds.X+b.Bounds.W/2, b.Bounds.Y+b.Bounds.H/2)
	tt.Frame()
}

const overviewGPUFixture = `---finally-gpu:devices---
0, NVIDIA RTX 4090, 550.54.14, 24564, 8192, 16372, 63, 24, 56, 35, 142.80, 450.00, 2520, 10501
1, NVIDIA A16, 550.54.14, 16384, 0, 16384, 1, 0, 27, [N/A], 18, 62.5, 210, 405
---finally-gpu:processes---
4170, /usr/bin/python, 8192
---finally-gpu:header---
| NVIDIA-SMI 550.54.14 Driver Version: 550.54.14 CUDA Version: 12.4 |
---finally-gpu:end---
`

func dockerOverviewFake(s *Session, calls chan<- string, gpu string) dockerRunner {
	var stats strings.Builder
	for _, ct := range s.overview.docker.d.Containers {
		if ct.Stats == nil || ct.Paused {
			continue
		}
		fmt.Fprintf(&stats, `{"ID":%q,"Name":%q,"CPUPerc":"%.1f%%","MemUsage":"%dMiB / 8GiB"}`+"\n",
			ct.ID, ct.Name, ct.Stats.CPU, ct.Stats.MemUsed>>20)
	}
	output := stats.String()
	return func(_ context.Context, _ *ssh.Client, script string, _ func(string)) (string, error) {
		if calls != nil {
			calls <- script
		}
		switch {
		case strings.Contains(script, "'stats' '--no-stream'"):
			return output, nil
		case strings.Contains(script, "'events' '--since'"):
			return `{"Type":"container","Action":"start","time":1795933310,"Actor":{"ID":"abcd","Attributes":{"name":"shop-web-1"}}}
{"Type":"image","Action":"pull","time":1795933260,"Actor":{"ID":"nginx:1.27-alpine"}}`, nil
		case strings.Contains(script, "command -v nvidia-smi"):
			return gpu, nil
		case strings.Contains(script, ".KernelVersion"), strings.Contains(script, ".Host.Kernel"):
			return `{"kernel":"6.8.0-57-generic","registries":2}`, nil
		case strings.Contains(script, "'compose' 'version'"):
			return "Docker Compose version v5.8.1", nil
		case strings.Contains(script, "'compose' 'ls'"):
			return `[{"Name":"shop","Status":"running(3)","ConfigFiles":"/srv/shop/compose.yaml"},{"Name":"backup","Status":"exited(1)"}]`, nil
		default:
			return "", fmt.Errorf("unexpected command: %s", script)
		}
	}
}

func mountDockerOverview(t *testing.T, d monitor.Docker, lang string, width, height int) (*App, *fakePlatform, *ui.Tester, *Session) {
	t.Helper()
	a, p, tt, _ := dockerPageApp(t, d)
	p.SetLocale(lang)
	tt.SetLocale(lang)
	tt.SetSize(width, height)
	s := a.sessions[0]
	a.openPanelTab(s, tabDocker)
	a.openDockerPage(s, dockerSecOverview)
	t.Cleanup(func() {
		for poll := range a.polls {
			a.stopPoll(poll)
		}
	})
	return a, p, tt, s
}

func TestDockerOverviewReadsAndStops(t *testing.T) {
	a, p, tt, s := mountDockerOverview(t, demoDocker(), "en", 1280, 820)
	calls := make(chan string, 24)
	s.overview.docker.run = dockerOverviewFake(s, calls, "---finally-gpu:end---\n")
	page := &s.docker.overview
	if a.dockerGPU(s) != nil || a.dockerGPU(s) != nil {
		t.Fatal("GPU data appeared before the asynchronous read")
	}
	tt.Frame()
	p.until(t, "overview data", func() bool {
		return page.info.read && page.used && page.saw && page.gpu.load.read && s.docker.compose.read
	})
	data := a.dockerGPU(s)
	if data == nil || len(data.GPUs) != 0 {
		t.Fatalf("GPU empty state = %+v", data)
	}
	if count := dockerOverviewProjectCount(s, page); count != 2 {
		t.Fatalf("expected Compose discovery to augment labels, got %d", count)
	}
	wantTexts(t, tt, "data", "6.8.0-57-generic", "14.3%", locales.DockerOvTopMemory(), locales.DockerGpuEmpty())
	var scripts []string
	for len(calls) != 0 {
		scripts = append(scripts, <-calls)
	}
	for _, expected := range []string{dockerOverviewInfoScript(page.cmd), dockerOverviewStatsScript(page.cmd), dockerOverviewEventsScript(page.cmd), page.cmd.GPUScript()} {
		count := 0
		for _, script := range scripts {
			if script == expected {
				count++
			}
		}
		if count != 1 {
			t.Errorf("ran %d copies of %q, want one", count, expected)
		}
	}
	if page.stats.run == nil || page.events.run == nil {
		t.Fatal("dashboard did not start polling")
	}
	a.openDockerPage(s, dockerSecImages)
	tt.Frame()
	if page.stats.run != nil || page.events.run != nil {
		t.Fatal("dashboard kept polling after it was hidden")
	}
	s.ctx = context.WithValue(context.Background(), struct{}{}, "reconnect")
	s.overview.docker.connection = s.ctx
	if a.dockerGPU(s) != nil {
		t.Fatal("GPU reading survived a connection change")
	}
}

func TestDockerOverviewErrorsAndPodman(t *testing.T) {
	d := demoDocker()
	d.Tool = "podman"
	a, p, tt, s := mountDockerOverview(t, d, "en", 900, 600)
	read := dockerOverviewFake(s, nil, overviewGPUFixture)
	s.overview.docker.run = func(ctx context.Context, client *ssh.Client, script string, report func(string)) (string, error) {
		if script == dockerOverviewStatsScript(monitor.CmdOf(&d)) {
			return "sample failure", fmt.Errorf("exit status 1")
		}
		return read(ctx, client, script, report)
	}
	tt.Frame()
	p.until(t, "error and GPU", func() bool { return s.docker.overview.statErr != nil && s.docker.overview.gpu.load.read })
	wantTexts(t, tt, "Podman", dockerOverviewError(s.docker.overview.statErr), locales.DockerOvRegistryDockerOnly())
	if b, ok := tt.AccessByRole(ui.RoleButton, locales.DockerPageRegistry()); !ok || !b.Disabled {
		t.Fatal("Podman registry tile lacked the disabled state")
	} else {
		tt.RightClickAt(b.Bounds.X+b.Bounds.W/2, b.Bounds.Y+b.Bounds.H/2)
		if err := tt.ChooseMenuItem(locales.DockerPageRegistry()); err == nil || !strings.Contains(err.Error(), "disabled") {
			t.Fatalf("disabled Podman registry menu: %v", err)
		}
		tt.CloseMenu()
	}
	clickDockerOverviewTile(t, tt, locales.DockerPageRegistry())
	if s.docker.section != dockerSecOverview {
		t.Fatal("Podman registry tile was enabled")
	}
	if reason := gpuGuideReason(a.overviewDockerPage(s)); reason != locales.DockerGpuGuideDockerOnly() {
		t.Fatalf("Podman GPU guide reason = %q", reason)
	}
}

func TestDockerOverviewScreenshots(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		for _, size := range []struct{ w, h int }{{1280, 820}, {900, 600}} {
			name := fmt.Sprintf("%s-%dx%d", lang, size.w, size.h)
			t.Run(name, func(t *testing.T) {
				_, p, tt, s := mountDockerOverview(t, demoDocker(), lang, size.w, size.h)
				s.overview.docker.run = dockerOverviewFake(s, nil, overviewGPUFixture)
				tt.Frame()
				page := &s.docker.overview
				p.until(t, "screenshot data", func() bool {
					return page.used && page.saw && page.gpu.load.read && page.info.read && s.docker.compose.read
				})
				for _, appearance := range []string{"light", "dark"} {
					tt.SetDark(appearance == "dark")
					for _, scene := range []struct {
						name string
						view int
					}{{"overview", dockerGPUOverview}, {"gpu", dockerGPUDetails}, {"toolkit", dockerGPUGuide}} {
						page.gpu.view = scene.view
						tt.Frame()
						tt.Frame()
						saveShot(t, tt, "docker-"+scene.name+"-"+name+"-"+appearance+".png")
						if scene.view == dockerGPUDetails {
							page.gpu.tab = 1
							tt.Frame()
							saveShot(t, tt, "docker-gpu-processes-"+name+"-"+appearance+".png")
							page.gpu.tab = 0
						}
					}
				}
			})
		}
	}
}

func TestDockerGPUDetailsAndGuide(t *testing.T) {
	a, p, tt, s := mountDockerOverview(t, demoDocker(), "en", 1280, 820)
	s.overview.docker.run = dockerOverviewFake(s, nil, overviewGPUFixture)
	tt.Frame()
	page := &s.docker.overview
	p.until(t, "NVIDIA devices", func() bool { return page.gpu.load.read && page.used && page.saw })
	tt.Scroll(640, 410, 0, 800)
	tt.Frame()
	clickButton(t, tt, locales.DockerGpuDetails())
	tt.Frame()
	wantTexts(t, tt, "GPU details", "#0  NVIDIA RTX 4090", "12.4", "8192 MiB", "—", locales.DockerGpuUnknown())
	if page.gpu.poll.run == nil || page.stats.run != nil {
		t.Fatal("GPU details must poll independently of dashboard")
	}
	clickNamed(t, tt, locales.DockerGpuProcesses())
	wantTexts(t, tt, "compute processes", "/usr/bin/python", "4170", "8192 MiB")
	clickNamed(t, tt, locales.DockerGpuDevices())
	clickButton(t, tt, locales.DockerGpuGuide())
	tt.Frame()
	wantTexts(t, tt, "guide", locales.DockerGpuGuideNotice())
	if page.gpu.poll.run != nil {
		t.Fatal("GPU read continued while showing the guide")
	}
	clickButton(t, tt, locales.DockerGpuCopy())
	if got := tt.Clipboard(); got != dockerGPUPaste(dockerGPUApt) {
		t.Fatalf("copied APT commands = %q", got)
	}
	clickNamed(t, tt, locales.DockerGpuDnf())
	clickButton(t, tt, locales.DockerGpuCopy())
	if got := tt.Clipboard(); got != dockerGPUPaste(dockerGPUDnf) {
		t.Fatalf("copied DNF commands = %q", got)
	}
	if len(a.sessions) != 2 {
		t.Fatal("viewing or copying the guide unexpectedly opened a tab")
	}
}

func TestDockerOverviewEventLimit(t *testing.T) {
	var out strings.Builder
	for i := range 12 {
		fmt.Fprintf(&out, `{"Type":"image","Action":"pull","time":%d}`+"\n", i+1)
	}
	events, err := parseDockerOverviewEvents(out.String())
	if err != nil || len(events) != 6 || !events[0].Time.Equal(time.Unix(12, 0)) {
		t.Fatalf("events = %+v (%v)", events, err)
	}
	if _, err := parseDockerOverviewEvents("junk"); err == nil {
		t.Fatal("accepted invalid event output")
	}
	if _, err := parseDockerOverviewInfo("junk"); err == nil || !strings.Contains(err.Error(), "invalid") {
		t.Fatal("accepted invalid engine output")
	}
}
