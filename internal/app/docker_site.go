package app

import "finallyshell/internal/monitor"

// Websites for containers and applications: a site on the server's
// Caddy or Nginx proxying a domain to a port a container publishes.
// The App Store, the container menu and the Compose section call these.

// dockerSiteTarget is what a website is created for. Pass the container or
// project identity when known so the wizard can check its port bindings.
type dockerSiteTarget struct {
	Name          string // shown in the wizard: the application's or container's name
	Project       string // the Compose project, when it is one
	Directory     string // the application project directory when known
	Container     string // the container, when it is one
	Ports         []int  // the host TCP ports it publishes, the first the default upstream
	Domain        string // a domain filled in already, or ""
	WebSocket     bool   // the application needs WebSocket proxying
	ClientMaxBody string // optional Nginx upload limit, such as 10G
}

func (target dockerSiteTarget) matchesAppContainer(ct *monitor.Container) bool {
	return ct.Project == target.Project && ct.Status == "running" && !ct.Paused &&
		(ct.ComposeDir == "" || ct.ComposeDir == target.Directory)
}

// dockerSiteLink is a website on the server that proxies to a port of a
// target.
type dockerSiteLink struct {
	Server  string // "caddy" or "nginx"
	Domains []string
	Port    int
	HTTPS   bool
	rowID   string
}
