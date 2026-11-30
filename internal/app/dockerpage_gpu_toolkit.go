package app

import (
	"slices"
	"strings"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

// Stable package repositories and Docker runtime setup from
// https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html.
const dockerGPUApt = `sudo apt-get update
sudo apt-get install -y ca-certificates curl gnupg
curl -fsSL https://nvidia.github.io/libnvidia-container/gpgkey | sudo gpg --dearmor -o /usr/share/keyrings/nvidia-container-toolkit-keyring.gpg
curl -fsSL https://nvidia.github.io/libnvidia-container/stable/deb/nvidia-container-toolkit.list | sed 's#deb https://#deb [signed-by=/usr/share/keyrings/nvidia-container-toolkit-keyring.gpg] https://#g' | sudo tee /etc/apt/sources.list.d/nvidia-container-toolkit.list > /dev/null
sudo apt-get update
sudo apt-get install -y nvidia-container-toolkit
sudo nvidia-ctk runtime configure --runtime=docker
sudo systemctl restart docker`

const dockerGPUDnf = `sudo curl -fsSL https://nvidia.github.io/libnvidia-container/stable/rpm/nvidia-container-toolkit.repo -o /etc/yum.repos.d/nvidia-container-toolkit.repo
sudo dnf install -y nvidia-container-toolkit
sudo nvidia-ctk runtime configure --runtime=docker
sudo systemctl restart docker`

// A shell without bracketed paste interprets pasted newlines as Enter.
// Paste a single conditional chain and leave its submission to the user.
func dockerGPUPaste(script string) string {
	return strings.ReplaceAll(strings.TrimSpace(script), "\n", " && ")
}

func (a *App) dockerGPUGuide(c *ui.Context, s *Session, page *dockerOverviewPage) {
	gpu := &page.gpu
	dockerGPUHeader(c, locales.DockerGpuGuide(), func() { gpu.view = dockerGPUDetails })
	ui.Scroll(c.Key("gpu-toolkit")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c).FillWidth().Padding(8, 12).Gap(10).Children(func() {
			widgets.Muted(c, locales.DockerGpuGuideNotice()).FontSize(13)
			ui.Segmented(c, &gpu.pkg, locales.DockerGpuApt(), locales.DockerGpuDnf()).Label(locales.DockerGpuGuide())
			script := dockerGPUApt
			if gpu.pkg == 1 {
				script = dockerGPUDnf
			}
			reason := gpuGuideReason(page)
			if reason == "" && !resourceTarget(s).available() {
				reason = locales.DockerUnavailable()
			}
			if reason != "" {
				widgets.Muted(c, reason).FontSize(12)
			}
			copy := func() {
				c.WriteClipboard(dockerGPUPaste(script))
				c.Toast(locales.CopiedText(locales.DockerGpuCommands()))
			}
			paste := func() { a.openGPUToolkitTerminal(s, script) }
			ui.Row(c).FillWidth().Gap(8).Wrap().Children(func() {
				if ui.Button(c, locales.DockerGpuCopy()).Clicked() {
					copy()
				}
				if ui.PrimaryButton(c, locales.DockerGpuTerminal()).Disabled(reason != "").Tooltip(reason).Clicked() {
					paste()
				}
			})
			ui.Column(c).FillWidth().MinWidth(0).Padding(10).Radius(8).Border(1, colors.line).Background(colors.card).
				ContextMenu(func(m *ui.Menu) {
					if m.Item(locales.DockerGpuCopy()).Chosen() {
						copy()
					}
					if resourceMenuItem(m, locales.DockerGpuTerminal(), reason, false) {
						paste()
					}
				}).Children(func() {
				ui.Text(c, script).Font("monospace").FontSize(12).FillWidth().MinWidth(0)
			})
		})
	})
}

func (a *App) openGPUToolkitTerminal(s *Session, script string) {
	if !resourceTarget(s).available() || gpuGuideReason(a.overviewDockerPage(s)) != "" {
		return
	}
	host := *s.Host
	host.EntryMode = config.EntryTerminal
	a.openSessionThen(nil, &host, func(tab *Session) {
		a.active = slices.Index(a.sessions, tab)
		line := dockerGPUPaste(script)
		life := tab.ctx
		if life == nil {
			return
		}
		deadline := time.Now().Add(30 * time.Second)
		var pasteWhenConnected func()
		pasteWhenConnected = func() {
			if tab.ctx != life || life.Err() != nil || !slices.Contains(a.sessions, tab) {
				return
			}
			if tab.status == statusConnected && tab.pane() != nil && tab.pane().term != nil {
				tab.pane().term.Paste(line)
			} else if tab.status == statusConnecting && time.Now().Before(deadline) {
				time.AfterFunc(100*time.Millisecond, func() { a.post(pasteWhenConnected) })
			}
		}
		pasteWhenConnected()
	})
}
