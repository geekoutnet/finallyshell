package monitor

import (
	"context"
	"errors"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ErrNginxSystemdConfigHintUnavailable does not expose probe diagnostics or arguments.
var ErrNginxSystemdConfigHintUnavailable = errors.New("systemd configuration hint unavailable")

// The frame distinguishes probe output from incidental diagnostics; it does not authenticate the SSH server.
const nginxSystemdHintFrame = "NGINX_SYSTEMD_HINT_V1 "

// ReadNginxSystemdConfigHint returns an explicit -c candidate from the selected
// process's current systemd service declaration. The declaration does not prove
// what this process started with or authorize reading, executing or writing
// anything at that path. The probe does not open the candidate file.
func ReadNginxSystemdConfigHint(ctx context.Context, run func(context.Context, string) (string, string, error), process NginxProcess) (string, error) {
	unavailable := ErrNginxSystemdConfigHintUnavailable
	if process.PID <= 0 || uint64(process.PID) > 1<<32-1 || process.StartTicks == 0 || !nginxSystemdHintPath(process.Executable) {
		return "", unavailable
	}
	switch strings.ToLower(path.Base(process.Executable)) {
	case "nginx", "openresty", "tengine":
	default:
		return "", unavailable
	}
	ns, found := strings.CutPrefix(process.MountNamespace, "mnt:[")
	ns, closed := strings.CutSuffix(ns, "]")
	id, err := strconv.ParseUint(ns, 10, 64)
	if !found || !closed || err != nil || id == 0 || ns != strconv.FormatUint(id, 10) || ctx.Err() != nil {
		return "", unavailable
	}
	command := opsCommand("/usr/bin/env", "-i", "LC_ALL=C", "/usr/bin/python3", "-I", "-S", "-c", nginxSystemdHintScript,
		strconv.Itoa(process.PID), strconv.FormatUint(process.StartTicks, 10), process.Executable, process.MountNamespace) + " 2>/dev/null"
	stdout, stderr, err := run(ctx, command)
	if err != nil || stderr != "" || ctx.Err() != nil {
		return "", unavailable
	}
	frame, ok := strings.CutPrefix(stdout, nginxSystemdHintFrame)
	length, candidate, complete := strings.Cut(frame, "\n")
	if !ok || !complete || length != strconv.Itoa(len(candidate)) || !nginxSystemdHintPath(candidate) {
		return "", unavailable
	}
	return candidate, nil
}

func nginxSystemdHintPath(p string) bool {
	return len(p) <= 4095 && path.IsAbs(p) && p != "/" && path.Clean(p) == p && utf8.ValidString(p) &&
		!strings.ContainsAny(p, "$%") && !strings.ContainsFunc(p, unicode.IsControl)
}

const nginxSystemdHintScript = `import json, os, posixpath, re, select, socket, stat, struct, subprocess, sys, time, unicodedata

PROC = "/proc"
BUS = ["/usr/bin/busctl"]
BUS_SOCKET = "/run/dbus/system_bus_socket"
DBUS = "org.freedesktop.DBus"
SYSTEMD = "org.freedesktop.systemd1"
MANAGER = "/org/freedesktop/systemd1"
OPTIONS = ["--system", "--json=short", "--no-pager", "--allow-interactive-authorization=no",
           "--auto-start=no", "--timeout=2s", "call"]


def require(ok):
    if not ok:
        raise ValueError()


def bus_path(fd):
    return "/proc/self/fd/" + str(fd)


def verify_bus_peer(fd):
    # Pin the pathname before connecting: busctl opens this same socket inode,
    # not a potentially replaced name. This detects a foreign PID view, not a
    # privileged proxy that can impersonate the local system bus.
    require(stat.S_ISSOCK(os.fstat(fd).st_mode))
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as peer:
        peer.settimeout(2)
        peer.connect(bus_path(fd))
        size = struct.calcsize("3i")
        pid = struct.unpack("3i", peer.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, size))[0]
    require(pid > 0 and os.readlink(PROC + "/" + str(pid) + "/ns/pid") == os.readlink(PROC + "/self/ns/pid"))


def call(fd, *args):
    # Keep both streams bounded; even complete JSON accompanied by a diagnostic is inconclusive.
    deadline = time.monotonic() + 3
    child = subprocess.Popen(BUS + ["--address=unix:path=" + bus_path(fd)] + OPTIONS + list(args),
                             stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE, pass_fds=(fd,))
    with child:
        streams = [child.stdout, child.stderr]
        output = bytearray()
        try:
            while streams:
                remaining = deadline - time.monotonic()
                require(remaining > 0)
                ready, _, _ = select.select(streams, [], [], remaining)
                require(ready)
                for stream in ready:
                    chunk = os.read(stream.fileno(), 4096)
                    if not chunk:
                        streams.remove(stream)
                    else:
                        require(stream == child.stdout and len(output) + len(chunk) <= 65536)
                        output.extend(chunk)
            require(child.wait(timeout=max(0, deadline - time.monotonic())) == 0)
            return json.loads(output.decode("utf-8"))
        finally:
            if child.poll() is None:
                child.kill()


def reply(obj, signature):
    require(obj["type"] == signature)
    return obj["data"]


def single_reply(obj, signature):
    values = reply(obj, signature)
    require(isinstance(values, list) and len(values) == 1)
    return values[0]


def owner(fd):
    target = (DBUS, "/org/freedesktop/DBus", DBUS)
    name = single_reply(call(fd, *target, "GetNameOwner", "s", SYSTEMD), "s")
    require(re.fullmatch(r":[0-9]+\.[0-9]+", name))
    pid = single_reply(call(fd, *target, "GetConnectionUnixProcessID", "s", name), "u")
    require(type(pid) is int and pid == 1)
    return name


def property_value(fd, name, unit, interface, prop, signature):
    inner = single_reply(call(fd, name, unit, DBUS + ".Properties", "Get", "ss", SYSTEMD + "." + interface, prop), "v")
    return reply(inner, signature)


def process_matches(dirfd, pid, start, executable, mount):
    # The same open proc directory is held across both samples, including PID reuse.
    with os.fdopen(os.open("stat", os.O_RDONLY, dir_fd=dirfd), "rb") as stat_file:
        stat = stat_file.read(8193)
    require(len(stat) <= 8192 and stat.startswith(pid.encode() + b" ("))
    fields = stat.rsplit(b") ", 1)[1].split()
    require(fields[0] not in (b"Z", b"X", b"x") and fields[19] == start.encode())
    with os.fdopen(os.open("cmdline", os.O_RDONLY, dir_fd=dirfd), "rb") as title_file:
        title = title_file.read(26).split(b"\0", 1)[0]
    # Only recognize the process role, never interpret the flattened title's arguments.
    require(title.startswith((b"nginx: master process ", b"openresty: master process ",
                              b"OpenResty: master process ", b"tengine: master process ", b"Tengine: master process ")))
    require(os.readlink("exe", dir_fd=dirfd) == executable)
    require(os.readlink("ns/mnt", dir_fd=dirfd) == mount == os.readlink(PROC + "/self/ns/mnt"))
    require(os.readlink("ns/pid", dir_fd=dirfd) == os.readlink(PROC + "/self/ns/pid") == os.readlink(PROC + "/1/ns/pid"))
    require(os.path.samestat(os.stat("root", dir_fd=dirfd), os.stat(PROC + "/self/root")))


def unit_for(bus, owner, pid):
    unit = single_reply(call(bus, owner, MANAGER, SYSTEMD + ".Manager", "GetUnitByPID", "u", pid), "o")
    require(re.fullmatch(MANAGER + r"/unit/[A-Za-z0-9_]+", unit))
    return unit


def service_start(bus, owner, unit, pid, executable):
    name = property_value(bus, owner, unit, "Unit", "Id", "s")
    require(isinstance(name, str) and name.endswith(".service") and len(name) > len(".service"))
    main_pid = property_value(bus, owner, unit, "Service", "MainPID", "u")
    require(type(main_pid) is int and main_pid == int(pid))
    commands = property_value(bus, owner, unit, "Service", "ExecStart", "a(sasbttttuii)")
    return name, commands, config_candidate(commands, executable)


def config_candidate(commands, executable):
    require(isinstance(commands, list) and len(commands) == 1)
    command = commands[0]
    require(isinstance(command, list) and len(command) == 10 and command[0] == executable and command[2] is False)
    require(all(type(n) is int for n in command[3:]))
    argv = command[1]
    require(isinstance(argv, list) and len(argv) == 3 and argv[:2] == [executable, "-c"])
    path = argv[2]
    require(isinstance(path, str) and len(path.encode("utf-8")) <= 4095 and path.startswith("/") and
            not path.startswith("//") and path != "/" and posixpath.normpath(path) == path and
            not any(c in "$%" or unicodedata.category(c) == "Cc" for c in path))
    return path


def probe(dirfd, bus, pid, start, executable, mount):
    process_matches(dirfd, pid, start, executable, mount)
    verify_bus_peer(bus)
    systemd = owner(bus)
    unit = unit_for(bus, systemd, pid)
    first = service_start(bus, systemd, unit, pid, executable)
    # Only claim that the evidence agreed at the observed samples.
    require(unit_for(bus, systemd, pid) == unit)
    require(service_start(bus, systemd, unit, pid, executable) == first)
    require(owner(bus) == systemd)
    process_matches(dirfd, pid, start, executable, mount)
    return first[2]


try:
    pid = sys.argv[1]
    fd = os.open(PROC + "/" + pid, os.O_RDONLY | os.O_DIRECTORY)
    try:
        bus = os.open(BUS_SOCKET, os.O_PATH | os.O_NOFOLLOW)
        try:
            candidate = probe(fd, bus, *sys.argv[1:])
        finally:
            os.close(bus)
    finally:
        os.close(fd)
    data = candidate.encode("utf-8")
    sys.stdout.buffer.write(b"` + nginxSystemdHintFrame + `%d\n" % len(data) + data)
except Exception:
    sys.exit(1)
`
