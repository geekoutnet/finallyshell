package config

import (
	"encoding/base64"
	"net"
	"net/netip"
	"path"
	"regexp"
	"strings"
)

// NginxTransactionDomain is independent of aliases, sessions and execution
// generations. Scope must be a stable ID supplied by the verified management
// boundary; distinct IDs must not refer to overlapping configuration ranges.
type NginxTransactionDomain struct{ HostKey, Scope string }

func (i NginxTransactionInstance) domain() NginxTransactionDomain {
	return NginxTransactionDomain{i.HostKey, i.Scope}
}

var (
	nginxLedgerScope    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,255}$`)
	nginxLedgerIdentity = regexp.MustCompile(`^[A-Za-z0-9_:\[\]-]{1,128}$`)
	nginxLedgerHost     = regexp.MustCompile(`^[A-Za-z0-9_.:%-]+$`)
	nginxLedgerPath     = regexp.MustCompile(`^/[A-Za-z0-9_./+@-]+$`)
)

// Valid checks that the immutable instance metadata fits the ledger format.
// It does not authenticate the SSH peer or establish runtime ownership.
func (i NginxTransactionInstance) Valid() bool {
	encoded, ok := strings.CutPrefix(i.HostKey, "SHA256:")
	if !ok || len(encoded) != 43 {
		return false
	}
	digest, err := base64.RawStdEncoding.Strict().DecodeString(encoded)
	return err == nil && len(digest) == len(NginxTransactionDigest{}) && validNginxLedgerEndpoint(i.Endpoint) &&
		nginxLedgerScope.MatchString(i.Scope) && nginxLedgerIdentity.MatchString(i.Boot) &&
		nginxLedgerIdentity.MatchString(i.PIDNamespace) && nginxLedgerIdentity.MatchString(i.MountNamespace) && i.PID > 1 && i.StartTicks != 0 &&
		(i.Root == "/" || validNginxLedgerPath(i.Root)) && (i.CWD == "/" || validNginxLedgerPath(i.CWD)) &&
		(i.Prefix == "/" || validNginxLedgerPath(i.Prefix)) && validNginxLedgerPath(i.Executable) &&
		validNginxLedgerPath(i.Main) && validNginxLedgerPath(i.Log) && i.RootID.Inode != 0 && i.CWDID.Inode != 0 && i.ExecutableID.Inode != 0 &&
		i.RunIdentity != (NginxTransactionDigest{}) && i.ExecutionContext != (NginxTransactionDigest{})
}

func validNginxLedgerEndpoint(endpoint string) bool {
	host, port, err := net.SplitHostPort(endpoint)
	if err != nil || net.JoinHostPort(host, port) != endpoint || !validNginxTrustEndpoint(endpoint) || !nginxLedgerHost.MatchString(host) {
		return false
	}
	if strings.Contains(host, ":") {
		addr, err := netip.ParseAddr(host)
		return err == nil && addr.Is6()
	}
	return true
}

func validNginxLedgerPath(p string) bool {
	return len(p) <= 1024 && nginxLedgerPath.MatchString(p) && path.Clean(p) == p
}

func validNginxLedgerSize(size int64) bool { return 0 <= size && size <= 256<<10 }

// initial preserves the immutable request and removes only mutable progress.
func (r NginxTransactionRecord) initial() NginxTransactionRecord {
	return NginxTransactionRecord{ID: r.ID, Parent: r.Parent, Instance: r.Instance, Original: r.Original,
		ExpectedVersion: r.ExpectedVersion, Surrounding: r.Surrounding, Candidate: r.Candidate, CandidateSize: r.CandidateSize}
}

func (r NginxTransactionRecord) settled() bool { return r.Terminal != NginxTransactionPending }

func (r NginxTransactionRecord) restores(parent NginxTransactionRecord) bool {
	return parent.settled() && parent.Restorable && r.Parent == parent.ID && r.Instance == parent.Instance &&
		r.Original == parent.Installed && r.Surrounding == parent.Surrounding &&
		r.Candidate == parent.Original.Digest && r.CandidateSize == parent.Original.Size
}

func (r NginxTransactionRecord) canUpdate(next NginxTransactionRecord) bool {
	return !r.settled() && next.initial() == r.initial() && next.valid() && next.Stage >= r.Stage && next.Stage <= r.Stage+1 &&
		(r.BackupVerdict == 0 || r.BackupVerdict == next.BackupVerdict && r.Backup == next.Backup) &&
		(r.ValidationVerdict == 0 || r.ValidationVerdict == next.ValidationVerdict && r.ValidatedSurrounding == next.ValidatedSurrounding) &&
		(r.CommitVerdict == 0 || r.CommitVerdict == next.CommitVerdict && r.Installed == next.Installed) &&
		(r.ReloadVerdict == 0 || r.ReloadVerdict == next.ReloadVerdict) &&
		(r.Runtime == (NginxTransactionRuntime{}) || r.Runtime == next.Runtime)
}

func (r NginxTransactionRecord) valid() bool {
	zero := NginxTransactionDigest{}
	f := r.Original
	if r.ID == (NginxTransactionID{}) || r.ID == r.Parent || !r.Instance.Valid() || !validNginxLedgerPath(f.Path) || f.Path == r.Instance.Main ||
		f.ID.Inode == 0 || f.Digest == zero || !validNginxLedgerSize(f.Size) || !validNginxLedgerSize(r.CandidateSize) ||
		r.ExpectedVersion == zero || r.Surrounding == zero || r.Candidate == zero || r.Candidate == f.Digest ||
		r.Stage > NginxTransactionReloading || r.Disk > NginxTransactionDiskUnknown || r.Check > NginxTransactionCheckUnknown || r.Run > NginxTransactionRunUnknown ||
		!r.validReceipts() || r.Restorable != (r.settled() && r.Disk == NginxTransactionInstalled) || !r.validDisk() || !r.validRun() {
		return false
	}
	check := NginxTransactionNotChecked
	switch {
	case r.ValidationVerdict == NginxTransactionAccepted:
		check = NginxTransactionPassed
	case r.ValidationVerdict == NginxTransactionRefused:
		check = NginxTransactionRejected
	case r.Stage == NginxTransactionValidating && r.Terminal != NginxTransactionLocalNotDispatched:
		check = NginxTransactionCheckUnknown
	}
	if r.Check != check || (r.Terminal != NginxTransactionTerminalObservation && r.TerminalDigest != zero) {
		return false
	}
	switch r.Terminal {
	case NginxTransactionPending:
		return r.BackupVerdict != NginxTransactionRefused && r.ValidationVerdict != NginxTransactionRefused &&
			r.CommitVerdict != NginxTransactionRefused && r.CommitVerdict != NginxTransactionChanged && r.ReloadVerdict != NginxTransactionRefused
	case NginxTransactionLocalNotDispatched:
		return r.stageVerdict() == 0
	case NginxTransactionRefusedReceipt:
		return r.stageVerdict() == NginxTransactionRefused || (r.Stage == NginxTransactionCommitting && r.CommitVerdict == NginxTransactionChanged)
	case NginxTransactionTerminalObservation:
		switch r.Disk {
		case NginxTransactionOriginal:
			return r.TerminalDigest == r.ExpectedVersion && r.Stage < NginxTransactionReloading && r.CommitVerdict != NginxTransactionChanged
		case NginxTransactionExternal:
			return r.TerminalDigest != zero && r.TerminalDigest != r.ExpectedVersion && r.Stage == NginxTransactionCommitting && r.CommitVerdict == NginxTransactionChanged
		case NginxTransactionInstalled:
			return r.TerminalDigest == r.Surrounding && (r.Stage == NginxTransactionCommitting ||
				r.ReloadVerdict == NginxTransactionRefused || r.Run == NginxTransactionOld || r.Run == NginxTransactionEffective)
		}
	}
	return false
}

func (r NginxTransactionRecord) stageVerdict() NginxTransactionVerdict {
	switch r.Stage {
	case NginxTransactionBackingUp:
		return r.BackupVerdict
	case NginxTransactionValidating:
		return r.ValidationVerdict
	case NginxTransactionCommitting:
		return r.CommitVerdict
	case NginxTransactionReloading:
		return r.ReloadVerdict
	}
	return 0
}

func (r NginxTransactionRecord) validReceipts() bool {
	if r.BackupVerdict > NginxTransactionRefused || r.ValidationVerdict > NginxTransactionRefused ||
		r.CommitVerdict > NginxTransactionChanged || r.ReloadVerdict > NginxTransactionRefused {
		return false
	}
	if r.BackupVerdict != 0 && r.Stage < NginxTransactionBackingUp ||
		r.Stage >= NginxTransactionValidating && r.BackupVerdict != NginxTransactionAccepted || r.ValidationVerdict != 0 && r.Stage < NginxTransactionValidating ||
		r.Stage >= NginxTransactionCommitting && r.ValidationVerdict != NginxTransactionAccepted || r.CommitVerdict != 0 && r.Stage < NginxTransactionCommitting ||
		r.Stage == NginxTransactionReloading && r.CommitVerdict != NginxTransactionAccepted || r.ReloadVerdict != 0 && r.Stage != NginxTransactionReloading {
		return false
	}
	if r.BackupVerdict == NginxTransactionAccepted {
		b := r.Backup
		if b.ID.Inode == 0 || b.ID == r.Original.ID || b.Token == (NginxTransactionID{}) || b.Digest != r.Original.Digest || b.Size != r.Original.Size {
			return false
		}
	} else if r.Backup != (NginxTransactionBackup{}) {
		return false
	}
	if r.ValidationVerdict == NginxTransactionAccepted {
		if r.ValidatedSurrounding != r.Surrounding {
			return false
		}
	} else if r.ValidatedSurrounding != (NginxTransactionDigest{}) {
		return false
	}
	if r.CommitVerdict != NginxTransactionAccepted {
		return r.Installed == (NginxTransactionFile{})
	}
	f := r.Installed
	return f.Path == r.Original.Path && f.ID.Inode != 0 && f.ID != r.Original.ID && f.ID != r.Backup.ID && f.Size == r.CandidateSize && f.Digest == r.Candidate
}

func (r NginxTransactionRecord) validDisk() bool {
	switch r.CommitVerdict {
	case NginxTransactionAccepted:
		return r.Disk == NginxTransactionInstalled || (!r.settled() && r.Disk == NginxTransactionExternal)
	case NginxTransactionChanged:
		return r.Disk == NginxTransactionExternal
	case NginxTransactionRefused:
		return r.Disk == NginxTransactionOriginal
	}
	if r.Stage == NginxTransactionStart {
		return r.Disk == NginxTransactionNotCommitted || r.Disk == NginxTransactionOriginal ||
			(r.Disk == NginxTransactionExternal && r.Terminal != NginxTransactionRefusedReceipt)
	}
	if !r.settled() && r.Disk == NginxTransactionExternal {
		return true
	}
	if r.Stage == NginxTransactionCommitting && !r.settled() {
		return r.Disk == NginxTransactionDiskUnknown
	}
	return r.Disk == NginxTransactionOriginal
}

func (r NginxTransactionRecord) validRun() bool {
	e := r.Runtime
	if r.Run == NginxTransactionEffective || r.Run == NginxTransactionOld {
		if r.Stage != NginxTransactionReloading || r.Terminal != NginxTransactionTerminalObservation || r.ReloadVerdict == NginxTransactionRefused ||
			e.Before == (NginxTransactionDigest{}) || e.After == (NginxTransactionDigest{}) {
			return false
		}
		if r.Run == NginxTransactionEffective {
			return e.Before != e.After && e.Attributed && e.NewBusiness && !e.OldBusiness
		}
		return e.Before == e.After && e.OldBusiness && !e.NewBusiness
	}
	if e != (NginxTransactionRuntime{}) {
		return false
	}
	if r.Stage < NginxTransactionReloading || r.ReloadVerdict == NginxTransactionRefused || r.Terminal == NginxTransactionLocalNotDispatched {
		return r.Run == NginxTransactionNoSignal
	}
	if r.ReloadVerdict == NginxTransactionAccepted {
		return r.Run == NginxTransactionRequested
	}
	return r.Run == NginxTransactionRunUnknown
}
