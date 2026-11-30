package app

// Calls between the Docker tab's sections.

// dockerRunImage shows the containers section with the new-container
// form open on image ref (an image's "Run container" item).
func (a *App) dockerRunImage(s *Session, ref string) {
	a.openDockerPage(s, dockerSecContainers)
	a.openCtrForm(dockerTarget{session: s, client: s.client}, nil, false, ref)
}
