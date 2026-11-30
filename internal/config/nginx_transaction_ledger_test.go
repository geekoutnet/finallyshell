package config

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testNginxLedgerRecord(id byte) NginxTransactionRecord {
	digest := func(s string) NginxTransactionDigest { return sha256.Sum256([]byte(s)) }
	return NginxTransactionRecord{
		ID: NginxTransactionID{id},
		Instance: NginxTransactionInstance{
			Endpoint: "example.test:22", HostKey: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", Scope: "nginx-control",
			Boot: "boot-a", PIDNamespace: "pid:[10]", MountNamespace: "mnt:[11]", PID: 100, StartTicks: 55,
			Root: "/", CWD: "/", Executable: "/usr/sbin/nginx", Main: "/etc/nginx/nginx.conf", Prefix: "/etc/nginx", Log: "/var/log/nginx/error.log",
			RootID: NginxTransactionFileID{1, 2}, CWDID: NginxTransactionFileID{1, 2}, ExecutableID: NginxTransactionFileID{1, 3},
			RunIdentity: digest("run-id"), ExecutionContext: digest("launch-context"),
		},
		Original:        NginxTransactionFile{Path: "/etc/nginx/conf.d/site.conf", ID: NginxTransactionFileID{1, 4}, Size: 8, Digest: digest("original")},
		ExpectedVersion: digest("all dependencies"), Surrounding: digest("other dependencies"), Candidate: digest("candidate"), CandidateSize: 9,
	}
}

func testNginxLedger(t *testing.T) (*NginxTransactionLedger, string) {
	t.Helper()
	dir := t.TempDir()
	ledger, err := InitializeNginxTransactionLedger(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return ledger, dir
}

func TestNginxTransactionLedgerRequiresCanonicalEndpoint(t *testing.T) {
	for _, endpoint := range []string{"[example.test]:22", "[not:an:ipv6]:22"} {
		t.Run(endpoint, func(t *testing.T) {
			ledger, _ := testNginxLedger(t)
			r := testNginxLedgerRecord(1)
			r.Instance.Endpoint = endpoint
			if err := ledger.Create(t.Context(), r); !errors.Is(err, ErrNginxTransactionConflict) {
				t.Errorf("noncanonical endpoint %q accepted: %v", endpoint, err)
			}
		})
	}
	ledger, _ := testNginxLedger(t)
	r := testNginxLedgerRecord(2)
	r.Instance.Endpoint = "[2001:db8::1]:22"
	if err := ledger.Create(t.Context(), r); err != nil {
		t.Fatalf("canonical IPv6 address was refused: %v", err)
	}
}

func TestNginxTransactionLedgerRestart(t *testing.T) {
	_, dir := testNginxLedger(t)
	// Read the actual file in a fresh process after the writer has exited.
	for _, action := range []string{"write-before-exit", "restart"} {
		cmd := testNginxLedgerChild(t, dir, action)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", action, err, output)
		}
	}
}

func TestNginxTransactionLedgerCAS(t *testing.T) {
	ledger, _ := testNginxLedger(t)
	ctx := context.Background()
	r := testNginxLedgerRecord(1)
	if err := ledger.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	next := r
	next.Stage, next.Disk = NginxTransactionBackingUp, NginxTransactionOriginal
	if err := ledger.Update(ctx, r, next); err != nil {
		t.Fatal(err)
	}
	settled := r
	settled.Terminal = NginxTransactionLocalNotDispatched
	if err := ledger.Update(ctx, r, settled); !errors.Is(err, ErrNginxTransactionConflict) {
		t.Fatalf("stale CAS: %v", err)
	}
	wrongVersion := next
	wrongVersion.ExpectedVersion[0] ^= 1
	wrongVersion.Terminal = NginxTransactionLocalNotDispatched
	if err := ledger.Update(ctx, next, wrongVersion); !errors.Is(err, ErrNginxTransactionConflict) {
		t.Fatalf("changed immutable version: %v", err)
	}
	if got, err := ledger.Get(ctx, r.ID); err != nil || got != next {
		t.Fatalf("record changed after refusal: %+v, %v", got, err)
	}
	if err := ledger.Create(ctx, r); !errors.Is(err, ErrNginxTransactionConflict) {
		t.Fatalf("reused operation ID: %v", err)
	}
}

func TestNginxTransactionLedgerCorruption(t *testing.T) {
	ctx := context.Background()
	for _, name := range []string{"missing", "truncated", "wrong version", "changed metadata", "duplicate key with valid checksum", "impossible state with valid checksum", "missing lock"} {
		t.Run(name, func(t *testing.T) {
			ledger, dir := testNginxLedger(t)
			r := testNginxLedgerRecord(1)
			if err := ledger.Create(ctx, r); err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(dir, "nginx-transactions.ledger")
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "missing":
				err = os.Remove(p)
			case "missing lock":
				err = os.Remove(filepath.Join(dir, "nginx-transactions.lock"))
			default:
				switch name {
				case "truncated":
					data = data[:len(data)/2]
				case "wrong version":
					data[0] ^= 1
				case "changed metadata":
					data = bytes.Replace(data, []byte(`"Terminal":0`), []byte(`"Terminal":1`), 1)
				case "duplicate key with valid checksum", "impossible state with valid checksum":
					const headerSize = len("FINALLYSHELL_NGINX_TX_V1\n")
					body := data[headerSize+sha256.Size:]
					if name == "duplicate key with valid checksum" {
						body = bytes.Replace(body, []byte(`"Terminal":0`), []byte(`"Terminal":0,"Terminal":1`), 1)
					} else {
						body = bytes.Replace(body, []byte(`"Disk":0`), []byte(`"Disk":2`), 1)
					}
					digest := sha256.Sum256(body)
					data = append(append(data[:headerSize], digest[:]...), body...)
				}
				err = os.WriteFile(p, data, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := OpenNginxTransactionLedger(ctx, dir); !errors.Is(err, ErrNginxTransactionUnavailable) {
				t.Fatalf("open damaged store: %v", err)
			}
			if _, err := InitializeNginxTransactionLedger(ctx, dir); err == nil {
				t.Fatal("initialization overwrote incomplete store")
			}
			r.ID[0]++
			if err := ledger.Create(ctx, r); !errors.Is(err, ErrNginxTransactionUnavailable) {
				t.Fatalf("already-open handle accepted damaged store: %v", err)
			}
		})
	}
}

func TestNginxTransactionLedgerRestoreParent(t *testing.T) {
	ledger, _ := testNginxLedger(t)
	ctx := context.Background()
	r := testNginxLedgerRecord(1)
	if err := ledger.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	var next NginxTransactionRecord
	advance := func() {
		t.Helper()
		if err := ledger.Update(ctx, r, next); err != nil {
			t.Fatal(err)
		}
		r = next
	}
	next = r
	next.Stage, next.Disk = NginxTransactionBackingUp, NginxTransactionOriginal
	advance()
	next.BackupVerdict = NginxTransactionAccepted
	next.Backup = NginxTransactionBackup{ID: NginxTransactionFileID{1, 5}, Token: NginxTransactionID{9}, Digest: r.Original.Digest, Size: r.Original.Size}
	advance()
	next.Stage, next.Check = NginxTransactionValidating, NginxTransactionCheckUnknown
	advance()
	next.ValidationVerdict, next.Check = NginxTransactionAccepted, NginxTransactionPassed
	next.ValidatedSurrounding = r.Surrounding
	advance()
	next.Stage, next.Disk = NginxTransactionCommitting, NginxTransactionDiskUnknown
	advance()
	next.CommitVerdict, next.Disk = NginxTransactionAccepted, NginxTransactionInstalled
	next.Installed = r.Original
	next.Installed.ID.Inode += 2
	next.Installed.Digest, next.Installed.Size = r.Candidate, r.CandidateSize
	advance()
	child := testNginxLedgerRecord(2)
	child.Parent, child.Original = r.ID, r.Installed
	child.Candidate, child.CandidateSize = r.Original.Digest, r.Original.Size
	if err := ledger.Create(ctx, child); !errors.Is(err, ErrNginxTransactionBusy) {
		t.Fatalf("unsettled parent: %v", err)
	}
	next.Terminal, next.Restorable = NginxTransactionTerminalObservation, true
	next.TerminalDigest = r.Surrounding
	bad := next
	bad.TerminalDigest[0] ^= 1
	if err := ledger.Update(ctx, r, bad); !errors.Is(err, ErrNginxTransactionConflict) {
		t.Fatalf("wrong terminal observation version: %v", err)
	}
	advance()
	wrong := child
	wrong.Surrounding[0] ^= 1
	if err := ledger.Create(ctx, wrong); !errors.Is(err, ErrNginxTransactionConflict) {
		t.Fatalf("inconsistent restore version: %v", err)
	}
	wrong = child
	wrong.Instance.Scope = "wrong-scope"
	if err := ledger.Create(ctx, wrong); !errors.Is(err, ErrNginxTransactionConflict) {
		t.Fatalf("wrong restore domain: %v", err)
	}
	if err := ledger.Create(ctx, child); err != nil {
		t.Fatal(err)
	}
	done := child
	done.Terminal = NginxTransactionLocalNotDispatched
	if err := ledger.Update(ctx, child, done); err != nil {
		t.Fatal(err)
	}
	latest, err := ledger.Latest(ctx, NginxTransactionDomain{r.Instance.HostKey, r.Instance.Scope})
	if err != nil || latest != child.ID {
		t.Fatalf("latest after restore: %x, %v", latest, err)
	}
	child.ID[0]++
	if err := ledger.Create(ctx, child); !errors.Is(err, ErrNginxTransactionConflict) {
		t.Fatalf("stale restore parent: %v", err)
	}
}

func TestNginxTransactionLedgerCrossProcessCreate(t *testing.T) {
	ledger, dir := testNginxLedger(t)
	output := raceNginxLedgerProcesses(t, dir, "create-a", "create-b")
	if strings.Count(output, "created") != 1 || strings.Count(output, "occupied") != 1 {
		t.Fatalf("expected exactly one creator: %s", output)
	}
	pending, err := ledger.Pending(context.Background())
	if err != nil || len(pending) != 1 {
		t.Fatalf("expected one unresolved record: %+v, %v", pending, err)
	}
}

func TestNginxTransactionLedgerCrossProcessCAS(t *testing.T) {
	ledger, dir := testNginxLedger(t)
	r := testNginxLedgerRecord(1)
	ctx := context.Background()
	if err := ledger.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	output := raceNginxLedgerProcesses(t, dir, "update-a", "update-b")
	if strings.Count(output, "updated") != 1 || strings.Count(output, "conflict") != 1 {
		t.Fatalf("expected exactly one CAS winner: %s", output)
	}
	got, err := ledger.Get(ctx, r.ID)
	if err != nil || got.Terminal != NginxTransactionLocalNotDispatched {
		t.Fatalf("did not persist winning update: %+v, %v", got, err)
	}
}

func raceNginxLedgerProcesses(t *testing.T, dir, a, b string) string {
	t.Helper()
	cmdA := testNginxLedgerChild(t, dir, a)
	cmdB := testNginxLedgerChild(t, dir, b)
	start := func(cmd *exec.Cmd) (io.WriteCloser, *bytes.Buffer) {
		t.Helper()
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out := new(bytes.Buffer)
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return stdin, out
	}
	stdinA, outA := start(cmdA)
	stdinB, outB := start(cmdB)
	_ = stdinA.Close()
	_ = stdinB.Close()
	errA, errB := cmdA.Wait(), cmdB.Wait()
	if errA != nil || errB != nil {
		t.Fatalf("child processes: %v %v\n%s\n%s", errA, errB, outA, outB)
	}
	return outA.String() + outB.String()
}

func TestNginxTransactionLedgerProcessExit(t *testing.T) {
	ledger, dir := testNginxLedger(t)
	ctx := context.Background()
	r := testNginxLedgerRecord(1)
	if err := ledger.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	cmd := testNginxLedgerChild(t, dir, "hold-lock")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	// The child already took the kernel lock and staged a partial file.
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() && scanner.Text() != "NGINX_LEDGER_LOCKED" {
	}
	if scanner.Text() != "NGINX_LEDGER_LOCKED" {
		t.Fatalf("child never acquired lock: %s, %v", scanner.Text(), scanner.Err())
	}
	blocked, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := ledger.Pending(blocked); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("another process held the lock; read should not proceed: %v", err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	fresh, cancelFresh := context.WithTimeout(ctx, 5*time.Second)
	defer cancelFresh()
	reopened, err := OpenNginxTransactionLedger(fresh, dir)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := reopened.Pending(fresh)
	if err != nil || len(pending) != 1 || pending[0] != r {
		t.Fatalf("interrupted write changed the pending record: %+v, %v", pending, err)
	}
	r.ID[0]++
	if err := reopened.Create(fresh, r); !errors.Is(err, ErrNginxTransactionBusy) {
		t.Fatalf("OS lock release also released the durable domain: %v", err)
	}
}

func TestNginxTransactionLedgerLocalOnly(t *testing.T) {
	ledger, dir := testNginxLedger(t)
	t.Setenv("FINALLYSHELL_DIR", dir)
	r := testNginxLedgerRecord(1)
	if err := ledger.Create(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "nginx-transactions.ledger"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"original", "candidate", "launch-context", "all dependencies"} {
		if bytes.Contains(data, []byte(secret)) {
			t.Errorf("raw input persisted: %q", secret)
		}
	}
	snapshot, err := SaveBackup(NewStore(), Settings{}, nil, nil, time.Now(), "fixture", "fixture", "prepull", "")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join(backupsDir(), snapshot.ID))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "nginx-transactions") {
			t.Errorf("local configuration backup copied transaction state: %s", entry.Name())
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(dir, "nginx-transactions.ledger"))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("ledger permissions: %v, %v", info, err)
		}
	}
}

func testNginxLedgerChild(t *testing.T, dir, action string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNginxTransactionLedgerProcess$", "-test.v")
	cmd.Env = append(os.Environ(), "TEST_FINALLYSHELL_NGINX_LEDGER_DIR="+dir, "TEST_FINALLYSHELL_NGINX_LEDGER_ACTION="+action)
	return cmd
}

func TestNginxTransactionLedgerProcess(t *testing.T) {
	action := os.Getenv("TEST_FINALLYSHELL_NGINX_LEDGER_ACTION")
	if action == "" {
		return
	}
	ctx := context.Background()
	dir := os.Getenv("TEST_FINALLYSHELL_NGINX_LEDGER_DIR")
	ledger, err := OpenNginxTransactionLedger(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if action == "write-before-exit" {
		r := testNginxLedgerRecord(1)
		if err := ledger.Create(ctx, r); err != nil {
			t.Fatal(err)
		}
		next := r
		next.Stage, next.Disk = NginxTransactionBackingUp, NginxTransactionOriginal
		if err := ledger.Update(ctx, r, next); err != nil {
			t.Fatal(err)
		}
		return
	}
	if action == "restart" {
		pending, err := ledger.Pending(ctx)
		r := testNginxLedgerRecord(1)
		r.Stage, r.Disk = NginxTransactionBackingUp, NginxTransactionOriginal
		if err != nil || len(pending) != 1 || pending[0] != r {
			t.Fatalf("did not restore pending record: %+v, %v", pending, err)
		}
		alias := testNginxLedgerRecord(2)
		alias.Instance.Endpoint, alias.Instance.Boot, alias.Instance.PID = "alias.test:2222", "new-boot", 200
		if err := ledger.Create(ctx, alias); !errors.Is(err, ErrNginxTransactionBusy) {
			t.Fatalf("alias and new master released lock: %v", err)
		}
		// An independent, verified scope may proceed.
		alias.Instance.Scope = "independent-scope"
		if err := ledger.Create(ctx, alias); err != nil {
			t.Fatal(err)
		}
		r.Terminal = NginxTransactionLocalNotDispatched
		if err := ledger.Update(ctx, pending[0], r); err != nil {
			t.Fatal(err)
		}
		alias.ID[0]++
		alias.Instance.Scope = "nginx-control"
		if err := ledger.Create(ctx, alias); err != nil {
			t.Fatalf("known terminal record did not release lock: %v", err)
		}
		return
	}
	if action == "hold-lock" {
		f, err := os.OpenFile(filepath.Join(dir, nginxTransactionLock), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		ok, err := tryNginxLedgerLock(f)
		if !ok || err != nil {
			t.Fatalf("child kernel lock: %v, %v", ok, err)
		}
		if err := os.WriteFile(filepath.Join(dir, nginxTransactionFile+".partial.tmp"), []byte("interrupted write"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(os.Stdout, "NGINX_LEDGER_LOCKED\n"); err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
		return
	}
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		t.Fatal(err)
	}
	r := testNginxLedgerRecord(1)
	if action == "update-a" || action == "update-b" {
		next := r
		next.Terminal = NginxTransactionLocalNotDispatched
		if action == "update-b" {
			next.Disk = NginxTransactionOriginal
		}
		switch err := ledger.Update(ctx, r, next); {
		case err == nil:
			t.Log("updated")
		case errors.Is(err, ErrNginxTransactionConflict):
			t.Log("conflict")
		default:
			t.Fatal(err)
		}
		return
	}
	if action == "create-b" {
		r.ID[0]++
		r.Instance.Endpoint, r.Instance.PID = "alias.test:22", 999
	}
	switch err := ledger.Create(ctx, r); {
	case err == nil:
		t.Log("created")
	case errors.Is(err, ErrNginxTransactionBusy):
		t.Log("occupied")
	default:
		t.Fatal(err)
	}
}
