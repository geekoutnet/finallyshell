package monitor

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
)

// 同一账本实例可由新的事务所有者读取；每次写入都是比较并更新。
type boundTestLedger struct {
	mu        sync.Mutex
	records   map[nginxBoundOpID]nginxBoundRecord
	latestIDs map[nginxBoundManagementScope]nginxBoundOpID
	fail      func(nginxBoundRecord) bool
}

func (l *boundTestLedger) get(_ context.Context, id nginxBoundOpID) (nginxBoundRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r, ok := l.records[id]
	if !ok {
		return r, errNginxBoundLedger
	}
	return r, nil
}

func (l *boundTestLedger) latest(_ context.Context, domain nginxBoundManagementScope) (nginxBoundOpID, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	id := l.latestIDs[domain]
	r, ok := l.records[id]
	if !ok || !r.valid(id) || r.key.instance.domain.managementScope() != domain {
		return nginxBoundOpID{}, errNginxBoundLedger
	}
	return id, nil
}

func (l *boundTestLedger) create(_ context.Context, r nginxBoundRecord) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil && l.fail(r) {
		return errNginxBoundLedger
	}
	id, domain := r.key.id, r.key.instance.domain.managementScope()
	if _, exists := l.records[id]; exists {
		return errNginxBoundLedger
	}
	previousID := l.latestIDs[domain]
	prior, found := l.records[previousID]
	if previousID != (nginxBoundOpID{}) {
		if !found || !prior.valid(previousID) || prior.key.instance.domain.managementScope() != domain {
			return errNginxBoundLedger
		}
		if !prior.settled() {
			return errNginxBoundBusy
		}
	}
	if r.key.parent != (nginxBoundOpID{}) && (r.key.parent != prior.key.id || !prior.outcome.restore ||
		r.key.instance != prior.key.instance || r.key.original != prior.commit.target || r.key.surrounding != prior.key.surrounding ||
		r.key.desired != prior.backup.ref.digest || r.key.desiredSize != prior.backup.ref.size) {
		return errNginxBoundConflict
	}
	l.records[id], l.latestIDs[domain] = r, id
	return nil
}

func (l *boundTestLedger) update(_ context.Context, prev, next nginxBoundRecord) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.records[prev.key.id] != prev || prev.key != next.key || (l.fail != nil && l.fail(next)) {
		return errNginxBoundLedger
	}
	l.records[prev.key.id] = next
	return nil
}

type boundTestBackend struct {
	t           *testing.T
	ledger      *boundTestLedger
	evidence    nginxBoundEvidence
	text        string
	calls       []string
	fault       string
	hook        func(string)
	backupData  map[nginxBoundOpID]nginxBoundBackupRead
	observation nginxBoundObservation
}

func boundHarness(t *testing.T) (*nginxBoundTransactions, *boundTestBackend, nginxBoundPlan) {
	t.Helper()
	l := &boundTestLedger{records: make(map[nginxBoundOpID]nginxBoundRecord), latestIDs: make(map[nginxBoundManagementScope]nginxBoundOpID)}
	b := &boundTestBackend{t: t, ledger: l, evidence: boundEvidence(), text: "old\r\n", backupData: make(map[nginxBoundOpID]nginxBoundBackupRead)}
	return &nginxBoundTransactions{ledger: l, backend: b}, b, boundPlan(t, b.evidence)
}

func (b *boundTestBackend) call(name string, p nginxBoundPlan, stage nginxBoundStage) {
	b.calls = append(b.calls, name)
	if stage != nginxBoundStart {
		r, err := b.ledger.get(context.Background(), p.key.id)
		if err != nil || r.key != p.key || r.stage != stage || r.settled() {
			b.t.Errorf("%s ran without its own durable pending marker", name)
		}
		b.observation.key, b.observation.stage = p.key, stage
	}
	if b.hook != nil {
		b.hook(name)
	}
}

var boundWireErr = errors.New("backend diagnostic must not propagate")

func (b *boundTestBackend) preflight(_ context.Context, p nginxBoundPlan) (nginxBoundSnapshot, error) {
	b.call("preflight", p, nginxBoundStart)
	if b.fault == "preflight denied" {
		return nginxBoundSnapshot{}, errNginxBoundDenied
	}
	b.observation = nginxBoundObservation{key: p.key}
	return verifyNginxBoundSnapshot(b.evidence)
}

func (b *boundTestBackend) backup(_ context.Context, p nginxBoundPlan) (nginxBoundBackup, error) {
	b.call("backup", p, nginxBoundBackingUp)
	if b.fault == "backup denied" {
		return nginxBoundBackup{key: p.key, verdict: nginxBoundRefused}, nil
	}
	ref := nginxBoundBackupRef{nginxBoundFileID{2, uint64(100 + len(b.backupData))}, p.key.id, boundDigest(b.text), int64(len(b.text))}
	b.backupData[p.key.id] = nginxBoundBackupRead{p.key, ref, []byte(b.text)}
	r := nginxBoundBackup{p.key, ref, nginxBoundAccepted}
	b.observation.backup = r
	if b.fault == "lost backup" {
		return nginxBoundBackup{}, boundWireErr
	}
	return r, nil
}

func (b *boundTestBackend) validate(_ context.Context, p nginxBoundPlan, backup nginxBoundBackup) (nginxBoundValidation, error) {
	b.call("validate", p, nginxBoundValidating)
	r := nginxBoundValidation{p.key, backup.ref, p.key.surrounding, nginxBoundAccepted}
	switch b.fault {
	case "validation denied":
		r.verdict, r.surrounding = nginxBoundRefused, nginxBoundDigest{}
	case "wrong validation id":
		r.key.id[0] ^= 1
	case "wrong validation digest":
		r.key.desired[0] ^= 1
	case "wrong validation graph":
		r.surrounding[0] ^= 1
	}
	if b.fault == "lost validation receipt" {
		return nginxBoundValidation{}, boundWireErr
	}
	b.observation.validation = r
	return r, nil
}

func (b *boundTestBackend) commit(_ context.Context, p nginxBoundPlan, v nginxBoundValidation) (nginxBoundCommit, error) {
	b.call("commit", p, nginxBoundCommitting)
	r := nginxBoundCommit{key: p.key, backup: v.backup, verdict: nginxBoundAccepted}
	if b.fault == "lost before commit" {
		return nginxBoundCommit{}, boundWireErr
	}
	version, _ := boundSnapshot(b.t, b.evidence).versions(p.key.original.path)
	if version != p.key.version || b.evidence.live != p.key.instance || b.fault == "commit denied" {
		if b.fault == "commit denied" {
			r.verdict = nginxBoundRefused
		} else {
			r.verdict = nginxBoundChanged
		}
		b.observation.commit = r
		if b.fault == "lost changed receipt" {
			return nginxBoundCommit{}, boundWireErr
		}
		return r, nil
	}
	b.text = p.candidate
	f := &b.evidence.files[1]
	f.id.inode += 1000 // 模拟替换生成新 inode，不与其它配置文件重号。
	f.digest, f.size = boundDigest(b.text), int64(len(b.text))
	r.target = *f
	b.observation.commit = r
	if b.fault == "lost after commit" {
		return nginxBoundCommit{}, boundWireErr
	}
	if b.fault == "wrong commit identity" {
		r.backup.id.inode++
	}
	return r, nil
}

func (b *boundTestBackend) reload(_ context.Context, p nginxBoundPlan, c nginxBoundCommit) (nginxBoundReload, error) {
	b.call("reload", p, nginxBoundReloading)
	r := nginxBoundReload{p.key, c.target, nginxBoundAccepted}
	switch b.fault {
	case "reload denied":
		r.verdict = nginxBoundRefused
	case "reload old worker":
		b.observation.runtime = nginxBoundRunEvidence{before: boundDigest("old"), after: boundDigest("old"), oldBusiness: true}
	case "reload unverified":
		b.observation.runtime = nginxBoundRunEvidence{before: boundDigest("old"), after: boundDigest("new"), attributed: true}
	case "unattributed business":
		b.observation.runtime = nginxBoundRunEvidence{before: boundDigest("old"), after: boundDigest("new"), newBusiness: true}
	default:
		b.observation.runtime = nginxBoundRunEvidence{before: boundDigest("old"), after: boundDigest("new"), attributed: true, newBusiness: true}
	}
	if b.fault == "lost reload" {
		return nginxBoundReload{}, boundWireErr
	}
	b.observation.reload = r
	return r, nil
}

func (b *boundTestBackend) observe(_ context.Context, r nginxBoundRecord) (nginxBoundObservation, error) {
	b.call("observe", nginxBoundPlan{}, nginxBoundStart)
	if b.fault == "observe denied" {
		return nginxBoundObservation{}, boundWireErr
	}
	o := b.observation
	o.terminal = b.fault != "still in flight"
	o.notCommitted = o.commit.verdict != nginxBoundAccepted && b.fault != "no terminal commit evidence"
	o.current = boundSnapshot(b.t, b.evidence)
	if b.fault == "wrong observation stage" {
		o.stage--
	}
	if b.fault == "wrong observation id" {
		o.key.id[0] ^= 1
	}
	if b.fault == "tampered reference" {
		o.backup.ref.id.inode++
	}
	if b.fault == "no commit receipt" {
		o.commit = nginxBoundCommit{}
	}
	if b.fault == "no backup receipt" {
		o.backup = nginxBoundBackup{}
	}
	return o, nil
}

func (b *boundTestBackend) readBackup(_ context.Context, key nginxBoundKey, ref nginxBoundBackupRef, limit int64) (nginxBoundBackupRead, error) {
	b.call("readBackup", nginxBoundPlan{}, nginxBoundStart)
	r := b.backupData[key.id]
	if r.ref != ref || limit != ref.size || limit > SystemEditLimit {
		b.t.Error("backup read did not use its recorded identity and exact bound")
		return nginxBoundBackupRead{}, boundWireErr
	}
	switch b.fault {
	case "tampered bytes":
		r.data = []byte(strings.Repeat("x", len(r.data)))
	case "oversized read":
		r.data = append(r.data, 'x')
	case "replaced backup":
		r.ref.id.inode++
	case "wrong backup transaction":
		r.key.id[0] ^= 1
	}
	return r, nil
}

func boundWantCalls(t *testing.T, b *boundTestBackend, want ...string) {
	t.Helper()
	if !slices.Equal(b.calls, want) {
		t.Fatalf("calls = %v, want %v", b.calls, want)
	}
}

func TestNginxBoundApplyPermission(t *testing.T) {
	for _, tc := range []struct {
		fault string
		calls []string
		disk  nginxBoundDisk
		check nginxBoundCheck
	}{
		{"preflight denied", []string{"preflight"}, nginxBoundNotCommitted, nginxBoundNotChecked},
		{"backup denied", []string{"preflight", "backup"}, nginxBoundOriginal, nginxBoundNotChecked},
		{"commit denied", []string{"preflight", "backup", "validate", "commit"}, nginxBoundOriginal, nginxBoundPassed},
		{"reload denied", []string{"preflight", "backup", "validate", "commit", "reload"}, nginxBoundInstalled, nginxBoundPassed},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			tx, b, p := boundHarness(t)
			b.fault = tc.fault
			o, err := tx.apply(t.Context(), p)
			if !errors.Is(err, errNginxBoundDenied) || o.disk != tc.disk || o.check != tc.check || o.run != nginxBoundNoSignal {
				t.Fatalf("outcome = %+v, %v", o, err)
			}
			boundWantCalls(t, b, tc.calls...)
		})
	}
}

func TestNginxBoundApplyValidation(t *testing.T) {
	for _, fault := range []string{"validation denied", "wrong validation id", "wrong validation digest", "wrong validation graph"} {
		t.Run(fault, func(t *testing.T) {
			tx, b, p := boundHarness(t)
			b.fault = fault
			o, err := tx.apply(t.Context(), p)
			want := nginxBoundCheckUnknown
			if fault == "validation denied" {
				want = nginxBoundRejected
			}
			if err == nil || o.disk != nginxBoundOriginal || o.check != want || o.run != nginxBoundNoSignal || !o.backup || b.text != "old\r\n" {
				t.Fatalf("outcome = %+v, %v, disk = %q", o, err, b.text)
			}
			boundWantCalls(t, b, "preflight", "backup", "validate")
		})
	}
}

func TestNginxBoundApplyReloadUnverified(t *testing.T) {
	for _, tc := range []struct {
		fault string
		run   nginxBoundRun
	}{
		{"reload unverified", nginxBoundRequested}, {"unattributed business", nginxBoundRequested},
		{"reload old worker", nginxBoundOld}, {"", nginxBoundEffective},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			tx, b, p := boundHarness(t)
			b.fault = tc.fault
			o, err := tx.apply(t.Context(), p)
			if (err != nil) != (tc.run == nginxBoundRequested) || o.disk != nginxBoundInstalled || o.run != tc.run || !o.backup {
				t.Fatalf("outcome = %+v, %v", o, err)
			}
			boundWantCalls(t, b, "preflight", "backup", "validate", "commit", "reload", "observe")
			if tc.run == nginxBoundRequested {
				b.calls = nil
				if _, err := tx.prepareRestore(t.Context(), p.key.id); !errors.Is(err, errNginxBoundUnknown) {
					t.Fatalf("unverified runtime allowed restore: %v", err)
				}
				boundWantCalls(t, b)
			}
		})
	}
}

func TestNginxBoundApplyRequiresLedger(t *testing.T) {
	for i, n := range []string{"start", "backup", "validate", "commit", "reload"} {
		t.Run(n, func(t *testing.T) {
			tx, b, p := boundHarness(t)
			b.ledger.fail = func(r nginxBoundRecord) bool { return r.stage == nginxBoundStage(i) }
			_, err := tx.apply(t.Context(), p)
			if !errors.Is(err, errNginxBoundLedger) {
				t.Fatalf("got %v", err)
			}
			boundWantCalls(t, b, []string{"preflight", "backup", "validate", "commit"}[:i]...)
		})
	}
}

func TestNginxBoundApplyRejectsMissingOrCorruptLedger(t *testing.T) {
	for _, damage := range []string{"unavailable", "missing active record", "corrupt active record"} {
		t.Run(damage, func(t *testing.T) {
			tx, b, p := boundHarness(t)
			blocked, err := newNginxBoundPlan(boundSnapshot(t, b.evidence), boundLeaf, []byte("earlier edit"))
			if err != nil {
				t.Fatal(err)
			}
			b.ledger.latestIDs[p.key.instance.domain.managementScope()] = blocked.key.id
			switch damage {
			case "unavailable":
				tx.ledger = nil
			case "corrupt active record":
				b.ledger.records[blocked.key.id] = nginxBoundRecord{key: blocked.key, stage: 255}
			}
			if _, err := tx.apply(t.Context(), p); !errors.Is(err, errNginxBoundLedger) {
				t.Fatalf("apply with %s ledger: %v", damage, err)
			}
			if _, err := tx.reconcile(t.Context(), blocked.key.id); !errors.Is(err, errNginxBoundLedger) {
				t.Fatalf("reconcile with %s ledger: %v", damage, err)
			}
			boundWantCalls(t, b)
		})
	}
}

func TestNginxBoundApplyRespectsOpenedVersion(t *testing.T) {
	for _, point := range []string{"preflight", "commit"} {
		t.Run(point, func(t *testing.T) {
			tx, b, p := boundHarness(t)
			b.hook = func(stage string) {
				if stage == point {
					b.text = "operator change"
					b.evidence.files[1].digest = boundDigest(b.text)
				}
			}
			o, err := tx.apply(t.Context(), p)
			if !errors.Is(err, errNginxBoundConflict) || o.disk != nginxBoundExternal || b.text != "operator change" {
				t.Fatalf("outcome = %+v, %v, content = %q", o, err, b.text)
			}
			if point == "preflight" {
				boundWantCalls(t, b, "preflight")
			} else {
				boundWantCalls(t, b, "preflight", "backup", "validate", "commit")
			}
		})
	}
}

func TestNginxBoundApplyDoesNotReleaseWhileBackendBlocked(t *testing.T) {
	tx, b, p := boundHarness(t)
	changed := boundEvidence()
	changed.live.pid++
	changed.live.startTicks++
	changed.startup = changed.live
	p2 := boundPlan(t, changed)
	entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
	b.hook = func(stage string) {
		if stage == "commit" {
			close(entered)
			<-release
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { defer close(finished); _, _ = tx.apply(ctx, p) }()
	select {
	case <-finished:
		t.Fatal("transaction never dispatched commit")
	case <-entered:
	}
	defer func() { close(release); <-finished }()
	cancel()
	restarted := &nginxBoundTransactions{ledger: b.ledger, backend: b}
	if _, err := restarted.apply(t.Context(), p2); !errors.Is(err, errNginxBoundBusy) {
		t.Errorf("overlapping apply: %v", err)
	}
	if _, err := restarted.reconcile(t.Context(), p.key.id); !errors.Is(err, errNginxBoundBusy) {
		t.Errorf("in-flight reconcile: %v", err)
	}
}

func TestNginxBoundReconcileAfterDisconnect(t *testing.T) {
	for _, tc := range []struct {
		fault, observe    string
		disk              nginxBoundDisk
		run               nginxBoundRun
		unknown, external bool
	}{
		{"lost backup", "", nginxBoundOriginal, nginxBoundNoSignal, false, false},
		{"lost before commit", "", nginxBoundOriginal, nginxBoundNoSignal, false, false},
		{"lost before commit", "no terminal commit evidence", nginxBoundDiskUnknown, nginxBoundNoSignal, true, false},
		{"lost after commit", "", nginxBoundInstalled, nginxBoundNoSignal, false, false},
		{"lost after commit", "still in flight", nginxBoundDiskUnknown, nginxBoundNoSignal, true, false},
		{"lost after commit", "observe denied", nginxBoundDiskUnknown, nginxBoundNoSignal, true, false},
		{"lost after commit", "wrong observation id", nginxBoundDiskUnknown, nginxBoundNoSignal, true, false},
		{"lost after commit", "wrong observation stage", nginxBoundDiskUnknown, nginxBoundNoSignal, true, false},
		{"lost after commit", "wrong current host", nginxBoundDiskUnknown, nginxBoundNoSignal, true, false},
		{"lost after commit", "replaced startup", nginxBoundDiskUnknown, nginxBoundNoSignal, true, false},
		{"wrong commit identity", "", nginxBoundInstalled, nginxBoundNoSignal, false, false},
		{"lost after commit", "no commit receipt", nginxBoundDiskUnknown, nginxBoundNoSignal, true, false},
		{"lost after commit", "no backup receipt", nginxBoundDiskUnknown, nginxBoundNoSignal, true, false},
		{"lost after commit", "", nginxBoundExternal, nginxBoundNoSignal, true, true},
		{"lost reload", "", nginxBoundInstalled, nginxBoundEffective, false, false},
	} {
		t.Run(tc.fault+"/"+tc.observe, func(t *testing.T) {
			tx, b, p := boundHarness(t)
			b.fault = tc.fault
			if _, err := tx.apply(t.Context(), p); !errors.Is(err, errNginxBoundUnknown) {
				t.Fatalf("interrupted apply: %v", err)
			}
			b.calls, b.fault = nil, tc.observe
			switch tc.observe {
			case "wrong current host":
				b.evidence.live.domain.endpoint = "b.test:22"
				b.evidence.startup = b.evidence.live
			case "replaced startup":
				b.evidence.live.startTicks++
				b.evidence.startup = b.evidence.live
			}
			if tc.external {
				b.evidence.files[2].id.inode++
			}
			restarted := &nginxBoundTransactions{ledger: b.ledger, backend: b}
			o, err := restarted.reconcile(t.Context(), p.key.id)
			if (err != nil) != tc.unknown || o.disk != tc.disk || o.run != tc.run {
				t.Fatalf("reconcile = %+v, %v", o, err)
			}
			boundWantCalls(t, b, "observe")
			r, _ := b.ledger.get(t.Context(), p.key.id)
			if r.settled() == tc.unknown || (tc.fault == "lost reload" && r.reload != (nginxBoundReload{})) {
				t.Fatal("wrong gate or invented reload receipt")
			}
			if tc.unknown {
				b.calls = nil
				nextEvidence := b.evidence
				nextEvidence.live.domain, nextEvidence.startup.domain = p.key.instance.domain, p.key.instance.domain
				next, err := newNginxBoundPlan(boundSnapshot(t, nextEvidence), boundLeaf, []byte("another edit"))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := restarted.apply(t.Context(), next); !errors.Is(err, errNginxBoundBusy) {
					t.Fatalf("unknown record did not keep the stable domain gate: %v", err)
				}
				boundWantCalls(t, b)
			}
		})
	}
}

func TestNginxBoundReconcileChangedReceiptSettlesExternal(t *testing.T) {
	tx, b, p := boundHarness(t)
	b.fault = "lost changed receipt"
	b.hook = func(stage string) {
		if stage == "commit" {
			b.evidence.files[2].id.inode++
		}
	}
	if _, err := tx.apply(t.Context(), p); !errors.Is(err, errNginxBoundUnknown) {
		t.Fatalf("lost receipt: %v", err)
	}
	b.calls, b.fault = nil, "still in flight"
	if o, err := tx.reconcile(t.Context(), p.key.id); !errors.Is(err, errNginxBoundUnknown) || o.restore {
		t.Fatalf("in-flight observation settled: %+v, %v", o, err)
	}
	b.calls, b.fault = nil, ""
	o, err := tx.reconcile(t.Context(), p.key.id)
	if err != nil || o.disk != nginxBoundExternal || o.restore {
		t.Fatalf("terminal changed receipt: %+v, %v", o, err)
	}
	boundWantCalls(t, b, "observe")
	r, err := b.ledger.get(t.Context(), p.key.id)
	if err != nil || !r.settled() || r.commit.verdict != nginxBoundChanged {
		t.Fatalf("conflict did not retain the terminal receipt: %v", err)
	}
}

func TestNginxBoundReconcileUncommittedWithMissingValidationReceipt(t *testing.T) {
	tx, b, p := boundHarness(t)
	b.fault = "lost validation receipt"
	if _, err := tx.apply(t.Context(), p); !errors.Is(err, errNginxBoundUnknown) {
		t.Fatal(err)
	}
	b.calls, b.fault = nil, ""
	o, err := tx.reconcile(t.Context(), p.key.id)
	if err != nil || o.disk != nginxBoundOriginal || o.check != nginxBoundCheckUnknown || o.restore {
		t.Fatalf("trusted non-commit terminal could not settle without manufacturing validation: %+v, %v", o, err)
	}
	boundWantCalls(t, b, "observe")
}

func TestNginxBoundRestoreDoesNotClobber(t *testing.T) {
	for _, fault := range []string{"changed inode", "changed file", "changed dependency", "wrong instance", "still in flight", "tampered reference", "tampered bytes", "oversized read", "replaced backup", "wrong backup transaction", ""} {
		t.Run(fault, func(t *testing.T) {
			tx, b, p := boundHarness(t)
			if o, err := tx.apply(t.Context(), p); err != nil || !o.restore {
				t.Fatalf("setup = %+v, %v", o, err)
			}
			b.calls, b.fault = nil, fault
			switch fault {
			case "changed inode":
				b.evidence.files[1].id.inode++
			case "changed file":
				b.evidence.files[1].digest = boundDigest("edited")
			case "changed dependency":
				b.evidence.includes[2].expression = "external/*.conf"
			case "wrong instance":
				b.evidence.live.startTicks++
				b.evidence.startup = b.evidence.live
			}
			r, err := tx.prepareRestore(t.Context(), p.key.id)
			if fault != "" {
				if err == nil || r.key.id != (nginxBoundOpID{}) || b.text != "new\n" {
					t.Fatalf("bad backup produced a plan: %v", err)
				}
				if len(b.calls) < 1 || len(b.calls) > 2 || b.calls[0] != "observe" || (len(b.calls) == 2 && b.calls[1] != "readBackup") {
					t.Fatalf("restore preparation dispatched: %v", b.calls)
				}
				return
			}
			if err != nil || r.key.id == p.key.id || r.key.parent != p.key.id || r.candidate != "old\r\n" {
				t.Fatalf("valid backup did not produce a new bound plan: %v", err)
			}
			boundWantCalls(t, b, "observe", "readBackup")
			b.calls = nil
			if o, err := tx.apply(t.Context(), r); err != nil || o.run != nginxBoundEffective || b.text != "old\r\n" || len(b.backupData) != 2 {
				t.Fatalf("restoration = %+v, %v, disk = %q", o, err, b.text)
			}
			boundWantCalls(t, b, "preflight", "backup", "validate", "commit", "reload", "observe")
		})
	}
}

func TestNginxBoundApplySameManagementScopeAcrossEndpoints(t *testing.T) {
	tx, b, p := boundHarness(t)
	b.fault = "lost before commit"
	if _, err := tx.apply(t.Context(), p); !errors.Is(err, errNginxBoundUnknown) {
		t.Fatal(err)
	}
	b.calls, b.fault = nil, ""
	alias := b.evidence
	alias.live.domain.endpoint = "alias.test:22"
	alias.startup = alias.live
	if _, err := tx.apply(t.Context(), boundPlan(t, alias)); !errors.Is(err, errNginxBoundBusy) {
		t.Errorf("alias bypassed the same authenticated host and management scope: %v", err)
	}
	boundWantCalls(t, b)
}

func TestNginxBoundApplyCancellationBeforeValidationDispatch(t *testing.T) {
	tx, b, p := boundHarness(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b.ledger.fail = func(r nginxBoundRecord) bool {
		if r.stage == nginxBoundValidating && !r.settled() {
			cancel() // 恰在落盘待派发记录时取消。
		}
		return false
	}
	if _, err := tx.apply(ctx, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("apply: %v", err)
	}
	boundWantCalls(t, b, "preflight", "backup")
	b.calls = nil
	o, err := tx.reconcile(t.Context(), p.key.id)
	if err != nil || o.check != nginxBoundNotChecked || o.disk != nginxBoundOriginal {
		t.Fatalf("known undispatched validation did not settle: %+v, %v", o, err)
	}
	boundWantCalls(t, b)
}

func TestNginxBoundApplyRejectsFabricatedTerminalRecord(t *testing.T) {
	for _, tc := range []struct {
		stage   nginxBoundStage
		outcome nginxBoundOutcome
	}{
		{nginxBoundBackingUp, nginxBoundOutcome{disk: nginxBoundOriginal}},
		{nginxBoundCommitting, nginxBoundOutcome{disk: nginxBoundInstalled, check: nginxBoundPassed}},
		{nginxBoundReloading, nginxBoundOutcome{disk: nginxBoundInstalled, check: nginxBoundPassed, run: nginxBoundEffective}},
	} {
		tx, b, p := boundHarness(t)
		r := nginxBoundRecord{key: p.key, stage: tc.stage, outcome: tc.outcome, terminal: nginxBoundTerminalObservation}
		b.ledger.records[p.key.id] = r
		b.ledger.latestIDs[p.key.instance.domain.managementScope()] = p.key.id
		if _, err := tx.reconcile(t.Context(), p.key.id); !errors.Is(err, errNginxBoundLedger) {
			t.Errorf("phase %v allowed a fabricated terminal result: %v", tc.stage, err)
		}
		next, err := newNginxBoundPlan(boundSnapshot(t, b.evidence), boundLeaf, []byte("second"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.apply(t.Context(), next); !errors.Is(err, errNginxBoundLedger) {
			t.Errorf("phase %v opened the write gate with missing receipts: %v", tc.stage, err)
		}
	}
}

func TestNginxBoundRestoreRejectsSupersededRecordBeforeRead(t *testing.T) {
	tx, b, p := boundHarness(t)
	if _, err := tx.apply(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	next, err := newNginxBoundPlan(boundSnapshot(t, b.evidence), boundLeaf, []byte("second"))
	if err != nil {
		t.Fatal(err)
	}
	b.fault = "preflight denied"
	if _, err := tx.apply(t.Context(), next); !errors.Is(err, errNginxBoundDenied) {
		t.Fatalf("establish latest transaction: %v", err)
	}
	b.calls, b.fault = nil, ""
	if _, err := tx.prepareRestore(t.Context(), p.key.id); !errors.Is(err, errNginxBoundConflict) {
		t.Errorf("restore did not reject superseded record: %v", err)
	}
	boundWantCalls(t, b)
}

func TestNginxBoundRestoreRechecksInputSafety(t *testing.T) {
	tx, b, _ := boundHarness(t)
	b.text = "proxy_set_header Authorization bearer;\n"
	b.evidence.files[1].digest = boundDigest(b.text)
	b.evidence.files[1].size = int64(len(b.text))
	p := boundPlan(t, b.evidence)
	if o, err := tx.apply(t.Context(), p); err != nil || !o.restore {
		t.Fatalf("setup did not leave a recovery candidate: %+v, %v", o, err)
	}
	b.calls = nil
	if plan, err := tx.prepareRestore(t.Context(), p.key.id); !errors.Is(err, errNginxBoundEvidence) || plan.key.id != (nginxBoundOpID{}) {
		t.Fatalf("backup qualification bypassed candidate safety: %v", err)
	}
	boundWantCalls(t, b, "observe", "readBackup")
}

func TestNginxBoundRestoreCASRejectsSupersededPreparedPlan(t *testing.T) {
	tx, b, p := boundHarness(t)
	if _, err := tx.apply(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	restore, err := tx.prepareRestore(t.Context(), p.key.id)
	if err != nil {
		t.Fatal(err)
	}
	next, err := newNginxBoundPlan(boundSnapshot(t, b.evidence), boundLeaf, []byte("second"))
	if err != nil {
		t.Fatal(err)
	}
	b.fault = "preflight denied"
	if _, err := tx.apply(t.Context(), next); !errors.Is(err, errNginxBoundDenied) {
		t.Fatalf("setup latest: %v", err)
	}
	b.calls, b.fault = nil, ""
	if _, err := tx.apply(t.Context(), restore); !errors.Is(err, errNginxBoundConflict) {
		t.Fatalf("stale restoration passed the final CAS: %v", err)
	}
	boundWantCalls(t, b)
}

func TestNginxBoundRestoreRechecksAfterConfirmation(t *testing.T) {
	tx, b, p := boundHarness(t)
	if _, err := tx.apply(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	r, err := tx.prepareRestore(t.Context(), p.key.id)
	if err != nil {
		t.Fatal(err)
	}
	b.hook = func(stage string) {
		if stage == "commit" {
			b.evidence.files[1].id.inode++
		}
	}
	if o, err := tx.apply(t.Context(), r); !errors.Is(err, errNginxBoundConflict) || o.disk != nginxBoundExternal || b.text != "new\n" {
		t.Fatalf("restoration overwrote a later version: %+v, %v", o, err)
	}
	original, _ := b.ledger.get(t.Context(), p.key.id)
	if !original.settled() || original.commit.verdict != nginxBoundAccepted {
		t.Fatal("recovery lost the original receipt")
	}
}
