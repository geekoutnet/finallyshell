package monitor

import (
	"context"
	"errors"
	"testing"

	"finallyshell/internal/config"
)

// A reconnected client has only the read-only observation operation. Dispatch
// of any write phase would reach the nil embedded implementation and fail.
type nginxBoundLedgerObserver struct {
	nginxBoundBackend
	observeOnly func(nginxBoundRecord) (nginxBoundObservation, error)
}

func (b nginxBoundLedgerObserver) observe(_ context.Context, r nginxBoundRecord) (nginxBoundObservation, error) {
	return b.observeOnly(r)
}

func TestNginxBoundLocalLedgerReopenOnlyObserves(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	store, err := config.InitializeNginxTransactionLedger(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	ledger := nginxBoundLocalLedger{store: store}
	evidence := boundEvidence()
	plan := boundPlan(t, evidence)
	initial := nginxBoundRecord{key: plan.key}
	if err := ledger.create(ctx, initial); err != nil {
		t.Fatalf("reserve transaction: %v", err)
	}
	original := initial
	original.outcome.disk = nginxBoundOriginal
	if err := ledger.update(ctx, initial, original); err != nil {
		t.Fatalf("record original disk state: %v", err)
	}
	pending := original
	pending.stage = nginxBoundBackingUp
	if err := ledger.update(ctx, original, pending); err != nil {
		t.Fatalf("persist backup dispatch boundary: %v", err)
	}

	// A new ledger handle and a new transaction client have no in-memory state
	// from the original connection. Changing aliases must not free the lock.
	store, err = config.OpenNginxTransactionLedger(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	ledger = nginxBoundLocalLedger{store: store}
	other := boundPlan(t, evidence).key
	other.instance.domain.endpoint = "alias.example.test:22"
	if err := ledger.create(ctx, nginxBoundRecord{key: other}); !errors.Is(err, errNginxBoundBusy) {
		t.Fatalf("pending domain reused via alias: %v", err)
	}
	domain := plan.key.instance.domain.managementScope()
	if latest, err := ledger.latest(ctx, domain); err != nil || latest != plan.key.id {
		t.Fatalf("the original transaction is no longer the domain's latest: %v", err)
	}
	observations := 0
	backend := nginxBoundLedgerObserver{observeOnly: func(r nginxBoundRecord) (nginxBoundObservation, error) {
		observations++
		if r != pending {
			t.Fatal("observation did not receive the exact persisted transaction")
		}
		return nginxBoundObservation{}, errors.New("terminal receipt unavailable")
	}}
	reconnected := nginxBoundTransactions{ledger: ledger, backend: backend}
	if _, err := reconnected.reconcile(ctx, plan.key.id); !errors.Is(err, errNginxBoundUnknown) || observations != 1 {
		t.Fatalf("reconcile should observe once and retain the unknown result: %d, %v", observations, err)
	}
	if got, err := ledger.get(ctx, plan.key.id); err != nil || got != pending {
		t.Fatalf("the read-only observation changed the pending record: %v", err)
	}
}

func TestNginxBoundLocalLedgerPreservesTransitionRecords(t *testing.T) {
	for _, fault := range []string{"preflight denied", "validation denied", "lost validation receipt", "lost before commit", "lost after commit", "reload denied", "reload old worker", ""} {
		name := fault
		if name == "" {
			name = "effective"
		}
		t.Run(name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			tx, backend, plan := boundHarness(t)
			backend.fault = fault
			var writes []nginxBoundRecord
			backend.ledger.fail = func(r nginxBoundRecord) bool {
				writes = append(writes, r)
				return false
			}
			_, _ = tx.apply(ctx, plan)
			if fault == "lost validation receipt" || fault == "lost before commit" || fault == "lost after commit" {
				if _, err := tx.reconcile(ctx, plan.key.id); err != nil {
					t.Fatalf("resolve the lost receipt in the state machine: %v", err)
				}
			}
			if len(writes) < 2 {
				t.Fatal("transaction did not produce the expected recorded transitions")
			}
			store, err := config.InitializeNginxTransactionLedger(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			ledger := nginxBoundLocalLedger{store: store}
			if err := ledger.create(ctx, writes[0]); err != nil {
				t.Fatalf("reserve transaction: %v", err)
			}
			for n, rec := range writes[1:] {
				if err := ledger.update(ctx, writes[n], rec); err != nil {
					t.Fatalf("persist transition %d (stage=%d, terminal=%d, disk=%d, check=%d, run=%d): %v", n+1,
						rec.stage, rec.terminal, rec.outcome.disk, rec.outcome.check, rec.outcome.run, err)
				}
				if got, err := ledger.get(ctx, plan.key.id); err != nil || got != rec {
					t.Fatalf("restore transition %d: %v", n+1, err)
				}
			}
		})
	}
}
