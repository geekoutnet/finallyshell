package monitor

import (
	"strings"
	"testing"
)

func TestDockerImageTransferCommands(t *testing.T) {
	cmd := DockerCmd{Tool: "docker"}
	for _, tc := range []struct{ registry, namespace, ref, want string }{
		{"registry.example", "team", "cache:v1", "registry.example/team/cache:v1"},
		{"registry.example", "team", "other/cache:v1", "registry.example/other/cache:v1"},
		{"registry.example", "team", "remote.example/cache:v1", "remote.example/cache:v1"},
		{"docker.io", "", "cache", "docker.io/cache"},
		{"bad;arg", "", "cache", ""},
		{"registry.example", "../ops", "cache", ""},
	} {
		got, err := ImagePullReference(tc.registry, tc.namespace, tc.ref)
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("pull %+v: %q, %v", tc, got, err)
		}
	}
	target, err := ImagePushReference("registry.example:5000", "team", "demo", "v2")
	if err != nil || target != "registry.example:5000/team/demo:v2" {
		t.Fatal(target, err)
	}
	for _, fields := range [][4]string{{"docker.io", "", "demo", "v1"}, {"docker.io", "team", "a/b", "v1"}, {"docker.io", "team", "demo", "bad tag"}} {
		if _, err := ImagePushReference(fields[0], fields[1], fields[2], fields[3]); err == nil {
			t.Errorf("accepted %v", fields)
		}
	}
	for _, clean := range []bool{false, true} {
		publish, err := cmd.ImagePublish("abcdef123456", target, clean)
		if err != nil || !strings.Contains(publish, cmd.Line("image", "tag", "--", "abcdef123456", target)) ||
			!strings.Contains(publish, cmd.Line("image", "push", "--", target)) ||
			strings.Contains(publish, "'rm' '--no-prune'") != clean {
			t.Fatal(publish, err)
		}
		checkSyntax(t, publish)
	}
	source, original, err := ImageMirrorReference("nginx", "mirror.example:5000")
	if err != nil || source != "mirror.example:5000/library/nginx:latest" || original != "docker.io/library/nginx:latest" {
		t.Fatal(source, original, err)
	}
	script, err := cmd.ImagePullMirror("nginx", "mirror.example:5000", "linux/arm64")
	if err != nil || !strings.Contains(script, cmd.Line("image", "pull", "--platform", "linux/arm64", "--", source)) ||
		!strings.Contains(script, cmd.Line("image", "rm", "--no-prune", "--", source)) || !strings.Contains(script, dockerQuote(original)) {
		t.Fatal(script, err)
	}
	checkSyntax(t, script)
	for _, ref := range []string{"registry.example/team/demo:v2", "nginx@sha256:" + strings.Repeat("a", 64), "--help"} {
		if _, _, err := ImageMirrorReference(ref, "mirror.example"); err == nil {
			t.Errorf("mirror accepted %q", ref)
		}
	}
	if _, _, err := ImageMirrorReference("nginx", "index.docker.io"); err == nil {
		t.Fatal("mirror aliases must not resolve to the original registry")
	}
}

func TestDockerInlineBuildAndRegistryInput(t *testing.T) {
	cmd := DockerCmd{Tool: "docker"}
	const content = "FROM scratch\r\nLABEL fslive=unique\r\n"
	for _, path := range []string{"", "/tmp/my project's context"} {
		input, err := cmd.ImageBuildContent(ImageBuild{Context: path, Tags: []string{"test:build"}}, content)
		if err != nil || strings.Contains(input.Script(), "fslive=unique") || strings.Contains(input.input, "\r") || !strings.Contains(input.Script(), `cat > "$temp/Dockerfile"`) {
			t.Fatal(input.Script(), err)
		}
		if path != "" && !strings.Contains(input.Script(), dockerQuote(path)) {
			t.Fatal("context path was not quoted")
		}
		checkSyntax(t, input.Script())
	}
	if _, err := cmd.ImageBuildContent(ImageBuild{Context: "relative"}, content); err == nil {
		t.Fatal("accepted relative context")
	}
	if _, err := cmd.VolumeCreate("a", "local", "", ""); err == nil {
		t.Fatal("accepted a one-character volume name")
	}
	input, err := cmd.RegistryTest("registry.example", "reader", "synthetic value")
	if err != nil || !input.private || input.input != "synthetic value\n" || strings.Contains(input.Script(), "synthetic value") || !strings.Contains(input.Script(), `docker '--config' "$config" 'login'`) {
		t.Fatal("credential test did not isolate the private input")
	}
	checkSyntax(t, input.Script())
	rows, err := ParseDockerRegistries(`{"registries":["https://index.docker.io/v1/","docker.io"],"users":{"https://index.docker.io/v1/":"reader"}}`)
	if err != nil || len(rows.Registries) != 1 || rows.Users["docker.io"] != "reader" || len(rows.Users) != 1 {
		t.Fatal(rows, err)
	}
}
