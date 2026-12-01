package config

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
)

var (
	ErrNginxDockerLedgerUnavailable = errors.New("nginx docker ledger unavailable or corrupt")
	ErrNginxDockerLedgerBusy        = errors.New("nginx docker scope has an unresolved operation")
	ErrNginxDockerLedgerConflict    = errors.New("nginx docker ledger operation conflict")
	ErrNginxDockerLedgerNotFound    = errors.New("nginx docker operation not found")
)

type NginxDockerOperationID [16]byte

func (id NginxDockerOperationID) String() string { return hex.EncodeToString(id[:]) }

func ParseNginxDockerOperationID(s string) (NginxDockerOperationID, error) {
	var id NginxDockerOperationID
	if len(s) != hex.EncodedLen(len(id)) {
		return NginxDockerOperationID{}, ErrNginxDockerLedgerConflict
	}
	if _, err := hex.Decode(id[:], []byte(s)); err != nil || id == (NginxDockerOperationID{}) || id.String() != s {
		return NginxDockerOperationID{}, ErrNginxDockerLedgerConflict
	}
	return id, nil
}

// NginxDockerTarget binds the request to the authenticated SSH peer, the login
// user whose home holds the remote ledger, and the observed Engine and deployment.
// An empty DeploymentID is reserved for an install with no deployment yet and
// locks the entire Engine.
type NginxDockerTarget struct {
	Endpoint, HostKey      string
	User                   string
	EngineID, DeploymentID string
}

type NginxDockerState uint8

const (
	NginxDockerPending NginxDockerState = iota
	NginxDockerDispatching
	NginxDockerNotDispatched
	NginxDockerSucceeded
	NginxDockerFailed
)

// NginxDockerRecord contains only identity, state and a digest of the immutable
// request. Do not pass command output, config text, credentials or panel URLs.
type NginxDockerRecord struct {
	ID            NginxDockerOperationID
	Target        NginxDockerTarget
	RequestDigest [sha256.Size]byte
	State         NginxDockerState
}

var (
	nginxDockerSSHUser      = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)
	nginxDockerEngineID     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_:-]{0,127}$`)
	nginxDockerDeploymentID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
)

func (r NginxDockerRecord) valid() bool {
	t := r.Target
	fingerprint, ok := strings.CutPrefix(t.HostKey, "SHA256:")
	if !ok || len(fingerprint) != 43 {
		return false
	}
	key, err := base64.RawStdEncoding.Strict().DecodeString(fingerprint)
	return err == nil && len(key) == sha256.Size && validNginxLedgerEndpoint(t.Endpoint) && nginxDockerSSHUser.MatchString(t.User) &&
		nginxDockerEngineID.MatchString(t.EngineID) && (t.DeploymentID == "" || nginxDockerDeploymentID.MatchString(t.DeploymentID)) &&
		r.ID != (NginxDockerOperationID{}) && r.RequestDigest != ([sha256.Size]byte{}) && r.State <= NginxDockerFailed
}

func (s NginxDockerState) terminal() bool { return s >= NginxDockerNotDispatched }

func (r NginxDockerRecord) canUpdate(next NginxDockerRecord) bool {
	if next.ID != r.ID || next.Target != r.Target || next.RequestDigest != r.RequestDigest || next.State > NginxDockerFailed {
		return false
	}
	switch r.State {
	case NginxDockerPending:
		return next.State == NginxDockerDispatching || next.State == NginxDockerNotDispatched
	case NginxDockerDispatching:
		return next.State.terminal()
	default:
		return false
	}
}

// NginxDockerLedger stores local operation metadata. Every call reads the durable
// state under a cross-process lock in the same private local directory.
type NginxDockerLedger struct{ dir string }

func (l *NginxDockerLedger) Get(ctx context.Context, id NginxDockerOperationID) (NginxDockerRecord, error) {
	var record NginxDockerRecord
	err := l.withState(ctx, func(s nginxDockerLedgerState) error {
		i, ok := s.byID[id]
		if !ok {
			return ErrNginxDockerLedgerNotFound
		}
		record = s.records[i]
		return nil
	})
	return record, err
}

// Pending returns all unresolved operations (including dispatches with no
// trusted terminal result) in creation order, without claiming any of them.
func (l *NginxDockerLedger) Pending(ctx context.Context) ([]NginxDockerRecord, error) {
	var records []NginxDockerRecord
	err := l.withState(ctx, func(s nginxDockerLedgerState) error {
		for _, r := range s.records {
			if !r.State.terminal() {
				records = append(records, r)
			}
		}
		return nil
	})
	return records, err
}

// Create reserves a new ID permanently and a scope until the operation is
// explicitly settled. Even an exact duplicate must use Get, not dispatch again.
func (l *NginxDockerLedger) Create(ctx context.Context, r NginxDockerRecord) error {
	return l.withState(ctx, func(s nginxDockerLedgerState) error {
		if !r.valid() || r.State != NginxDockerPending {
			return ErrNginxDockerLedgerConflict
		}
		if _, exists := s.byID[r.ID]; exists {
			return ErrNginxDockerLedgerConflict
		}
		if s.busy(r.Target) {
			return ErrNginxDockerLedgerBusy
		}
		return l.write(append(s.records, r))
	})
}

// Update is a strict compare-and-swap. Dispatch only after claiming Dispatching
// durably. Use NotDispatched only when sure no command was dispatched, and
// Succeeded/Failed only with a trusted terminal result for this exact request.
// The ledger does not obtain or authenticate remote evidence itself.
func (l *NginxDockerLedger) Update(ctx context.Context, before, after NginxDockerRecord) error {
	return l.withState(ctx, func(s nginxDockerLedgerState) error {
		i, exists := s.byID[before.ID]
		if !exists || s.records[i] != before || !before.canUpdate(after) {
			return ErrNginxDockerLedgerConflict
		}
		s.records[i] = after
		return l.write(s.records)
	})
}
