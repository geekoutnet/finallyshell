package monitor

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestCtrParseRun(t *testing.T) {
	text := "docker run -dit --name=web -p8080:80 -p '[::1]:4443:443/tcp' \\\r\n -e 'GREETING=hello $world' --memory-reservation 32m --pull=always -v 'data:/data:ro' alpine sh -c 'echo ok; exit 0'"
	form, err := ParseCtrRun(text)
	if err != nil || form.Name != "web" || form.Restart != "unless-stopped" || !form.TTY || !form.Stdin || !form.PullAlways ||
		len(form.Ports) != 2 || form.Ports[0].IP != "127.0.0.1" || form.Ports[1].IP != "::1" || !form.Mounts[0].ReadOnly ||
		!slices.Equal(form.Command, []string{"sh", "-c", "echo ok; exit 0"}) || form.Env[0] != "GREETING=hello $world" {
		t.Fatalf("import: %+v, %v", form, err)
	}
	for _, text := range []string{"docker run --unknown alpine", "docker run alpine; echo bad", "docker run alpine $(uname)", "docker run alpine \"$HOST\"", "docker run alpine\ntrue", `docker run alpine 'unterminated`} {
		if _, err := ParseCtrRun(text); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
	if form, err := ParseCtrRun(`podman run --rm alpine ""`); err != nil || form.Restart != "no" || !slices.Equal(form.Command, []string{""}) {
		t.Fatalf("auto-remove import: %+v, %v", form, err)
	}
}

func TestCtrGPURequestPreservation(t *testing.T) {
	ct := Container{Name: "gpu", Inspect: json.RawMessage(`{"Config":{"Image":"alpine"},"HostConfig":{"DeviceRequests":[{"Count":-1,"Capabilities":[["gpu"]]},{"Driver":"cdi","DeviceIDs":["vendor.com/gpu=other"]}]}}`)}
	raw, err := ctrInspectOf(&ct)
	if err != nil {
		t.Fatal(err)
	}
	old := ctrConfigOf(&ct, raw)
	if old.GPUs != "all" {
		t.Fatalf("detected GPUs: %q", old.GPUs)
	}
	next := old
	next.GPUs = "2"
	ctrEditHost(&raw, old, next)
	requests := ctrGet[[]ctrFields](raw.HostConfig, "DeviceRequests")
	if len(requests) != 2 || ctrGet[string](requests[0], "Driver") != "cdi" || ctrGet[int](requests[1], "Count") != 2 {
		t.Fatalf("device requests: %+v", requests)
	}
}

func TestCtrListenerAndGroup(t *testing.T) {
	listeners := "tcp LISTEN 0 100 127.0.0.1:8080 0.0.0.0:*\nudp UNCONN 0 0 0.0.0.0:8080 0.0.0.0:*\ntcp LISTEN 0 100 [2001:db8::2]:8080 [::]:*\n"
	ports := []CtrPort{{IP: "127.0.0.1", Host: "8080", Container: "80", Protocol: "tcp+udp"}}
	own := []PortBinding{{HostIP: "127.0.0.1", HostPort: 8080, Proto: "tcp"}}
	if got := CtrPortConflicts(listeners, ports, own); !slices.Equal(got, []string{"8080/udp"}) {
		t.Fatalf("conflicts: %v", got)
	}
	cmd := DockerCmd{Tool: "docker"}
	start, err := cmd.CtrGroupScript([]string{"db", "web"}, 30, true)
	if err != nil || strings.Index(start, "'start' '--' 'db'") >= strings.Index(start, "'start' '--' 'web'") || !strings.Contains(start, "sleep '30'") {
		t.Fatalf("start: %v %s", err, start)
	}
	stop, err := cmd.CtrGroupScript([]string{"db", "web"}, 0, false)
	if err != nil || strings.Index(stop, "'stop' '--' 'web'") >= strings.Index(stop, "'stop' '--' 'db'") {
		t.Fatalf("stop: %v %s", err, stop)
	}
	if script, err := cmd.ExecSelectedShell("web", "bash", true); err != nil || script != "docker 'exec' '-it' '-u' '0' 'web' 'bash'" {
		t.Fatalf("shell: %s %v", script, err)
	}
	if _, err := cmd.NetworkConnect("network", "demo", "", "", "127.0.0.1"); err == nil {
		t.Fatal("accepted IPv4 for --ip6")
	}
}

func TestCtrBackupInputs(t *testing.T) {
	mount := Mount{Type: "bind", Source: "/srv/team's data", Destination: "/data"}
	dir := "/var/backups/team's data"
	cmd := DockerCmd{Tool: "docker"}
	script, err := cmd.CtrBackupCreate("container", dir, []Mount{mount}, true)
	if err != nil || !strings.Contains(script, `'mkdir'`) && !strings.Contains(script, `mkdir -p -- "$dir"`) || !strings.Contains(script, `'/srv/team'\''s data'`) {
		t.Fatalf("create backup: %v %s", err, script)
	}
	path := ctrBackupPrefix(mount) + "example.tar.gz"
	list, err := ParseCtrBackups(dir + "/" + path + "\t123\t1700000000\n")
	if err != nil || len(list) != 1 || !list[0].Matches(mount) || list[0].Size != 123 {
		t.Fatalf("archive listing: %+v %v", list, err)
	}
	if _, err := cmd.CtrBackupRestore("container", dir, list[0], Mount{Type: "bind", Source: "/other"}); err == nil {
		t.Fatal("allowed restore to a different mount")
	}
	if _, err := CtrBackupDelete(dir, "../backup.tar.gz"); err == nil {
		t.Fatal("accepted archive traversal")
	}
	if _, err := cmd.CtrBackupCreate("container", mount.Source+"/recursive", []Mount{mount}, false); err == nil {
		t.Fatal("accepted recursive backup destination")
	}
}

func TestCtrExtendedRun(t *testing.T) {
	cmd := DockerCmd{Tool: "docker"}
	form := CtrConfig{Name: "demo", Image: "alpine", Restart: "unless-stopped", MemoryReservation: "32m", GPUs: "2",
		Ports:   []CtrPort{{IP: "127.0.0.1", Host: "8080", Container: "80", Protocol: "tcp+udp"}},
		Network: "private", IPv6: "2001:db8::2", ExtraNetworks: []CtrNet{{Name: "second", IPv6: "2001:db8:1::2"}}}
	script, err := cmd.CtrRunScript(form)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"'create'", "'--memory-reservation' '32m'", "'--gpus' '2'", "'127.0.0.1:8080:80/tcp'", "'127.0.0.1:8080:80/udp'", "'--ip6' '2001:db8::2'", "'--ip6' '2001:db8:1::2'", "trap ", "'start'"} {
		if !strings.Contains(script, value) {
			t.Errorf("missing %s in %s", value, script)
		}
	}
	form.MemoryReservation = "1m"
	if _, err := cmd.CtrRunScript(form); err == nil {
		t.Error("accepted a reservation below Docker's minimum")
	}
}
