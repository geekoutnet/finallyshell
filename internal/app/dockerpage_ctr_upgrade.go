package app

import (
	"slices"
	"strings"

	"finallyshell/internal/monitor"
	"finallyshell/internal/widgets"
	"finallyshell/locales"
	"github.com/egoist/mygo/ui"
	"golang.org/x/mod/semver"
)

type ctrUpgradeView struct {
	image, repository, original, tag string
	pull, downgrade                  bool
	inspect                          []byte
}

func ctrImageTag(ref string) (repository, tag string) {
	if strings.Contains(ref, "@") || strings.HasPrefix(ref, "sha256:") {
		return "", ""
	}
	if i := strings.LastIndexByte(ref, ':'); i > strings.LastIndexByte(ref, '/') {
		return ref[:i], ref[i+1:]
	}
	return ref, "latest"
}

func ctrDowngrade(original, target string) bool {
	old, next := "v"+strings.TrimPrefix(original, "v"), "v"+strings.TrimPrefix(target, "v")
	return semver.IsValid(old) && semver.IsValid(next) && semver.Compare(next, old) < 0
}

func (a *App) openCtrUpgrade(target dockerTarget, ct *monitor.Container) {
	config, err := monitor.CtrConfigOf(ct)
	if err != nil {
		a.notify(locales.DockerCtrInspectMissing())
		return
	}
	repository, tag := ctrImageTag(config.Image)
	if repository == "" {
		a.notify(locales.DockerCtrInvalidField(locales.DockerCtrFCurrentImage()))
		return
	}
	a.setCtrModal(&ctrModal{target: target, upgrade: &ctrUpgradeView{image: config.Image, repository: repository,
		original: tag, tag: tag, pull: true, inspect: slices.Clone(ct.Inspect)}})
}

func (a *App) ctrUpgradeDialog(c *ui.Context, modal *ctrModal, open *bool) {
	view, target := modal.upgrade, modal.target
	s := target.session
	title := locales.DockerCtrFUpgrade()
	ui.Text(c, title).FontSize(16).Bold()
	ui.Text(c, target.name).Selectable()
	widgets.Muted(c, locales.DockerCtrFCurrentImage()).FontSize(12)
	ui.Text(c, view.image).Selectable()
	var tags []string
	for _, image := range s.overview.docker.d.Images {
		if image.Repository == view.repository && image.Tag != "<none>" {
			tags = append(tags, image.Tag)
		}
	}
	ctrField(c, locales.DockerCtrFTag(), &view.tag, "latest", ctrChoices(tags))
	ui.Checkbox(c, &view.pull, locales.DockerCtrFPullTarget())
	lower := ctrDowngrade(view.original, strings.TrimSpace(view.tag))
	if lower {
		ui.Checkbox(c, &view.downgrade, locales.DockerCtrFDowngrade())
	} else {
		view.downgrade = false
	}
	widgets.Muted(c, locales.DockerCtrEditWarning())
	ct := dockerContainer(s, target.id)
	var reason string
	if ct == nil || !slices.Equal(ct.Inspect, view.inspect) {
		reason = locales.DockerCtrChanged()
	} else {
		reason = ctrEditReason(target, ct)
	}
	var task *ctrTask
	var script string
	if reason == "" {
		config, err := monitor.CtrConfigOf(ct)
		if err == nil {
			config.Image, config.Pull, config.PullAlways = view.repository+":"+strings.TrimSpace(view.tag), view.pull, view.pull
			task = &ctrTask{target: target, ids: []string{target.id}, names: []string{target.name}, kind: "edit", title: title,
				form: &ctrForm{config: config, inspect: view.inspect}}
			script, err = task.script()
		}
		if err != nil {
			reason = ctrErrorText(err)
		}
	}
	if reason == "" && lower && !view.downgrade {
		reason = locales.DockerCtrFDowngrade()
	}
	if reason == "" && !view.pull && strings.TrimSpace(view.tag) == view.original {
		reason = locales.DockerCtrFUpgradeNoChange()
	}
	if reason == "" && task != nil {
		reason = task.unavailable(a)
	}
	if resourceButtons(c, open, strings.TrimSuffix(title, "…"), reason) {
		modal.task = task
		a.runCtrTask(task, script)
	}
}
