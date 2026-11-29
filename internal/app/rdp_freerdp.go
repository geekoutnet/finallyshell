package app

import (
	"os"
	"strings"

	"finallyshell/internal/widgets"
	"finallyshell/locales"

	"github.com/egoist/mygo/ui"
)

var localFreeRDPInstallCommand = func() string {
	release, err := os.ReadFile("/etc/os-release")
	if os.IsNotExist(err) {
		release, err = os.ReadFile("/usr/lib/os-release")
	}
	if err != nil {
		return ""
	}
	return freeRDPInstallCommand(string(release))
}

// Only suggest commands for releases with known package names. Never source
// os-release or interpolate any of its contents into the command.
func freeRDPInstallCommand(release string) string {
	var id, version string
	for line := range strings.Lines(release) {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		value = strings.Trim(value, `"'`)
		switch key {
		case "ID":
			id = value
		case "VERSION_ID":
			version = value
		}
	}
	switch id {
	case "debian":
		switch version {
		case "11", "12":
			return "sudo apt install freerdp2-x11"
		case "13":
			return "sudo apt install freerdp3-x11"
		}
	case "ubuntu":
		switch version {
		case "22.04", "24.04":
			return "sudo apt install freerdp2-x11"
		}
	case "fedora":
		return "sudo dnf install freerdp"
	case "arch":
		return "sudo pacman -S freerdp"
	case "opensuse-leap", "opensuse-tumbleweed":
		return "sudo zypper install freerdp"
	}
	return ""
}

type freeRDPHelp struct{ command string }

func (h *freeRDPHelp) view(c *ui.Context) {
	if h.command == "" {
		widgets.Muted(c, locales.RdpFreeRDPInstallNote()).Wrap()
		return
	}
	ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, h.command).Selectable().Shrink(1)
		if ui.Button(c, locales.Copy()).Clicked() {
			c.WriteClipboard(h.command)
		}
	})
}
