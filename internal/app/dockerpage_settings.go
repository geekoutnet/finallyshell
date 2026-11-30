package app

import "github.com/egoist/mygo/ui"

// The Settings section of the Docker tab: the Docker service, the daemon's settings and mirrors, installing and removing Docker.

// dockerSettingsPage is the state of the section, kept in Session.docker.
type dockerSettingsPage struct{}

// dockerSettingsSection draws the section (placeholder of the batch skeleton).
func (a *App) dockerSettingsSection(c *ui.Context, s *Session) {
	dockerSectionTodo(c)
}

// refreshDockerSettings reads again what the section shows, on the refresh button.
func (a *App) refreshDockerSettings(s *Session) {}

// dockerInstallOffer is drawn under the message that the server has no
// Docker: the way to install it.
func (a *App) dockerInstallOffer(c *ui.Context, s *Session) {}

// dockerServiceOffer is drawn under the message that the Docker service
// is not running: the way to start it.
func (a *App) dockerServiceOffer(c *ui.Context, s *Session) {}
