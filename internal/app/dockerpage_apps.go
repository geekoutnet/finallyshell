package app

import "github.com/egoist/mygo/ui"

// The App Store section of the Docker tab: the built-in catalog of applications (internal/appstore) and the ones installed on the server.

// dockerAppsPage is the state of the section, kept in Session.docker.
type dockerAppsPage struct{}

// dockerAppsSection draws the section (placeholder of the batch skeleton).
func (a *App) dockerAppsSection(c *ui.Context, s *Session) {
	dockerSectionTodo(c)
}

// refreshDockerApps reads again what the section shows, on the refresh button.
func (a *App) refreshDockerApps(s *Session) {}
