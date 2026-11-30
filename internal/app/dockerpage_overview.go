package app

import (
	"cmp"
	"context"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/icons"
	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
	"golang.org/x/crypto/ssh"
)

type dockerOverviewPage struct {
	client  *ssh.Client
	life    context.Context
	cmd     monitor.DockerCmd
	info    dockerResourceLoad[dockerOverviewInfo]
	seenAt  time.Time
	stats   sessionPoll
	usage   dockerOverviewStats
	used    bool
	statErr error
	events  sessionPoll
	recent  []monitor.DockerEvent
	saw     bool
	evtErr  error
	gpu     dockerGPUPage
}

func (a *App) overviewDockerPage(s *Session) *dockerOverviewPage {
	page := &s.docker.overview
	cmd := monitor.CmdOf(&s.overview.docker.d)
	if page.client != s.client || page.life != s.ctx || page.cmd != cmd {
		if page.info.request != nil {
			page.info.request.cancel()
		}
		if page.gpu.load.request != nil {
			page.gpu.load.request.cancel()
		}
		a.stopPoll(&page.stats)
		a.stopPoll(&page.events)
		a.stopPoll(&page.gpu.poll)
		*page = dockerOverviewPage{client: s.client, life: s.ctx, cmd: cmd}
	}
	return page
}

func (a *App) refreshDockerOverview(s *Session) {
	page := a.overviewDockerPage(s)
	a.loadDockerOverview(s, page, true)
	a.stopPoll(&page.stats)
	page.events.pollNow()
	page.gpu.poll.pollNow()
	if page.gpu.poll.run == nil {
		a.loadDockerGPU(s, page, true)
	}
}

func (a *App) loadDockerOverview(s *Session, page *dockerOverviewPage, force bool) {
	engineAt := s.overview.docker.at
	if force || !page.info.loading && (page.seenAt != engineAt || !page.info.read && page.info.err == nil) {
		readDockerResource(a, s, &page.info, true, resourceOnce(dockerOverviewInfoScript(page.cmd), parseDockerOverviewInfo))
		if page.info.loading {
			page.seenAt = engineAt
		}
	}
	compose := &s.docker.compose
	if resourceTarget(s).available() && (!compose.reading || compose.client != s.client || compose.cli.Engine != page.cmd) &&
		(force || !compose.read || compose.client != s.client || compose.cli.Engine != page.cmd || time.Since(compose.at) > dockerStale) {
		a.refreshDockerCompose(s)
	}
}

func (a *App) dockerOverviewSection(c *ui.Context, s *Session) {
	page := a.overviewDockerPage(s)
	if page.gpu.view != dockerGPUOverview {
		a.dockerGPUView(c, s, page)
		return
	}
	a.loadDockerOverview(s, page, false)
	overviewPoll(a, s, &page.stats, 3*time.Second, true, dockerOverviewStatsScript(page.cmd), parseDockerOverviewStats, func(result dockerOverviewStats, err error) {
		page.statErr = err
		if err == nil {
			page.usage, page.used = result, true
		}
	})
	overviewPoll(a, s, &page.events, 15*time.Second, false, dockerOverviewEventsScript(page.cmd), parseDockerOverviewEvents, func(result []monitor.DockerEvent, err error) {
		page.evtErr = err
		if err == nil {
			page.recent, page.saw = result, true
		}
	})
	a.dockerGPU(s)
	width, _ := c.Size()
	scroll := ui.Scroll(c.Key("docker-overview")).Grow(1).MinHeight(0).FillWidth()
	if measured := scroll.LayoutBounds().W; measured > 0 {
		width = measured
	}
	scroll.Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Padding(12).Gap(10).Children(func() {
			a.dockerOverviewTiles(c, s, page, width)
			engine := func() { dockerOverviewEngine(c, &s.overview.docker.d, page) }
			usage := func() { a.dockerOverviewUsage(c, s, page) }
			disk := func() { a.dockerOverviewDisk(c, s) }
			events := func() { dockerOverviewEvents(c, page) }
			gpu := func() { a.dockerGPUCard(c, page) }
			if width >= 680 {
				overviewRow(c, "engine-usage", engine, usage)
				overviewRow(c, "disk-events", disk, events)
			} else {
				overviewRow(c, "engine", engine)
				overviewRow(c, "usage", usage)
				overviewRow(c, "disk", disk)
				overviewRow(c, "events", events)
			}
			overviewRow(c, "gpu", gpu)
		})
	})
}

func (a *App) dockerOverviewTiles(c *ui.Context, s *Session, page *dockerOverviewPage, width float32) {
	d := &s.overview.docker.d
	var containerSize, imageSize, volumeSize, activeImages string
	for _, u := range d.Disk {
		switch strings.ToLower(u.Type) {
		case "containers":
			containerSize = u.Size
		case "images":
			imageSize, activeImages = u.Size, u.Active
		case "local volumes", "volumes":
			volumeSize = u.Size
		}
	}
	imageHint := imageSize
	if active, err := strconv.Atoi(activeImages); err == nil {
		imageHint = dockerOverviewJoin(locales.DockerOvImagesUsed(active), imageSize)
	}
	num := strconv.Itoa
	registries, registryReason := dockerOverviewRegistryCount(page)
	counts := dockerOverviewJoin(locales.OverviewRunning(d.Running), locales.OverviewPaused(d.Paused), locales.OverviewStopped(d.Stopped))
	names := dockerSectionNames()
	tiles := []struct {
		section                     int
		icon, value, detail, reason string
	}{
		{dockerSecContainers, "container", num(d.NumContainers), dockerOverviewJoin(counts, containerSize), ""},
		{dockerSecCompose, "layers", num(dockerOverviewProjectCount(s, page)), "", ""},
		{dockerSecImages, "box", num(max(d.NumImages, len(d.Images))), imageHint, ""},
		{dockerSecNetworks, "network", num(len(d.Networks)), "", ""},
		{dockerSecVolumes, "hard-drive", num(len(d.Volumes)), volumeSize, ""},
		{dockerSecRegistry, "server", registries, registryReason, registryReason},
	}
	cols := 6
	if width < 800 {
		cols = 3
	}
	if width < 510 {
		cols = 2
	}
	ui.Grid(c).FillWidth().Columns(cols).Gap(8).Children(func() {
		for _, t := range tiles {
			label := names[t.section]
			tile := ui.Column(c.Key(t.section)).MinWidth(0).Padding(9, 10).Gap(4).Radius(8).Border(1, colors.line).Background(colors.card)
			dockerOverviewLink(tile, label, dockerOverviewJoin(t.value, t.detail), t.reason, func() { a.openDockerPage(s, t.section) })
			tile.Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Get(t.icon)).FontSize(13).TextColor(theme.Accent).Shrink(0)
					ui.Text(c, label).FontSize(12).Bold().SingleLine().Grow(1).MinWidth(0)
					if t.reason == "" {
						ui.Icon(c, icons.Get("arrow-up-right")).FontSize(12).TextColor(theme.TextMuted).Shrink(0)
					}
				})
				ui.Text(c, t.value).FontSize(24).Bold().SingleLine().FontFeatures("tnum")
				if t.detail != "" {
					widgets.Muted(c, t.detail).FontSize(11).MaxLines(3)
				}
			})
		}
	})
}

func dockerOverviewProjectCount(s *Session, page *dockerOverviewPage) int {
	d, compose := &s.overview.docker.d, &s.docker.compose
	if compose.client == s.client && compose.cli.Engine == page.cmd {
		return len(compose.projects(d))
	}
	return len(monitor.ComposeProjectsFromContainers(d.Containers))
}

func dockerOverviewRegistryCount(page *dockerOverviewPage) (count, reason string) {
	if page.cmd.Tool == "podman" {
		return "—", locales.DockerOvRegistryDockerOnly()
	}
	if page.info.read {
		return strconv.Itoa(page.info.rows.Registries), ""
	}
	return "—", ""
}

func dockerOverviewJoin(values ...string) string {
	var known []string
	for _, value := range values {
		if value != "" {
			known = append(known, value)
		}
	}
	return strings.Join(known, " · ")
}

func dockerOverviewLink(tile ui.Element, label, detail, reason string, open func()) {
	// Keep secondary clicks available so the disabled menu can give its reason.
	tile.Role(ui.RoleButton).Label(label).Tooltip(cmp.Or(reason, detail, label)).AccessDisabled(reason != "")
	if reason == "" {
		tile.Cursor(ui.CursorPointer).Focusable()
		if tile.Hovered() {
			tile.Background(theme.Accent.Alpha(0.10))
		}
		if tile.Clicked() {
			open()
		}
	}
	tile.ContextMenu(func(m *ui.Menu) {
		if resourceMenuItem(m, label, reason, false) {
			open()
		}
	})
}

func dockerOverviewEngine(c *ui.Context, d *monitor.Docker, page *dockerOverviewPage) {
	overviewCard(c, "server", locales.DockerOvEngine(), nil, func() {
		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			widgets.StatusDot(c, colors.gaugeOK)
			ui.Text(c, dockerOverviewJoin(dockerName(d), d.Version)).FontSize(20).Bold().SingleLine().MinWidth(0)
		})
		rows := dockerSummary(d)
		rows = append(rows, labelValue{locales.SysOS(), orDash(d.OS)}, labelValue{locales.SysKernel(), orDash(page.info.rows.Kernel)})
		for i, row := range rows {
			copyRow(c.Key(i), row.label, row.value, 108, false)
		}
		if page.info.err != nil {
			dockerProblem(c, dockerOverviewError(page.info.err), "")
		}
	})
}

func (a *App) dockerOverviewUsage(c *ui.Context, s *Session, page *dockerOverviewPage) {
	overviewCard(c, "activity", locales.DockerOvUsage(), nil, func() {
		if page.statErr != nil {
			dockerProblem(c, dockerOverviewError(page.statErr), "")
		}
		if !page.used {
			if page.statErr == nil {
				widgets.Muted(c, locales.DockerReading()).FontSize(12)
			}
			return
		}
		usage, d := page.usage, &s.overview.docker.d
		ui.Grid(c).Columns(2).FillWidth().Gap(8).Children(func() {
			cpu := strconv.FormatFloat(usage.cpu, 'f', 1, 64) + "%"
			mem := formatSize(int64(usage.memory))
			var cpuRatio, memRatio float64
			if d.CPUs > 0 {
				cpuRatio = usage.cpu / (100 * float64(d.CPUs))
			}
			if d.MemTotal > 0 {
				memRatio = float64(usage.memory) / float64(d.MemTotal)
			}
			statTile(c.Key("cpu"), locales.DockerOvCPU(), cpu, func() { ui.Progress(c, min(cpuRatio, 1)).FillWidth().Height(5).Label(locales.DockerOvCPU()) })
			statTile(c.Key("memory"), locales.SysMemory(), mem, func() { ui.Progress(c, min(memRatio, 1)).FillWidth().Height(5).Label(locales.SysMemory()) })
		})
		if len(usage.rows) == 0 {
			widgets.Muted(c, locales.DockerOvNoStats()).FontSize(12)
			return
		}
		ui.Grid(c).Columns(2).FillWidth().Gap(8).Children(func() {
			a.dockerOverviewRank(c.Key("cpu-rank"), s, usage.top(false), locales.DockerOvTopCPU(), false)
			a.dockerOverviewRank(c.Key("memory-rank"), s, usage.top(true), locales.DockerOvTopMemory(), true)
		})
	})
}

func (a *App) dockerOverviewRank(c *ui.Context, s *Session, rows []dockerOverviewStat, title string, memory bool) {
	ui.Column(c).MinWidth(0).Gap(3).Children(func() {
		ui.Text(c, title).FontSize(12).Bold().MaxLines(2)
		for i, r := range rows {
			value := strconv.FormatFloat(r.cpu, 'f', 1, 64) + "%"
			if memory {
				value = formatSize(int64(r.memory))
			}
			row := ui.Row(c.Key(i)).Padding(2, 3).Radius(4).Gap(5).MinWidth(0).FillWidth().AlignItems(ui.Center)
			if dockerContainer(s, r.id) != nil {
				dockerOverviewLink(row, r.name, r.name, "", func() { a.openContainer(s, r.id) })
			} else {
				row.Tooltip(r.name)
			}
			row.Children(func() {
				widgets.Muted(c, r.name).FontSize(12).SingleLine().Grow(1).MinWidth(0)
				ui.Text(c, value).FontSize(12).SingleLine().FontFeatures("tnum").Shrink(0)
			})
		}
	})
}

func (a *App) dockerOverviewDisk(c *ui.Context, s *Session) {
	open := func() {
		s.docker.resources.system.mode = dockerSystemOverview
		a.openDockerPage(s, dockerSecSystem)
	}
	overviewCard(c, "hard-drive", locales.DockerDiskUsage(), func() {
		if ui.Button(c, locales.DockerPageSystem()).Clicked() {
			open()
		}
	}, func() {
		disk := s.overview.docker.d.Disk
		if len(disk) == 0 {
			widgets.Muted(c, locales.DockerOvNoDisk()).FontSize(12)
		}
		for i, row := range disk {
			line := locales.DockerDiskLine(orDash(row.Size), orDash(row.Reclaimable))
			copyRow(c.Key(i), dockerDiskLabel(row.Type), line, 94, true)
		}
	})
}

func dockerOverviewEvents(c *ui.Context, page *dockerOverviewPage) {
	overviewCard(c, "history", locales.DockerOvEvents(), nil, func() {
		if page.evtErr != nil {
			dockerProblem(c, dockerOverviewError(page.evtErr), "")
		}
		if len(page.recent) == 0 && page.evtErr == nil {
			text := locales.DockerReading()
			if page.saw {
				text = locales.DockerOvNoEvents()
			}
			widgets.Muted(c, text).FontSize(12)
		}
		for i, event := range page.recent {
			actor := cmp.Or(event.Name, event.ID)
			description := dockerOverviewJoin(event.Type, event.Action, actor)
			ui.Row(c.Key(i)).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, description).FontSize(12).SingleLine().Grow(1).MinWidth(0).Tooltip(description)
				if !event.Time.IsZero() {
					widgets.Muted(c, event.Time.Local().Format("15:04:05")).FontSize(11).FontFeatures("tnum").Shrink(0).Tooltip(localTime(event.Time))
				}
			})
		}
	})
}
