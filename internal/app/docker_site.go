package app

import "finallyshell/locales"

// Websites for containers and applications: a site on the server's
// Caddy or Nginx proxying a domain to a port a container publishes.
// The App Store, the container menu and the Compose section call these.

// dockerSiteTarget is what a website is created for.
type dockerSiteTarget struct {
	Name      string // shown in the wizard: the application's or container's name
	Project   string // the Compose project, when it is one
	Container string // the container, when it is one
	Ports     []int  // the host TCP ports it publishes, the first the default upstream
	Domain    string // a domain filled in already, or ""
	WebSocket bool   // the application needs WebSocket proxying
}

// dockerSiteLink is a website on the server that proxies to a port of a
// target.
type dockerSiteLink struct {
	Server  string // "caddy" or "nginx"
	Domains []string
	Port    int
	HTTPS   bool
}

// openDockerSiteWizard opens the wizard creating a website for target.
func (a *App) openDockerSiteWizard(s *Session, target dockerSiteTarget) {
	a.notify(locales.DockerSiteSoon())
}

// dockerSitesFor lists the websites known on s that proxy to one of
// ports, from what the Caddy and Nginx pages read.
func (a *App) dockerSitesFor(s *Session, ports []int) []dockerSiteLink { return nil }
