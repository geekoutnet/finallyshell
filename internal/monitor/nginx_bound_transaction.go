package monitor

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
)

var (
	errNginxBoundBusy    = errors.New("nginx management domain has an unresolved transaction")
	errNginxBoundLedger  = errors.New("nginx bound ledger is unavailable or inconsistent")
	errNginxBoundDenied  = errors.New("nginx bound operation was refused")
	errNginxBoundUnknown = errors.New("nginx bound operation requires observation")
)

type nginxBoundStage uint8

const (
	nginxBoundStart nginxBoundStage = iota
	nginxBoundBackingUp
	nginxBoundValidating
	nginxBoundCommitting
	nginxBoundReloading
)

type nginxBoundVerdict uint8

const (
	nginxBoundAccepted nginxBoundVerdict = iota + 1
	nginxBoundRefused
	nginxBoundChanged
)

type nginxBoundDisk uint8

const (
	nginxBoundNotCommitted nginxBoundDisk = iota
	nginxBoundOriginal
	nginxBoundInstalled
	nginxBoundExternal
	nginxBoundDiskUnknown
)

type nginxBoundCheck uint8

const (
	nginxBoundNotChecked nginxBoundCheck = iota
	nginxBoundRejected
	nginxBoundPassed
	nginxBoundCheckUnknown
)

type nginxBoundRun uint8

const (
	nginxBoundNoSignal nginxBoundRun = iota
	nginxBoundRequested
	nginxBoundOld
	nginxBoundEffective
	nginxBoundRunUnknown
)

type nginxBoundOutcome struct {
	disk   nginxBoundDisk
	check  nginxBoundCheck
	run    nginxBoundRun
	backup bool
	// restore 仅表示可尝试核查恢复：备份仍须回读并满足内容安全边界。
	restore bool
}

type nginxBoundBackupRef struct {
	id     nginxBoundFileID
	token  nginxBoundOpID
	digest nginxBoundDigest
	size   int64
}

type nginxBoundBackup struct {
	key     nginxBoundKey
	ref     nginxBoundBackupRef
	verdict nginxBoundVerdict
}

type nginxBoundValidation struct {
	key         nginxBoundKey
	backup      nginxBoundBackupRef
	surrounding nginxBoundDigest // 隔离候选视图中，排除叶子元数据后的实际完整清单摘要。
	verdict     nginxBoundVerdict
}

type nginxBoundCommit struct {
	key     nginxBoundKey
	backup  nginxBoundBackupRef
	target  nginxBoundFile
	verdict nginxBoundVerdict
}

type nginxBoundReload struct {
	key     nginxBoundKey
	target  nginxBoundFile
	verdict nginxBoundVerdict
}

type nginxBoundRunEvidence struct {
	before, after                        nginxBoundDigest
	attributed, oldBusiness, newBusiness bool
}

type nginxBoundObservation struct {
	key                    nginxBoundKey
	stage                  nginxBoundStage
	terminal, notCommitted bool
	current                nginxBoundSnapshot
	backup                 nginxBoundBackup
	validation             nginxBoundValidation
	commit                 nginxBoundCommit
	reload                 nginxBoundReload
	runtime                nginxBoundRunEvidence
}

type nginxBoundBackupRead struct {
	key  nginxBoundKey
	ref  nginxBoundBackupRef
	data []byte
}

type nginxBoundTerminal uint8

const (
	nginxBoundPending nginxBoundTerminal = iota
	nginxBoundLocalNotDispatched
	nginxBoundRefusedReceipt
	nginxBoundTerminalObservation
)

type nginxBoundRecord struct {
	key            nginxBoundKey
	stage          nginxBoundStage
	terminal       nginxBoundTerminal
	terminalDigest nginxBoundDigest // 仅终态观察有值：原版本、外部版本或已提交版本的周边摘要。
	outcome        nginxBoundOutcome
	backup         nginxBoundBackup
	validation     nginxBoundValidation
	commit         nginxBoundCommit
	reload         nginxBoundReload
	runtime        nginxBoundRunEvidence
}

func (r nginxBoundRecord) settled() bool { return r.terminal != nginxBoundPending }

// 成功返回必须表示记录已持久化。create 原子保留唯一 ID 和稳定管理域；
// 恢复还须核对 parent 是同一域最新且有恢复资格的终态。update 是 CAS。
// 缺失、损坏或无法确定当前域门禁时拒绝，不能重建空账本放行。
type nginxBoundLedger interface {
	get(context.Context, nginxBoundOpID) (nginxBoundRecord, error)
	latest(context.Context, nginxBoundManagementScope) (nginxBoundOpID, error)
	create(context.Context, nginxBoundRecord) error
	update(context.Context, nginxBoundRecord, nginxBoundRecord) error
}

// 仅假后端。返回阶段回执代表该次派发已终止；错误或不匹配不是拒绝证明。
// 真后端必须在实际提交点复核完整版本并条件替换，重载必须绑定仍然有效的执行代。
// observe 和 readBackup 只能读取已重新认证的原对象，不允许派发或重试。
// 终态还须证明同号副作用不会迟到：另一个本机进程可能已记账、尚未派发。
// 未查到请求、文件未变或只有本机账本锁，都不能代替此证明。
type nginxBoundBackend interface {
	preflight(context.Context, nginxBoundPlan) (nginxBoundSnapshot, error)
	backup(context.Context, nginxBoundPlan) (nginxBoundBackup, error)
	validate(context.Context, nginxBoundPlan, nginxBoundBackup) (nginxBoundValidation, error)
	commit(context.Context, nginxBoundPlan, nginxBoundValidation) (nginxBoundCommit, error)
	reload(context.Context, nginxBoundPlan, nginxBoundCommit) (nginxBoundReload, error)
	observe(context.Context, nginxBoundRecord) (nginxBoundObservation, error)
	readBackup(context.Context, nginxBoundKey, nginxBoundBackupRef, int64) (nginxBoundBackupRead, error)
}

type nginxBoundTransactions struct {
	ledger  nginxBoundLedger
	backend nginxBoundBackend
}

// 本进程内先占槽，防止同步调用尚未返回时，新的事务所有者抢先对账。
// 跨重启门禁依赖持久账本，不依赖这个映射。
var nginxBoundInFlight sync.Map

func (k nginxBoundKey) valid() bool {
	f := k.original
	return k.id != (nginxBoundOpID{}) && k.parent != k.id && k.instance.valid() &&
		f.path != k.instance.main && ValidNginxPath(f.path) && f.id.valid() && f.regular && f.owned && f.links == 1 &&
		f.size >= 0 && f.size <= SystemEditLimit && k.desiredSize >= 0 && k.desiredSize <= SystemEditLimit &&
		k.version != (nginxBoundDigest{}) && k.surrounding != (nginxBoundDigest{}) && f.digest != (nginxBoundDigest{}) &&
		k.desired != (nginxBoundDigest{}) && k.desired != f.digest
}

func (r nginxBoundRecord) valid(id nginxBoundOpID) bool {
	k, out := r.key, r.outcome
	backup, validation, commit, reload := r.backup.verdict, r.validation.verdict, r.commit.verdict, r.reload.verdict
	if k.id != id || !k.valid() || r.stage > nginxBoundReloading || r.terminal > nginxBoundTerminalObservation ||
		(r.backup != (nginxBoundBackup{}) && (r.stage < nginxBoundBackingUp || !r.backup.matches(k))) ||
		(r.validation != (nginxBoundValidation{}) && (r.stage < nginxBoundValidating || !r.validation.matches(k, r.backup.ref))) ||
		(r.commit != (nginxBoundCommit{}) && (r.stage < nginxBoundCommitting || !r.commit.matches(k, r.backup.ref))) ||
		(r.reload != (nginxBoundReload{}) && (r.stage < nginxBoundReloading || !r.reload.matches(k, r.commit.target))) ||
		(r.stage >= nginxBoundValidating && backup != nginxBoundAccepted) ||
		(r.stage >= nginxBoundCommitting && validation != nginxBoundAccepted) ||
		(r.stage >= nginxBoundReloading && commit != nginxBoundAccepted) ||
		out.backup != (backup == nginxBoundAccepted) || out.restore != (r.settled() && out.disk == nginxBoundInstalled) {
		return false
	}
	check := nginxBoundNotChecked
	switch {
	case validation == nginxBoundAccepted:
		check = nginxBoundPassed
	case validation == nginxBoundRefused:
		check = nginxBoundRejected
	case r.stage == nginxBoundValidating && r.terminal != nginxBoundLocalNotDispatched:
		check = nginxBoundCheckUnknown
	}
	if out.check != check || !r.validDisk() || !r.validRun() {
		return false
	}
	zero := nginxBoundDigest{}
	switch r.terminal {
	case nginxBoundPending:
		return r.terminalDigest == zero && backup != nginxBoundRefused && validation != nginxBoundRefused && commit != nginxBoundRefused && commit != nginxBoundChanged && reload != nginxBoundRefused
	case nginxBoundLocalNotDispatched:
		return r.terminalDigest == zero && r.stageVerdict() == 0
	case nginxBoundRefusedReceipt:
		return r.terminalDigest == zero && (r.stageVerdict() == nginxBoundRefused || (r.stage == nginxBoundCommitting && commit == nginxBoundChanged))
	case nginxBoundTerminalObservation:
		switch out.disk {
		case nginxBoundOriginal:
			return r.terminalDigest == k.version && r.stage < nginxBoundReloading && commit != nginxBoundChanged
		case nginxBoundExternal:
			return r.terminalDigest != zero && r.terminalDigest != k.version && r.stage == nginxBoundCommitting && commit == nginxBoundChanged
		case nginxBoundInstalled:
			return r.terminalDigest == k.surrounding && (r.stage < nginxBoundReloading || reload == nginxBoundRefused || out.run == nginxBoundOld || out.run == nginxBoundEffective)
		}
	}
	return false
}

func (r nginxBoundRecord) stageVerdict() nginxBoundVerdict {
	switch r.stage {
	case nginxBoundBackingUp:
		return r.backup.verdict
	case nginxBoundValidating:
		return r.validation.verdict
	case nginxBoundCommitting:
		return r.commit.verdict
	case nginxBoundReloading:
		return r.reload.verdict
	}
	return 0
}

func (r nginxBoundRecord) validDisk() bool {
	disk := r.outcome.disk
	switch r.commit.verdict {
	case nginxBoundAccepted:
		return disk == nginxBoundInstalled || (!r.settled() && disk == nginxBoundExternal)
	case nginxBoundChanged:
		return disk == nginxBoundExternal
	case nginxBoundRefused:
		return disk == nginxBoundOriginal
	}
	if r.stage == nginxBoundStart {
		return disk == nginxBoundNotCommitted || disk == nginxBoundOriginal || (disk == nginxBoundExternal && r.terminal != nginxBoundRefusedReceipt)
	}
	if !r.settled() && disk == nginxBoundExternal {
		return true
	}
	if r.stage == nginxBoundCommitting && !r.settled() {
		return disk == nginxBoundDiskUnknown
	}
	return disk == nginxBoundOriginal
}

func (r nginxBoundRecord) validRun() bool {
	run := r.outcome.run
	if run == nginxBoundEffective || run == nginxBoundOld {
		return r.stage == nginxBoundReloading && r.terminal == nginxBoundTerminalObservation && r.reload.verdict != nginxBoundRefused &&
			((run == nginxBoundEffective && r.runtime.effective()) || (run == nginxBoundOld && r.runtime.old()))
	}
	if r.runtime != (nginxBoundRunEvidence{}) {
		return false
	}
	if r.stage < nginxBoundReloading || r.reload.verdict == nginxBoundRefused || r.terminal == nginxBoundLocalNotDispatched {
		return run == nginxBoundNoSignal
	}
	if r.reload.verdict == nginxBoundAccepted {
		return run == nginxBoundRequested
	}
	return run == nginxBoundRunUnknown
}

func (b nginxBoundBackup) matches(k nginxBoundKey) bool {
	if b.key != k {
		return false
	}
	switch b.verdict {
	case nginxBoundAccepted:
		return b.ref.id.valid() && b.ref.id != k.original.id && b.ref.token != (nginxBoundOpID{}) &&
			b.ref.size == k.original.size && b.ref.digest == k.original.digest
	case nginxBoundRefused:
		return b.ref == (nginxBoundBackupRef{})
	}
	return false
}

func (v nginxBoundValidation) matches(k nginxBoundKey, b nginxBoundBackupRef) bool {
	return v.key == k && v.backup == b && ((v.verdict == nginxBoundAccepted && v.surrounding == k.surrounding) ||
		(v.verdict == nginxBoundRefused && v.surrounding == (nginxBoundDigest{})))
}

func (c nginxBoundCommit) matches(k nginxBoundKey, b nginxBoundBackupRef) bool {
	if c.key != k || c.backup != b {
		return false
	}
	switch c.verdict {
	case nginxBoundAccepted:
		return c.target.path == k.original.path && c.target.id.valid() && c.target.id != k.original.id &&
			c.target.digest == k.desired && c.target.size == k.desiredSize && c.target.owned && c.target.regular && c.target.links == 1 && c.target.id != b.id
	case nginxBoundRefused, nginxBoundChanged:
		return c.target == (nginxBoundFile{})
	}
	return false
}

func (l nginxBoundReload) matches(k nginxBoundKey, target nginxBoundFile) bool {
	return l.key == k && l.target == target && (l.verdict == nginxBoundAccepted || l.verdict == nginxBoundRefused)
}

func (tx *nginxBoundTransactions) apply(ctx context.Context, plan nginxBoundPlan) (nginxBoundOutcome, error) {
	k := plan.key
	if !k.valid() || k.desiredSize != int64(len(plan.candidate)) || k.desired != sha256.Sum256([]byte(plan.candidate)) ||
		!nginxBoundCandidateSafe(plan.candidate) || tx.backend == nil {
		return nginxBoundOutcome{}, errNginxBoundEvidence
	}
	if tx.ledger == nil {
		return nginxBoundOutcome{}, errNginxBoundLedger
	}
	if err := ctx.Err(); err != nil {
		return nginxBoundOutcome{}, err
	}
	domain := k.instance.domain.managementScope()
	if _, inFlight := nginxBoundInFlight.LoadOrStore(domain, struct{}{}); inFlight {
		return nginxBoundOutcome{}, errNginxBoundBusy
	}
	defer nginxBoundInFlight.Delete(domain)
	r := nginxBoundRecord{key: k}
	if err := tx.ledger.create(ctx, r); err != nil {
		switch {
		case errors.Is(err, errNginxBoundBusy):
			return r.outcome, errNginxBoundBusy
		case errors.Is(err, errNginxBoundConflict):
			return r.outcome, errNginxBoundConflict
		default:
			return r.outcome, errNginxBoundLedger
		}
	}
	// 调用者取消后仍需保存已返回的可信回执；不能因 UI 失效忘记已派发阶段。
	durable := context.WithoutCancel(ctx)
	save := func(next nginxBoundRecord) error {
		if !next.valid(k.id) {
			return errNginxBoundLedger
		}
		if err := tx.ledger.update(durable, r, next); err != nil {
			return errNginxBoundLedger
		}
		r = next
		return nil
	}
	finish := func(next nginxBoundRecord, source nginxBoundTerminal, cause error) (nginxBoundOutcome, error) {
		next.terminal = source
		if err := save(next); err != nil {
			return r.outcome, err
		}
		return r.outcome, cause
	}
	begin := func(stage nginxBoundStage) error {
		previous := r
		abort := func(cause error) error {
			// 明确尚未调用后端，保留上一阶段的证据，不能宣称本阶段结果未知。
			previous.stage = stage
			previous.outcome.restore = previous.outcome.disk == nginxBoundInstalled
			_, err := finish(previous, nginxBoundLocalNotDispatched, cause)
			return err
		}
		if err := ctx.Err(); err != nil {
			return abort(err)
		}
		next := r
		next.stage = stage
		switch stage {
		case nginxBoundValidating:
			next.outcome.check = nginxBoundCheckUnknown
		case nginxBoundCommitting:
			next.outcome.disk = nginxBoundDiskUnknown
		case nginxBoundReloading:
			next.outcome.run = nginxBoundRunUnknown
		}
		if err := save(next); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return abort(err)
		}
		return nil
	}

	current, err := tx.backend.preflight(ctx, plan)
	if err != nil {
		if ctx.Err() != nil {
			return finish(r, nginxBoundLocalNotDispatched, ctx.Err())
		}
		return finish(r, nginxBoundLocalNotDispatched, errNginxBoundDenied)
	}
	if current.instance != k.instance {
		return finish(r, nginxBoundLocalNotDispatched, errNginxBoundEvidence)
	}
	version, _ := current.versions(k.original.path)
	if target, ok := current.editable(k.original.path); !ok || target != k.original || version != k.version {
		next := r
		next.outcome.disk = nginxBoundExternal
		return finish(next, nginxBoundLocalNotDispatched, errNginxBoundConflict)
	}
	r0 := r
	r0.outcome.disk = nginxBoundOriginal
	if err := save(r0); err != nil {
		return r.outcome, err
	}
	if err := begin(nginxBoundBackingUp); err != nil {
		return r.outcome, err
	}
	backup, err := tx.backend.backup(ctx, plan)
	if err != nil || !backup.matches(k) {
		return r.outcome, errNginxBoundUnknown
	}
	next := r
	next.backup = backup
	if backup.verdict == nginxBoundRefused {
		return finish(next, nginxBoundRefusedReceipt, errNginxBoundDenied)
	}
	next.outcome.backup = true
	if err := save(next); err != nil {
		return r.outcome, err
	}
	if err := begin(nginxBoundValidating); err != nil {
		return r.outcome, err
	}
	validation, err := tx.backend.validate(ctx, plan, backup)
	if err != nil || !validation.matches(k, backup.ref) {
		return r.outcome, errNginxBoundUnknown
	}
	next = r
	next.validation = validation
	if validation.verdict == nginxBoundRefused {
		next.outcome.check = nginxBoundRejected
		return finish(next, nginxBoundRefusedReceipt, errNginxBoundDenied)
	}
	next.outcome.check = nginxBoundPassed
	if err := save(next); err != nil {
		return r.outcome, err
	}
	if err := begin(nginxBoundCommitting); err != nil {
		return r.outcome, err
	}
	commit, err := tx.backend.commit(ctx, plan, validation)
	if err != nil || !commit.matches(k, backup.ref) {
		return r.outcome, errNginxBoundUnknown
	}
	next = r
	next.commit = commit
	switch commit.verdict {
	case nginxBoundRefused:
		next.outcome.disk = nginxBoundOriginal
		return finish(next, nginxBoundRefusedReceipt, errNginxBoundDenied)
	case nginxBoundChanged:
		next.outcome.disk = nginxBoundExternal
		return finish(next, nginxBoundRefusedReceipt, errNginxBoundConflict)
	}
	next.outcome.disk = nginxBoundInstalled
	if err := save(next); err != nil {
		return r.outcome, err
	}
	if err := begin(nginxBoundReloading); err != nil {
		return r.outcome, err
	}
	reload, err := tx.backend.reload(ctx, plan, commit)
	if err != nil || !reload.matches(k, commit.target) {
		return r.outcome, errNginxBoundUnknown
	}
	next = r
	next.reload = reload
	if reload.verdict == nginxBoundRefused {
		next.outcome.run, next.outcome.restore = nginxBoundNoSignal, true
		return finish(next, nginxBoundRefusedReceipt, errNginxBoundDenied)
	}
	next.outcome.run = nginxBoundRequested
	if err := save(next); err != nil {
		return r.outcome, err
	}
	return tx.observeRecord(ctx, r)
}

func (tx *nginxBoundTransactions) record(ctx context.Context, id nginxBoundOpID) (nginxBoundRecord, error) {
	if tx.ledger == nil || tx.backend == nil || id == (nginxBoundOpID{}) {
		return nginxBoundRecord{}, errNginxBoundLedger
	}
	r, err := tx.ledger.get(ctx, id)
	if err != nil || !r.valid(id) {
		return nginxBoundRecord{}, errNginxBoundLedger
	}
	return r, nil
}

func (tx *nginxBoundTransactions) reconcile(ctx context.Context, id nginxBoundOpID) (nginxBoundOutcome, error) {
	r, err := tx.record(ctx, id)
	if err != nil {
		return nginxBoundOutcome{}, err
	}
	domain := r.key.instance.domain.managementScope()
	if _, inFlight := nginxBoundInFlight.LoadOrStore(domain, struct{}{}); inFlight {
		return r.outcome, errNginxBoundBusy
	}
	defer nginxBoundInFlight.Delete(domain)
	r, err = tx.record(ctx, id)
	if err != nil || r.key.instance.domain.managementScope() != domain {
		return nginxBoundOutcome{}, errNginxBoundLedger
	}
	if r.settled() {
		return r.outcome, nil
	}
	return tx.observeRecord(ctx, r)
}

func (tx *nginxBoundTransactions) observeRecord(ctx context.Context, r nginxBoundRecord) (nginxBoundOutcome, error) {
	if ctx.Err() != nil {
		return r.outcome, errNginxBoundUnknown
	}
	o, err := tx.backend.observe(ctx, r)
	if err != nil || !o.matches(r) {
		return r.outcome, errNginxBoundUnknown
	}
	next := r.withObservation(o)
	if !next.valid(r.key.id) {
		return r.outcome, errNginxBoundUnknown
	}
	if next != r {
		if err := tx.ledger.update(context.WithoutCancel(ctx), r, next); err != nil {
			return r.outcome, errNginxBoundLedger
		}
	}
	if !next.settled() {
		return next.outcome, errNginxBoundUnknown
	}
	return next.outcome, nil
}

func (o nginxBoundObservation) matches(r nginxBoundRecord) bool {
	k := r.key
	if o.key != k || o.stage != r.stage || !o.terminal || o.current.instance != k.instance {
		return false
	}
	if o.backup != (nginxBoundBackup{}) && (o.stage < nginxBoundBackingUp || !o.backup.matches(k) ||
		(r.backup != (nginxBoundBackup{}) && o.backup != r.backup)) {
		return false
	}
	if o.validation != (nginxBoundValidation{}) && (o.stage < nginxBoundValidating || o.backup.verdict != nginxBoundAccepted ||
		!o.validation.matches(k, o.backup.ref) || (r.validation != (nginxBoundValidation{}) && o.validation != r.validation)) {
		return false
	}
	if o.commit != (nginxBoundCommit{}) && (o.stage < nginxBoundCommitting || o.backup.verdict != nginxBoundAccepted ||
		o.validation.verdict != nginxBoundAccepted || !o.commit.matches(k, o.backup.ref) ||
		(r.commit != (nginxBoundCommit{}) && o.commit != r.commit)) {
		return false
	}
	if o.reload != (nginxBoundReload{}) && (o.stage != nginxBoundReloading || o.commit.verdict != nginxBoundAccepted ||
		!o.reload.matches(k, o.commit.target) || (r.reload != (nginxBoundReload{}) && o.reload != r.reload)) {
		return false
	}
	return true
}

func (r nginxBoundRecord) withObservation(o nginxBoundObservation) nginxBoundRecord {
	original := r.key.original
	target, editable := o.current.editable(original.path)
	version, surrounding := o.current.versions(original.path)
	if o.notCommitted && o.commit.verdict != nginxBoundAccepted && r.commit.verdict != nginxBoundAccepted && r.stage < nginxBoundReloading {
		unchanged := editable && target == original && version == r.key.version
		switch {
		case unchanged && o.commit.verdict != nginxBoundChanged:
			r.outcome.disk = nginxBoundOriginal
		case !unchanged && o.commit.verdict == nginxBoundChanged:
			r.outcome.disk = nginxBoundExternal
		default:
			r.outcome.disk = nginxBoundExternal
			return r
		}
		// 未提交和阶段终态可以证实；校验回执缺失仍保持校验未知，不补造回执。
		r.terminal, r.terminalDigest = nginxBoundTerminalObservation, version
		if o.commit != (nginxBoundCommit{}) {
			r.commit = o.commit
		}
	} else if !o.notCommitted && o.commit.verdict == nginxBoundAccepted {
		if !editable || target != o.commit.target || surrounding != r.key.surrounding {
			r.outcome.disk = nginxBoundExternal
			return r
		}
		r.commit, r.outcome.disk = o.commit, nginxBoundInstalled
	} else {
		return r
	}
	if o.backup != (nginxBoundBackup{}) {
		r.backup, r.outcome.backup = o.backup, o.backup.verdict == nginxBoundAccepted
	}
	if o.validation != (nginxBoundValidation{}) {
		r.validation = o.validation
		r.outcome.check = nginxBoundPassed
		if r.validation.verdict == nginxBoundRefused {
			r.outcome.check = nginxBoundRejected
		}
	}
	if r.outcome.disk == nginxBoundInstalled {
		if o.reload != (nginxBoundReload{}) {
			r.reload = o.reload
		}
		switch {
		case r.stage < nginxBoundReloading || r.reload.verdict == nginxBoundRefused:
			r.outcome.run, r.terminal = nginxBoundNoSignal, nginxBoundTerminalObservation
		case o.runtime.effective():
			r.runtime, r.outcome.run, r.terminal = o.runtime, nginxBoundEffective, nginxBoundTerminalObservation
		case o.runtime.old():
			r.runtime, r.outcome.run, r.terminal = o.runtime, nginxBoundOld, nginxBoundTerminalObservation
		case r.reload.verdict == nginxBoundAccepted:
			r.outcome.run = nginxBoundRequested
		}
		if r.settled() {
			r.terminalDigest = surrounding
		}
		r.outcome.restore = r.settled() && r.outcome.backup
	}
	return r
}

func (r nginxBoundRunEvidence) effective() bool {
	return r.before != (nginxBoundDigest{}) && r.after != (nginxBoundDigest{}) && r.before != r.after && r.attributed && r.newBusiness && !r.oldBusiness
}

func (r nginxBoundRunEvidence) old() bool {
	return r.before != (nginxBoundDigest{}) && r.before == r.after && r.oldBusiness && !r.newBusiness
}

func (tx *nginxBoundTransactions) prepareRestore(ctx context.Context, id nginxBoundOpID) (nginxBoundPlan, error) {
	r, err := tx.record(ctx, id)
	if err != nil {
		return nginxBoundPlan{}, err
	}
	domain := r.key.instance.domain.managementScope()
	if _, inFlight := nginxBoundInFlight.LoadOrStore(domain, struct{}{}); inFlight {
		return nginxBoundPlan{}, errNginxBoundBusy
	}
	defer nginxBoundInFlight.Delete(domain)
	r, err = tx.record(ctx, id)
	if err != nil || r.key.instance.domain.managementScope() != domain {
		return nginxBoundPlan{}, errNginxBoundLedger
	}
	// 重载已请求但运行结果仍未知时，即使磁盘写入可证，也不能恢复或放开管理域。
	if !r.settled() || !r.outcome.restore {
		return nginxBoundPlan{}, errNginxBoundUnknown
	}
	requireLatest := func() error {
		latest, err := tx.ledger.latest(ctx, domain)
		if err != nil || latest == (nginxBoundOpID{}) {
			return errNginxBoundLedger
		}
		if latest != id {
			return errNginxBoundConflict
		}
		return nil
	}
	if err := requireLatest(); err != nil {
		return nginxBoundPlan{}, err
	}
	o, err := tx.backend.observe(ctx, r)
	if err != nil || !o.matches(r) {
		return nginxBoundPlan{}, errNginxBoundUnknown
	}
	k, ref := r.key, r.backup.ref
	if o.notCommitted || o.commit != r.commit || o.backup != r.backup {
		return nginxBoundPlan{}, errNginxBoundUnknown
	}
	target, ok := o.current.editable(k.original.path)
	_, surrounding := o.current.versions(k.original.path)
	if !ok || target != r.commit.target || surrounding != k.surrounding {
		return nginxBoundPlan{}, errNginxBoundConflict
	}
	if err := requireLatest(); err != nil {
		return nginxBoundPlan{}, err
	}
	read, err := tx.backend.readBackup(ctx, k, ref, ref.size)
	if err != nil || read.key != k || read.ref != ref || int64(len(read.data)) != ref.size || sha256.Sum256(read.data) != ref.digest {
		return nginxBoundPlan{}, errNginxBoundEvidence
	}
	plan, err := newNginxBoundPlan(o.current, target.path, read.data)
	if err != nil {
		return nginxBoundPlan{}, err
	}
	plan.key.parent = id
	return plan, nil
}
