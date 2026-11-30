package app

import (
	"encoding/json"
	"strings"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

type ctrTopRead struct {
	busy    bool
	err     string
	rows    []monitor.CtrProcess
	cancel  func()
	started bool
}

func ctrTopReason(target dockerTarget, ct *monitor.Container) string {
	if !target.available() || ct == nil || !monitor.ValidName(ct.ID) {
		return locales.DockerUnavailable()
	}
	if !ctrExecuting(ct) {
		return locales.DockerCtrMustRun()
	}
	return ""
}

func (a *App) loadCtrTop(d *containerDialog, ct *monitor.Container) {
	target := dockerRowTarget(d.s, ct)
	if d.top.busy || ctrTopReason(target, ct) != "" {
		return
	}
	cmd := monitor.CmdOf(&d.s.overview.docker.d)
	script, err := cmd.CtrTopScript(ct.ID)
	if err != nil {
		d.top.err = ctrErrorText(err)
		return
	}
	run, ctx, cancel := a.ctrRunner(target, 10*time.Second)
	d.top = ctrTopRead{busy: true, cancel: cancel, started: true}
	go func() {
		defer cancel()
		out, err := run(ctx, target.client, script, nil)
		var rows []monitor.CtrProcess
		if err == nil {
			rows, err = monitor.ParseCtrTop(out, cmd.Tool == "podman")
		}
		a.post(func() {
			d.top.busy, d.top.cancel = false, nil
			if !target.available() {
				return
			}
			if err != nil {
				d.top.err = ctrReadError(err, out)
				return
			}
			d.top.rows = rows
		})
	}()
}

func (a *App) ctrTopSection(c *ui.Context, d *containerDialog, ct *monitor.Container) {
	reason := ctrTopReason(dockerRowTarget(d.s, ct), ct)
	ctrSection(c, locales.DockerCtrLProcesses(), func() {
		if ui.Button(c, locales.Refresh()).Disabled(d.top.busy || reason != "").Tooltip(reason).Clicked() {
			a.loadCtrTop(d, ct)
		}
	}, func() {
		switch {
		case reason != "":
			widgets.Muted(c, reason).Padding(4)
			return
		case d.top.err != "":
			ui.Text(c, d.top.err).TextColor(theme.Danger).Selectable().MaxLines(3).Padding(4)
			return
		case d.top.busy:
			widgets.Muted(c, locales.DockerReading()).Padding(4)
			return
		case len(d.top.rows) == 0:
			widgets.Muted(c, locales.DockerNone()).Padding(4)
			return
		}
		podman := d.s.overview.docker.d.Tool == "podman"
		row := func(p monitor.CtrProcess, header bool) {
			ui.Row(c).FillWidth().Gap(8).Padding(3, 4).Children(func() {
				for i, field := range []struct {
					value string
					width float32
				}{{p.PID, 52}, {p.User, 84}, {p.CPU, 54}, {p.Memory, 66}, {p.Elapsed, 80}} {
					if podman && i == 3 {
						continue
					}
					ui.Text(c, field.value).FontSize(12).Width(field.width).Shrink(0).SingleLine().Tooltip(field.value)
				}
				text := ui.Text(c, p.Command).FontSize(12).SingleLine().Grow(1).MinWidth(0).Tooltip(p.Command)
				if !header {
					text.Selectable()
				}
			})
		}
		row(monitor.CtrProcess{PID: locales.DockerPID(), User: locales.DockerUser(), CPU: locales.Cpu() + " %", Memory: locales.DockerColMemory() + " %", Elapsed: locales.DockerCtrLElapsed(), Command: locales.DockerCommand()}, true)
		for _, process := range d.top.rows {
			ui.Column(c.Key(process.PID)).FillWidth().Children(func() { row(process, false) })
		}
	})
}

func ctrInspectText(raw json.RawMessage, showEnv bool) string {
	if showEnv {
		return inspectJSON(raw)
	}
	var inspect map[string]json.RawMessage
	if json.Unmarshal(raw, &inspect) != nil || inspect == nil {
		return ""
	}
	for configKey, data := range inspect {
		if !strings.EqualFold(configKey, "Config") {
			continue
		}
		var cfg map[string]json.RawMessage
		if json.Unmarshal(data, &cfg) != nil {
			return ""
		}
		for key, value := range cfg {
			if !strings.EqualFold(key, "Env") {
				continue
			}
			var env []string
			if json.Unmarshal(value, &env) != nil {
				return ""
			}
			for i, entry := range env {
				if name, _, ok := strings.Cut(entry, "="); ok {
					env[i] = name + "=" + secretMask
				}
			}
			cfg[key], _ = json.Marshal(env)
		}
		inspect[configKey], _ = json.Marshal(cfg)
	}
	text, _ := json.MarshalIndent(inspect, "", "  ")
	return string(text)
}
