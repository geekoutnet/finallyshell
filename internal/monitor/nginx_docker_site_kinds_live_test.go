package monitor

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestNginxDockerSiteKindsLive(t *testing.T) {
	dial := nginxDockerLiveDial(t)
	box := dial()
	boxID := os.Getenv("FINALLYSHELL_NGINX_DOCKER_TESTBOX_ID")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	inspect := func() NginxDockerOverview {
		t.Helper()
		v, err := InspectNginxDocker(ctx, box.read)
		if err != nil || v.Code != "ok" || v.Binding == nil || !v.Binding.Running || v.Pending != "" {
			t.Fatalf("requires an already running isolated deployment: %s, %v", v.Code, err)
		}
		return v
	}
	initial := inspect()
	_, empty, _, err := RenderNginxDockerConfig(nil)
	if err != nil || initial.Binding.Revision != empty || len(initial.Sites) != 0 {
		t.Fatal("requires the known empty deployment from the update or lifecycle test")
	}
	var unique [16]byte
	if _, err := rand.Read(unique[:]); err != nil {
		t.Fatal(err)
	}
	fixture := fmt.Sprintf("site-kinds-%x", unique)
	deploy := initial.Binding.DeploymentID
	network := "finallyshell-nginx-" + deploy
	const volume = "finallyshell-nginx-site-data"
	const label = `{{index .Labels "io.finallyshell.nginx.deployment"}}`
	const staticMarker = "finallyshell-static-fixture"
	const proxyMarker = "finallyshell-proxy-fixture"
	const upstreamPort = 18090
	remote := func(stage string, args ...string) string {
		t.Helper()
		out, _, err := box.read(ctx, SystemCommand(args...))
		if err != nil {
			t.Fatalf("%s failed", stage)
		}
		return strings.TrimSpace(out)
	}
	nestedArgs := func(args []string) []string {
		return append([]string{"docker", "--config", "/dev/null", "--host", "unix:///var/run/docker.sock"}, args...)
	}
	docker := func(stage string, args ...string) string {
		t.Helper()
		return remote(stage, nestedArgs(args)...)
	}
	cleanup := func(stage string, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		// The original SSH transport is gone after a restart, and testing
		// may have closed the replacement before running this cleanup.
		if err := exec.CommandContext(ctx, "docker", append([]string{"exec", boxID}, nestedArgs(args)...)...).Run(); err != nil {
			t.Errorf("%s failed", stage)
		}
	}
	if got := docker("identify managed data volume", "volume", "inspect", "--format", `{{.Driver}} `+label, volume); got != "local "+deploy {
		t.Fatal("could not identify the deployment's data volume")
	}
	netID := docker("resolve managed bridge ID", "network", "inspect", "--format", `{{.Id}}`, network)
	if !nginxDockerHex(netID, 64) || docker("identify managed bridge", "network", "inspect", "--format", `{{.Driver}} `+label, netID) != "bridge "+deploy {
		t.Fatal("could not identify the deployment's private bridge")
	}
	gatewayAddress := func() string {
		t.Helper()
		return docker("read the managed bridge gateway", "network", "inspect", "--format", `{{range .IPAM.Config}}{{println .Gateway}}{{end}}`, netID)
	}
	gateway, err := netip.ParseAddr(gatewayAddress())
	if err != nil || !gateway.Is4() || !gateway.IsPrivate() {
		t.Fatal("requires a private IPv4 gateway for the managed bridge")
	}
	upstream := netip.AddrPortFrom(gateway, upstreamPort)
	for _, line := range strings.Split(boundLiveDocker(t, "port", boxID), "\n") {
		port, address, ok := strings.Cut(line, " -> ")
		addr, err := netip.ParseAddrPort(address)
		if !ok || err != nil || !addr.Addr().IsLoopback() || port == fmt.Sprintf("%d/tcp", upstreamPort) {
			t.Fatal("the outer testbox must publish only loopback ports and must not publish the fixture upstream")
		}
	}
	listeners := func() string {
		t.Helper()
		return remote("inspect the upstream listening address", "ss", "-Hlnt", "sport = :"+fmt.Sprint(upstreamPort))
	}
	if listeners() != "" {
		t.Fatal("the fixture upstream port is already in use")
	}
	release, ok := nginxDockerStableRelease(initial.Architecture)
	if !ok {
		t.Fatal("unknown test image")
	}
	staticArgs := func(script string) []string {
		return []string{"run", "--rm", "--pull=never", "--network", "none", "--entrypoint", "/bin/sh",
			"--mount", "type=volume,source=" + volume + ",target=/fixture,volume-nocopy", release.ImageID,
			"-ec", script, "site-fixture", fixture, staticMarker}
	}
	// Write once, using a networkless helper. The restarting upstream has no
	// data mount, so a successful static probe proves the file survived.
	docker("write the unique static marker", staticArgs(`mkdir -m 755 -- "/fixture/$1"; printf '%s' "$2" > "/fixture/$1/index.html"; chmod 644 "/fixture/$1/index.html"`)...)
	t.Cleanup(func() {
		cleanup("remove the unique static marker", staticArgs(`rm -- "/fixture/$1/index.html"; rmdir -- "/fixture/$1"`)...)
	})
	// A dynamically allocated container IP can change owners at daemon boot.
	// Listen instead on the verified bridge gateway inside the outer box's
	// network namespace, with neither a wildcard listener nor a published port.
	id := docker("start the synthetic upstream", "run", "--detach", "--pull=never", "--restart", "unless-stopped", "--network", "host",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--user", "101:101", "--read-only",
		"--tmpfs", "/tmp:rw,nodev,nosuid,noexec,uid=101,gid=101,mode=0700",
		"--tmpfs", "/var/cache/nginx:rw,nodev,nosuid,noexec,uid=101,gid=101,mode=0700",
		"--entrypoint", "/bin/sh", release.ImageID, "-ec", `
printf 'pid /tmp/site-fixture.pid; error_log stderr; events {} http { access_log off; server { listen %s; location / { return 200 "%s"; } } }\n' "$1" "$2" > /tmp/site-fixture.conf
exec /usr/sbin/nginx -c /tmp/site-fixture.conf -g 'daemon off;'`, "site-fixture", upstream.String(), proxyMarker)
	if !nginxDockerHex(id, 64) {
		t.Fatal("test upstream did not yield its full container ID")
	}
	t.Cleanup(func() {
		cleanup("remove the exact test upstream", "container", "rm", "-f", "--", id)
	})
	started := func(container string) time.Time {
		t.Helper()
		fields := strings.Fields(docker("inspect container startup", "container", "inspect", "--format", `{{.Id}} {{.State.Running}} {{.State.StartedAt}} {{.HostConfig.RestartPolicy.Name}}`, container))
		if len(fields) != 4 || fields[0] != container || fields[1] != "true" || fields[3] != "unless-stopped" {
			t.Fatal("the exact expected container is not running with its restart policy")
		}
		stamp, err := time.Parse(time.RFC3339Nano, fields[2])
		if err != nil || stamp.IsZero() {
			t.Fatal("invalid container start time")
		}
		return stamp
	}
	probe := func(ctx context.Context, address netip.AddrPort, host, path string) (string, string) {
		out, _, err := box.read(ctx, SystemCommand("curl", "--silent", "--max-time", "2", "--noproxy", "*",
			"--write-out", "\n%{http_code}", "--header", "Host: "+host, "http://"+address.String()+path))
		if err != nil {
			return "000", ""
		}
		i := strings.LastIndexByte(out, '\n')
		if i < 0 {
			return "000", ""
		}
		return out[i+1:], out[:i]
	}
	ready := func(stage string, address netip.AddrPort, host, path, marker string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			status, body := probe(ctx, address, host, path)
			if status == "200" {
				if body != marker {
					t.Fatalf("%s returned the wrong marker", stage)
				}
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("%s did not become ready (last HTTP status %s)", stage, status)
			case <-tick.C:
			}
		}
	}
	verifyUpstream := func() {
		t.Helper()
		ready("direct upstream probe", upstream, "upstream.test", "/", proxyMarker)
		if fields := strings.Fields(listeners()); len(fields) != 5 || fields[3] != upstream.String() {
			t.Fatal("upstream did not listen exclusively on the managed bridge gateway")
		}
	}
	verifyUpstream()
	upstreamBefore := started(id)
	apply := func(v NginxDockerOverview, action NginxDockerAction, sites []NginxDockerSite) NginxDockerOverview {
		t.Helper()
		var operation [16]byte
		if _, err := rand.Read(operation[:]); err != nil {
			t.Fatal(err)
		}
		b := v.Binding
		r, err := ExecuteNginxDocker(ctx, box.read, NginxDockerRequest{
			ID: fmt.Sprintf("%x", operation), Action: action, EngineID: b.EngineID, DeploymentID: b.DeploymentID,
			ContainerID: b.ContainerID, ImageID: b.ImageID, Revision: b.Revision, Running: b.Running,
			Generation: v.Generation, NotAfter: v.ServerTime + 60, Sites: sites,
		})
		if err != nil || r.State != "succeeded" {
			t.Fatalf("%s: %s/%s/%s, %v", action, r.State, r.Code, r.Phase, err)
		}
		return inspect()
	}
	sites := []NginxDockerSite{
		{ID: "static-fixture", Enabled: true, NginxManagedSite: NginxManagedSite{Names: []string{"static.test"},
			Routes: []NginxManagedRoute{{Path: "/", Kind: "static", Target: NginxDockerStaticRoot + "/" + fixture}}}},
		{ID: "proxy-fixture", Enabled: true, NginxManagedSite: NginxManagedSite{Names: []string{"proxy.test"},
			Routes: []NginxManagedRoute{{Path: "/", Kind: "proxy", Target: "http://" + upstream.String()}}}},
	}
	_, revision, health, err := RenderNginxDockerConfig(sites)
	if err != nil {
		t.Fatal(err)
	}
	configured := apply(initial, NginxDockerSites, sites)
	if configured.Binding.Revision != revision || configured.Generation != initial.Generation+1 {
		t.Fatal("the configured binding does not match the requested site revision")
	}
	checkSites := func() {
		t.Helper()
		for _, site := range []struct{ host, marker string }{{"static.test", staticMarker}, {"proxy.test", proxyMarker}} {
			status, body := probe(ctx, configured.Binding.Bind, site.host, "/")
			if status != "200" || body != site.marker {
				t.Fatalf("%s did not serve its expected marker (HTTP %s)", site.host, status)
			}
		}
	}
	checkSites()
	if os.Getenv("FINALLYSHELL_TEST_NGINX_DOCKER_TESTBOX_RESTART") == "1" {
		managedBefore := started(configured.Binding.ContainerID)
		outerStarted := func() time.Time {
			t.Helper()
			out := boundLiveDocker(t, "inspect", "--format", `{{.State.StartedAt}}`, boxID)
			stamp, err := time.Parse(time.RFC3339Nano, out)
			if err != nil || stamp.IsZero() {
				t.Fatal("invalid outer testbox start time")
			}
			return stamp
		}
		before := outerStarted()
		// Restart only the exact verified outer container, never the host engine.
		if err := exec.CommandContext(ctx, "docker", "restart", "--time", "15", boxID).Run(); err != nil {
			t.Fatalf("could not restart the selected testbox: %v", err)
		}
		boot := outerStarted()
		if !boot.After(before) {
			t.Fatal("the exact testbox did not start a new execution")
		}
		if err := exec.CommandContext(ctx, "docker", "exec", boxID, "sh", "-ec", `
for attempt in $(seq 1 25); do
    if systemctl is-active --quiet ssh.service && systemctl is-active --quiet docker.service; then exit 0; fi
    sleep 1
done
exit 1`).Run(); err != nil {
			t.Fatal("SSH and the nested Docker daemon did not come back after the testbox restart")
		}
		box = dial()
		if gatewayAddress() != gateway.String() {
			t.Fatal("the same managed bridge did not restore its gateway")
		}
		verifyUpstream()
		ready("managed health probe", configured.Binding.Bind, NginxDockerHealthHost, NginxDockerHealthPath, health)
		after := inspect()
		if *after.Binding != *configured.Binding || after.Generation != configured.Generation {
			t.Fatal("testbox restart did not restore the same running binding and revision")
		}
		upstreamAfter, managedAfter := started(id), started(after.Binding.ContainerID)
		if !upstreamAfter.After(upstreamBefore) || !managedAfter.After(managedBefore) || upstreamAfter.Before(boot) || managedAfter.Before(boot) {
			t.Fatal("the exact upstream and managed containers did not both start under the new outer execution")
		}
		checkSites()
		t.Logf("outer boot %s; same upstream started %s at %s; same managed container started %s; generation %d unchanged; static and proxy HTTP 200",
			boot.Format(time.RFC3339Nano), upstreamAfter.Format(time.RFC3339Nano), upstream, managedAfter.Format(time.RFC3339Nano), after.Generation)
		configured = after
	}
	restored := apply(configured, NginxDockerRollback, nil)
	if restored.Binding.DeploymentID != deploy || restored.Binding.Revision != empty || len(restored.Sites) != 0 || restored.Generation != configured.Generation+1 {
		t.Fatal("rollback did not restore the original empty config")
	}
}
