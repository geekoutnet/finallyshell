package app

import (
	"context"
	"slices"
	"strings"
	"time"

	"finallyshell/internal/monitor"
	"finallyshell/locales"

	"golang.org/x/crypto/ssh"
)

type dockerSiteEngineCheck struct {
	client     *ssh.Client
	connection context.Context
	cmd        monitor.DockerCmd
	snapshot   time.Time
	checked    time.Time
	result     string
}

// The read is shared by every site action on this connection and engine
// snapshot. A confirmation requests a fresh read before handing off to an editor.
func (a *App) dockerSiteEngine(s *Session, confirmed func(string)) string {
	if s == nil || !systemReady(s, s.client) || resourceContext(s).Err() != nil {
		return locales.DockerUnavailable()
	}
	state := &s.overview.docker
	target := resourceTarget(s)
	if !target.available() || state.err != nil {
		if confirmed == nil && state.loading && state.client == s.client && state.connection == s.ctx {
			return locales.DockerSiteEngineChecking()
		}
		return locales.DockerSiteEngineUnknown()
	}
	cmd := monitor.CmdOf(&state.d)
	if check := s.dockerSiteEngine; confirmed == nil && check != nil && check.client == s.client &&
		check.connection == s.ctx && check.cmd == cmd && check.snapshot == state.at {
		if check.checked.IsZero() {
			return locales.DockerSiteEngineChecking()
		}
		if time.Since(check.checked) < dockerStale {
			return dockerSiteEngineReason(check.result)
		}
	}
	check := &dockerSiteEngineCheck{client: s.client, connection: s.ctx, cmd: cmd, snapshot: state.at}
	s.dockerSiteEngine = check
	run := a.dockerExec(s, monitor.RunDockerProgress, nil, false).command
	ctx, cancel := context.WithTimeout(resourceContext(s), dockerTimeout)
	go func() {
		defer cancel()
		out, err := run(ctx, check.client, cmd.LocalEngine(), nil)
		result := ""
		if err == nil && ctx.Err() == nil {
			result = strings.TrimSpace(out)
		}
		a.post(func() {
			if s.dockerSiteEngine != check || s.ctx != check.connection || !target.available() || state.err != nil ||
				resourceContext(s).Err() != nil || !slices.Contains(a.sessions, s) || check.cmd != monitor.CmdOf(&state.d) || check.snapshot != state.at {
				if confirmed != nil {
					confirmed(locales.DockerSiteEngineUnknown())
				}
				return
			}
			check.result, check.checked = result, time.Now()
			if confirmed != nil {
				confirmed(dockerSiteEngineReason(result))
			}
		})
	}()
	return locales.DockerSiteEngineChecking()
}

func dockerSiteEngineReason(result string) string {
	switch result {
	case "local":
		return ""
	case "remote":
		return locales.DockerSiteEngineRemote()
	default:
		return locales.DockerSiteEngineUnknown()
	}
}
