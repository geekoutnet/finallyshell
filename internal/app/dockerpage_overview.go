package app

import (
	"finallyshell/internal/monitor"

	"github.com/egoist/mygo/ui"
)

// The Overview section of the Docker tab: the engine's summary as a Docker panel's dashboard.

// dockerOverviewPage is the state of the section, kept in Session.docker.
type dockerOverviewPage struct{}

// dockerOverviewSection draws the section (placeholder of the batch skeleton).
func (a *App) dockerOverviewSection(c *ui.Context, s *Session) {
	dockerSectionTodo(c)
}

// refreshDockerOverview reads again what the section shows, on the refresh button.
func (a *App) refreshDockerOverview(s *Session) {}

// dockerGPU is the GPUs of s's Docker host as last read, starting a read
// when there is none (nil until it is read). The App Store's install
// form asks it whether to offer the GPU.
func (a *App) dockerGPU(s *Session) *monitor.GPUState { return nil }
