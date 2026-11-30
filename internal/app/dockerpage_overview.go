package app

import "github.com/egoist/mygo/ui"

// The Overview section of the Docker tab: the engine's summary as a Docker panel's dashboard.

// dockerOverviewPage is the state of the section, kept in Session.docker.
type dockerOverviewPage struct{}

// dockerOverviewSection draws the section (placeholder of the batch skeleton).
func (a *App) dockerOverviewSection(c *ui.Context, s *Session) {
	dockerSectionTodo(c)
}

// refreshDockerOverview reads again what the section shows, on the refresh button.
func (a *App) refreshDockerOverview(s *Session) {}
