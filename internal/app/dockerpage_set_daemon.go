package app

import (
	"cmp"
	"crypto/rand"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

func daemonUnavailable(s *Session, page *dockerResourcesPage) string {
	if page.tool.Tool != "docker" {
		return locales.DockerResPodman()
	}
	if page.system.info.rows.Rootless || s.overview.docker.d.CgroupDriver == "none" && strings.Contains(s.overview.docker.d.RootDir, "/.local/") {
		return locales.DockerSysConfigUnavailable()
	}
	return page.blocked(s)
}

func (a *App) dockerSettingsDaemon(c *ui.Context, s *Session, p *dockerSettingsPage) {
	page := a.dockerResources(s)
	reason := cmp.Or(daemonUnavailable(s, page), p.reason(s, true))
	dockerSettingsCard(c, locales.DockerSetDaemon(), func() {
		ui.Text(c, "/etc/docker/daemon.json").Selectable()
		ui.Text(c, locales.DockerSysConfigWarning()).TextColor(theme.TextMuted)
		if p.status.rows.Socket != "" {
			ui.Text(c, p.status.rows.Socket).Selectable()
		}
		if value := s.overview.docker.d.RootDir; value != "" {
			ui.Text(c, locales.DockerSetDataRoot()+"  "+value).Selectable()
		}
		if reason != "" {
			widgets.Muted(c, reason)
		}
		dockerSettingsActions(c, []dockerSetAction{{locales.DockerSysConfig(), reason, func() { a.openDaemonConfig(s, page) }, false}}, page)
	})
}

type daemonEditor struct {
	load           dockerResourceLoad[string]
	before, raw    string
	rawAtOpen      string
	form           monitor.DaemonSettings
	mode, lastMode int
	ready, formOK  bool
	rootAck        bool
	rootPending    string
	probes         map[string]string
}

func (edit *daemonEditor) init(raw string) {
	edit.before, edit.raw, edit.ready = raw, raw, true
	if strings.TrimSpace(raw) == "" {
		edit.raw = "{}\n"
	}
	edit.readForm()
}

func (edit *daemonEditor) readForm() {
	form, err := monitor.ParseDaemonSettings(edit.raw)
	edit.form, edit.formOK = form, err == nil
}

func (a *App) openDaemonConfig(s *Session, page *dockerResourcesPage) {
	edit := &daemonEditor{probes: make(map[string]string)}
	load := func(force bool) {
		edit.ready = false
		readDockerResourceAccess(a, s, &edit.load, force, true, resourceOnce(page.tool.DaemonRead(), func(out string) (string, error) { return out, nil }))
	}
	page.show(locales.DockerSysConfig(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, "/etc/docker/daemon.json").Bold().Selectable()
		resourceStatus(c, &edit.load, func() { load(true) })
		if !edit.load.read || edit.load.loading || edit.load.err != nil {
			if dockerPrivilegeFailed(edit.load.err) {
				dockerPrivilegeHelp(c, s)
			}
			return
		}
		if !edit.ready {
			edit.init(edit.load.rows)
		}
		ui.Segmented(c, &edit.mode, locales.DockerSetCommon(), locales.DockerSysMirrors(), locales.DockerSysRaw()).Label(locales.DockerSetDaemon())
		if edit.mode != edit.lastMode {
			if edit.mode == 2 {
				if edit.formOK {
					if updated, err := edit.compile(); err == nil {
						edit.raw = updated
					}
				}
				edit.rawAtOpen = edit.raw
			} else if edit.lastMode == 2 && edit.raw != edit.rawAtOpen {
				edit.readForm()
			}
			edit.lastMode = edit.mode
		}
		switch edit.mode {
		case 2:
			resourceArea(c, locales.DockerSysRaw(), &edit.raw, 205)
		case 1:
			if edit.formOK {
				a.dockerMirrorFields(c, s, page, dialog, edit)
			}
		default:
			if edit.formOK {
				dockerDaemonFields(c, s, edit)
			}
		}
		if !edit.formOK && edit.mode != 2 {
			widgets.Muted(c, locales.DockerSetUseRaw())
		}
	})
	page.dialog.footer = func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		if !edit.ready || edit.load.loading || edit.load.err != nil {
			if ui.Button(c, locales.Cancel()).AlignSelf(ui.End).Clicked() {
				*open = false
			}
			return
		}
		value := edit.raw
		var err error
		if edit.mode != 2 {
			if edit.formOK {
				value, err = edit.compile()
			} else {
				err = monitor.ErrDockerResourceInput
			}
		}
		input, inputErr := page.tool.DaemonSave(edit.before, value, time.Now())
		reason := daemonUnavailable(s, page)
		if err != nil || inputErr != nil {
			reason = cmp.Or(reason, locales.DockerSysBadConfig())
		}
		if monitor.DaemonJSONEqual(edit.before, value) {
			reason = cmp.Or(reason, locales.DockerSetNoChanges())
		}
		root := monitor.DaemonDataRoot(value)
		if edit.rootPending != root {
			edit.rootPending, edit.rootAck = root, false
		}
		if monitor.DaemonDataRoot(edit.before) != root {
			ui.Text(c, locales.DockerSetDataRootHint()).TextColor(theme.Danger)
			ui.Checkbox(c, &edit.rootAck, locales.DockerSetDataRootAck())
			if !edit.rootAck {
				reason = cmp.Or(reason, locales.DockerSetDataRootAck())
			}
		}
		if reason != "" && reason != locales.DockerSetNoChanges() {
			widgets.Muted(c, reason)
		}
		if resourceButtons(c, open, locales.Save(), reason) {
			a.confirmDockerDaemonSave(s, page, dialog, value, input)
		}
	}
	page.dialog.clear = func() {
		if edit.load.request != nil {
			edit.load.request.cancel()
		}
	}
	load(false)
}

func (edit *daemonEditor) compile() (string, error) {
	return monitor.WithDaemonSettings(edit.raw, edit.form)
}

func dockerDaemonFields(c *ui.Context, s *Session, edit *daemonEditor) {
	f := &edit.form
	resourceArea(c, locales.DockerSetInsecure(), &f.Insecure, 48)
	resourceText(c, locales.DockerSetLogDriver(), &f.LogDriver)
	ui.Row(c).FillWidth().Gap(8).Children(func() {
		for _, field := range []struct {
			label string
			value *string
		}{{locales.DockerSetMaxSize(), &f.MaxSize}, {locales.DockerSetMaxFile(), &f.MaxFile}} {
			ui.Column(c.Key(field.label)).Grow(1).MinWidth(0).Children(func() { resourceText(c, field.label, field.value) })
		}
	})
	widgets.Muted(c, locales.DockerSetLogHint()).FontSize(12)
	resourceText(c, locales.DockerSetDataRoot(), &f.DataRoot)
	widgets.Muted(c, locales.DockerSetDataRootCurrent(resourceValue(s.overview.docker.d.RootDir))).FontSize(12)
	ui.Row(c).FillWidth().Gap(10).Wrap().Children(func() {
		ui.Checkbox(c, &f.IPv6, locales.DockerSetIPv6())
		ui.Checkbox(c, &f.LiveRestore, locales.DockerSetLiveRestore())
		ui.Checkbox(c, &f.IPTables, locales.DockerSetIPTables())
	})
	if !f.IPTables {
		widgets.Muted(c, locales.DockerSetIPTablesHint()).TextColor(theme.Danger)
	}
	if f.IPv6 {
		resourceText(c, locales.DockerSetIPv6CIDR(), &f.IPv6CIDR)
		if ui.Button(c, locales.DockerSetGenerateULA()).Clicked() {
			var subnet [5]byte
			_, _ = rand.Read(subnet[:])
			f.IPv6CIDR = fmt.Sprintf("fd%02x:%02x%02x:%02x%02x::/64", subnet[0], subnet[1], subnet[2], subnet[3], subnet[4])
		}
	}
	resourceArea(c, locales.DockerSetPools(), &f.Pools, 48)
	widgets.Muted(c, locales.DockerSetPoolsHint()).FontSize(12)
	resourceText(c, locales.DockerSetCgroup(), &f.Cgroup)
	if f.Cgroup == "cgroupfs" && s.overview.docker.d.CgroupVersion == "2" {
		widgets.Muted(c, locales.DockerSetCgroupHint())
	}
	major, _, _ := strings.Cut(strings.TrimPrefix(s.overview.docker.d.Version, "v"), ".")
	if parsed, err := strconv.Atoi(major); err == nil && parsed < 23 {
		widgets.Muted(c, locales.DockerSetProxyVersion())
		return
	}
	resourceText(c, locales.DockerSetHTTPProxy(), &f.HTTPProxy)
	resourceText(c, locales.DockerSetHTTPSProxy(), &f.HTTPSProxy)
	resourceText(c, locales.DockerSetNoProxy(), &f.NoProxy)
}

func (a *App) confirmDockerDaemonSave(s *Session, page *dockerResourcesPage, editorDialog *dockerResourceDialog, raw string, input monitor.DockerInput) {
	page.show(locales.Save(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, locales.DockerSetSaveConfirm(s.Host.Name))
		ui.Row(c).FillWidth().Wrap().Justify(ui.End).Gap(8).Children(func() {
			if ui.Button(c, locales.Cancel()).Clicked() {
				page.dialog = editorDialog
			}
			reason := daemonUnavailable(s, page)
			if ui.PrimaryButton(c, locales.Save()).Disabled(reason != "").Tooltip(reason).Clicked() && reason == "" {
				dialog.after = func() {
					a.refreshResourceAfterAction(s, page, dockerSecSettings)
					a.offerDockerRestart(s, page, raw, dialog.work.output)
				}
				a.runDockerResource(s, page, dialog, dockerResourceStep{input: &input, root: true})
			}
		})
	})
}

func (a *App) offerDockerRestart(s *Session, page *dockerResourcesPage, config, output string) {
	page.show(locales.DockerSysConfig(), func(c *ui.Context, _ *dockerResourceDialog, open *bool) {
		ui.Text(c, locales.DockerSysRestartLater())
		if output != "" {
			ui.Text(c, strings.TrimSpace(output)).Selectable()
		}
		if resourceButtons(c, open, locales.DockerSysRestart(), daemonUnavailable(s, page)) {
			a.confirmDockerRestart(s, page, config)
		}
	})
}

func (a *App) confirmDockerRestart(s *Session, page *dockerResourcesPage, config string) {
	ack := false
	page.show(locales.DockerSysRestart(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, locales.DockerSysRestartWarning()).Bold().TextColor(theme.Danger)
		ui.Checkbox(c, &ack, locales.DockerSysRestartAck())
		script, err := page.tool.DaemonRestart(config)
		reason := daemonUnavailable(s, page)
		if err != nil || !ack {
			reason = cmp.Or(reason, locales.DockerSysRestartAck())
		}
		if resourceButtons(c, open, locales.DockerSysRestart(), reason) {
			a.runDockerResource(s, page, dialog, dockerResourceStep{script: script, root: true})
		}
	})
}

var dockerMirrorPresets = []string{"https://registry-1.docker.io", "https://mirror.ccs.tencentyun.com", "https://docker.m.daocloud.io"}

func (a *App) dockerMirrorFields(c *ui.Context, s *Session, page *dockerResourcesPage, dialog *dockerResourceDialog, edit *daemonEditor) {
	mirrors := &edit.form.Mirrors
	p := a.dockerSettings(s)
	widgets.Muted(c, locales.DockerSetMirrorHint()).FontSize(12)
	for index, endpoint := range *mirrors {
		ui.Column(c.Key(index)).FillWidth().Gap(3).Children(func() {
			ui.TextInput(c, &(*mirrors)[index]).FillWidth().Label(locales.DockerSysMirrors())
			if state := edit.probes[endpoint]; state != "" {
				widgets.Muted(c, state).FontSize(12)
			}
			check := func() { a.probeDockerMirrors(s, p, page, dialog, edit, []string{endpoint}) }
			move := func(other int) { (*mirrors)[index], (*mirrors)[other] = (*mirrors)[other], (*mirrors)[index] }
			reason := dockerMirrorCheckReason(s, p, []string{endpoint})
			up, down := "", ""
			if index == 0 {
				up = locales.DockerSetFirstMirror()
			}
			if index == len(*mirrors)-1 {
				down = locales.DockerSetLastMirror()
			}
			dockerSettingsActions(c, []dockerSetAction{
				{locales.DockerSetMirrorCheck(), reason, check, false},
				{locales.DockerSetMoveUp(), up, func() { move(index - 1) }, false},
				{locales.DockerSetMoveDown(), down, func() { move(index + 1) }, false},
				{locales.Delete(), "", func() { *mirrors = slices.Delete(*mirrors, index, index+1) }, false},
			}, page)
		})
		if len(*mirrors) <= index || (*mirrors)[index] != endpoint {
			break
		}
	}
	ui.Row(c).FillWidth().Wrap().Gap(6).Children(func() {
		if ui.Button(c, locales.DockerSysAddMirror()).Disabled(len(*mirrors) >= 100).Clicked() {
			*mirrors = append(*mirrors, "")
		}
		ui.Button(c, locales.DockerSetMirrorPresets()).Disabled(len(*mirrors) >= 100).Menu(func(m *ui.Menu) {
			for _, preset := range dockerMirrorPresets {
				if m.Item(preset).Disabled(slices.Contains(*mirrors, preset)).Chosen() {
					*mirrors = append(*mirrors, preset)
				}
			}
		})
		selected := slices.Clone(*mirrors)
		reason := dockerMirrorCheckReason(s, p, selected)
		if ui.Button(c, locales.DockerSetMirrorCheckAll()).Disabled(reason != "").Tooltip(reason).Clicked() && reason == "" {
			a.probeDockerMirrors(s, p, page, dialog, edit, selected)
		}
	})
}

func dockerMirrorCheckReason(s *Session, p *dockerSettingsPage, endpoints []string) string {
	if reason := p.reason(s, false); reason != "" {
		return reason
	}
	if !p.status.rows.Mirrors {
		return locales.DockerSetNeedsPython()
	}
	if !monitor.ValidDockerMirrorList(endpoints) {
		return locales.DockerSetMirrorInvalid()
	}
	return ""
}

func (a *App) probeDockerMirrors(s *Session, p *dockerSettingsPage, page *dockerResourcesPage, editorDialog *dockerResourceDialog, edit *daemonEditor, endpoints []string) {
	script, err := monitor.MirrorCheckScript(endpoints)
	if err != nil {
		return
	}
	page.dialog = nil
	p.dialogs.show(locales.DockerSetMirrorCheck(), func(*ui.Context, *dockerResourceDialog, *bool) {})
	dialog := p.dialogs.dialog
	dialog.clear = func() {
		if page.dialog == nil {
			page.dialog = editorDialog
		}
	}
	a.startDockerSettingsWork(s, p, dialog, script, false, false, func(raw string) (func(), error) {
		results, err := monitor.ParseMirrorProbes(raw)
		if err != nil {
			return nil, err
		}
		return func() {
			stamp := time.Now().Format("15:04:05")
			for _, result := range results {
				switch result.Status {
				case "ok":
					edit.probes[result.URL] = locales.DockerSetMirrorOK(strconv.FormatInt(result.Millis, 10), stamp)
				case "auth":
					edit.probes[result.URL] = locales.DockerSetMirrorAuth() + " · " + stamp
				case "connect":
					edit.probes[result.URL] = locales.DockerSetMirrorConnect() + " · " + stamp
				default:
					edit.probes[result.URL] = locales.DockerSetMirrorHTTP(result.Status) + " · " + stamp
				}
			}
			p.dialogs.closeDialog()
		}, nil
	})
}
