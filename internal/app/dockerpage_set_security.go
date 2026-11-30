package app

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

type dockerSettingsSecurity struct {
	images   dockerResourceLoad[[]monitor.ImageRow]
	baseline []monitor.DockerBaselineFinding
	checked  bool
	scanned  string
	findings []monitor.TrivyFinding
	severity string
	table    dockerResourceTable
}

func (a *App) dockerSettingsSecurity(c *ui.Context, s *Session, p *dockerSettingsPage) {
	data := &p.security
	reason := p.reason(s, true)
	if p.tool.Tool != "docker" {
		reason = locales.DockerResPodman()
	}
	dockerSettingsCard(c, locales.DockerSetImageScan(), func() {
		ui.Text(c, locales.DockerSetScanHint())
		if reason != "" {
			widgets.Muted(c, reason)
		}
		dockerSettingsActions(c, []dockerSetAction{{locales.DockerSetImageScan(), reason, func() { a.openDockerTrivy(s, p) }, false}}, &p.dialogs)
		if data.scanned != "" {
			ui.Text(c, locales.DockerSetScanSummary(data.scanned, len(data.findings))).Bold()
			if len(data.findings) != 0 {
				dockerTrivyTable(c, data)
			}
		}
	})
	dockerSettingsCard(c, locales.DockerSetBaseline(), func() {
		ui.Text(c, locales.DockerSetBaselineHint())
		baselineReason := reason
		if baselineReason == "" && !p.status.rows.Mirrors {
			baselineReason = locales.DockerSetNeedsPython()
		}
		dockerSettingsActions(c, []dockerSetAction{{locales.DockerSetBaseline(), baselineReason, func() { a.openDockerBaseline(s, p) }, false}}, &p.dialogs)
		if !data.checked {
			return
		}
		ui.Text(c, locales.DockerSetBaselineSummary(len(data.baseline))).Bold()
		for i, finding := range data.baseline {
			ui.Column(c.Key(i)).FillWidth().Gap(3).Padding(6, 0).BorderWidth(1, 0, 0, 0).BorderColor(colors.line).Children(func() {
				label, advice := dockerBaselineText(finding.Check)
				ui.Text(c, label).Bold()
				ui.Text(c, finding.Detail).Selectable()
				widgets.Muted(c, advice)
			})
		}
	})
}

func (a *App) openDockerTrivy(s *Session, p *dockerSettingsPage) {
	data := &p.security
	selected := ""
	load := func(force bool) {
		readDockerResource(a, s, &data.images, force, resourceOnce(p.tool.ImageList(), monitor.ParseImageList))
	}
	load(true)
	p.dialogs.show(locales.DockerSetImageScan(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		resourceStatus(c, &data.images, func() { load(true) })
		ui.Text(c, locales.DockerSetScanConfirm())
		var options []string
		for _, image := range data.images.rows {
			if image.Untagged {
				options = append(options, image.ID)
			} else {
				options = append(options, image.Ref)
			}
		}
		slices.Sort(options)
		options = slices.Compact(options)
		ui.Button(c, cmp.Or(selected, locales.DockerSetPickImage())).Label(locales.DockerSetPickImage()).FillWidth().Disabled(len(options) == 0).Menu(func(m *ui.Menu) {
			for _, option := range options {
				if m.Item(option).Checked(option == selected).Chosen() {
					selected = option
				}
			}
		})
		if data.images.read && len(options) == 0 {
			widgets.Muted(c, locales.DockerSetNoImages())
		}
		script, err := p.tool.TrivyScanScript(selected)
		reason := cmp.Or(p.reason(s, true), resourceListReason(&data.images))
		if err != nil || !slices.Contains(options, selected) {
			reason = cmp.Or(reason, locales.DockerSetPickImage())
		}
		if resourceButtons(c, open, locales.DockerSetImageScan(), reason) {
			name := selected
			a.startDockerSettingsWork(s, p, dialog, script, true, true, func(raw string) (func(), error) {
				findings, err := monitor.ParseTrivyScan(raw)
				if err != nil {
					return nil, err
				}
				return func() {
					data.scanned, data.findings, data.severity, data.table = name, findings, "", dockerResourceTable{}
					p.dialogs.closeDialog()
				}, nil
			})
		}
	})
}

func dockerTrivyTable(c *ui.Context, data *dockerSettingsSecurity) {
	levels := []string{"", "CRITICAL", "HIGH", "MEDIUM", "LOW", "UNKNOWN"}
	labels := []string{locales.DockerSetAllSeverities(), locales.DockerSetSeverityCritical(), locales.DockerSetSeverityHigh(), locales.DockerSetSeverityMedium(), locales.DockerSetSeverityLow(), locales.DockerSetSeverityUnknown()}
	levelLabel := func(code string) string {
		if i := slices.Index(levels, code); i >= 0 {
			return labels[i]
		}
		return labels[len(labels)-1]
	}
	ui.Button(c, levelLabel(data.severity)).Label(locales.DockerSetSeverity()).AlignSelf(ui.Start).Menu(func(m *ui.Menu) {
		for i, level := range levels {
			if m.Item(labels[i]).Checked(data.severity == level).Chosen() {
				data.severity = level
			}
		}
	})
	cols := []ui.TableColumn{
		resourceColumn("severity", locales.DockerSetSeverity(), 94), resourceColumn("id", locales.DockerSetVuln(), 145),
		resourceColumn("pkg", locales.DockerSetPackage(), 130), resourceColumn("installed", locales.DockerSetInstalled(), 100),
		resourceColumn("fixed", locales.DockerSetFixed(), 100),
	}
	var rows []dockerResourceRow
	for i, v := range data.findings {
		severity := v.Severity
		if !slices.Contains(levels, severity) || severity == "" {
			severity = "UNKNOWN"
		}
		if data.severity != "" && data.severity != severity {
			continue
		}
		rows = append(rows, dockerResourceRow{key: strconv.Itoa(i), name: v.ID, values: []string{levelLabel(severity), v.ID, v.Package, v.InstalledVersion, v.FixedVersion}, order: map[string]int64{"severity": int64(slices.Index(levels, severity))}})
	}
	if data.table.sort.Column != "" {
		rows = data.table.shown(rows, cols)
	}
	ui.Column(c).Height(float32(min(240, 32+max(1, len(rows))*28))).FillWidth().Children(func() {
		data.table.draw(c, locales.DockerSetImageScan(), cols, rows, func(m *ui.Menu, key string) {
			index, _ := strconv.Atoi(key)
			v := data.findings[index]
			if m.Item(locales.CopyAll()).Chosen() {
				c.WriteClipboard(strings.Join([]string{v.ID, v.Severity, v.Target, v.Package, v.InstalledVersion, v.FixedVersion}, "\n"))
			}
		}, nil)
	})
}

func (a *App) openDockerBaseline(s *Session, p *dockerSettingsPage) {
	script, err := p.tool.BaselineScript()
	if err != nil {
		return
	}
	p.dialogs.show(locales.DockerSetBaseline(), func(c *ui.Context, dialog *dockerResourceDialog, open *bool) {
		ui.Text(c, locales.DockerSetBaselineConfirm())
		if resourceButtons(c, open, locales.DockerSetBaseline(), p.reason(s, true)) {
			a.startDockerSettingsWork(s, p, dialog, script, true, false, func(raw string) (func(), error) {
				findings, err := monitor.ParseDockerBaseline(raw)
				if err != nil {
					return nil, err
				}
				return func() {
					p.security.baseline, p.security.checked = findings, true
					p.dialogs.closeDialog()
				}, nil
			})
		}
	})
}

func dockerBaselineText(check string) (string, string) {
	switch check {
	case "socket":
		return locales.DockerSetRiskSocket(), locales.DockerSetFixSocket()
	case "members":
		return locales.DockerSetRiskMembers(), locales.DockerSetFixMembers()
	case "files":
		return locales.DockerSetRiskFiles(), locales.DockerSetFixFiles()
	case "audit":
		return locales.DockerSetRiskAudit(), locales.DockerSetFixAudit()
	case "tcp":
		return locales.DockerSetRiskTCP(), locales.DockerSetFixTCP()
	case "userns":
		return locales.DockerSetRiskUserNS(), locales.DockerSetFixUserNS()
	case "icc":
		return locales.DockerSetRiskICC(), locales.DockerSetFixICC()
	case "nnp":
		return locales.DockerSetRiskNNP(), locales.DockerSetFixNNP()
	case "privileged":
		return locales.DockerSetRiskPrivileged(), locales.DockerSetFixPrivileged()
	case "network":
		return locales.DockerSetRiskNetwork(), locales.DockerSetFixNetwork()
	case "pid":
		return locales.DockerSetRiskPID(), locales.DockerSetFixPID()
	case "mount":
		return locales.DockerSetRiskMount(), locales.DockerSetFixMount()
	default:
		return locales.DockerSetRiskCap(), locales.DockerSetFixCap()
	}
}
