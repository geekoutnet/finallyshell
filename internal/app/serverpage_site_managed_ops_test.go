package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
)

func managedOpsFixture(t *testing.T) (siteManagedOps, monitor.NginxDockerRequest) {
	t.Helper()
	return managedOpsFixtureIn(t, t.TempDir())
}

func managedOpsFixtureIn(t *testing.T, dir string) (siteManagedOps, monitor.NginxDockerRequest) {
	t.Helper()
	ledger, err := config.InitializeNginxDockerLedger(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	op := siteManagedOps{ledger: ledger, endpoint: "example.invalid:22", user: "operator",
		hostKey: "SHA256:" + base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))}
	id := strings.Repeat("1", 32)
	return op, monitor.NginxDockerRequest{ID: id, DeploymentID: id, EngineID: "engine-1",
		Action: monitor.NginxDockerInstall, Architecture: "amd64", Version: monitor.NginxDockerStableVersion,
		Generation: 1, NotAfter: time.Now().Add(time.Minute).Unix()}
}

func TestSiteManagedDispatchRequiresFreshAuthorization(t *testing.T) {
	op, req := managedOpsFixture(t)
	called := false
	op.run = func(context.Context, string) (string, string, error) {
		called = true
		return "", "", errors.New("unexpected SSH")
	}
	id, _ := config.ParseNginxDockerOperationID(req.ID)
	op.execute(t.Context(), req, func() bool {
		record, err := op.ledger.Get(t.Context(), id)
		if err != nil || record.State != config.NginxDockerDispatching {
			t.Fatalf("authorization preceded durable intent: %v, %v", record.State, err)
		}
		return false
	})
	if got, err := op.ledger.Get(t.Context(), id); called || err != nil || got.State != config.NginxDockerNotDispatched {
		t.Fatalf("stale confirmation dispatched or left a pending record: %v, %v", got.State, err)
	}
}

func TestSiteManagedKnownUnsentReleasesPending(t *testing.T) {
	op, req := managedOpsFixture(t)
	op.run = func(context.Context, string) (string, string, error) {
		return "", "", monitor.ErrScriptNotDispatched
	}
	if _, err := op.execute(t.Context(), req, func() bool { return true }); !errors.Is(err, monitor.ErrScriptNotDispatched) {
		t.Fatalf("known unsent operation lost its classification: %v", err)
	}
	id, _ := config.ParseNginxDockerOperationID(req.ID)
	if record, err := op.ledger.Get(t.Context(), id); err != nil || record.State != config.NginxDockerNotDispatched {
		t.Fatalf("known unsent operation retained its lock: %v, %v", record.State, err)
	}
}

func TestSiteManagedReopenLedgerQueriesOnlyOriginalRequest(t *testing.T) {
	dir := t.TempDir()
	op, req := managedOpsFixtureIn(t, dir)
	calls := 0
	op.run = func(_ context.Context, cmd string) (string, string, error) {
		calls++
		if !strings.Contains(cmd, "'execute'") {
			t.Fatal("initial dispatch did not execute")
		}
		return "", "", context.Canceled
	}
	if _, err := op.execute(t.Context(), req, func() bool { return true }); err == nil {
		t.Fatal("lost connection reported success")
	}
	if _, err := op.execute(t.Context(), req, func() bool { return true }); err == nil || calls != 1 {
		t.Fatal("duplicate operation reached SSH")
	}
	// A new desktop workflow must recover the operation from disk, not from
	// the original dispatcher or its SSH connection.
	ledger, err := config.OpenNginxDockerLedger(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	op = siteManagedOps{ledger: ledger, endpoint: op.endpoint, hostKey: op.hostKey, user: op.user}
	pending, err := ledger.Pending(t.Context())
	if err != nil || len(pending) != 1 || pending[0].State != config.NginxDockerDispatching {
		t.Fatalf("lost operation was not retained: %v, %v", pending, err)
	}
	record := pending[0]
	digest := hex.EncodeToString(record.RequestDigest[:])
	op.run = func(_ context.Context, cmd string) (string, string, error) {
		calls++
		if !strings.Contains(cmd, fmt.Sprintf("'receipt' '%s' '%s' '%s'", req.EngineID, req.ID, digest)) {
			t.Fatal("reconciliation did not query the exact operation")
		}
		return fmt.Sprintf("FINALLYSHELL_NGINX_DOCKER_V1\n{\"id\":%q,\"engine_id\":%q,\"digest\":%q,\"state\":\"succeeded\",\"code\":\"ok\"}", req.ID, req.EngineID, digest), "", nil
	}
	other := op
	other.hostKey += "x"
	if _, err := other.reconcile(t.Context(), record); err == nil || calls != 1 {
		t.Fatal("another host key queried the request")
	}
	otherUser := op
	otherUser.user = "another-operator"
	if _, err := otherUser.reconcile(t.Context(), record); err == nil || calls != 1 {
		t.Fatal("another SSH account queried the request")
	}
	if _, err := op.reconcile(t.Context(), record); err != nil || calls != 2 {
		t.Fatalf("original request did not reconcile: %v", err)
	}
	if err := op.owns(t.Context(), req.EngineID, req.DeploymentID); err != nil {
		t.Fatalf("verified install did not establish local provenance: %v", err)
	}
	if err := other.owns(t.Context(), req.EngineID, req.DeploymentID); err == nil {
		t.Fatal("provenance survived SSH host key change")
	}
}

func TestSiteManagedDoesNotAdoptRemoteDeployment(t *testing.T) {
	op, req := managedOpsFixture(t)
	req.Action = monitor.NginxDockerStop
	req.ID = strings.Repeat("2", 32)
	req.Architecture, req.Version = "", ""
	req.Running = true
	req.ContainerID = strings.Repeat("a", 64)
	req.ImageID = "sha256:" + strings.Repeat("b", 64)
	req.Revision = strings.Repeat("c", 64)
	op.run = func(context.Context, string) (string, string, error) {
		t.Fatal("unowned deployment was modified")
		return "", "", nil
	}
	if _, err := op.execute(t.Context(), req, func() bool { return true }); err == nil {
		t.Fatal("remote metadata alone authorized a write")
	}
}
