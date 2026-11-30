package monitor

import (
	"strings"
	"testing"
)

func TestDockerSettingsPatch(t *testing.T) {
	raw := `{"log-opts":{"compress":"true","max-size":"10m"},"exec-opts":["other=1"],"storage-driver":"overlay2"}`
	form, err := ParseDaemonSettings(raw)
	if err != nil {
		t.Fatal(err)
	}
	form.MaxFile, form.Cgroup = "3", "systemd"
	form.IPv6, form.IPv6CIDR = true, "fd12:3456::/64"
	form.Pools = "10.32.0.0/12 24"
	form.Insecure = "localhost:5000\n192.0.2.0/24"
	updated, err := WithDaemonSettings(raw, form)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{`"compress": "true"`, `"other=1"`, `"overlay2"`, `"native.cgroupdriver=systemd"`, `"size": 24`, `"max-file": "3"`} {
		if !strings.Contains(updated, value) {
			t.Errorf("missing %s in %s", value, updated)
		}
	}
	form.IPv6CIDR = "192.0.2.0/24"
	if _, err := WithDaemonSettings(raw, form); err == nil {
		t.Fatal("accepted IPv4 as an IPv6 subnet")
	}
}

func TestDockerSettingsCommands(t *testing.T) {
	cmd := DockerCmd{Tool: "docker"}
	script, err := cmd.ServiceScript("stop")
	if err != nil || !strings.Contains(script, "'docker.socket' 'docker.service'") {
		t.Fatalf("stop: %v %s", err, script)
	}
	if _, err := cmd.ServiceScript("stop; true"); err == nil {
		t.Fatal("accepted an invalid action")
	}
	if _, err := MirrorCheckScript([]string{"https://user@example.org"}); err == nil {
		t.Fatal("accepted credentials in a mirror URL")
	}
	if _, err := DockerInstallScript("official", "https://example.org/docker-ce?x=1"); err == nil {
		t.Fatal("accepted invalid mirror URL")
	}
	script, err = cmd.TrivyScanScript("alpine:3.22")
	if err != nil || !strings.Contains(script, "'aquasec/trivy:latest'") || strings.Contains(script, "target=/run/docker.sock") {
		t.Fatalf("trivy: %v %s", err, script)
	}
	var results []TrivyFinding
	results, err = ParseTrivyScan(`{"Results":[{"Target":"alpine","Vulnerabilities":[{"VulnerabilityID":"CVE-2","Severity":"LOW","PkgName":"lib"},{"VulnerabilityID":"CVE-1","Severity":"CRITICAL","PkgName":"lib","FixedVersion":"2"}]}]}`)
	if err != nil || len(results) != 2 || results[0].ID != "CVE-1" {
		t.Fatalf("results: %+v %v", results, err)
	}
	if _, err = ParseTrivyScan(`{}`); err == nil {
		t.Fatal("accepted an incomplete report")
	}
	findings, err := ParseDockerBaseline(`{"socket":["666","root","docker"],"members":"tester","args":["dockerd","-H","tcp://127.0.0.1:2375"],"config":{},"containers":[{"Name":"/sample","HostConfig":{"Privileged":true}}]}`)
	if err != nil || len(findings) < 4 {
		t.Fatalf("baseline: %+v %v", findings, err)
	}
}

func TestDockerSettingsParsersAndPackageCommands(t *testing.T) {
	status, err := ParseDockerSettingsStatus("manager=systemd\nActiveState=active\nsocket-boot=enabled\ncompose=5.8.1\ncompose-packaged=yes\nuninstallable=yes\nmirrors=yes\n")
	if err != nil || status.SocketBoot != "enabled" || status.Compose != "5.8.1" || !status.ComposePackaged || !status.Uninstallable || !status.Mirrors {
		t.Fatalf("status: %+v %v", status, err)
	}
	mirrors, err := ParseMirrorProbes(`{"url":"https://example.org","status":"ok","ms":25}`)
	if err != nil || len(mirrors) != 1 || mirrors[0].Millis != 25 {
		t.Fatalf("mirror result: %+v %v", mirrors, err)
	}
	cmd := DockerCmd{Tool: "docker"}
	for _, tc := range []struct{ method, token string }{{"distribution", "--only-upgrade"}, {"official", "sha256sum '-c'"}} {
		script, err := cmd.ComposeUpgradeScript(tc.method)
		if err != nil || !strings.Contains(script, tc.token) {
			t.Fatalf("upgrade %s: %s %v", tc.method, script, err)
		}
	}
	for _, remove := range []bool{false, true} {
		script, err := cmd.UninstallScript("fs-testbox-12", remove)
		if err != nil || !strings.Contains(script, "'fs-testbox-12'") || strings.Contains(script, "'--one-file-system'") != remove {
			t.Fatalf("uninstall: %s %v", script, err)
		}
	}
	if _, err := cmd.UninstallScript("somehost; true", false); err == nil {
		t.Fatal("accepted invalid hostname")
	}
	if script, err := (DockerCmd{Tool: "podman"}).ServiceScript("restart"); err != nil || !strings.Contains(script, "'podman.socket' 'podman.service'") {
		t.Fatalf("Podman: %s %v", script, err)
	}
}
