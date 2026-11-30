package monitor

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrNginxStartupEvidenceInvalid     = errors.New("invalid nginx startup evidence")
	ErrNginxStartupIdentityUnavailable = errors.New("nginx startup identity unavailable")
)

// NginxStartupEvidenceLimit bounds the complete v1 record including the signature.
const NginxStartupEvidenceLimit = 24 * 1024

const (
	nginxStartupWitnessMagic = "FINALLYSHELL_NGINX_STARTUP_V1"
	nginxStartupProbeMagic   = "FINALLYSHELL_NGINX_IDENTITY_V1"
	nginxStartupProbeLimit   = 28 * 1024
)

// NginxStartupFileIdentity describes a procfs link and the file it identified.
type NginxStartupFileIdentity struct {
	Path          string
	Device, Inode uint64
}

// NginxStartupIdentity contains observations, not a continuous execution token.
// Paths, credentials and cgroup membership are as visible to the observer.
type NginxStartupIdentity struct {
	NginxProcess
	BootID                                        string
	PIDNamespace, UserNamespace, NetworkNamespace string
	UTSNamespace, IPCNamespace, CgroupNamespace   string
	UIDs, GIDs                                    [4]uint32 // real, effective, saved, filesystem
	ParentPID                                     int
	Root, WorkingDirectory                        NginxStartupFileIdentity
	ExecutableDevice, ExecutableInode             uint64
	CgroupSHA256                                  string // SHA-256 of the raw procfs cgroup text
}

// NginxStartupOptions holds the structured -p and -c path options, or empty
// strings for defaults. These options are not used to resolve the opened path.
type NginxStartupOptions struct {
	Prefix string
	Config string
}

// NginxStartupDaemon is the historical signed relation between the launcher
// and master, not a claim that a service manager currently owns the instance.
type NginxStartupDaemon struct {
	Mode               string // direct or daemonized
	LauncherPID        int
	LauncherStartTicks uint64
}

// VerifiedNginxStartupEvidence reports a trusted signer's historical
// observation. It neither proves current loaded bytes nor authorizes writes.
type VerifiedNginxStartupEvidence struct {
	ObservedAt     time.Time
	MainConfigPath string
	Identity       NginxStartupIdentity
	Options        NginxStartupOptions
	Daemon         NginxStartupDaemon
}

// VerifyNginxStartupEvidence requires independently pinned SSH endpoint,
// accepted host-key fingerprint and witness key. Time and freshness policy
// come from the caller; future observations are rejected without leeway.
//
// V1 consists of seven LF-terminated lines: magic, endpoint, fingerprint,
// Unix seconds, identity, configuration, and the unpadded standard base64
// Ed25519 signature over the first six lines (including their LFs). Identity
// is the fixed tab-delimited set parsed by parseNginxStartupIdentity. The
// configuration columns are opened absolute path, -p, -c, daemon mode,
// launcher PID and launcher start ticks. There is no quoting or escaping.
func VerifyNginxStartupEvidence(data []byte, endpoint, fingerprint string, publicKey ed25519.PublicKey, now time.Time, maxAge time.Duration) (VerifiedNginxStartupEvidence, error) {
	invalid := ErrNginxStartupEvidenceInvalid
	if len(data) > NginxStartupEvidenceLimit || len(publicKey) != ed25519.PublicKeySize ||
		now.IsZero() || maxAge <= 0 || !nginxStartupEndpoint(endpoint) || !nginxStartupFingerprint(fingerprint) {
		return VerifiedNginxStartupEvidence{}, invalid
	}
	record := string(data)
	lines := strings.SplitN(record, "\n", 8)
	if len(lines) != 8 || lines[7] != "" || lines[0] != nginxStartupWitnessMagic || lines[1] != endpoint || lines[2] != fingerprint {
		return VerifiedNginxStartupEvidence{}, invalid
	}
	signature, ok := nginxStartupBase64(lines[6], ed25519.SignatureSize)
	if !ok || !ed25519.Verify(publicKey, []byte(record[:len(record)-len(lines[6])-1]), signature) {
		return VerifiedNginxStartupEvidence{}, invalid
	}
	seconds, ok := nginxStartupUint(lines[3], 64, false)
	if !ok || seconds > 253402300799 { // 9999-12-31T23:59:59Z
		return VerifiedNginxStartupEvidence{}, invalid
	}
	observed := time.Unix(int64(seconds), 0).UTC()
	if observed.After(now) || observed.Before(now.Add(-maxAge)) {
		return VerifiedNginxStartupEvidence{}, invalid
	}
	identity, ok := parseNginxStartupIdentity(lines[4])
	if !ok {
		return VerifiedNginxStartupEvidence{}, invalid
	}
	config := strings.SplitN(lines[5], "\t", 7)
	if len(config) != 6 || !nginxStartupPath(config[0], true, false) ||
		(config[1] != "" && !nginxStartupPath(config[1], false, true)) ||
		(config[2] != "" && !nginxStartupPath(config[2], false, false)) {
		return VerifiedNginxStartupEvidence{}, invalid
	}
	launcher, pidOK := nginxStartupUint(config[4], 31, false)
	launcherTicks, ticksOK := nginxStartupUint(config[5], 64, false)
	if !pidOK || !ticksOK {
		return VerifiedNginxStartupEvidence{}, invalid
	}
	switch config[3] {
	case "direct":
		if int(launcher) != identity.PID || launcherTicks != identity.StartTicks {
			return VerifiedNginxStartupEvidence{}, invalid
		}
	case "daemonized":
		if int(launcher) == identity.PID || launcherTicks > identity.StartTicks {
			return VerifiedNginxStartupEvidence{}, invalid
		}
	default:
		return VerifiedNginxStartupEvidence{}, invalid
	}
	return VerifiedNginxStartupEvidence{
		ObservedAt:     observed,
		MainConfigPath: config[0],
		Identity:       identity,
		Options:        NginxStartupOptions{Prefix: config[1], Config: config[2]},
		Daemon:         NginxStartupDaemon{Mode: config[3], LauncherPID: int(launcher), LauncherStartTicks: launcherTicks},
	}, nil
}

// ReadNginxStartupIdentity checks two read-only snapshots of the selected
// procfs entry. It cannot exclude an intervening or later exec of the same
// process, and never inspects the config or returns remote diagnostics.
func ReadNginxStartupIdentity(ctx context.Context, run func(context.Context, string) (string, string, error), process NginxProcess) (NginxStartupIdentity, error) {
	unavailable := ErrNginxStartupIdentityUnavailable
	if run == nil || ctx.Err() != nil || !validNginxStartupProcess(process) {
		return NginxStartupIdentity{}, unavailable
	}
	command := opsCommand("/usr/bin/env", "-i", "LC_ALL=C", "/usr/bin/python3", "-I", "-B", "-S", "-c", nginxStartupIdentityScript,
		strconv.Itoa(process.PID)) + " 2>/dev/null"
	stdout, stderr, err := run(ctx, command)
	if err != nil || stderr != "" || len(stdout) > nginxStartupProbeLimit || ctx.Err() != nil {
		return NginxStartupIdentity{}, unavailable
	}
	lines := strings.SplitN(stdout, "\n", 4)
	if len(lines) != 4 || lines[0] != nginxStartupProbeMagic || lines[1] != lines[2] || lines[3] != "" {
		return NginxStartupIdentity{}, unavailable
	}
	identity, ok := parseNginxStartupIdentity(lines[1])
	if !ok || identity.NginxProcess != process {
		return NginxStartupIdentity{}, unavailable
	}
	return identity, nil
}

func parseNginxStartupIdentity(line string) (NginxStartupIdentity, bool) {
	// boot, PID, ticks, exe, mnt/pid/user/net/uts/ipc/cgroup ns, UID/GID,
	// PPID, root path/dev/inode, cwd path/dev/inode, exe dev/inode, cgroup hash.
	f := strings.SplitN(line, "\t", 24)
	if len(f) != 23 || !nginxStartupBootID(f[0]) || !nginxStartupHex(f[22], 64) {
		return NginxStartupIdentity{}, false
	}
	pid, pidOK := nginxStartupUint(f[1], 31, false)
	ticks, ticksOK := nginxStartupUint(f[2], 64, false)
	parent, parentOK := nginxStartupUint(f[13], 31, true)
	if !pidOK || !ticksOK || !parentOK || parent == pid {
		return NginxStartupIdentity{}, false
	}
	process := NginxProcess{PID: int(pid), StartTicks: ticks, Executable: f[3], MountNamespace: f[4]}
	if !validNginxStartupProcess(process) {
		return NginxStartupIdentity{}, false
	}
	for i, namespace := range [...]string{"pid", "user", "net", "uts", "ipc", "cgroup"} {
		if !nginxStartupNamespace(f[5+i], namespace) {
			return NginxStartupIdentity{}, false
		}
	}
	uids, uidOK := nginxStartupCredentials(f[11])
	gids, gidOK := nginxStartupCredentials(f[12])
	root, rootOK := nginxStartupFileIdentity(f[14], f[15], f[16])
	cwd, cwdOK := nginxStartupFileIdentity(f[17], f[18], f[19])
	dev, devOK := nginxStartupUint(f[20], 64, true)
	ino, inoOK := nginxStartupUint(f[21], 64, false)
	if !uidOK || !gidOK || !rootOK || !cwdOK || !devOK || !inoOK {
		return NginxStartupIdentity{}, false
	}
	return NginxStartupIdentity{
		NginxProcess: process, BootID: f[0], PIDNamespace: f[5], UserNamespace: f[6],
		NetworkNamespace: f[7], UTSNamespace: f[8], IPCNamespace: f[9], CgroupNamespace: f[10],
		UIDs: uids, GIDs: gids, ParentPID: int(parent), Root: root, WorkingDirectory: cwd,
		ExecutableDevice: dev, ExecutableInode: ino, CgroupSHA256: f[22],
	}, true
}

func validNginxStartupProcess(process NginxProcess) bool {
	return process.PID > 0 && uint64(process.PID) <= 1<<31-1 && process.StartTicks != 0 &&
		nginxStartupPath(process.Executable, true, false) && nginxStartupNamespace(process.MountNamespace, "mnt")
}

func nginxStartupFileIdentity(p, device, inode string) (NginxStartupFileIdentity, bool) {
	dev, devOK := nginxStartupUint(device, 64, true)
	ino, inoOK := nginxStartupUint(inode, 64, false)
	return NginxStartupFileIdentity{Path: p, Device: dev, Inode: ino}, devOK && inoOK && nginxStartupPath(p, true, true)
}

func nginxStartupCredentials(s string) ([4]uint32, bool) {
	var ids [4]uint32
	fields := strings.SplitN(s, ":", 5)
	if len(fields) != len(ids) {
		return ids, false
	}
	for i, field := range fields {
		id, ok := nginxStartupUint(field, 32, true)
		if !ok {
			return ids, false
		}
		ids[i] = uint32(id)
	}
	return ids, true
}

func nginxStartupNamespace(s, kind string) bool {
	inside, prefix := strings.CutPrefix(s, kind+":[")
	inode, suffix := strings.CutSuffix(inside, "]")
	_, ok := nginxStartupUint(inode, 64, false)
	return prefix && suffix && ok
}

func nginxStartupUint(s string, bits int, zero bool) (uint64, bool) {
	n, err := strconv.ParseUint(s, 10, bits)
	return n, err == nil && (zero || n != 0) && s == strconv.FormatUint(n, 10)
}

func nginxStartupBootID(s string) bool {
	if len(s) != 36 || s == "00000000-0000-0000-0000-000000000000" || s[8] != '-' || s[13] != '-' || s[18] != '-' || s[23] != '-' {
		return false
	}
	return nginxStartupHex(strings.ReplaceAll(s, "-", ""), 32)
}

func nginxStartupHex(s string, length int) bool {
	if len(s) != length {
		return false
	}
	for i := 0; i < len(s); i++ {
		if b := s[i]; (b < '0' || b > '9') && (b < 'a' || b > 'f') {
			return false
		}
	}
	return true
}

func nginxStartupPath(s string, absolute, root bool) bool {
	return s != "" && len(s) <= 4095 && nginxStartupText(s) && (!absolute || path.IsAbs(s)) &&
		(root || s != "/") && path.Clean(s) == s && !strings.HasSuffix(s, " (deleted)")
}

func nginxStartupText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	})
}

func nginxStartupEndpoint(s string) bool {
	if len(s) > 512 || !nginxStartupText(s) || strings.ContainsFunc(s, unicode.IsSpace) || strings.ContainsAny(s, "/\\@") {
		return false
	}
	host, port, err := net.SplitHostPort(s)
	_, portOK := nginxStartupUint(port, 16, false)
	if err != nil || !portOK || host == "" || net.JoinHostPort(host, port) != s {
		return false
	}
	if strings.Contains(host, ":") {
		addr, err := netip.ParseAddr(host)
		return err == nil && addr.Is6()
	}
	return true
}

func nginxStartupFingerprint(s string) bool {
	value, ok := strings.CutPrefix(s, "SHA256:")
	_, valid := nginxStartupBase64(value, 32)
	return ok && valid
}

func nginxStartupBase64(s string, size int) ([]byte, bool) {
	coding := base64.RawStdEncoding.Strict()
	if len(s) != coding.EncodedLen(size) {
		return nil, false
	}
	out, err := coding.DecodeString(s)
	return out, err == nil && len(out) == size
}

// This runs unprivileged, opens no configuration or witness file, and passes
// no selected path to the shell. O_PATH gives metadata without reading a target.
const nginxStartupIdentityScript = `import hashlib, os, stat, sys

PROC = "/proc"
ROLE = (b"nginx: master process ", b"openresty: master process ", b"OpenResty: master process ",
        b"tengine: master process ", b"Tengine: master process ")


def require(ok):
    if not ok:
        raise ValueError()


def read_file(name, limit, proc=None):
    fd = os.open(name, os.O_RDONLY | os.O_NOFOLLOW, dir_fd=proc)
    with os.fdopen(fd, "rb") as f:
        data = f.read(limit + 1)
    require(0 < len(data) <= limit)
    return data


def read_title(proc):
    fd = os.open("cmdline", os.O_RDONLY | os.O_NOFOLLOW, dir_fd=proc)
    try:
        # No buffered reads: inspect only the longest recognized role prefix.
        return os.read(fd, 26).split(b"\0", 1)[0]
    finally:
        os.close(fd)


def file_identity(proc, name, is_type):
    fd = os.open(name, os.O_PATH, dir_fd=proc)
    try:
        data = os.fstat(fd)
        link = os.readlink(PROC + "/self/fd/" + str(fd))
        require(is_type(data.st_mode) and link == os.readlink(name, dir_fd=proc))
        return (link, str(data.st_dev), str(data.st_ino))
    finally:
        os.close(fd)


def credentials(status, key):
    values = [line.split()[1:] for line in status.split(b"\n") if line.startswith(key + b":\t")]
    require(len(values) == 1 and len(values[0]) == 4)
    return b":".join(values[0]).decode("ascii")


def sample(proc, pid):
    boot = read_file(PROC + "/sys/kernel/random/boot_id", 64)
    require(boot.endswith(b"\n"))
    boot = boot[:-1].decode("ascii")
    process_stat = read_file("stat", 8192, proc)
    require(process_stat.startswith(pid.encode("ascii") + b" ("))
    fields = process_stat.rsplit(b") ", 1)[1].split()
    require(fields[0] not in (b"Z", b"X", b"x") and read_title(proc).startswith(ROLE))
    ticks, parent = fields[19].decode("ascii"), fields[1].decode("ascii")
    exe, exe_device, exe_inode = file_identity(proc, "exe", stat.S_ISREG)
    root = file_identity(proc, "root", stat.S_ISDIR)
    cwd = file_identity(proc, "cwd", stat.S_ISDIR)
    namespaces = tuple(os.readlink("ns/" + ns, dir_fd=proc) for ns in ("mnt", "pid", "user", "net", "uts", "ipc", "cgroup"))
    status = read_file("status", 65536, proc)
    uid, gid = credentials(status, b"Uid"), credentials(status, b"Gid")
    group = hashlib.sha256(read_file("cgroup", 16384, proc)).hexdigest()
    columns = (boot, pid, ticks, exe, *namespaces, uid, gid, parent, *root, *cwd, exe_device, exe_inode, group)
    require(not any("\t" in value or "\n" in value for value in columns))
    return "\t".join(columns).encode("utf-8")


try:
    pid = sys.argv[1]
    require(pid.encode("ascii").isdigit())
    # Keep the same procfs directory open across both snapshots despite PID reuse.
    proc = os.open(PROC + "/" + pid, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        first, second = sample(proc, pid), sample(proc, pid)
        require(first == second and len(first) <= 14000)
    finally:
        os.close(proc)
    sys.stdout.buffer.write(b"` + nginxStartupProbeMagic + `\n" + first + b"\n" + second + b"\n")
except Exception:
    sys.exit(1)
`
