package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const (
	nginxDockerLedgerFile   = "nginx-docker-operations.ledger"
	nginxDockerLedgerLock   = "nginx-docker-operations.lock"
	nginxDockerLedgerHeader = "FINALLYSHELL_NGINX_DOCKER_OPS_V1\n"
	nginxDockerLedgerLimit  = 8 << 20
)

// InitializeNginxDockerLedger is explicit first-time provisioning, not recovery.
// The directory must already exist. Either existing file forbids initialization;
// a failed write after reserving the marker deliberately leaves it in place.
func InitializeNginxDockerLedger(ctx context.Context, dir string) (*NginxDockerLedger, error) {
	l, err := nginxDockerLedgerAt(dir)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(filepath.Join(l.dir, nginxDockerLedgerFile)); !errors.Is(err, os.ErrNotExist) {
		return nil, ErrNginxDockerLedgerUnavailable
	}
	f, err := os.OpenFile(filepath.Join(l.dir, nginxDockerLedgerLock), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, nginxDockerLedgerIO(err)
	}
	defer f.Close()
	if err := lockNginxDockerLedger(ctx, f); err != nil {
		return nil, err
	}
	if err := f.Sync(); err != nil {
		return nil, nginxDockerLedgerIO(err)
	}
	if err := syncNginxLedgerDirectory(l.dir); err != nil {
		return nil, nginxDockerLedgerIO(err)
	}
	if err := l.write([]NginxDockerRecord{}); err != nil {
		return nil, err
	}
	return l, nil
}

// OpenNginxDockerLedger validates the ledger and never creates either file.
func OpenNginxDockerLedger(ctx context.Context, dir string) (*NginxDockerLedger, error) {
	l, err := nginxDockerLedgerAt(dir)
	if err != nil {
		return nil, err
	}
	if err := l.withState(ctx, func(nginxDockerLedgerState) error { return nil }); err != nil {
		return nil, err
	}
	return l, nil
}

func nginxDockerLedgerAt(dir string) (*NginxDockerLedger, error) {
	if dir == "" {
		return nil, ErrNginxDockerLedgerUnavailable
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, nginxDockerLedgerIO(err)
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, nginxDockerLedgerIO(err)
	}
	return &NginxDockerLedger{dir: dir}, nil
}

type nginxDockerLedgerState struct {
	records []NginxDockerRecord
	byID    map[NginxDockerOperationID]int
	pending map[string]map[string]struct{}
}

func (s nginxDockerLedgerState) busy(target NginxDockerTarget) bool {
	// The SSH endpoint, host key and login user bind the request, not the lock.
	// Different connections can still reach the same authenticated Engine.
	known := s.pending[target.EngineID]
	if target.DeploymentID == "" {
		return len(known) != 0
	}
	_, engineWide := known[""]
	_, deployment := known[target.DeploymentID]
	return engineWide || deployment
}

func (l *NginxDockerLedger) withState(ctx context.Context, fn func(nginxDockerLedgerState) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l == nil || l.dir == "" {
		return ErrNginxDockerLedgerUnavailable
	}
	path := filepath.Join(l.dir, nginxDockerLedgerLock)
	f, err := openNginxLedgerFile(path, os.O_RDWR, 0)
	if err != nil {
		return nginxDockerLedgerIO(err)
	}
	defer f.Close()
	if err := lockNginxDockerLedger(ctx, f); err != nil {
		return err
	}
	if err := checkNginxLedgerFile(path, f, 0); err != nil {
		return nginxDockerLedgerIO(err)
	}
	if err := syncNginxLedgerDirectory(l.dir); err != nil {
		return nginxDockerLedgerIO(err)
	}
	s, err := l.read()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn(s)
}

func lockNginxDockerLedger(ctx context.Context, file *os.File) error {
	err := waitNginxLedgerLock(ctx, file)
	if errors.Is(err, ErrNginxTransactionUnavailable) {
		return nginxDockerLedgerIO(err)
	}
	return err
}

func nginxDockerLedgerIO(err error) error {
	return fmt.Errorf("%w: %w", ErrNginxDockerLedgerUnavailable, err)
}

func (l *NginxDockerLedger) read() (nginxDockerLedgerState, error) {
	f, err := openNginxLedgerFile(filepath.Join(l.dir, nginxDockerLedgerFile), os.O_RDONLY, nginxDockerLedgerLimit)
	if err != nil {
		return nginxDockerLedgerState{}, nginxDockerLedgerIO(err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, nginxDockerLedgerLimit+1))
	if err != nil {
		return nginxDockerLedgerState{}, nginxDockerLedgerIO(err)
	}
	body, ok := bytes.CutPrefix(data, []byte(nginxDockerLedgerHeader))
	if !ok || len(data) > nginxDockerLedgerLimit || len(body) <= sha256.Size {
		return nginxDockerLedgerState{}, ErrNginxDockerLedgerUnavailable
	}
	checksum, body := body[:sha256.Size], body[sha256.Size:]
	digest := sha256.Sum256(body)
	var records []NginxDockerRecord
	if !bytes.Equal(checksum, digest[:]) || json.Unmarshal(body, &records) != nil || records == nil {
		return nginxDockerLedgerState{}, ErrNginxDockerLedgerUnavailable
	}
	// Reject ignored and duplicate fields even if the checksum is valid.
	canonical, err := json.Marshal(records)
	if err != nil || !bytes.Equal(body, canonical) {
		return nginxDockerLedgerState{}, ErrNginxDockerLedgerUnavailable
	}
	s := nginxDockerLedgerState{records, make(map[NginxDockerOperationID]int, len(records)), make(map[string]map[string]struct{})}
	for i, r := range records {
		if _, duplicate := s.byID[r.ID]; duplicate || !r.valid() || s.busy(r.Target) {
			return nginxDockerLedgerState{}, ErrNginxDockerLedgerUnavailable
		}
		s.byID[r.ID] = i
		if !r.State.terminal() {
			if s.pending[r.Target.EngineID] == nil {
				s.pending[r.Target.EngineID] = make(map[string]struct{})
			}
			s.pending[r.Target.EngineID][r.Target.DeploymentID] = struct{}{}
		}
	}
	return s, nil
}

func (l *NginxDockerLedger) write(records []NginxDockerRecord) error {
	body, err := json.Marshal(records)
	if err != nil || len(nginxDockerLedgerHeader)+sha256.Size+len(body) > nginxDockerLedgerLimit {
		return ErrNginxDockerLedgerUnavailable
	}
	f, err := os.CreateTemp(l.dir, nginxDockerLedgerFile+".*.tmp")
	if err != nil {
		return nginxDockerLedgerIO(err)
	}
	defer os.Remove(f.Name())
	digest := sha256.Sum256(body)
	_, err = f.Write(bytes.Join([][]byte{[]byte(nginxDockerLedgerHeader), digest[:], body}, nil))
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = replaceNginxLedgerFile(f.Name(), filepath.Join(l.dir, nginxDockerLedgerFile))
	}
	if err != nil {
		return nginxDockerLedgerIO(err)
	}
	return nil
}
