package monitor

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDockerLiveCtrExtended(t *testing.T) {
	if os.Getenv("TESTBOX_NAME") == "" || os.Getenv("TESTBOX_NAME") == "fs-testbox" {
		t.Skip("extended fixtures require a dedicated testbox copy")
	}
	box := openDockerLiveBox(t)
	cmd, name := box.cmd, box.name
	primary, secondary := name+"-first", name+"-second"
	createNetwork := func(network, subnet string) {
		box.raw(t, dockerLiveScript(cmd.NetworkCreate(DockerNetworkSpec{Name: network, Driver: "bridge", Labels: "fslive=" + name,
			EnableIPv6: true, IPv6: DockerSubnet{Subnet: subnet}})))
	}
	createNetwork(primary, "fd42:51::/64")
	createNetwork(secondary, "fd42:52::/64")
	source, dir := box.dir+"/data", box.dir+"/backups"
	box.raw(t, "mkdir -- "+dockerQuote(source)+" && printf original > "+dockerQuote(source+"/sample"))
	box.raw(t, cmd.Line("pull", "--", "alpine:3.20"))
	form := CtrConfig{Name: name, Image: "alpine:3.20", Network: primary, IPv6: "fd42:51::20", Restart: "unless-stopped",
		ExtraNetworks: []CtrNet{{Name: secondary, IPv6: "fd42:52::20", Aliases: "second"}}, MemoryReservation: "32m",
		Ports: []CtrPort{{IP: "127.0.0.1", Host: "18087", Container: "80", Protocol: "tcp+udp"}}, Labels: []string{"fslive=" + name},
		Mounts: []CtrMount{{Source: source, Target: "/data"}}, User: "1000", Command: []string{"sleep", "600"}}
	box.raw(t, dockerLiveScript(cmd.CtrRunScript(form)))
	ct := box.container(t, name)
	if len(ct.Networks) != 2 || len(ct.Ports) != 2 {
		t.Fatalf("unexpected networks or ports: %+v %+v", ct.Networks, ct.Ports)
	}
	if ports := CtrPortConflicts(box.raw(t, CtrListeningScript), form.Ports, nil); !slices.Contains(ports, "18087/tcp") || !slices.Contains(ports, "18087/udp") {
		t.Fatalf("published listeners not detected: %v", ports)
	}
	box.contains(t, cmd.CtrBootScript(), "enabled")
	line := dockerLiveScript(cmd.ExecSelectedShell(ct.ID, "sh", true))
	if out, err := RunDocker(box.ctx, box.client, strings.Replace(line, "'-it'", "'-i'", 1)+" '-c' 'id -u'"); err != nil || strings.TrimSpace(out) != "0" {
		t.Fatalf("root shell: %v %s", err, out)
	}
	line = dockerLiveScript(cmd.ExecSelectedShell(ct.ID, "sh", false))
	box.contains(t, strings.Replace(line, "'-it'", "'-i'", 1)+" '-c' 'id -u'", "1000")
	backupMount := ct.Mounts[0]
	box.raw(t, dockerLiveScript(cmd.CtrBackupCreate(ct.ID, dir, []Mount{backupMount}, true)))
	if !box.container(t, name).Running {
		t.Fatal("backup did not restart the container")
	}
	list, err := ParseCtrBackups(box.raw(t, dockerLiveScript(CtrBackupList(dir))))
	if err != nil || len(list) != 1 || !list[0].Matches(backupMount) {
		t.Fatalf("backup list: %v %v", list, err)
	}
	backup := list[0]
	stage := "/tmp/finallyshell-ctr-" + strings.Repeat("0", 16) + strings.TrimPrefix(name, "fslive")
	box.raw(t, dockerLiveScript(CtrBackupStage(dir, backup.Name, stage, "tester")))
	box.contains(t, "stat -c '%U %a' -- "+dockerQuote(stage+"/archive.tar.gz"), "tester 600")
	box.contains(t, "tar -xOzf "+dockerQuote(stage+"/archive.tar.gz")+" -- ./sample", "original")
	box.raw(t, dockerLiveScript(CtrBackupUnstage(stage)))
	if script, err := cmd.CtrBackupRestore(ct.ID, dir, backup, backupMount); script != "" || !errors.Is(err, ErrCtrBackupRestoreDisabled) {
		t.Fatal("restore must reject a valid backup without generating a script")
	}
	box.contains(t, "cat -- "+dockerQuote(source+"/sample"), "original")
	box.raw(t, dockerLiveScript(CtrBackupDelete(dir, backup.Name)))
	box.raw(t, dockerLiveScript(cmd.NetworkDisconnect(secondary, ct.ID, false)))
	box.raw(t, dockerLiveScript(cmd.NetworkConnect(secondary, ct.ID, "", "second", "fd42:52::21")))
	ct = box.container(t, name)
	form, err = CtrConfigOf(&ct)
	if err != nil || form.IPv6 != "fd42:51::20" || len(form.ExtraNetworks) != 1 || form.ExtraNetworks[0].IPv6 != "fd42:52::21" || form.MemoryReservation != "33554432" {
		t.Fatalf("inspect form: %+v %v", form, err)
	}
	form.IPv6, form.ExtraNetworks[0].IPv6, form.MemoryReservation = "fd42:51::22", "fd42:52::23", "48m"
	form.PullAlways = true
	box.raw(t, dockerLiveScript(cmd.CtrEditScript(&ct, form, time.Now())))
	ct = box.container(t, name)
	form, err = CtrConfigOf(&ct)
	if err != nil || form.IPv6 != "fd42:51::22" || len(form.ExtraNetworks) != 1 || form.ExtraNetworks[0].IPv6 != "fd42:52::23" || form.MemoryReservation != "50331648" {
		t.Fatalf("edited form: %+v %v", form, err)
	}
	other := name + "-other"
	bad := CtrConfig{Name: other, Image: "alpine:3.20", Labels: form.Labels, ExtraNetworks: []CtrNet{{Name: name + "-missing"}}, Command: form.Command}
	script, err := cmd.CtrRunScript(bad)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := RunDocker(box.ctx, box.client, script); err == nil || !strings.Contains(out, "not found") {
		t.Fatalf("missing network: %v %s", err, out)
	}
	if out := box.raw(t, cmd.Line("ps", "-aq", "--filter", "name="+other)); out != "" {
		t.Fatalf("orphan container id: %s", out)
	}
	bad.ExtraNetworks = nil
	box.raw(t, dockerLiveScript(cmd.CtrRunScript(bad)))
	box.raw(t, dockerLiveScript(cmd.CtrGroupScript([]string{name, other}, 0, false)))
	if box.container(t, name).Running || box.container(t, other).Running {
		t.Fatal("group did not stop both containers")
	}
	box.raw(t, dockerLiveScript(cmd.CtrGroupScript([]string{name, other}, 0, true)))
	if !box.container(t, name).Running || !box.container(t, other).Running {
		t.Fatal("group did not start both containers")
	}
	ref := name + ":snapshot"
	archive := box.dir + "/snapshot.tar.gz"
	box.raw(t, dockerLiveScript(cmd.CtrCommitArchiveScript(ct.ID, ref, "live", "test", true, archive, true)))
	box.raw(t, "gzip -t -- "+dockerQuote(archive))
	occupied := dockerLiveScript(cmd.CtrCommitArchiveScript(ct.ID, name+":occupied", "live", "test", true, archive, true))
	if out, err := RunDocker(box.ctx, box.client, occupied); err == nil || !strings.Contains(out, "already exists") {
		t.Fatalf("archive collision: %v %s", err, out)
	}

	// Without a GPU driver Docker rejects a GPU request. Its diagnostic
	// confirms the real daemon received the flag, without needing hardware.
	bad.Name, bad.GPUs = name+"-gpu", "all"
	script = dockerLiveScript(cmd.CtrRunScript(bad))
	out, err := RunDocker(box.ctx, box.client, script)
	if err != nil && !strings.Contains(strings.ToLower(out), "gpu") {
		t.Fatalf("GPU request: %v %s", err, out)
	}
}
