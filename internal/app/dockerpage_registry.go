package app

import "github.com/egoist/mygo/ui"

// The Registries section of the Docker tab: the registries the engine logs in to.

// dockerRegistryPage is the state of the section, kept in Session.docker.
type dockerRegistryPage struct{}

// dockerRegistrySection draws the section (placeholder of the batch skeleton).
func (a *App) dockerRegistrySection(c *ui.Context, s *Session) {
	dockerSectionTodo(c)
}

// refreshDockerRegistry reads again what the section shows, on the refresh button.
func (a *App) refreshDockerRegistry(s *Session) {}
