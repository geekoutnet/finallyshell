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
	"time"
)

const (
	nginxTransactionFile   = "nginx-transactions.ledger"
	nginxTransactionLock   = "nginx-transactions.lock"
	nginxTransactionHeader = "FINALLYSHELL_NGINX_TX_V1\n"
	nginxTransactionLimit  = 8 << 20
)

var (
	ErrNginxTransactionUnavailable = errors.New("nginx transaction ledger unavailable or corrupt")
	ErrNginxTransactionBusy        = errors.New("nginx transaction domain has an unresolved record")
	ErrNginxTransactionConflict    = errors.New("nginx transaction ledger version conflict")
	ErrNginxTransactionNotFound    = errors.New("nginx transaction record not found")
)

type NginxTransactionID [16]byte
type NginxTransactionDigest [sha256.Size]byte

type NginxTransactionInstance struct {
	Endpoint, HostKey, Scope                 string
	Boot, PIDNamespace, MountNamespace       string
	PID                                      int
	StartTicks                               uint64
	Root, CWD, Executable, Main, Prefix, Log string
	RootID, CWDID, ExecutableID              NginxTransactionFileID
	RunIdentity, ExecutionContext            NginxTransactionDigest
}

type NginxTransactionFileID struct{ Device, Inode uint64 }

type NginxTransactionFile struct {
	Path   string
	ID     NginxTransactionFileID
	Digest NginxTransactionDigest
	Size   int64
}

type NginxTransactionBackup struct {
	ID     NginxTransactionFileID
	Token  NginxTransactionID
	Digest NginxTransactionDigest
	Size   int64
}

type NginxTransactionStage uint8

const (
	NginxTransactionStart NginxTransactionStage = iota
	NginxTransactionBackingUp
	NginxTransactionValidating
	NginxTransactionCommitting
	NginxTransactionReloading
)

type NginxTransactionVerdict uint8

const (
	NginxTransactionAccepted NginxTransactionVerdict = iota + 1
	NginxTransactionRefused
	NginxTransactionChanged
)

type NginxTransactionDisk uint8

const (
	NginxTransactionNotCommitted NginxTransactionDisk = iota
	NginxTransactionOriginal
	NginxTransactionInstalled
	NginxTransactionExternal
	NginxTransactionDiskUnknown
)

type NginxTransactionCheck uint8

const (
	NginxTransactionNotChecked NginxTransactionCheck = iota
	NginxTransactionRejected
	NginxTransactionPassed
	NginxTransactionCheckUnknown
)

type NginxTransactionRun uint8

const (
	NginxTransactionNoSignal NginxTransactionRun = iota
	NginxTransactionRequested
	NginxTransactionOld
	NginxTransactionEffective
	NginxTransactionRunUnknown
)

type NginxTransactionRuntime struct {
	Before, After                        NginxTransactionDigest
	Attributed, OldBusiness, NewBusiness bool
}

type NginxTransactionTerminal uint8

const (
	NginxTransactionPending NginxTransactionTerminal = iota
	NginxTransactionLocalNotDispatched
	NginxTransactionRefusedReceipt
	NginxTransactionTerminalObservation
)

// NginxTransactionRecord holds typed metadata only. Receipts refer to the same
// immutable request; only the accepted backup's opaque token is stored.
type NginxTransactionRecord struct {
	ID, Parent                                                     NginxTransactionID
	Instance                                                       NginxTransactionInstance
	Original                                                       NginxTransactionFile
	ExpectedVersion, Surrounding, Candidate                        NginxTransactionDigest
	CandidateSize                                                  int64
	Stage                                                          NginxTransactionStage
	Terminal                                                       NginxTransactionTerminal
	Restorable                                                     bool
	ValidatedSurrounding, TerminalDigest                           NginxTransactionDigest
	Disk                                                           NginxTransactionDisk
	Check                                                          NginxTransactionCheck
	Run                                                            NginxTransactionRun
	BackupVerdict, ValidationVerdict, CommitVerdict, ReloadVerdict NginxTransactionVerdict
	Backup                                                         NginxTransactionBackup
	Installed                                                      NginxTransactionFile
	Runtime                                                        NginxTransactionRuntime
}

// NginxTransactionLedger stores only local transaction metadata. Every operation
// uses the same OS lock and reloads from disk, including on an already open handle.
// Use one private local directory shared by all participating processes.
type NginxTransactionLedger struct{ dir string }

// InitializeNginxTransactionLedger is explicit first-time provisioning, not
// recovery. If either file exists, it refuses to overwrite the ledger. A failure
// after reserving the lock marker deliberately leaves the marker behind.
func InitializeNginxTransactionLedger(ctx context.Context, dir string) (*NginxTransactionLedger, error) {
	l, err := nginxLedgerAt(dir)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(filepath.Join(l.dir, nginxTransactionFile)); !errors.Is(err, os.ErrNotExist) {
		return nil, ErrNginxTransactionUnavailable
	}
	f, err := os.OpenFile(filepath.Join(l.dir, nginxTransactionLock), os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, nginxLedgerIO(err)
	}
	defer f.Close()
	if err := waitNginxLedgerLock(ctx, f); err != nil {
		return nil, err
	}
	if err := f.Sync(); err != nil {
		return nil, nginxLedgerIO(err)
	}
	if err := l.write([]NginxTransactionRecord{}); err != nil {
		return nil, err
	}
	return l, nil
}

// OpenNginxTransactionLedger never creates missing files. dir must refer to an
// existing private local directory; use the same directory across restarts.
func OpenNginxTransactionLedger(ctx context.Context, dir string) (*NginxTransactionLedger, error) {
	l, err := nginxLedgerAt(dir)
	if err != nil {
		return nil, err
	}
	if err := l.withState(ctx, func(nginxLedgerState) error { return nil }); err != nil {
		return nil, err
	}
	return l, nil
}

func nginxLedgerAt(dir string) (*NginxTransactionLedger, error) {
	if dir == "" {
		return nil, ErrNginxTransactionUnavailable
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, nginxLedgerIO(err)
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, nginxLedgerIO(err)
	}
	return &NginxTransactionLedger{dir: dir}, nil
}

func (l *NginxTransactionLedger) Get(ctx context.Context, id NginxTransactionID) (NginxTransactionRecord, error) {
	var record NginxTransactionRecord
	err := l.withState(ctx, func(s nginxLedgerState) error {
		i, ok := s.byID[id]
		if !ok {
			return ErrNginxTransactionNotFound
		}
		record = s.records[i]
		return nil
	})
	return record, err
}

// Latest returns the most recent ID for the authenticated management domain.
// Recovery uses this as a read gate; Create checks the parent again under lock.
func (l *NginxTransactionLedger) Latest(ctx context.Context, domain NginxTransactionDomain) (NginxTransactionID, error) {
	var id NginxTransactionID
	err := l.withState(ctx, func(s nginxLedgerState) error {
		i, ok := s.latest[domain]
		if !ok {
			return ErrNginxTransactionNotFound
		}
		id = s.records[i].ID
		return nil
	})
	return id, err
}

// Pending returns all unresolved records in creation order, including after a
// restart. Reading a record does not reserve or release its management domain.
func (l *NginxTransactionLedger) Pending(ctx context.Context) ([]NginxTransactionRecord, error) {
	var records []NginxTransactionRecord
	err := l.withState(ctx, func(s nginxLedgerState) error {
		for _, r := range s.records {
			if !r.settled() {
				records = append(records, r)
			}
		}
		return nil
	})
	return records, err
}

// Create reserves both the operation ID (permanently) and its stable management
// domain (until a trusted, matching terminal Update). The caller must provide a
// canonical scope fixed by the trusted management boundary, not a UI selection.
func (l *NginxTransactionLedger) Create(ctx context.Context, r NginxTransactionRecord) error {
	return l.withState(ctx, func(s nginxLedgerState) error {
		if !r.valid() || r != r.initial() {
			return ErrNginxTransactionConflict
		}
		if err := s.checkCreate(r); err != nil {
			return err
		}
		return l.write(append(s.records, r))
	})
}

// Update compares the full last durable record and never changes the immutable
// request, rewinds a phase, overwrites a receipt, or modifies a terminal record.
// The transaction engine, not the local lock, must authenticate remote receipts.
func (l *NginxTransactionLedger) Update(ctx context.Context, before, after NginxTransactionRecord) error {
	return l.withState(ctx, func(s nginxLedgerState) error {
		i, ok := s.byID[before.ID]
		if !ok || s.records[i] != before || !before.canUpdate(after) {
			return ErrNginxTransactionConflict
		}
		if before == after {
			return nil
		}
		s.records[i] = after
		return l.write(s.records)
	})
}

type nginxLedgerState struct {
	records []NginxTransactionRecord
	byID    map[NginxTransactionID]int
	latest  map[NginxTransactionDomain]int
}

func (s nginxLedgerState) checkCreate(r NginxTransactionRecord) error {
	if _, ok := s.byID[r.ID]; ok {
		return ErrNginxTransactionConflict
	}
	if i, ok := s.latest[r.Instance.domain()]; ok {
		previous := s.records[i]
		if !previous.settled() {
			return ErrNginxTransactionBusy
		}
		if r.Parent == (NginxTransactionID{}) || r.restores(previous) {
			return nil
		}
	} else if r.Parent == (NginxTransactionID{}) {
		return nil
	}
	return ErrNginxTransactionConflict
}

func (l *NginxTransactionLedger) withState(ctx context.Context, fn func(nginxLedgerState) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l == nil || l.dir == "" {
		return ErrNginxTransactionUnavailable
	}
	path := filepath.Join(l.dir, nginxTransactionLock)
	f, err := openNginxLedgerFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	// Closing the sole descriptor releases the lock even on process exit. The
	// lock is on the fixed marker, never on the replaceable data file.
	defer f.Close()
	if err := waitNginxLedgerLock(ctx, f); err != nil {
		return err
	}
	if err := checkNginxLedgerFile(path, f, 0); err != nil {
		return err
	}
	if err := syncNginxLedgerDirectory(l.dir); err != nil {
		return nginxLedgerIO(err)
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

func waitNginxLedgerLock(ctx context.Context, file *os.File) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ok, err := tryNginxLedgerLock(file)
		if err != nil {
			return nginxLedgerIO(err)
		}
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func nginxLedgerIO(err error) error { return fmt.Errorf("%w: %w", ErrNginxTransactionUnavailable, err) }

func openNginxLedgerFile(path string, flags int, limit int64) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nginxLedgerIO(err)
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, ErrNginxTransactionUnavailable
	}
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, nginxLedgerIO(err)
	}
	if err := checkNginxLedgerFile(path, f, limit); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func checkNginxLedgerFile(path string, f *os.File, limit int64) error {
	info, err := os.Lstat(path)
	if err != nil {
		return nginxLedgerIO(err)
	}
	opened, err := f.Stat()
	if err != nil {
		return nginxLedgerIO(err)
	}
	if !info.Mode().IsRegular() || !os.SameFile(info, opened) || opened.Size() > limit {
		return ErrNginxTransactionUnavailable
	}
	return nil
}

func (l *NginxTransactionLedger) read() (nginxLedgerState, error) {
	f, err := openNginxLedgerFile(filepath.Join(l.dir, nginxTransactionFile), os.O_RDONLY, nginxTransactionLimit)
	if err != nil {
		return nginxLedgerState{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, nginxTransactionLimit+1))
	if err != nil {
		return nginxLedgerState{}, nginxLedgerIO(err)
	}
	body, ok := bytes.CutPrefix(data, []byte(nginxTransactionHeader))
	if !ok || len(data) > nginxTransactionLimit || len(body) <= sha256.Size {
		return nginxLedgerState{}, ErrNginxTransactionUnavailable
	}
	checksum, body := body[:sha256.Size], body[sha256.Size:]
	digest := sha256.Sum256(body)
	var records []NginxTransactionRecord
	if !bytes.Equal(checksum, digest[:]) || json.Unmarshal(body, &records) != nil || records == nil {
		return nginxLedgerState{}, ErrNginxTransactionUnavailable
	}
	// Exact encoding rejects ignored fields, duplicate keys and partial arrays.
	canonical, err := json.Marshal(records)
	if err != nil || !bytes.Equal(body, canonical) {
		return nginxLedgerState{}, ErrNginxTransactionUnavailable
	}
	s := nginxLedgerState{records, make(map[NginxTransactionID]int, len(records)), make(map[NginxTransactionDomain]int)}
	for i, r := range records {
		if !r.valid() || s.checkCreate(r) != nil {
			return nginxLedgerState{}, ErrNginxTransactionUnavailable
		}
		s.byID[r.ID] = i
		s.latest[r.Instance.domain()] = i
	}
	return s, nil
}

func (l *NginxTransactionLedger) write(records []NginxTransactionRecord) error {
	body, err := json.Marshal(records)
	if err != nil || len(nginxTransactionHeader)+sha256.Size+len(body) > nginxTransactionLimit {
		return ErrNginxTransactionUnavailable
	}
	f, err := os.CreateTemp(l.dir, nginxTransactionFile+".*.tmp")
	if err != nil {
		return nginxLedgerIO(err)
	}
	defer os.Remove(f.Name())
	digest := sha256.Sum256(body)
	_, err = f.Write(bytes.Join([][]byte{[]byte(nginxTransactionHeader), digest[:], body}, nil))
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = replaceNginxLedgerFile(f.Name(), filepath.Join(l.dir, nginxTransactionFile))
	}
	if err != nil {
		return nginxLedgerIO(err)
	}
	return nil
}
