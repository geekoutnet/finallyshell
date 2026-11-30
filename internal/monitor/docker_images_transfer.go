package monitor

import "strings"

// ImageRegistryPath splits an explicit registry from a Docker image reference.
func ImageRegistryPath(ref string) (registry, repository string) {
	first, tail, ok := strings.Cut(ref, "/")
	if ok && (first == "localhost" || strings.ContainsAny(first, ".:") || strings.ToLower(first) != first) {
		return first, tail
	}
	return "", ref
}

// ImagePullReference qualifies a relative reference using the selected registry.
// An already qualified reference always names its own registry.
func ImagePullReference(registry, namespace, ref string) (string, error) {
	if !ValidImageReference(ref) {
		return "", ErrImageReference
	}
	if host, _ := ImageRegistryPath(ref); host != "" || registry == "" {
		return ref, nil
	}
	if !ValidDockerRegistry(registry) || registry != "localhost" && !strings.ContainsAny(registry, ".:") {
		return "", ErrImageReference
	}
	if namespace != "" && !strings.Contains(ref, "/") {
		if !imageComponent.MatchString(namespace) {
			return "", ErrImageReference
		}
		ref = namespace + "/" + ref
	}
	ref = registry + "/" + ref
	if !ValidImageReference(ref) {
		return "", ErrImageReference
	}
	return ref, nil
}

func ImagePushReference(registry, namespace, repository, tag string) (string, error) {
	if registry == "" || !imageComponent.MatchString(repository) || !imageTag.MatchString(tag) ||
		(namespace == "" && registry == "docker.io") || (namespace != "" && !imageComponent.MatchString(namespace)) {
		return "", ErrImageReference
	}
	return ImagePullReference(registry, namespace, repository+":"+tag)
}

// ImagePublish pushes an exact image ID. A pre-existing tag can be reused
// if it points at that image. Such a tag is never replaced or cleaned up.
func (c DockerCmd) ImagePublish(id, target string, clean bool) (string, error) {
	if !ValidImageID(id) || !ValidImageTag(target) {
		return "", ErrImageReference
	}
	inspect := c.imageIDLine(target)
	script := scriptHead + "expected=$(" + c.imageIDLine(id) + ") || exit $?\n" +
		"existing=$(" + inspect + " 2>/dev/null) || existing=\n" +
		"created=\n" +
		`if [ -z "$existing" ]; then` + "\n  " + c.Line("image", "tag", "--", id, target) + " || exit $?\n  created=1\n" +
		`elif [ "$existing" != "$expected" ]; then` + "\n" +
		"  printf '%s\\n' " + dockerQuote("Destination tag already refers to another image: "+target) + "\n  exit 1\nfi\n"
	if clean {
		script += c.imageCleanupTag(target, "created", "expected")
	}
	return script + imageChild(c.Line("image", "push", "--", target)) + "\n", nil
}

func ImageMirrorReference(ref, mirror string) (source, target string, err error) {
	tag, digest, valid := imageReference(ref)
	host, repo := ImageRegistryPath(ref)
	if !valid || digest != "" || host != "" && !dockerHubRegistry(host) || !ValidDockerRegistry(mirror) || dockerHubRegistry(mirror) {
		return "", "", ErrImageReference
	}
	if tag == "" {
		repo += ":latest"
	}
	if !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	source, err = ImagePullReference(mirror, "", repo)
	target = "docker.io/" + repo
	if err != nil || !ValidImageTag(target) {
		return "", "", ErrImageReference
	}
	return source, target, nil
}

func dockerHubRegistry(host string) bool {
	return strings.EqualFold(host, "docker.io") || strings.EqualFold(host, "index.docker.io") || strings.EqualFold(host, "registry-1.docker.io")
}

func (c DockerCmd) ImagePullMirror(ref, mirror, platform string) (string, error) {
	source, target, err := ImageMirrorReference(ref, mirror)
	if err != nil {
		return "", err
	}
	pull, err := c.ImagePull(source, platform, false)
	if err != nil {
		return "", err
	}
	inspect := c.imageIDLine(source)
	return scriptHead + "if " + inspect + " >/dev/null 2>&1; then\n  printf '%s\\n' " +
		dockerQuote("Mirror tag already exists locally: "+source) + "\n  exit 1\nfi\n" +
		"mirror_id=\n" + c.imageCleanupTag(source, "mirror_id", "mirror_id") +
		imageChild(strings.TrimSpace(strings.TrimPrefix(pull, scriptHead+"exec "))) + `
pull_status=$?
mirror_id=$(` + inspect + ` 2>/dev/null) || mirror_id=
[ "$pull_status" -eq 0 ] || exit "$pull_status"
[ -n "$mirror_id" ] || exit 1
` + c.Line("image", "tag", "--") + ` "$mirror_id" ` + dockerQuote(target) + "\n", nil
}

func (c DockerCmd) imageIDLine(ref string) string {
	return c.Line("image", "inspect", "--format", "{{.Id}}", "--", ref)
}

func (c DockerCmd) imageCleanupTag(ref, condition, id string) string {
	return `cleanup() {
  status=$?
  trap - EXIT
  if [ -n "$` + condition + `" ] && [ "$( ` + c.imageIDLine(ref) + ` 2>/dev/null)" = "$` + id + `" ]; then
    ` + c.Line("image", "rm", "--no-prune", "--", ref) + `
    result=$?
    if [ "$status" -eq 0 ]; then status=$result; fi
  fi
  exit "$status"
}
trap cleanup EXIT
`
}

// Wait in the shell so interruption can also stop the CLI and run cleanup.
func imageChild(command string) string {
	return command + ` </dev/null &
child=$!
trap 'kill -TERM "$child" 2>/dev/null; wait "$child" 2>/dev/null; exit 130' HUP INT TERM
wait "$child"`
}
