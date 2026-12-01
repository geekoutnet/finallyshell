package app

import (
	"context"
	"encoding/hex"
	"errors"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/monitor"
)

var errSiteManagedTarget = errors.New("managed nginx target is not verified for this SSH peer")

// siteManagedOps binds a captured SSH transport and authenticated peer to the
// local ledger. Call it off the UI thread with an immutable request snapshot.
type siteManagedOps struct {
	ledger                  *config.NginxDockerLedger
	endpoint, hostKey, user string
	run                     func(context.Context, string) (string, string, error)
}

func (o siteManagedOps) target(engine, deploy string) config.NginxDockerTarget {
	return config.NginxDockerTarget{Endpoint: o.endpoint, HostKey: o.hostKey, User: o.user, EngineID: engine, DeploymentID: deploy}
}

// The install operation ID is also the deployment ID. Its successful receipt
// is the local provenance; a remote label or state file alone cannot enroll it.
func (o siteManagedOps) owns(ctx context.Context, engine, deploy string) error {
	id, err := config.ParseNginxDockerOperationID(deploy)
	if err != nil {
		return errSiteManagedTarget
	}
	r, err := o.ledger.Get(ctx, id)
	if err != nil || r.Target != o.target(engine, "") || r.State != config.NginxDockerSucceeded {
		return errSiteManagedTarget
	}
	return nil
}

func (o siteManagedOps) execute(ctx context.Context, req monitor.NginxDockerRequest, authorize func() bool) (monitor.NginxDockerReceipt, error) {
	var zero monitor.NginxDockerReceipt
	id, err := config.ParseNginxDockerOperationID(req.ID)
	if err != nil {
		return zero, err
	}
	digest, err := monitor.NginxDockerRequestDigest(req)
	if err != nil {
		return zero, err
	}
	deploy := req.DeploymentID
	if req.Action == monitor.NginxDockerInstall {
		if deploy != req.ID {
			return zero, errSiteManagedTarget
		}
		deploy = ""
	} else if err := o.owns(ctx, req.EngineID, deploy); err != nil {
		return zero, err
	}
	if o.run == nil || authorize == nil {
		return zero, errSiteManagedTarget
	}
	record := config.NginxDockerRecord{ID: id, Target: o.target(req.EngineID, deploy), RequestDigest: digest}
	if err := o.ledger.Create(ctx, record); err != nil {
		return zero, err
	}
	claim := record
	claim.State = config.NginxDockerDispatching
	if err := o.ledger.Update(ctx, record, claim); err != nil {
		return zero, err
	}
	// The caller rechecks its view, lock and captured SSH session on the UI
	// thread after the durable claim. No remote mutation occurs on refusal.
	if !authorize() || ctx.Err() != nil {
		if err := o.settle(ctx, claim, config.NginxDockerNotDispatched); err != nil {
			return zero, err
		}
		return zero, monitor.ErrScriptNotDispatched
	}
	r, err := monitor.ExecuteNginxDocker(ctx, o.run, req)
	if errors.Is(err, monitor.ErrScriptNotDispatched) {
		if settleErr := o.settle(ctx, claim, config.NginxDockerNotDispatched); settleErr != nil {
			return zero, settleErr
		}
		return zero, err
	}
	return o.recordReceipt(ctx, claim, r, err)
}

func (o siteManagedOps) reconcile(ctx context.Context, record config.NginxDockerRecord) (monitor.NginxDockerReceipt, error) {
	var zero monitor.NginxDockerReceipt
	if record.Target != o.target(record.Target.EngineID, record.Target.DeploymentID) || o.run == nil {
		return zero, errSiteManagedTarget
	}
	actual, err := o.ledger.Get(ctx, record.ID)
	if err != nil {
		return zero, err
	}
	if actual != record {
		return zero, config.ErrNginxDockerLedgerConflict
	}
	switch record.State {
	case config.NginxDockerPending:
		return zero, o.settle(ctx, record, config.NginxDockerNotDispatched)
	case config.NginxDockerDispatching:
		r, err := monitor.ReadNginxDockerReceipt(ctx, o.run, record.Target.EngineID, record.ID.String(), hex.EncodeToString(record.RequestDigest[:]))
		return o.recordReceipt(ctx, record, r, err)
	default:
		return zero, config.ErrNginxDockerLedgerConflict
	}
}

func (o siteManagedOps) recordReceipt(ctx context.Context, record config.NginxDockerRecord, r monitor.NginxDockerReceipt, err error) (monitor.NginxDockerReceipt, error) {
	if err != nil {
		return monitor.NginxDockerReceipt{}, err
	}
	switch r.State {
	case "succeeded":
		err = o.settle(ctx, record, config.NginxDockerSucceeded)
	case "failed":
		err = o.settle(ctx, record, config.NginxDockerFailed)
	}
	return r, err
}

func (o siteManagedOps) settle(ctx context.Context, record config.NginxDockerRecord, state config.NginxDockerState) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	next := record
	next.State = state
	return o.ledger.Update(ctx, record, next)
}
