package app

import (
	"slices"
	"strings"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
)

type ctrBootCheck struct{ started, disabled bool }

func (a *App) ctrBootHint(c *ui.Context, target dockerTarget, check *ctrBootCheck, policy string) {
	if policy == "" || policy == "no" || !target.available() {
		return
	}
	if !check.started {
		check.started = true
		run, ctx, cancel := a.ctrRunner(target, 5*time.Second)
		cmd := monitor.CmdOf(&target.session.overview.docker.d)
		go func() {
			defer cancel()
			out, err := run(ctx, target.client, cmd.CtrBootScript(), nil)
			if err == nil && slices.Contains([]string{"disabled", "masked", "masked-runtime", "enabled-runtime"}, strings.TrimSpace(out)) {
				a.post(func() { check.disabled = true })
			}
		}()
	}
	if check.disabled {
		ui.Text(c, locales.DockerCtrFBoot()).FontSize(12).TextColor(theme.Danger)
	}
}

func (a *App) ctrCheckPorts(task *ctrTask) {
	ports := slices.Clone(task.form.config.Ports)
	if !slices.ContainsFunc(ports, func(port monitor.CtrPort) bool { return port.Host != "" }) {
		return
	}
	target := task.target
	var own []monitor.PortBinding
	if ct := dockerContainer(target.session, target.id); ct != nil {
		own = slices.Clone(ct.Ports)
	}
	task.checkingPorts = true
	run, ctx, cancel := a.ctrRunner(target, 5*time.Second)
	go func() {
		defer cancel()
		out, err := run(ctx, target.client, monitor.CtrListeningScript, nil)
		a.post(func() {
			task.checkingPorts = false
			if err == nil {
				task.portWarning = strings.Join(monitor.CtrPortConflicts(out, ports, own), ", ")
			}
		})
	}()
}

type ctrShellChoice struct {
	shell int
	root  bool
}

func (a *App) ctrShellDialog(c *ui.Context, modal *ctrModal, open *bool) {
	choice := modal.shell
	target := modal.target
	labels := []string{locales.DockerCtrFShellAuto(), "sh", "bash"}
	ui.Text(c, locales.DockerCtrFShell()).FontSize(16).Bold()
	ui.Text(c, target.name).Selectable()
	ui.Segmented(c, &choice.shell, labels...)
	ui.Checkbox(c, &choice.root, locales.DockerCtrFShellRoot())
	reason := ""
	if !ctrExecuting(dockerContainer(target.session, target.id)) {
		reason = locales.DockerCtrMustRun()
	}
	if resourceButtons(c, open, locales.DockerTerminal(), reason) {
		*open = false
		a.openDockerSelectedTerminal(target, monitor.CmdOf(&target.session.overview.docker.d), []string{"", "sh", "bash"}[choice.shell], choice.root)
	}
}

type ctrNetworkChoice struct {
	leave                     bool
	name, ipv4, ipv6, aliases string
}

func ctrNetworkChoices(s *Session, ct *monitor.Container, leave bool) []string {
	var choices []string
	for _, network := range ct.Networks {
		if leave && network.Name != "host" && network.Name != "none" {
			choices = append(choices, network.Name)
		}
	}
	if !leave && ct.NetworkMode != "host" && ct.NetworkMode != "none" && !strings.HasPrefix(ct.NetworkMode, "container:") {
		for _, network := range s.overview.docker.d.Networks {
			if network.Name != "host" && network.Name != "none" && !slices.ContainsFunc(ct.Networks, func(n monitor.ContainerNetwork) bool { return n.Name == network.Name }) {
				choices = append(choices, network.Name)
			}
		}
	}
	return ctrChoices(choices)
}

func (a *App) ctrNetworkMenu(menu *ui.Menu, target dockerTarget, ct *monitor.Container, when func(bool, string) string) {
	for _, leave := range []bool{false, true} {
		title := locales.DockerCtrFJoin()
		if leave {
			title = locales.DockerCtrFLeave()
		}
		choices := ctrNetworkChoices(target.session, ct, leave)
		reason := when(len(choices) > 0, locales.DockerCtrFNetNone())
		if menu.Item(title).Disabled(reason != "").Subtitle(reason).Chosen() {
			a.setCtrModal(&ctrModal{target: target, network: &ctrNetworkChoice{leave: leave, name: choices[0]}})
		}
	}
}

func (a *App) ctrNetworkDialog(c *ui.Context, modal *ctrModal, open *bool) {
	target, choice := modal.target, modal.network
	s := target.session
	ct := dockerContainer(s, target.id)
	if ct == nil {
		*open = false
		return
	}
	choices := ctrNetworkChoices(s, ct, choice.leave)
	title, warning := locales.DockerCtrFJoin(), locales.DockerCtrFJoinHint()
	if choice.leave {
		title, warning = locales.DockerCtrFLeave(), locales.DockerCtrFLeaveHint()
	}
	ui.Text(c, title).FontSize(16).Bold()
	ui.Text(c, ct.Name).Selectable()
	ui.Select(c, &choice.name, choices).Label(locales.DockerSecNetwork()).FillWidth()
	if !choice.leave {
		ctrFieldRow(c, ctrFormField{locales.DockerCtrFIPv4(), &choice.ipv4, ""}, ctrFormField{locales.DockerCtrFIPv6(), &choice.ipv6, ""})
		ctrField(c, locales.DockerCtrAliases(), &choice.aliases, "", nil)
	}
	if ct.Project != "" {
		widgets.Muted(c, locales.DockerCtrFComposeNet()).FontSize(12)
	}
	widgets.Muted(c, warning)
	cmd := monitor.CmdOf(&s.overview.docker.d)
	var script string
	var err error
	if choice.leave {
		script, err = cmd.NetworkDisconnect(choice.name, target.id, false)
	} else {
		script, err = cmd.NetworkConnect(choice.name, target.id, strings.TrimSpace(choice.ipv4), choice.aliases, strings.TrimSpace(choice.ipv6))
	}
	reason := ""
	if !slices.Contains(choices, choice.name) || s.overview.docker.work != nil {
		reason = locales.DockerUnavailable()
	} else if err != nil {
		reason = locales.DockerResBadEndpoint()
	}
	if resourceButtons(c, open, strings.TrimSuffix(title, "…"), reason) {
		task := &ctrTask{target: target, ids: []string{ct.ID}, names: []string{ct.Name}, title: title, kind: "network", customScript: script}
		modal.task = task
		a.runCtrTask(task, script)
	}
}
