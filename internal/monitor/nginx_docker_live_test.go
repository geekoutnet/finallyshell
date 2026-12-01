package monitor

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func nginxDockerLiveDial(t *testing.T) func() liveSystem {
	t.Helper()
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" || os.Getenv("FINALLYSHELL_TEST_NGINX_DOCKER") != "1" {
		t.Skip("requires a dedicated managed nginx testbox and mutation opt-in")
	}
	name, id := os.Getenv("TESTBOX_NAME"), os.Getenv("FINALLYSHELL_NGINX_DOCKER_TESTBOX_ID")
	if !regexp.MustCompile(`^fs-testbox-[0-9]+$`).MatchString(name) || !nginxDockerHex(id, 64) {
		t.Fatal("requires an explicitly identified testbox clone")
	}
	endpoint := os.Getenv("DOCKER_HOST")
	if os.Getenv("DOCKER_CONTEXT") != "" || endpoint == "" {
		endpoint = boundLiveDocker(t, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	}
	if !(strings.HasPrefix(endpoint, "unix:///") || strings.HasPrefix(endpoint, "npipe:////./pipe/")) ||
		boundLiveDocker(t, "info", "--format", "{{.OSType}}") != "linux" {
		t.Fatal("requires the local Linux Docker engine")
	}
	if got := boundLiveDocker(t, "inspect", "--format", "{{.Id}} {{.Name}} {{.Config.Hostname}} {{.State.Running}} {{json .Mounts}}", id); got != id+" /"+name+" "+name+" true []" {
		t.Fatal("requires the exact running clone without host mounts")
	}
	login, address, valid := strings.Cut(os.Getenv("FINALLYSHELL_TEST_SSH"), "@")
	user, secret, _ := strings.Cut(login, ":")
	addr, err := netip.ParseAddrPort(address)
	if !valid || user != "root" || secret == "" || err != nil || addr.Addr().String() != "127.0.0.1" ||
		boundLiveDocker(t, "port", id, "22/tcp") != address {
		t.Fatal("requires root on the selected testbox's loopback SSH mapping")
	}
	fp := strings.Fields(boundLiveDocker(t, "exec", id, "ssh-keygen", "-lf", "/etc/ssh/ssh_host_ed25519_key.pub", "-E", "sha256"))
	if len(fp) < 2 || !nginxStartupFingerprint(fp[1]) {
		t.Fatal("could not read the testbox host key fingerprint")
	}
	return func() liveSystem {
		client, err := dialNginxFixtureSSH(address, &ssh.ClientConfig{User: user, Auth: []ssh.AuthMethod{ssh.Password(secret)},
			HostKeyAlgorithms: []string{ssh.KeyAlgoED25519}, HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
				if ssh.FingerprintSHA256(key) != fp[1] {
					return fmt.Errorf("unexpected testbox host key")
				}
				return nil
			}}, 5*time.Second, 2*time.Minute)
		if err != nil {
			t.Fatal("could not authenticate the isolated SSH transport")
		}
		t.Cleanup(func() { client.Close() })
		box := liveSystem{client: client}
		if got := box.command(t, false, "hostname"); strings.TrimSpace(got) != name {
			t.Fatal("SSH did not reach the selected testbox")
		}
		return box
	}
}

func TestNginxDockerLifecycleLive(t *testing.T) {
	dial := nginxDockerLiveDial(t)
	box, observe := dial(), dial()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	inspect := func() NginxDockerOverview {
		t.Helper()
		v, err := InspectNginxDocker(ctx, observe.read)
		if err != nil {
			t.Fatalf("inspect through SSH: %v", err)
		}
		return v
	}
	initial := inspect()
	if initial.Code != "not_installed" || initial.Architecture != "amd64" {
		t.Fatalf("requires a fresh amd64 testbox: %s", initial.Code)
	}
	image, _ := nginxDockerStableRelease(initial.Architecture)
	outside := func(addr string) string {
		t.Helper()
		id := strings.TrimSpace(observe.command(t, false, "docker", "run", "--detach", "--pull=never", "--publish", addr+":80", image.ImageID))
		if !nginxDockerHex(id, 64) {
			t.Fatal("external fixture did not yield its full container ID")
		}
		t.Cleanup(func() { observe.command(t, false, "docker", "rm", "-f", id) })
		return id
	}
	newID := func() string {
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprintf("%x", b)
	}
	request := func(v NginxDockerOverview, kind NginxDockerAction) NginxDockerRequest {
		id := newID()
		r := NginxDockerRequest{ID: id, Action: kind, EngineID: v.EngineID, Generation: v.Generation, NotAfter: v.ServerTime + 60}
		if b := v.Binding; b != nil {
			r.DeploymentID, r.ContainerID, r.ImageID, r.Revision, r.Running = b.DeploymentID, b.ContainerID, b.ImageID, b.Revision, b.Running
		} else {
			r.DeploymentID = id
		}
		if kind == NginxDockerInstall || kind == NginxDockerUpdate {
			r.Version, r.Architecture = image.Version, image.Architecture
		}
		return r
	}
	apply := func(r NginxDockerRequest, state, code string) NginxDockerReceipt {
		t.Helper()
		receipt, err := ExecuteNginxDocker(ctx, box.read, r)
		if err != nil || receipt.State != state || receipt.Code != code {
			t.Fatalf("%s: got state %q, code %q, phase %q, error %v", r.Action, receipt.State, receipt.Code, receipt.Phase, err)
		}
		return receipt
	}
	externalID := outside("127.0.0.2:18080")
	external := func() string {
		t.Helper()
		return observe.command(t, false, "docker", "inspect", "--format", "{{.Id}} {{.State.Running}} {{.State.StartedAt}} {{json .NetworkSettings.Ports}}", externalID)
	}
	before := external()
	apply(request(initial, NginxDockerInstall), "failed", "conflict")
	if external() != before || inspect().Code != "not_installed" {
		t.Fatal("conflicting install changed the external Nginx or claimed the engine")
	}
	install := request(inspect(), NginxDockerInstall)
	install.Bind = netip.MustParseAddrPort("127.0.0.1:18081")
	apply(install, "succeeded", "ok")
	bound := inspect()
	if bound.Binding == nil || !bound.Binding.Running || bound.Binding.Bind != install.Bind || bound.Binding.ImageID != image.ImageID {
		t.Fatalf("install did not establish the expected deployment: %s", bound.Code)
	}
	stale := request(bound, NginxDockerRestart)
	stop := request(bound, NginxDockerStop)
	apply(stop, "succeeded", "ok")
	apply(stale, "failed", "stale")
	stopped := inspect()
	if stopped.Binding == nil || stopped.Binding.Running || stopped.Binding.ContainerID != bound.Binding.ContainerID {
		t.Fatal("stop did not preserve the original container in stopped state")
	}
	apply(request(stopped, NginxDockerStart), "succeeded", "ok")
	started := inspect()
	if started.Binding == nil || !started.Binding.Running || started.Binding.ContainerID != bound.Binding.ContainerID {
		t.Fatal("start did not restart the exact stopped container")
	}

	change := request(started, NginxDockerSites)
	change.Sites = []NginxDockerSite{{ID: "docs", Enabled: true, NginxManagedSite: NginxManagedSite{
		Names: []string{"docs.example.invalid"}, Routes: []NginxManagedRoute{{Path: "/", Kind: "redirect", Target: "https://example.invalid/next"}},
	}}}
	// The remote command finishes, but the client loses its terminal reply.
	// Use a fresh transport to read the exact receipt, never execute again.
	_, err := ExecuteNginxDocker(ctx, func(ctx context.Context, script string) (string, string, error) {
		if _, _, err := box.read(ctx, script); err != nil {
			return "", "", err
		}
		box.client.Close()
		return "", "", context.Canceled
	}, change)
	if err == nil {
		t.Fatal("discarded response reported success")
	}
	digest, err := NginxDockerRequestDigest(change)
	if err != nil {
		t.Fatal(err)
	}
	box = dial()
	r, err := ReadNginxDockerReceipt(ctx, box.read, change.EngineID, change.ID, fmt.Sprintf("%x", digest))
	if err != nil || r.State != "succeeded" || r.Code != "ok" {
		t.Fatalf("lost reply did not reconcile: %s/%s/%s, %v", r.State, r.Code, r.Phase, err)
	}
	changed := inspect()
	if changed.Binding == nil || changed.Binding.ContainerID == bound.Binding.ContainerID || changed.Binding.Revision == bound.Binding.Revision || !changed.CanRollback {
		t.Fatal("site edit did not switch to an independently verified revision")
	}
	if got := observe.command(t, false, "curl", "--silent", "--show-error", "--max-time", "5", "--output", "/dev/null", "--write-out", "%{http_code} %{redirect_url}", "--header", "Host: docs.example.invalid", "http://127.0.0.1:18081/"); got != "301 https://example.invalid/next" {
		t.Fatalf("new site did not produce the expected HTTP response: %q", got)
	}
	apply(request(changed, NginxDockerRollback), "succeeded", "ok")
	restored := inspect()
	if restored.Binding == nil || restored.Binding.ImageID != bound.Binding.ImageID || restored.Binding.Revision != bound.Binding.Revision || !restored.Binding.Running {
		t.Fatal("rollback did not restore the prior image and config revision")
	}
	if external() != before {
		t.Fatal("managed lifecycle changed the external Nginx")
	}
}

func TestNginxDockerLogsLive(t *testing.T) {
	box := nginxDockerLiveDial(t)()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	v, err := InspectNginxDocker(ctx, box.read)
	if err != nil || v.Binding == nil || !v.Binding.Running {
		t.Fatal("requires the running deployment created by the lifecycle or update test")
	}
	if _, err := ReadNginxDockerLogs(ctx, box.read, *v.Binding, v.Generation+1); err == nil {
		t.Fatal("logs accepted a different generation")
	}
	text, err := ReadNginxDockerLogs(ctx, box.read, *v.Binding, v.Generation)
	if err != nil || !strings.Contains(text, NginxDockerHealthPath) {
		t.Fatalf("verified container logs did not include the health probe: %v", err)
	}
}

func TestNginxDockerUpdateLive(t *testing.T) {
	box := nginxDockerLiveDial(t)()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	newID := func() string {
		var id [16]byte
		_, _ = rand.Read(id[:])
		return fmt.Sprintf("%x", id)
	}
	inspect := func() NginxDockerOverview {
		t.Helper()
		v, err := InspectNginxDocker(ctx, box.read)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	initial := inspect()
	if initial.Code != "not_installed" || initial.Architecture != "amd64" {
		t.Fatal("requires a separate, fresh amd64 testbox")
	}
	id := newID()
	install := NginxDockerRequest{ID: id, DeploymentID: id, EngineID: initial.EngineID, Generation: initial.Generation,
		NotAfter: initial.ServerTime + 60, Action: NginxDockerInstall,
		Architecture: initial.Architecture, Version: NginxDockerStableVersion}
	expired := install
	expired.ID = newID()
	expired.DeploymentID, expired.NotAfter = expired.ID, initial.ServerTime-1
	if r, err := ExecuteNginxDocker(ctx, box.read, expired); err != nil || r.State != "failed" || r.Code != "stale" {
		t.Fatalf("expired confirmation was not rejected: %s/%s, %v", r.State, r.Code, err)
	}
	if got := inspect(); got.Code != "not_installed" || got.Generation != initial.Generation {
		t.Fatal("expired confirmation changed the deployment or generation")
	}
	body, err := install.payload()
	if err != nil {
		t.Fatal(err)
	}
	// Seed the same production runner with the previous official test release;
	// the application never exposes this fixture-only release override.
	var old nginxDockerPayload
	if err := json.Unmarshal(body, &old); err != nil {
		t.Fatal(err)
	}
	old.Release = &nginxDockerRelease{Version: "1.30.7", Architecture: "amd64",
		Manifest: "sha256:4d1d4ce08432dc7dfe4af762cb224ce6b5273ae878f41e020ea2425d02ea91a4",
		ImageID:  "sha256:d5f49e5ab196322ceaca86fd802279f6ace122b19c43fa67d80b029f23936f53"}
	body, err = json.Marshal(old)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := nginxDockerResult(ctx, box.read, install.EngineID, id, fmt.Sprintf("%x", sha256.Sum256(body)), "execute", base64.StdEncoding.EncodeToString(body))
	if err != nil || receipt.State != "succeeded" {
		t.Fatalf("seed prior release: %s/%s/%s, %v", receipt.State, receipt.Code, receipt.Phase, err)
	}
	perform := func(v NginxDockerOverview, action NginxDockerAction) NginxDockerOverview {
		t.Helper()
		if v.Binding == nil {
			t.Fatalf("%s has no active binding: %s", action, v.Code)
		}
		b := v.Binding
		r := NginxDockerRequest{ID: newID(), Action: action, EngineID: v.EngineID, DeploymentID: b.DeploymentID,
			ContainerID: b.ContainerID, ImageID: b.ImageID, Revision: b.Revision, Running: b.Running,
			Generation: v.Generation, NotAfter: v.ServerTime + 60}
		if action == NginxDockerUpdate {
			r.Architecture, r.Version = v.Architecture, NginxDockerStableVersion
		}
		receipt, err := ExecuteNginxDocker(ctx, box.read, r)
		if err != nil || receipt.State != "succeeded" {
			t.Fatalf("%s failed: %s/%s/%s, %v", action, receipt.State, receipt.Code, receipt.Phase, err)
		}
		return inspect()
	}
	original := inspect()
	if original.Binding == nil || original.Binding.ImageID != old.Release.ImageID {
		t.Fatal("prior release was not active")
	}
	stopped := perform(original, NginxDockerStop)
	updated := perform(stopped, NginxDockerUpdate)
	current, _ := nginxDockerStableRelease("amd64")
	if updated.Binding == nil || updated.Binding.Running || updated.Binding.ImageID != current.ImageID ||
		updated.Binding.Revision != original.Binding.Revision || updated.Binding.ContainerID == original.Binding.ContainerID || !updated.CanRollback {
		t.Fatal("image update did not preserve the old stop state and config")
	}
	started := perform(updated, NginxDockerStart)
	restarted := perform(started, NginxDockerRestart)
	if restarted.Binding == nil || !restarted.Binding.Running || restarted.Binding.ContainerID != updated.Binding.ContainerID {
		t.Fatal("restart did not target the exact new container")
	}
	restored := perform(restarted, NginxDockerRollback)
	if restored.Binding == nil || !restored.Binding.Running || restored.Binding.ImageID != old.Release.ImageID {
		t.Fatal("rollback did not preserve the running state on the prior release")
	}

	// Restart only the verified testbox's nested daemon, never the host engine.
	box.command(t, false, "systemctl", "restart", "docker.service")
	_, revision, health, err := RenderNginxDockerConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + restored.Binding.Bind.String() + NginxDockerHealthPath
	got := box.command(t, false, "curl", "--fail", "--silent", "--show-error", "--max-time", "3",
		"--retry", "10", "--retry-connrefused", "--retry-delay", "1", "--retry-max-time", "20",
		"--header", "Host: "+NginxDockerHealthHost, url)
	if got != health {
		t.Fatal("daemon restart did not restore the expected HTTP response")
	}
	after := inspect()
	if after.Binding == nil || *after.Binding != *restored.Binding || after.Binding.Revision != revision || after.Generation != restored.Generation {
		t.Fatal("daemon restart changed the verified deployment or lost its revision")
	}
}
