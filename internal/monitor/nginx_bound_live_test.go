package monitor

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestNginxBoundFixtureLive(t *testing.T) {
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" {
		t.Skip("FINALLYSHELL_TEST_MUTATE not set")
	}
	for _, name := range []string{"external_content", "same_bytes_new_inode", "reload_only_a", "disconnect_after_commit"} {
		t.Run(name, func(t *testing.T) {
			box, owner, observer, transaction, reconnect := boundLiveBox(t)
			root, pair := startBoundLivePair(t, box, owner)
			call := func(connection liveSystem, verb string) boundLiveReply {
				return boundLiveCall(t, connection, root, verb)
			}
			before := call(observer, "snapshot").Pair
			boundLiveProbe(t, observer, pair[0], before[0].Worker, pair[0].Marker)
			boundLiveProbe(t, observer, pair[1], before[1].Worker, pair[1].Marker)
			boundLiveVerifySeparation(t, observer, pair[0].Site, root, before[0].Master.PID)

			if got := call(transaction, "validate"); got.Status != "validated" || got.Backup.Hash != before[0].Site.Hash ||
				got.Backup.ID == before[0].Site.ID || got.Backup.ID == (boundLiveID{}) {
				t.Fatal("isolated candidate validation did not preserve a verified backup")
			}
			if got := call(observer, "snapshot").Pair; got != before {
				t.Fatal("validation changed live files or process generations")
			}

			if name == "disconnect_after_commit" {
				boundLiveDisconnect(t, root, pair[0], before, observer, transaction, reconnect)
			} else if name != "reload_only_a" {
				// The completed validation reply is a deterministic barrier. A different
				// SSH transport requests the only authorized external fixture edit.
				external := call(observer, name).Pair
				_, original := pair[0].configText()
				wantBytes := original
				if name == "external_content" {
					wantBytes = strings.Replace(original, "return 200 "+pair[0].Marker+";", "return 200 external;", 1)
				}
				want := before
				want[0].Site = external[0].Site
				inodeChanged := external[0].Site.ID != before[0].Site.ID
				if external != want || inodeChanged != (name == "same_bytes_new_inode") || external[0].Site.Hash != boundLiveHash(wantBytes) {
					t.Fatal("external edit did not produce the expected isolated file version")
				}
				if got := call(transaction, "commit").Status; got != "changed" {
					t.Errorf("conditional commit must refuse the intervening edit; got %q", got)
				}
				if got := call(transaction, "reload").Status; got != "denied" {
					t.Error("a conflicting transaction allowed reload")
				}
				if got := call(observer, "snapshot"); got.Pair != external || got.Audit != (boundLiveAudit{}) {
					t.Error("conflicting transaction changed the external version, peer files, or processes")
				}
				boundLiveProbe(t, observer, pair[0], before[0].Worker, pair[0].Marker)
			} else {
				if got := call(transaction, "commit").Status; got != "installed" {
					t.Fatal("protected commit did not install the validated candidate")
				}
				installed := call(observer, "snapshot").Pair
				_, original := pair[0].configText()
				candidate := strings.Replace(original, "return 200 "+pair[0].Marker+";", "return 200 "+pair[0].Marker+"-new;", 1)
				want := before
				want[0].Site = installed[0].Site
				if installed != want || installed[0].Site.ID == before[0].Site.ID || installed[0].Site.Hash != boundLiveHash(candidate) {
					t.Fatal("commit did not exclusively replace A's original leaf with the exact candidate")
				}
				boundLiveProbe(t, observer, pair[0], before[0].Worker, pair[0].Marker)
				if got := call(transaction, "reload").Status; got != "signaled" {
					t.Fatal("bound master did not receive the real reload signal")
				}
				observed := call(observer, "await_new_worker")
				if observed.Audit != (boundLiveAudit{Commits: 1, HUPs: 1}) {
					t.Fatal("successful transaction did not perform exactly one commit and one HUP")
				}
				after := observed.Pair
				want = installed
				want[0].Worker = after[0].Worker
				if after != want || after[0].Worker.PID == before[0].Worker.PID || after[0].Worker.Ticks < before[0].Worker.Ticks {
					t.Fatal("reload did not produce exactly one attributable new worker for A")
				}
				boundLiveProbe(t, observer, pair[0], after[0].Worker, pair[0].Marker+"-new")
			}
			boundLiveProbe(t, observer, pair[1], before[1].Worker, pair[1].Marker)
		})
	}
}

func TestNginxBoundFixtureLiveReconcile(t *testing.T) {
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" {
		t.Skip("FINALLYSHELL_TEST_MUTATE not set")
	}
	box, owner, observer, tx, reconnect := boundLiveBox(t)
	root, pair := startBoundLivePair(t, box, owner)
	id, before, installed := boundLiveInstall(t, root, pair, observer, tx)
	checkpoint := boundLiveLoseReply(t, root, "reload_receipt "+id, id, observer, tx, true)
	fresh := reconnect()
	if got := boundLiveCall(t, fresh, root, "observe_receipt "+rand.Text()); got.Status != "missing" {
		t.Fatal("read-only reconciliation returned a receipt for another ID")
	}
	for range 2 {
		got := boundLiveCall(t, fresh, root, "observe_receipt "+id)
		if got != checkpoint || got.Receipt.Target != installed || got.Backup != got.Receipt.Backup ||
			got.Backup.Hash != before[0].Site.Hash || got.Audit != (boundLiveAudit{Commits: 1, HUPs: 1}) {
			t.Fatal("same-ID reconciliation lost evidence or repeated the commit or HUP")
		}
		boundLiveCheckGeneration(t, fresh, pair, before, installed.Site, got.Pair, pair[0].Marker+"-new")
	}
	t.Log("SSH reply lost after HUP; two observations preserved one commit and one HUP, A candidate bytes and new HTTP generation, and unchanged B")
}

func TestNginxBoundFixtureLiveRestore(t *testing.T) {
	if os.Getenv("FINALLYSHELL_TEST_MUTATE") != "1" {
		t.Skip("FINALLYSHELL_TEST_MUTATE not set")
	}
	for _, name := range []string{"success", "target_content", "target_inode", "backup_content", "after_prepare"} {
		t.Run(name, func(t *testing.T) {
			box, owner, observer, tx, _ := boundLiveBox(t)
			root, pair := startBoundLivePair(t, box, owner)
			id, before, installed := boundLiveInstall(t, root, pair, observer, tx)
			call := func(c liveSystem, verb string) boundLiveReply { return boundLiveCall(t, c, root, verb) }
			if got := call(tx, "reload_receipt "+id).Status; got != "signaled" {
				t.Fatalf("initial transaction did not request reload: %q", got)
			}
			prior := call(observer, "observe_receipt "+id)
			if prior.Status != "recorded" || prior.Receipt.ID != id || prior.Receipt.Target != installed || !prior.Receipt.SignalSent ||
				prior.Backup != prior.Receipt.Backup || prior.Backup.Hash != before[0].Site.Hash || prior.Audit != (boundLiveAudit{Commits: 1, HUPs: 1}) {
				t.Fatal("initial transaction did not reach a verified, recoverable terminal state")
			}
			boundLiveCheckGeneration(t, observer, pair, before, installed.Site, prior.Pair, pair[0].Marker+"-new")

			if name == "target_content" || name == "target_inode" || name == "backup_content" {
				call(observer, "restore_external_"+name)
			}
			restoreID := rand.Text()
			prepared := call(tx, "prepare_restore "+id+" "+restoreID)
			if name == "success" || name == "after_prepare" {
				if prepared.Status != "prepared" || prepared.Backup.Hash != installed.Site.Hash ||
					prepared.Backup.ID == installed.Site.ID || prepared.Backup.ID == (boundLiveID{}) {
					t.Fatal("restore did not independently back up and validate the installed version")
				}
				if got := call(observer, "observe_receipt "+id); got != prior {
					t.Fatal("preparing restore changed active files, processes, or the prior receipt")
				}
			} else if prepared.Status != "changed" {
				t.Fatalf("restore preparation accepted conflicting evidence: %q", prepared.Status)
			}
			if name == "after_prepare" {
				call(observer, "restore_external_target_content")
			}
			checkpoint := call(observer, "observe_receipt "+id)
			if name != "success" {
				boundLiveCheckRestoreEdit(t, pair[0], name, prior, checkpoint)
				want := "denied"
				if name == "after_prepare" {
					want = "changed"
				}
				if got := call(tx, "commit_restore "+restoreID).Status; got != want {
					t.Fatalf("restore commit must not overwrite external state: got %q, want %q", got, want)
				}
				if got := call(tx, "reload_receipt "+restoreID).Status; got != "denied" {
					t.Fatal("rejected restore allowed a reload")
				}
				if got := call(observer, "observe_receipt "+restoreID); got.Status != "missing" {
					t.Fatal("rejected restore created a commit receipt")
				}
				if got := call(observer, "observe_receipt "+id); got != checkpoint {
					t.Fatal("rejected restore changed external bytes, the prior receipt, a process, or a reload count")
				}
				boundLiveProbe(t, observer, pair[0], prior.Pair[0].Worker, pair[0].Marker+"-new")
				boundLiveProbe(t, observer, pair[1], before[1].Worker, pair[1].Marker)
				t.Log("restore refused the external change; one commit and one HUP, unchanged running A and B")
				return
			}
			if got := call(tx, "commit_restore "+restoreID).Status; got != "installed" {
				t.Fatalf("restore did not commit the verified backup: %q", got)
			}
			disk := call(observer, "snapshot")
			want := prior.Pair
			want[0].Site = disk.Pair[0].Site
			if disk.Pair != want || disk.Pair[0].Site.Hash != before[0].Site.Hash || disk.Pair[0].Site.ID == installed.Site.ID ||
				disk.Audit != (boundLiveAudit{Commits: 2, HUPs: 1}) {
				t.Fatal("restore did not replace only A's disk bytes before reloading")
			}
			boundLiveProbe(t, observer, pair[0], prior.Pair[0].Worker, pair[0].Marker+"-new")
			if got := call(tx, "reload_receipt "+restoreID).Status; got != "signaled" {
				t.Fatalf("restore did not request a bound reload: %q", got)
			}
			after := call(observer, "observe_receipt "+restoreID)
			if after.Status != "recorded" || after.Receipt.ID != restoreID || after.Receipt.Source != id || after.Receipt.Target != disk.Pair[0] ||
				!after.Receipt.SignalSent || after.Receipt.Backup != prepared.Backup || after.Backup != prepared.Backup ||
				after.Audit != (boundLiveAudit{Commits: 2, HUPs: 2}) {
				t.Fatal("restore receipt does not show a new bound transaction and exactly one extra commit and HUP")
			}
			if got := call(observer, "observe_receipt "+id); got.Receipt != prior.Receipt || got.Backup != prior.Backup || got.Pair != after.Pair || got.Audit != after.Audit {
				t.Fatal("restore overwrote the original transaction record or backup")
			}
			boundLiveCheckGeneration(t, observer, pair, prior.Pair, disk.Pair[0].Site, after.Pair, pair[0].Marker)
			t.Log("restore installed original A bytes and HTTP marker with a new A worker; two commits and two HUPs total, unchanged B")
		})
	}
}

func boundLiveInstall(t *testing.T, root string, pair [2]nginxInstanceFixture, observer, tx liveSystem) (string, [2]boundLiveState, boundLiveState) {
	t.Helper()
	before := boundLiveCall(t, observer, root, "snapshot").Pair
	boundLiveVerifySeparation(t, observer, pair[0].Site, root, before[0].Master.PID)
	boundLiveProbe(t, observer, pair[0], before[0].Worker, pair[0].Marker)
	boundLiveProbe(t, observer, pair[1], before[1].Worker, pair[1].Marker)
	if got := boundLiveCall(t, tx, root, "validate"); got.Status != "validated" || got.Backup.Hash != before[0].Site.Hash || got.Backup.ID == before[0].Site.ID {
		t.Fatal("initial transaction did not validate with a separate original backup")
	}
	id := rand.Text()
	got := boundLiveCall(t, tx, root, "commit_for_reload "+id)
	_, original := pair[0].configText()
	candidate := strings.Replace(original, "return 200 "+pair[0].Marker+";", "return 200 "+pair[0].Marker+"-new;", 1)
	disk := boundLiveCall(t, observer, root, "snapshot")
	want := before
	want[0].Site = disk.Pair[0].Site
	if got.Status != "installed" || got.Receipt.ID != id || got.Receipt.Target != disk.Pair[0] || disk.Pair != want ||
		disk.Pair[0].Site.Hash != boundLiveHash(candidate) || disk.Pair[0].Site.ID == before[0].Site.ID || disk.Audit != (boundLiveAudit{Commits: 1}) {
		t.Fatalf("initial transaction did not install only A's exact candidate: %q", got.Status)
	}
	boundLiveProbe(t, observer, pair[0], before[0].Worker, pair[0].Marker)
	return id, before, disk.Pair[0]
}

func boundLiveCheckGeneration(t *testing.T, box liveSystem, pair [2]nginxInstanceFixture, before [2]boundLiveState,
	site boundLiveFile, after [2]boundLiveState, marker string,
) {
	t.Helper()
	want := before
	want[0].Site, want[0].Worker = site, after[0].Worker
	if after != want || after[0].Worker.PID == before[0].Worker.PID || after[0].Worker.Ticks < before[0].Worker.Ticks {
		t.Fatal("expected only A's file and worker generation to change")
	}
	boundLiveProbe(t, box, pair[0], after[0].Worker, marker)
	boundLiveProbe(t, box, pair[1], before[1].Worker, pair[1].Marker)
}

func boundLiveCheckRestoreEdit(t *testing.T, f nginxInstanceFixture, name string, prior, checkpoint boundLiveReply) {
	t.Helper()
	want := prior
	_, original := f.configText()
	switch name {
	case "target_inode":
		want.Pair[0].Site.ID = checkpoint.Pair[0].Site.ID
		if want.Pair[0].Site.ID == prior.Pair[0].Site.ID {
			t.Fatal("external replacement did not change the target inode")
		}
	case "backup_content":
		want.Backup.Hash = boundLiveHash("external backup")
	default:
		want.Pair[0].Site.Hash = boundLiveHash(strings.Replace(original, "return 200 "+f.Marker+";", "return 200 external;", 1))
	}
	if checkpoint != want {
		t.Fatal("external edit did not change exactly the intended evidence")
	}
}

type boundLiveID [2]uint64

type boundLiveFile struct {
	ID   boundLiveID
	Hash string
}

type boundLiveProc struct {
	PID   int
	Ticks uint64
}

type boundLiveState struct {
	Main, Site, PIDFile boundLiveFile
	Master, Worker      boundLiveProc
}

type boundLiveReceipt struct {
	ID, Source string
	Target     boundLiveState
	Backup     boundLiveFile
	SignalSent bool
}

type boundLiveAudit struct {
	Commits, HUPs int
}

type boundLiveReply struct {
	Status  string
	Backup  boundLiveFile
	Pair    [2]boundLiveState
	Receipt boundLiveReceipt
	Audit   boundLiveAudit
}

func boundLiveHash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

// The local Docker control plane provisions and identifies the disposable
// fixture. All protocol calls and fresh TCP observations use separate,
// authenticated non-root SSH transports (never Docker exec or sudo).
func boundLiveBox(t *testing.T) (boxID string, owner, observer, transaction liveSystem, reconnect func() liveSystem) {
	t.Helper()
	name := os.Getenv("TESTBOX_NAME")
	if !regexp.MustCompile(`^fs-testbox-[a-z0-9]{1,16}$`).MatchString(name) {
		t.Fatal("requires an explicitly named disposable testbox")
	}
	wantID := os.Getenv("FINALLYSHELL_BOUND_TESTBOX_ID")
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(wantID) {
		t.Fatal("requires the explicit Docker identity of the owned testbox")
	}
	endpoint := os.Getenv("DOCKER_HOST")
	if os.Getenv("DOCKER_CONTEXT") != "" || endpoint == "" {
		endpoint = boundLiveDocker(t, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	}
	if !(strings.HasPrefix(endpoint, "unix:///") || strings.HasPrefix(endpoint, "npipe:////./pipe/")) ||
		boundLiveDocker(t, "info", "--format", "{{.OSType}}") != "linux" {
		t.Fatal("requires a local Linux Docker engine")
	}
	identity := strings.Fields(boundLiveDocker(t, "inspect", "--type", "container", "--format",
		"{{.Id}} {{.Name}} {{.Config.Hostname}} {{.Config.Image}} {{.State.Running}}", wantID))
	if len(identity) != 5 || identity[0] != wantID || identity[1] != "/"+name || identity[2] != name ||
		!strings.HasPrefix(identity[3], "finallyshell-testbox:") || identity[4] != "true" {
		t.Fatal("unexpected testbox Docker identity")
	}
	binds := boundLiveDocker(t, "inspect", "--type", "container", "--format", "{{json .Mounts}}", wantID)
	var mounts []struct{ Type, Source, Destination string }
	if json.Unmarshal([]byte(binds), &mounts) != nil || len(mounts) != 1 ||
		mounts[0].Type != "bind" || mounts[0].Source != "/sys/fs/cgroup" || mounts[0].Destination != "/sys/fs/cgroup" {
		t.Fatal("testbox has unexpected host mounts")
	}
	login, address, valid := strings.Cut(os.Getenv("FINALLYSHELL_TEST_SSH"), "@")
	user, secret, _ := strings.Cut(login, ":")
	addr, err := netip.ParseAddrPort(address)
	if !valid || user != "tester" || secret == "" || err != nil || addr.Addr().String() != "127.0.0.1" || addr.Port() == 0 ||
		boundLiveDocker(t, "port", wantID, "22/tcp") != address {
		t.Fatal("requires the selected testbox's loopback SSH mapping and tester login")
	}
	fingerprint := strings.Fields(boundLiveDocker(t, "exec", wantID, "ssh-keygen", "-lf", "/etc/ssh/ssh_host_ed25519_key.pub", "-E", "sha256"))
	if len(fingerprint) < 2 || !nginxStartupFingerprint(fingerprint[1]) {
		t.Fatal("testbox did not provide a valid public host key fingerprint")
	}
	// A standard testbox gives tester sudo. The caller must first remove
	// that authorization from their dedicated clone, never the shared box.
	policyCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	policy, err := exec.CommandContext(policyCtx, "docker", "exec", wantID, "env", "LC_ALL=C", "sudo", "-l", "-U", "tester").CombinedOutput()
	if err != nil || strings.TrimSpace(string(policy)) != "User tester is not allowed to run sudo on "+name+"." {
		t.Fatal("remove tester's sudo authorization in the dedicated testbox before running this fixture")
	}
	dial := func() liveSystem {
		client, err := dialNginxFixtureSSH(address, &ssh.ClientConfig{
			User: user, Auth: []ssh.AuthMethod{ssh.Password(secret)}, HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
			HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
				if ssh.FingerprintSHA256(key) != fingerprint[1] {
					return fmt.Errorf("unexpected fixture host key")
				}
				return nil
			},
		}, 5*time.Second, 45*time.Second)
		if err != nil {
			t.Fatal("could not authenticate the fixture SSH transport")
		}
		t.Cleanup(func() { client.Close() })
		box := liveSystem{client: client}
		runNginxFixtureSSH(t, box, "fixture SSH identity check failed", `set -eu
 test -f /.dockerenv
 test "$(hostname)" = `+privilegeQuote(name)+`
 test "$(id -un)" = tester
 test "$(id -u)" -ne 0`)
		return box
	}
	return wantID, dial(), dial(), dial(), dial
}

func boundLiveDocker(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", args...).Output()
	if err != nil {
		t.Fatalf("local Docker %s check failed", args[0])
	}
	return strings.TrimSpace(string(out))
}

func startBoundLivePair(t *testing.T, box string, owner liveSystem) (string, [2]nginxInstanceFixture) {
	t.Helper()
	root := "/tmp/fs-nginx-bound." + rand.Text()
	ports := strings.Fields(nginxFixtureCommand(t, owner, "could not reserve fixture ports", "python3", "-I", "-c", `import socket
with socket.socket() as a, socket.socket() as b:
    a.bind(('127.0.0.1', 0))
    b.bind(('127.0.0.1', 0))
    print(a.getsockname()[1], b.getsockname()[1])`))
	if len(ports) != 2 || ports[0] == ports[1] {
		t.Fatal("requires two separate private loopback ports")
	}
	var pair [2]nginxInstanceFixture
	shared, _, found := strings.Cut(nginxInstanceFixtureSupervisor, "\nos.umask(")
	if !found {
		t.Fatal("could not locate the reusable fixture supervisor helpers")
	}
	args := []string{"exec", "-i", box, "python3", "-I", "-c", shared + boundLiveSupervisor, root}
	for i, name := range [2]string{"first", "second"} {
		port, err := strconv.ParseUint(ports[i], 10, 16)
		if err != nil || port < 1024 {
			t.Fatal("invalid fixture loopback port")
		}
		f := newNginxInstanceFixture(root, name, int(port))
		pair[i] = f
		main, site := f.configText()
		main = strings.Replace(main, "http {\n", "http {\n    add_header X-Fixture-Worker $pid;\n", 1)
		args = append(args, f.Prefix, f.Executable, f.Config, f.Site, f.PIDFile, f.Marker, main, site)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	cmd := exec.CommandContext(ctx, "docker", args...)
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal("could not create fixture supervisor control pipe")
	}
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		cancel()
		t.Fatal("could not launch fixture supervisor")
	}
	ready, done := make(chan bool, 1), make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(out)
		ready <- scanner.Scan() && scanner.Text() == "ready"
		for scanner.Scan() {
		}
		done <- cmd.Wait()
	}()
	t.Cleanup(func() {
		defer cancel()
		in.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error("fixture supervisor did not exit cleanly")
			}
		case <-time.After(8 * time.Second):
			t.Error("fixture supervisor did not exit after stdin closed")
		}
	})
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("controlled fixture or isolated validation view could not be established")
		}
	case <-time.After(12 * time.Second):
		t.Fatal("fixture startup did not finish in time")
	}
	return root, pair
}

func boundLiveRequest(root, verb, replyMode string) string {
	return SystemCommand("python3", "-I", "-c", `import json, socket, sys
with socket.socket(socket.AF_UNIX) as sock:
    sock.settimeout(7)
    sock.connect(sys.argv[1] + '/control')
    sock.sendall(sys.argv[2].encode('ascii') + b'\n')
    reply = sock.makefile('r').readline(4096)
    if sys.argv[3] == 'hold' and json.loads(reply)['Status'] in ('installed', 'signaled'):
        # Do not release a successful receipt to SSH before an explicit gate.
        if sys.stdin.readline() != 'release\n':
            sys.exit(0)
    print(reply, end='')`, root, verb, replyMode)
}

func boundLiveCall(t *testing.T, box liveSystem, root, verb string) boundLiveReply {
	t.Helper()
	out := runNginxFixtureSSH(t, box, "controlled fixture request failed: "+verb, boundLiveRequest(root, verb, "immediate"))
	var reply boundLiveReply
	if err := json.Unmarshal([]byte(out), &reply); err != nil || reply.Status == "" || reply.Status == "error" {
		t.Fatalf("invalid controlled fixture reply for %s", verb)
	}
	return reply
}

func boundLiveDisconnect(t *testing.T, root string, fixture nginxInstanceFixture, before [2]boundLiveState,
	observer, transaction liveSystem, reconnect func() liveSystem,
) {
	t.Helper()
	id := rand.Text()
	checkpoint := boundLiveLoseReply(t, root, "commit_receipt "+id, id, observer, transaction, false)
	fresh := reconnect()
	if got := boundLiveCall(t, fresh, root, "observe_receipt "+rand.Text()); got.Status != "missing" {
		t.Fatal("read-only observation returned a receipt for an unrelated ID")
	}
	observed := boundLiveCall(t, fresh, root, "observe_receipt "+id)
	if observed != checkpoint || observed.Receipt.Target != observed.Pair[0] || observed.Receipt.Backup.Hash != before[0].Site.Hash {
		t.Fatal("reconnection did not read the same committed object and backup without replay")
	}
	_, original := fixture.configText()
	candidate := strings.Replace(original, "return 200 "+fixture.Marker+";", "return 200 "+fixture.Marker+"-new;", 1)
	want := before
	want[0].Site = observed.Pair[0].Site
	if observed.Pair != want || observed.Pair[0].Site.Hash != boundLiveHash(candidate) || observed.Pair[0].Site.ID == before[0].Site.ID {
		t.Fatal("read-only reconciliation observed an incorrect disk or process state")
	}
	boundLiveProbe(t, fresh, fixture, before[0].Worker, fixture.Marker)
}

func boundLiveLoseReply(t *testing.T, root, verb, id string, observer, transaction liveSystem, signaled bool) boundLiveReply {
	t.Helper()
	session, err := transaction.client.NewSession()
	if err != nil {
		t.Fatal("could not open the transaction SSH session")
	}
	defer session.Close()
	gate, err := session.StdinPipe()
	if err != nil {
		t.Fatal("could not hold the SSH receipt gate open")
	}
	defer gate.Close()
	var stdout bytes.Buffer
	session.Stdout = &stdout
	if err := session.Start(boundLiveRequest(root, verb, "hold")); err != nil {
		t.Fatal("could not start the guarded remote operation")
	}
	done := make(chan error, 1)
	go func() { done <- session.Wait() }()
	var checkpoint boundLiveReply
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		checkpoint = boundLiveCall(t, observer, root, "observe_receipt "+id)
		if checkpoint.Status == "recorded" && checkpoint.Receipt.SignalSent == signaled {
			break
		}
		select {
		case <-done:
			t.Fatal("operation replied before establishing the durable receipt barrier")
		case <-time.After(25 * time.Millisecond):
		}
	}
	want := boundLiveAudit{Commits: 1}
	if signaled {
		want.HUPs = 1
	}
	if checkpoint.Status != "recorded" || checkpoint.Receipt.ID != id || checkpoint.Receipt.SignalSent != signaled || checkpoint.Audit != want {
		t.Fatal("remote operation was not durably recorded before the SSH reply gate")
	}
	if err := transaction.client.Close(); err != nil {
		t.Fatal("could not close the real transaction SSH transport")
	}
	select {
	case err := <-done:
		if err == nil || stdout.Len() != 0 {
			t.Fatal("transaction did not lose its reply on the broken transport")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("transaction SSH command did not end after transport closure")
	}
	return checkpoint
}

func boundLiveProbe(t *testing.T, box liveSystem, f nginxInstanceFixture, worker boundLiveProc, marker string) {
	t.Helper()
	out := nginxFixtureCommand(t, box, "could not make a new fixture TCP request", "curl", "-q", "--noproxy", "*", "--http1.1",
		"-fsSi", "--max-time", "3", "-H", "Connection: close", fmt.Sprintf("http://127.0.0.1:%d/", f.Port))
	headers, body, ok := strings.Cut(strings.ReplaceAll(out, "\r\n", "\n"), "\n\n")
	if !ok || !strings.HasPrefix(headers, "HTTP/1.1 200 ") || body != marker || worker.PID < 2 || worker.Ticks == 0 ||
		!strings.Contains("\n"+headers+"\n", "\nX-Fixture-Worker: "+strconv.Itoa(worker.PID)+"\n") {
		t.Fatal("new TCP response was not served by the attributed fixture worker with the expected marker")
	}
}

func boundLiveVerifySeparation(t *testing.T, box liveSystem, leaf, root string, master int) {
	t.Helper()
	if master <= 1 {
		t.Fatal("invalid fixture master for credential separation check")
	}
	nginxFixtureCommand(t, box, "tester was not isolated from fixture writers and execution generation", "python3", "-I", "-c", `import os, signal, sys

def denied(run):
    try:
        run()
    except PermissionError:
        return
    raise RuntimeError('tester was not isolated')

denied(lambda: os.close(os.open(sys.argv[1], os.O_WRONLY | os.O_NOFOLLOW)))
# The unprivileged login cannot traverse the private parent to replace names.
assert not os.access(os.path.dirname(sys.argv[1]), os.W_OK | os.X_OK)
assert not os.access(sys.argv[2], os.W_OK)
with_fd = os.pidfd_open(int(sys.argv[3]))
try:
    denied(lambda: signal.pidfd_send_signal(with_fd, 0))
finally:
    os.close(with_fd)`, leaf, root, strconv.Itoa(master))
}
