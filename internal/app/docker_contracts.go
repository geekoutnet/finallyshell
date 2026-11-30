package app

import (
	"finallyshell/internal/monitor"
	"finallyshell/locales"
)

// Calls between the Docker tab's sections.

// dockerRunImage shows the containers section with the new-container
// form open on image ref (an image's "Run container" item).
func (a *App) dockerRunImage(s *Session, ref string) {
	a.openDockerPage(s, dockerSecContainers)
	form := &ctrForm{title: locales.DockerCtrNew(), config: monitor.CtrConfig{Image: ref, Pull: !monitor.ValidImageID(ref), Restart: "unless-stopped"}}
	a.setCtrModal(&ctrModal{target: dockerTarget{session: s, client: s.client}, form: form})
}
