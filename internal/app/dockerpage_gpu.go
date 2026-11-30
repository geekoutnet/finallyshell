package app

import (
	"fmt"
	"strconv"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

const (
	dockerGPUOverview = iota
	dockerGPUDetails
	dockerGPUGuide
)

type dockerGPUPage struct {
	load dockerResourceLoad[monitor.GPUState]
	poll sessionPoll
	err  error
	view int
	tab  int
	pkg  int
}

// dockerGPU returns the last reading for this connection and starts the
// initial read if needed. A successful reading can have no devices.
func (a *App) dockerGPU(s *Session) *monitor.GPUState {
	page := a.overviewDockerPage(s)
	a.loadDockerGPU(s, page, false)
	if !page.gpu.load.read {
		return nil
	}
	return &page.gpu.load.rows
}

func (a *App) loadDockerGPU(s *Session, page *dockerOverviewPage, force bool) {
	readDockerResource(a, s, &page.gpu.load, force, resourceOnce(page.cmd.GPUScript(), monitor.ParseGPU))
}

func (a *App) dockerGPUCard(c *ui.Context, page *dockerOverviewPage) {
	gpu := &page.gpu
	data := &gpu.load.rows
	open := func() { gpu.view = dockerGPUDetails }
	overviewCard(c, "cpu", locales.DockerGpuTitle(), func() {
		if ui.Button(c, locales.DockerGpuDetails()).Clicked() {
			open()
		}
	}, func() {
		switch {
		case !gpu.load.read:
			if gpu.load.err == nil {
				widgets.Muted(c, locales.DockerReading()).FontSize(12)
			}
		case len(data.GPUs) == 0:
			widgets.Muted(c, locales.DockerGpuEmpty()).FontSize(12)
		default:
			first := data.GPUs[0]
			row := ui.Row(c).Gap(8).FillWidth().AlignItems(ui.Center).MinWidth(0)
			row.ContextMenu(func(m *ui.Menu) {
				if m.Item(locales.DockerGpuDetails()).Chosen() {
					open()
				}
				if resourceMenuItem(m, locales.DockerGpuGuide(), gpuGuideReason(page), false) {
					gpu.view = dockerGPUGuide
				}
			})
			row.Children(func() {
				ui.Text(c, locales.DockerGpuCount(len(data.GPUs))).Bold().Shrink(0)
				widgets.Muted(c, first.Name).FontSize(12).SingleLine().Grow(1).MinWidth(0).Tooltip(first.Name)
			})
			a.dockerGPUToolkitStatus(c, page)
		}
		if gpu.load.err != nil {
			dockerProblem(c, dockerOverviewError(gpu.load.err), "")
		}
	})
}

func gpuGuideReason(page *dockerOverviewPage) string {
	switch {
	case page.cmd.Tool == "podman":
		return locales.DockerGpuGuideDockerOnly()
	case !page.gpu.load.read || len(page.gpu.load.rows.GPUs) == 0:
		return locales.DockerGpuEmpty()
	case page.gpu.load.rows.Toolkit:
		return locales.DockerGpuToolkitReady()
	default:
		return ""
	}
}

func (a *App) dockerGPUToolkitStatus(c *ui.Context, page *dockerOverviewPage) {
	if page.cmd.Tool == "podman" {
		widgets.Muted(c, locales.DockerGpuGuideDockerOnly()).FontSize(12)
		return
	}
	if page.gpu.load.rows.Toolkit {
		widgets.Muted(c, locales.DockerGpuToolkitReady()).FontSize(12)
		return
	}
	ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		widgets.Muted(c, locales.DockerGpuToolkitMissing()).FontSize(12)
		if ui.Button(c, locales.DockerGpuGuide()).Clicked() {
			page.gpu.view = dockerGPUGuide
		}
	})
}

func (a *App) dockerGPUView(c *ui.Context, s *Session, page *dockerOverviewPage) {
	gpu := &page.gpu
	if gpu.view == dockerGPUGuide {
		a.dockerGPUGuide(c, s, page)
		return
	}
	if !gpu.load.loading {
		overviewPoll(a, s, &gpu.poll, 2*time.Second, false, page.cmd.GPUScript(), monitor.ParseGPU, func(data monitor.GPUState, err error) {
			gpu.err = err
			if err == nil {
				gpu.load.rows, gpu.load.read, gpu.load.err = data, true, nil
			}
		})
	}
	dockerGPUHeader(c, locales.DockerGpuDetails(), func() { gpu.view = dockerGPUOverview })
	ui.Row(c).FillWidth().Padding(4, 12).Children(func() {
		ui.Segmented(c, &gpu.tab, locales.DockerGpuDevices(), locales.DockerGpuProcesses()).Label(locales.DockerGpuDetails())
	})
	width, _ := c.Size()
	scroll := ui.Scroll(c.Key(gpu.tab)).Grow(1).MinHeight(0).FillWidth()
	if measured := scroll.LayoutBounds().W; measured > 0 {
		width = measured
	}
	scroll.Children(func() {
		ui.Column(c).FillWidth().Padding(10, 12).Gap(8).Children(func() {
			err := gpu.err
			if err == nil {
				err = gpu.load.err
			}
			if err != nil {
				dockerProblem(c, dockerOverviewError(err), "")
			}
			switch {
			case !gpu.load.read:
				if err == nil {
					widgets.Muted(c, locales.DockerReading())
				}
			case len(gpu.load.rows.GPUs) == 0:
				widgets.Muted(c, locales.DockerGpuEmpty())
			case gpu.tab == 1:
				dockerGPUProcesses(c, gpu.load.rows.Processes)
			default:
				a.dockerGPUToolkitStatus(c, page)
				cols := 1
				if width >= 680 {
					cols = 2
				}
				ui.Grid(c).FillWidth().Gap(8).Columns(cols).Children(func() {
					for _, device := range gpu.load.rows.GPUs {
						dockerGPUDevice(c.Key(device.Index), device)
					}
				})
				widgets.Muted(c, locales.DockerGpuUnknown()).FontSize(12)
			}
		})
	})
}

func dockerGPUHeader(c *ui.Context, title string, back func()) {
	ui.Row(c).FillWidth().Padding(6, 12).Gap(10).AlignItems(ui.Center).Children(func() {
		if widgets.IconButton(c, "arrow-left", locales.DockerGpuBack()).Shrink(0).Clicked() {
			back()
		}
		ui.Text(c, title).FontSize(16).Bold().MinWidth(0)
	})
}

func dockerGPUDevice(c *ui.Context, gpu monitor.GPU) {
	percent := func(n int) string { return gpuNumber(int64(n), "%") }
	memory := func(n uint64, known bool) string {
		if !known {
			return "—"
		}
		return gpuNumber(int64(n), " MiB")
	}
	watts := func(n float64) string {
		if n < 0 {
			return "—"
		}
		return strconv.FormatFloat(n, 'f', 1, 64) + " W"
	}
	title := fmt.Sprintf("#%d  %s", gpu.Index, gpu.Name)
	overviewCard(c, "cpu", title, nil, func() {
		for i, r := range []labelValue{
			{locales.DockerGpuDriver(), orDash(gpu.Driver)}, {"CUDA", orDash(gpu.CUDA)},
			{locales.DockerGpuMemTotal(), memory(gpu.MemTotal, gpu.MemTotalKnown)},
			{locales.DockerGpuMemUsed(), memory(gpu.MemUsed, gpu.MemUsedKnown)},
			{locales.DockerGpuMemFree(), gpuNumber(gpu.MemFree, " MiB")},
			{locales.DockerGpuGPUUtil(), percent(gpu.Util)}, {locales.DockerGpuMemUtil(), percent(gpu.MemUtil)},
			{locales.DockerGpuTemperature(), gpuNumber(int64(gpu.TempC), " °C")}, {locales.DockerGpuFan(), percent(gpu.Fan)},
			{locales.DockerGpuPower(), watts(gpu.PowerDraw)}, {locales.DockerGpuPowerLimit(), watts(gpu.PowerLimit)},
			{locales.DockerGpuCoreClock(), gpuNumber(int64(gpu.ClockGr), " MHz")}, {locales.DockerGpuMemoryClock(), gpuNumber(int64(gpu.ClockMem), " MHz")},
		} {
			copyRow(c.Key(i), r.label, r.value, 124, false)
		}
	})
}

func gpuNumber(n int64, suffix string) string {
	if n < 0 {
		return "—"
	}
	return strconv.FormatInt(n, 10) + suffix
}

func dockerGPUProcesses(c *ui.Context, processes []monitor.GPUProcess) {
	if len(processes) == 0 {
		widgets.Muted(c, locales.DockerGpuNoProcesses())
		return
	}
	// The details scroll already owns vertical scrolling, so use a compact
	// row layout rather than a second independently scrolling table.
	ui.Row(c).FillWidth().Gap(8).Padding(6, 8).Background(colors.card).Children(func() {
		ui.Text(c, locales.DockerPID()).FontSize(12).Bold().Width(65)
		ui.Text(c, locales.DockerGpuProcessName()).FontSize(12).Bold().Grow(1).MinWidth(0)
		ui.Text(c, locales.DockerGpuMemUsed()).FontSize(12).Bold().Width(122)
	})
	for i, p := range processes {
		used := "—"
		if p.MemoryKnown {
			used = gpuNumber(int64(p.UsedMiB), " MiB")
		}
		ui.Row(c.Key(i)).FillWidth().Gap(8).Padding(5, 8).BorderWidth(0, 0, 1, 0).BorderColor(colors.line).Children(func() {
			widgets.Muted(c, strconv.Itoa(p.PID)).FontSize(12).Width(65).FontFeatures("tnum")
			ui.Text(c, p.Name).FontSize(12).SingleLine().Grow(1).MinWidth(0).Tooltip(p.Name)
			ui.Text(c, used).FontSize(12).SingleLine().Width(122).FontFeatures("tnum")
		})
	}
	widgets.Muted(c, locales.DockerGpuUnknown()).FontSize(12)
}
