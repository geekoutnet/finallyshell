package monitor

import (
	"context"
	"errors"

	"finallyshell/internal/config"
)

// nginxBoundLocalLedger adapts the local, metadata-only store. It does not
// authorize a target or supply a remote backend.
type nginxBoundLocalLedger struct {
	store *config.NginxTransactionLedger
}

func (l nginxBoundLocalLedger) get(ctx context.Context, id nginxBoundOpID) (nginxBoundRecord, error) {
	stored, err := l.store.Get(ctx, config.NginxTransactionID(id))
	if err != nil {
		return nginxBoundRecord{}, nginxBoundLocalLedgerError(err)
	}
	r := nginxBoundRecordFromStorage(stored)
	if !r.valid(id) || r.storageRecord() != stored {
		return nginxBoundRecord{}, errNginxBoundLedger
	}
	return r, nil
}

func (l nginxBoundLocalLedger) latest(ctx context.Context, scope nginxBoundManagementScope) (nginxBoundOpID, error) {
	id, err := l.store.Latest(ctx, config.NginxTransactionDomain{HostKey: scope.hostKey, Scope: scope.scope})
	return nginxBoundOpID(id), nginxBoundLocalLedgerError(err)
}

func (l nginxBoundLocalLedger) create(ctx context.Context, r nginxBoundRecord) error {
	stored := r.storageRecord()
	if !r.valid(r.key.id) || nginxBoundRecordFromStorage(stored) != r {
		return errNginxBoundLedger
	}
	return nginxBoundLocalLedgerError(l.store.Create(ctx, stored))
}

func (l nginxBoundLocalLedger) update(ctx context.Context, before, after nginxBoundRecord) error {
	prev, next := before.storageRecord(), after.storageRecord()
	if !before.valid(before.key.id) || !after.valid(before.key.id) ||
		nginxBoundRecordFromStorage(prev) != before || nginxBoundRecordFromStorage(next) != after {
		return errNginxBoundLedger
	}
	return nginxBoundLocalLedgerError(l.store.Update(ctx, prev, next))
}

func nginxBoundLocalLedgerError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, config.ErrNginxTransactionBusy):
		return errNginxBoundBusy
	case errors.Is(err, config.ErrNginxTransactionConflict):
		return errNginxBoundConflict
	default:
		return errNginxBoundLedger
	}
}

func (i nginxBoundInstance) storageInstance() config.NginxTransactionInstance {
	return config.NginxTransactionInstance{
		Endpoint: i.domain.endpoint, HostKey: i.domain.hostKey, Scope: i.domain.scope,
		Boot: i.boot, PIDNamespace: i.pidNamespace, MountNamespace: i.mountNamespace,
		PID: i.pid, StartTicks: i.startTicks, Root: i.root, CWD: i.cwd,
		Executable: i.executable, Main: i.main, Prefix: i.prefix, Log: i.log,
		RootID: i.rootID.storageID(), CWDID: i.cwdID.storageID(), ExecutableID: i.executableID.storageID(),
		RunIdentity: config.NginxTransactionDigest(i.credentials), ExecutionContext: config.NginxTransactionDigest(i.executionContext),
	}
}

func (r nginxBoundRecord) storageRecord() config.NginxTransactionRecord {
	key, ref, run := r.key, r.backup.ref, r.runtime
	return config.NginxTransactionRecord{
		ID: config.NginxTransactionID(key.id), Parent: config.NginxTransactionID(key.parent),
		Instance: key.instance.storageInstance(),
		Original: key.original.storageFile(), CandidateSize: key.desiredSize,
		ExpectedVersion: config.NginxTransactionDigest(key.version), Surrounding: config.NginxTransactionDigest(key.surrounding),
		Candidate: config.NginxTransactionDigest(key.desired),
		Stage:     config.NginxTransactionStage(r.stage), Terminal: config.NginxTransactionTerminal(r.terminal),
		TerminalDigest: config.NginxTransactionDigest(r.terminalDigest), Restorable: r.outcome.restore,
		Disk: config.NginxTransactionDisk(r.outcome.disk), Check: config.NginxTransactionCheck(r.outcome.check),
		Run:                  config.NginxTransactionRun(r.outcome.run),
		BackupVerdict:        config.NginxTransactionVerdict(r.backup.verdict),
		ValidationVerdict:    config.NginxTransactionVerdict(r.validation.verdict),
		ValidatedSurrounding: config.NginxTransactionDigest(r.validation.surrounding),
		CommitVerdict:        config.NginxTransactionVerdict(r.commit.verdict), ReloadVerdict: config.NginxTransactionVerdict(r.reload.verdict),
		Backup: config.NginxTransactionBackup{
			ID: ref.id.storageID(), Token: config.NginxTransactionID(ref.token), Digest: config.NginxTransactionDigest(ref.digest), Size: ref.size,
		},
		Installed: r.commit.target.storageFile(),
		Runtime: config.NginxTransactionRuntime{
			Before: config.NginxTransactionDigest(run.before), After: config.NginxTransactionDigest(run.after),
			Attributed: run.attributed, OldBusiness: run.oldBusiness, NewBusiness: run.newBusiness,
		},
	}
}

// Every receipt repeats the immutable key. The on-disk format stores it once
// and only carries restore/validation data that cannot be derived from it.
func nginxBoundRecordFromStorage(s config.NginxTransactionRecord) nginxBoundRecord {
	i, runtime := s.Instance, s.Runtime
	key := nginxBoundKey{
		id: nginxBoundOpID(s.ID), parent: nginxBoundOpID(s.Parent),
		instance: nginxBoundInstance{
			domain: nginxBoundDomain{endpoint: i.Endpoint, hostKey: i.HostKey, scope: i.Scope},
			boot:   i.Boot, pidNamespace: i.PIDNamespace, mountNamespace: i.MountNamespace,
			pid: i.PID, startTicks: i.StartTicks, root: i.Root, cwd: i.CWD,
			executable: i.Executable, main: i.Main, prefix: i.Prefix, log: i.Log,
			rootID: nginxBoundIDFromStorage(i.RootID), cwdID: nginxBoundIDFromStorage(i.CWDID), executableID: nginxBoundIDFromStorage(i.ExecutableID),
			credentials: nginxBoundDigest(i.RunIdentity), executionContext: nginxBoundDigest(i.ExecutionContext),
		},
		original: nginxBoundFileFromStorage(s.Original), desiredSize: s.CandidateSize,
		version: nginxBoundDigest(s.ExpectedVersion), surrounding: nginxBoundDigest(s.Surrounding), desired: nginxBoundDigest(s.Candidate),
	}
	r := nginxBoundRecord{
		key: key, stage: nginxBoundStage(s.Stage), terminal: nginxBoundTerminal(s.Terminal), terminalDigest: nginxBoundDigest(s.TerminalDigest),
		outcome: nginxBoundOutcome{disk: nginxBoundDisk(s.Disk), check: nginxBoundCheck(s.Check), run: nginxBoundRun(s.Run),
			backup: s.BackupVerdict == config.NginxTransactionAccepted, restore: s.Restorable},
		runtime: nginxBoundRunEvidence{before: nginxBoundDigest(runtime.Before), after: nginxBoundDigest(runtime.After),
			attributed: runtime.Attributed, oldBusiness: runtime.OldBusiness, newBusiness: runtime.NewBusiness},
	}
	ref := nginxBoundBackupRef{id: nginxBoundIDFromStorage(s.Backup.ID), token: nginxBoundOpID(s.Backup.Token),
		digest: nginxBoundDigest(s.Backup.Digest), size: s.Backup.Size}
	if s.BackupVerdict != 0 {
		r.backup = nginxBoundBackup{key: key, ref: ref, verdict: nginxBoundVerdict(s.BackupVerdict)}
	}
	if s.ValidationVerdict != 0 {
		r.validation = nginxBoundValidation{key: key, backup: ref, surrounding: nginxBoundDigest(s.ValidatedSurrounding), verdict: nginxBoundVerdict(s.ValidationVerdict)}
	}
	if s.CommitVerdict != 0 {
		r.commit = nginxBoundCommit{key: key, backup: ref, target: nginxBoundFileFromStorage(s.Installed), verdict: nginxBoundVerdict(s.CommitVerdict)}
	}
	if s.ReloadVerdict != 0 {
		r.reload = nginxBoundReload{key: key, target: r.commit.target, verdict: nginxBoundVerdict(s.ReloadVerdict)}
	}
	return r
}

func (id nginxBoundFileID) storageID() config.NginxTransactionFileID {
	return config.NginxTransactionFileID{Device: id.device, Inode: id.inode}
}

func nginxBoundIDFromStorage(id config.NginxTransactionFileID) nginxBoundFileID {
	return nginxBoundFileID{device: id.Device, inode: id.Inode}
}

func (f nginxBoundFile) storageFile() config.NginxTransactionFile {
	return config.NginxTransactionFile{Path: f.path, ID: f.id.storageID(), Digest: config.NginxTransactionDigest(f.digest), Size: f.size}
}

func nginxBoundFileFromStorage(f config.NginxTransactionFile) nginxBoundFile {
	if f == (config.NginxTransactionFile{}) {
		return nginxBoundFile{}
	}
	return nginxBoundFile{path: f.Path, id: nginxBoundIDFromStorage(f.ID), digest: nginxBoundDigest(f.Digest), size: f.Size,
		links: 1, regular: true, owned: true}
}
