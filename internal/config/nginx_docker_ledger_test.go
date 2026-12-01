package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func dockerLedgerRecord(id byte, engine, deployment string) NginxDockerRecord {
	return NginxDockerRecord{
		ID: NginxDockerOperationID{id},
		Target: NginxDockerTarget{
			Endpoint: "example.invalid:22", HostKey: "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
			User: "alice", EngineID: engine, DeploymentID: deployment,
		},
		RequestDigest: sha256.Sum256([]byte("an opaque operation request")),
	}
}

func testDockerLedger(t *testing.T) (context.Context, string, *NginxDockerLedger) {
	t.Helper()
	ctx, dir := context.Background(), t.TempDir()
	l, err := InitializeNginxDockerLedger(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	return ctx, dir, l
}

func TestNginxDockerLedgerOperationIDEncoding(t *testing.T) {
	const encoded = "0001abcdef0000000000000000000000"
	id, err := ParseNginxDockerOperationID(encoded)
	if err != nil || id != (NginxDockerOperationID{0, 1, 0xab, 0xcd, 0xef}) || id.String() != encoded {
		t.Fatalf("operation ID round trip: %v, %v", id, err)
	}
	for _, bad := range []string{"0001ABCDEF0000000000000000000000", "00000000000000000000000000000000", "short", "z001abcdef0000000000000000000000"} {
		if _, err := ParseNginxDockerOperationID(bad); err == nil {
			t.Fatalf("accepted invalid operation ID %q", bad)
		}
	}
}

func TestNginxDockerLedgerValidatesSSHUser(t *testing.T) {
	for _, user := range []string{"", "-ops", ".ops", "ops user", "ops/admin", `ops\admin`, "ops@host", "ops:secret", "ops\n", "用户", strings.Repeat("a", 65)} {
		t.Run(user, func(t *testing.T) {
			ctx, dir, l := testDockerLedger(t)
			r := dockerLedgerRecord(1, "engine-1", "deployment-1")
			r.Target.User = user
			if err := l.Create(ctx, r); !errors.Is(err, ErrNginxDockerLedgerConflict) {
				t.Fatalf("accepted invalid SSH user %q: %v", user, err)
			}
			if err := l.write([]NginxDockerRecord{r}); err != nil {
				t.Fatal(err)
			}
			if _, err := OpenNginxDockerLedger(ctx, dir); !errors.Is(err, ErrNginxDockerLedgerUnavailable) {
				t.Fatalf("opened checksummed record with invalid SSH user %q: %v", user, err)
			}
		})
	}
}

func TestNginxDockerLedgerRecoversByOriginalID(t *testing.T) {
	ctx, dir, l := testDockerLedger(t)
	r := dockerLedgerRecord(1, "engine-1", "deployment-1")
	r.Target.User = "_Ops.user-" + strings.Repeat("a", 54) // 64 bytes
	if _, err := l.Get(ctx, r.ID); !errors.Is(err, ErrNginxDockerLedgerNotFound) {
		t.Fatalf("unknown operation: %v", err)
	}
	if err := l.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	started := r
	started.State = NginxDockerDispatching
	if err := l.Update(ctx, r, started); err != nil {
		t.Fatal(err)
	}
	l, err := OpenNginxDockerLedger(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	got, err := l.Get(ctx, r.ID)
	if err != nil || got != started {
		t.Fatalf("original operation after restart: %+v, %v", got, err)
	}
	wrongAccount := got
	wrongAccount.Target.User = "bob"
	if wrongAccount.Target == got.Target {
		t.Fatal("a different SSH user matched the recovered target")
	}
	settled := wrongAccount
	settled.State = NginxDockerSucceeded
	if err := l.Update(ctx, wrongAccount, settled); !errors.Is(err, ErrNginxDockerLedgerConflict) {
		t.Fatalf("different SSH user settled the recovered operation: %v", err)
	}
	if got, err := l.Pending(ctx); err != nil || len(got) != 1 || got[0] != started {
		t.Fatalf("pending after restart: %+v, %v", got, err)
	}
	changed := r
	changed.RequestDigest[0] ^= 1
	if err := l.Create(ctx, changed); !errors.Is(err, ErrNginxDockerLedgerConflict) {
		t.Fatalf("different request with original ID: %v", err)
	}
	if err := l.Create(ctx, r); !errors.Is(err, ErrNginxDockerLedgerConflict) {
		t.Fatalf("same request must not acquire another dispatch: %v", err)
	}
}

func TestNginxDockerLedgerLocksEngineAndDeploymentAcrossAliases(t *testing.T) {
	ctx, _, l := testDockerLedger(t)
	install := dockerLedgerRecord(1, "engine-1", "")
	if err := l.Create(ctx, install); err != nil {
		t.Fatal(err)
	}
	alias := dockerLedgerRecord(2, "engine-1", "")
	alias.Target.Endpoint = "alias.invalid:2222"
	alias.Target.HostKey = "SHA256:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA"
	alias.Target.User = "bob"
	if err := l.Create(ctx, alias); !errors.Is(err, ErrNginxDockerLedgerBusy) {
		t.Fatalf("alias bypassed first-install lock: %v", err)
	}
	alias.Target.DeploymentID = "deployment-1"
	if err := l.Create(ctx, alias); !errors.Is(err, ErrNginxDockerLedgerBusy) {
		t.Fatalf("known deployment bypassed engine-level lock: %v", err)
	}
	otherEngine := dockerLedgerRecord(3, "engine-2", "deployment-1")
	if err := l.Create(ctx, otherEngine); err != nil {
		t.Fatalf("different engine should be independent: %v", err)
	}
	abandoned := install
	abandoned.State = NginxDockerNotDispatched
	if err := l.Update(ctx, install, abandoned); err != nil {
		t.Fatal(err)
	}
	if err := l.Create(ctx, alias); err != nil {
		t.Fatalf("explicitly undispatched install still blocks: %v", err)
	}
	aliasAgain := alias
	aliasAgain.ID = NginxDockerOperationID{4}
	aliasAgain.Target.User = "alice"
	if err := l.Create(ctx, aliasAgain); !errors.Is(err, ErrNginxDockerLedgerBusy) {
		t.Fatalf("different SSH user bypassed deployment lock: %v", err)
	}
	noDeployment := dockerLedgerRecord(5, "engine-1", "")
	if err := l.Create(ctx, noDeployment); !errors.Is(err, ErrNginxDockerLedgerBusy) {
		t.Fatalf("engine-level install bypassed deployment lock: %v", err)
	}
	otherDeployment := dockerLedgerRecord(6, "engine-1", "deployment-2")
	if err := l.Create(ctx, otherDeployment); err != nil {
		t.Fatalf("different known deployment should be independent: %v", err)
	}
}

func TestNginxDockerLedgerExplicitSettlementAndCAS(t *testing.T) {
	for _, state := range []NginxDockerState{NginxDockerNotDispatched, NginxDockerSucceeded, NginxDockerFailed} {
		ctx, dir, l := testDockerLedger(t)
		r := dockerLedgerRecord(1, "engine-1", "deployment-1")
		if err := l.Create(ctx, r); err != nil {
			t.Fatal(err)
		}
		next := dockerLedgerRecord(2, "engine-1", "deployment-1")
		started, settled := r, r
		started.State, settled.State = NginxDockerDispatching, state
		if state != NginxDockerNotDispatched {
			if err := l.Update(ctx, r, settled); !errors.Is(err, ErrNginxDockerLedgerConflict) {
				t.Fatalf("reported a terminal result before dispatch: %v", err)
			}
		}
		mutated := started
		mutated.Target.Endpoint = "alias.invalid:22"
		if err := l.Update(ctx, r, mutated); !errors.Is(err, ErrNginxDockerLedgerConflict) {
			t.Fatalf("rewrote authenticated endpoint: %v", err)
		}
		mutated = started
		mutated.Target.User = "bob"
		if err := l.Update(ctx, r, mutated); !errors.Is(err, ErrNginxDockerLedgerConflict) {
			t.Fatalf("rewrote SSH login user: %v", err)
		}
		if err := l.Update(ctx, r, started); err != nil {
			t.Fatal(err)
		}
		if err := l.Update(ctx, r, started); !errors.Is(err, ErrNginxDockerLedgerConflict) {
			t.Fatalf("stale dispatch claim succeeded: %v", err)
		}
		if err := l.Update(ctx, started, started); !errors.Is(err, ErrNginxDockerLedgerConflict) {
			t.Fatalf("no-op dispatch claim succeeded: %v", err)
		}
		if err := l.Create(ctx, next); !errors.Is(err, ErrNginxDockerLedgerBusy) {
			t.Fatalf("indeterminate dispatch released scope: %v", err)
		}
		if err := l.Update(ctx, started, settled); err != nil {
			t.Fatal(err)
		}
		l, err := OpenNginxDockerLedger(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := l.Update(ctx, settled, started); !errors.Is(err, ErrNginxDockerLedgerConflict) {
			t.Fatalf("terminal record rewound: %v", err)
		}
		if err := l.Create(ctx, next); err != nil {
			t.Fatalf("terminal operation still blocks: %v", err)
		}
		if got, err := l.Get(ctx, r.ID); err != nil || got != settled {
			t.Fatalf("settled operation overwritten: %+v, %v", got, err)
		}
	}
}

func TestNginxDockerLedgerNeverRecreatesMissingOrCorruptFiles(t *testing.T) {
	ctx := context.Background()
	fresh := t.TempDir()
	if _, err := OpenNginxDockerLedger(ctx, fresh); !errors.Is(err, ErrNginxDockerLedgerUnavailable) {
		t.Fatalf("uninitialized open: %v", err)
	}
	if entries, err := os.ReadDir(fresh); err != nil || len(entries) != 0 {
		t.Fatalf("read created files: %v, %v", entries, err)
	}
	for _, fault := range []string{"checksum", "missing-user-field", "missing-data", "missing-lock"} {
		t.Run(fault, func(t *testing.T) {
			ctx, dir, l := testDockerLedger(t)
			r := dockerLedgerRecord(1, "engine-1", "")
			if err := l.Create(ctx, r); err != nil {
				t.Fatal(err)
			}
			file, marker := filepath.Join(dir, nginxDockerLedgerFile), filepath.Join(dir, nginxDockerLedgerLock)
			switch fault {
			case "checksum":
				payload, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				payload[len(payload)-1] ^= 1
				if err := os.WriteFile(file, payload, 0o600); err != nil {
					t.Fatal(err)
				}
			case "missing-user-field":
				payload, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				const headerLen = len(nginxDockerLedgerHeader)
				body := payload[headerLen+sha256.Size:]
				legacy := bytes.Replace(body, []byte(`"User":"alice",`), nil, 1)
				if bytes.Equal(body, legacy) {
					t.Fatal("fixture did not contain a persisted SSH user")
				}
				digest := sha256.Sum256(legacy)
				if err := os.WriteFile(file, bytes.Join([][]byte{payload[:headerLen], digest[:], legacy}, nil), 0o600); err != nil {
					t.Fatal(err)
				}
			case "missing-data":
				if err := os.Remove(file); err != nil {
					t.Fatal(err)
				}
			case "missing-lock":
				if err := os.Remove(marker); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := l.Get(ctx, r.ID); !errors.Is(err, ErrNginxDockerLedgerUnavailable) {
				t.Fatalf("cached handle returned data after fault: %v", err)
			}
			if _, err := OpenNginxDockerLedger(ctx, dir); !errors.Is(err, ErrNginxDockerLedgerUnavailable) {
				t.Fatalf("fault was not propagated: %v", err)
			}
			if _, err := InitializeNginxDockerLedger(ctx, dir); !errors.Is(err, ErrNginxDockerLedgerUnavailable) {
				t.Fatalf("damaged ledger was reinitialized: %v", err)
			}
			if err := l.Create(ctx, dockerLedgerRecord(2, "engine-1", "")); !errors.Is(err, ErrNginxDockerLedgerUnavailable) {
				t.Fatalf("mutation proceeded after corruption: %v", err)
			}
		})
	}
}

func TestNginxDockerLedgerStoresOnlyTypedMetadata(t *testing.T) {
	ctx, dir, l := testDockerLedger(t)
	r := dockerLedgerRecord(1, "ABCD:1234:EFGH", "deployment-1")
	body := []byte("server { set $password sensitive; } https://panel.invalid/")
	r.RequestDigest = sha256.Sum256(body)
	for _, target := range []NginxDockerTarget{
		{Endpoint: "https://panel.invalid:22", HostKey: r.Target.HostKey, User: r.Target.User, EngineID: r.Target.EngineID, DeploymentID: r.Target.DeploymentID},
		{Endpoint: r.Target.Endpoint, HostKey: "secret-key", User: r.Target.User, EngineID: r.Target.EngineID, DeploymentID: r.Target.DeploymentID},
		{Endpoint: r.Target.Endpoint, HostKey: r.Target.HostKey, User: r.Target.User, DeploymentID: r.Target.DeploymentID},
		{Endpoint: r.Target.Endpoint, HostKey: r.Target.HostKey, User: r.Target.User, EngineID: r.Target.EngineID, DeploymentID: "https://panel.invalid/"},
	} {
		bad := r
		bad.Target = target
		if err := l.Create(ctx, bad); !errors.Is(err, ErrNginxDockerLedgerConflict) {
			t.Fatalf("accepted malformed identity %+v: %v", target, err)
		}
	}
	if err := l.Create(ctx, r); err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(filepath.Join(dir, nginxDockerLedgerFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range [][]byte{body, []byte("sensitive"), []byte("panel.invalid"), []byte("secret-key")} {
		if bytes.Contains(disk, secret) {
			t.Fatalf("unexpected raw request material in ledger: %q", secret)
		}
	}
}

func TestNginxDockerLedgerCrossProcessCreate(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, dir, l := testDockerLedger(t)
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestNginxDockerLedgerChild$")
	child.Env = append(os.Environ(), "FINALLYSHELL_TEST_DOCKER_LEDGER_DIR="+dir)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	localErr := l.Create(ctx, dockerLedgerRecord(1, "engine-1", ""))
	childErr := child.Wait()
	pending, err := l.Pending(ctx)
	if childErr != nil || (localErr != nil && !errors.Is(localErr, ErrNginxDockerLedgerBusy)) || err != nil || len(pending) != 1 {
		t.Fatalf("cross-process reservation: local=%v child=%v pending=%+v, %v", localErr, childErr, pending, err)
	}
}

func TestNginxDockerLedgerChild(t *testing.T) {
	dir := os.Getenv("FINALLYSHELL_TEST_DOCKER_LEDGER_DIR")
	if dir == "" {
		t.Skip("subprocess only")
	}
	ctx := context.Background()
	l, err := OpenNginxDockerLedger(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	r := dockerLedgerRecord(2, "engine-1", "deployment-1")
	r.Target.Endpoint = "alias.invalid:22"
	if err := l.Create(ctx, r); err != nil && !errors.Is(err, ErrNginxDockerLedgerBusy) {
		t.Fatal(err)
	}
}
