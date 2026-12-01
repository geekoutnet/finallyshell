package monitor

import (
	"context"
	"errors"
	"strconv"
)

// ErrBaoTaNginxUnknown means the source was not positively verified. It does
// not identify another source, and does not expose remote diagnostics.
var ErrBaoTaNginxUnknown = errors.New("BaoTa nginx source not verified")

const (
	// The independently checked linux/amd64 lnmp-trixie manifest sha256:3ceb1fc31ed658cbe8569b0b7ddbd7615bdf2b6a265ef11c9d7723023f719a88
	// pins this image configuration. docker load need not retain RepoDigests.
	nginxBaoTaImageID = "sha256:d963ae839bb7f66dc6c8734e0e1078c12c582b713f2861362265ee49d89ec1f5"
	nginxBaoTaBinary  = "/www/server/nginx/sbin/nginx"
	nginxBaoTaProof   = "FINALLYSHELL_BAOTA_NGINX_V1"
)

// ProbeBaoTaNginx checks whether the selected master and a live BaoTa panel
// belong to a container running the pinned image. It requires existing access
// to the system Docker socket and the relevant host procfs entries. A positive
// observation is an installation-source hint, not proof of process memory,
// loaded configuration, panel management of this instance, or permission to write.
func ProbeBaoTaNginx(ctx context.Context, run func(context.Context, string) (string, string, error), process NginxProcess) (bool, error) {
	if run == nil || ctx.Err() != nil || !validNginxStartupProcess(process) || process.Executable != nginxBaoTaBinary {
		return false, ErrBaoTaNginxUnknown
	}
	command := opsCommand("/usr/bin/env", "-i", "LC_ALL=C", "/usr/bin/python3", "-I", "-B", "-S", "-c", nginxBaoTaInstanceScript,
		strconv.Itoa(process.PID), strconv.FormatUint(process.StartTicks, 10), process.Executable, process.MountNamespace) + " 2>/dev/null"
	stdout, stderr, err := run(ctx, command)
	if err != nil || stderr != "" || stdout != nginxBaoTaProof+"\n" || ctx.Err() != nil {
		return false, ErrBaoTaNginxUnknown
	}
	return true, nil
}

const nginxBaoTaInstanceScript = `import hashlib, http.client, json, os, posixpath, re, signal, socket, stat, sys
from contextlib import contextmanager

IMAGE = "` + nginxBaoTaImageID + `"
NGINX = "` + nginxBaoTaBinary + `"
PANEL_DIR = "/www/server/panel"
PANEL = PANEL_DIR + "/BT-Panel"
PYTHON = PANEL_DIR + "/pyenv/bin/python3"
PANEL_RUNTIME = ("config", "data", "logs", "tmp", "vhost")
# Fingerprint from the fixed OCI layer's /www.tar.gz, not a live container.
# Hash one compact ASCII JSON [path, type, payload] line per retained entry,
# in path order. Payload is a file SHA-256, symlink target, or empty string.
EXTRACTED_TREE = "8238ff579a2fb89a3e86d36f4e96b2c5f6a5a1f4ceb22a8fa6d3365f0ffb6f33"
EXTRACTED_NAMES = "716dda7ed80df3dc6a88497c36bc72d148249b827addb48dddec659ca71dcde7"
EXTRACTED_COUNT = 18168
EXTRACTED_BYTES = 488915898
# Stock boot writes these data files; still require the original path and type.
EXTRACTED_RUNTIME = {
    PANEL_DIR + "/class/btdockerModel/config/docker_hub_last_update.pl",
    PANEL_DIR + "/class/btdockerModel/config/docker_hub_repos.db",
    PANEL_DIR + "/jobs_run_time.pl",
    PANEL_DIR + "/upgrade_flask_time.pl",
}
CODE_ROOTS = ("/www/server/nginx/sbin", "/www/server/nginx/modules", "/lib", "/lib64", "/usr/lib",
              "/usr/lib64", "/usr/local/lib", "/etc/ld.so.preload")
NS = ("mnt", "pid")
TOP = "/top?ps_args=-eo%20pid"


def require(ok):
    if not ok:
        raise ValueError()


class Docker(http.client.HTTPConnection):
    def connect(self):
        endpoint = "/run/docker.sock" if os.path.lexists("/run/docker.sock") else "/var/run/docker.sock"
        mode = os.stat(endpoint)
        require(stat.S_ISSOCK(mode.st_mode) and mode.st_uid == 0)
        self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        self.sock.settimeout(self.timeout)
        self.sock.connect(endpoint)


def get(path):
    limit = 4 * 1024 * 1024
    conn = Docker("localhost", timeout=3)
    try:
        conn.request("GET", path)
        with conn.getresponse() as response:
            require(response.status == 200)
            data = response.read(limit + 1)
            require(len(data) <= limit)
            return json.loads(data)
    finally:
        conn.close()


@contextmanager
def procdir(pid):
    fd = os.open("/proc/" + str(pid), os.O_PATH | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        yield "/proc/self/fd/" + str(fd)
    finally:
        os.close(fd)


def read(path, limit):
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
    with os.fdopen(fd, "rb") as stream:
        data = stream.read(limit + 1)
    require(0 < len(data) <= limit)
    return data


def mountinfo(proc):
    return read(proc + "/mountinfo", 1 << 20)


def mount_id(fd):
    values = re.findall(rb"(?m)^mnt_id:\s*([0-9]+)$", read("/proc/self/fdinfo/" + str(fd), 4096))
    require(len(values) == 1)
    return int(values[0])


def identity(fd, directory):
    info = os.fstat(fd)
    require((stat.S_ISDIR if directory else stat.S_ISREG)(info.st_mode))
    key = (info.st_dev, info.st_ino, mount_id(fd))
    return key if directory else key + (info.st_size, info.st_mtime_ns, info.st_ctime_ns)


def proc_link(proc, link, directory=False):
    name = proc + "/" + link
    fd = os.open(name, os.O_PATH)
    try:
        path = os.readlink(name)
        require(path == os.readlink("/proc/self/fd/" + str(fd)))
        return path, identity(fd, directory)
    finally:
        os.close(fd)


def exe(proc):
    return proc_link(proc, "exe")


def cwd(proc):
    where, key = proc_link(proc, "cwd", True)
    require(where == PANEL_DIR)
    return key


def observer_namespaces():
    return tuple(os.readlink("/proc/self/ns/" + ns) for ns in NS)


def inner_pid(proc, pid):
    status = read(proc + "/status", 1 << 16)
    fields, = re.findall(rb"(?m)^NSpid:\t([0-9]+(?:\t[0-9]+)*)$", status)
    outer, *inside = map(int, fields.split())
    require(outer == pid)
    return inside[-1] if inside else outer


def proc_state(proc, pid):
    raw = read(proc + "/stat", 8192)
    require(raw.startswith(str(pid).encode() + b" ("))
    fields = raw.rsplit(b") ", 1)[1].split()
    require(fields[0] not in (b"Z", b"X", b"x", b"T", b"t") and int(fields[19]) > 0)
    root_path, root = proc_link(proc, "root", True)
    require(root_path == "/")
    return {"ticks": int(fields[19]), "cgroup": read(proc + "/cgroup", 16384), "root": root,
            "namespaces": tuple(os.readlink(proc + "/ns/" + ns) for ns in NS), "inner_pid": inner_pid(proc, pid)}


def read_cmdline(proc, limit):
    fd = os.open(proc + "/cmdline", os.O_RDONLY | os.O_NOFOLLOW)
    try:
        return os.read(fd, limit)
    finally:
        os.close(fd)


@contextmanager
def root_path(proc, name, mount, final_link=False):
    # No symlink traversal inside the container. Only the fingerprint reader
    # can examine a final symlink, without following it.
    fd = os.open(proc + "/root", os.O_PATH | os.O_DIRECTORY)
    try:
        require(mount_id(fd) == mount)
        parts = name.lstrip("/").split("/")
        for i, part in enumerate(parts):
            child = os.open(part, os.O_PATH | os.O_NOFOLLOW, dir_fd=fd)
            os.close(fd)
            fd = child
            require(mount_id(fd) == mount and
                    (final_link and i == len(parts) - 1 or not stat.S_ISLNK(os.fstat(fd).st_mode)))
        yield fd
    finally:
        os.close(fd)


def root_file(proc, name, mount, directory=False):
    with root_path(proc, name, mount) as fd:
        return identity(fd, directory)


def live_pid_file(proc, mount):
    with root_path(proc, PANEL_DIR + "/logs/panel.pid", mount) as fd:
        first = identity(fd, False)
        # Reopen the already checked regular file, not a second path lookup.
        with open("/proc/self/fd/" + str(fd), "rb") as stream:
            data = stream.read(32)
        require(first == identity(fd, False) and re.fullmatch(rb"[1-9][0-9]{0,9}\n?", data))
        return int(data), first


def container_id(cgroup):
    ids = set()
    for row in cgroup.splitlines():
        scope = row.split(b":", 2)[2]
        found = re.search(rb"(?:^|/)(?:docker/([0-9a-f]{64})|docker-([0-9a-f]{64})\.scope)$", scope)
        if found:
            ids.add(found.group(1) or found.group(2))
    cid, = ids
    return cid.decode("ascii")


def below(name, base):
    return name == base or name.startswith(base.rstrip("/") + "/")


def code_path(name):
    if name.startswith(PANEL_DIR + "/"):
        return name[len(PANEL_DIR) + 1:].split("/", 1)[0] not in PANEL_RUNTIME
    return any(below(name, root) for root in CODE_ROOTS)


def code_ancestor(name):
    return any(below(root, name) for root in (PANEL_DIR, *CODE_ROOTS))


def overlay_mount(proc, mount, driver):
    rows = mountinfo(proc).splitlines()
    row, = [line for line in rows if line.split(b" ", 1)[0] == str(mount).encode()]
    for line in rows:
        if line != row:
            # mountinfo escapes space, tabs, LF and backslash as octal.
            where = re.sub(rb"\\([0-7]{3})", lambda m: bytes([int(m[1], 8)]), line.split(b" ", 5)[4])
            name = os.fsdecode(where)
            require(not code_path(name) and not code_ancestor(name))
    prefix, suffix = row.split(b" - ", 1)
    fs, _, options = suffix.split()
    require(prefix.split()[3:5] == [b"/", b"/"] and fs == b"overlay")
    values = options.split(b",")
    require(b"upperdir=" + os.fsencode(driver["UpperDir"]) in values and
            b"workdir=" + os.fsencode(driver["WorkDir"]) in values)
    lower, = [os.fsdecode(value[9:]) for value in values if value.startswith(b"lowerdir=")]
    actual, reported = lower.split(":"), driver["LowerDir"].split(":")
    require(len(actual) == len(reported) and all(posixpath.isabs(p) for p in actual + reported))
    # Docker's mount options may use shortened symlinks for the same layers.
    require([os.path.realpath(p) for p in actual] == [os.path.realpath(p) for p in reported])
    return row


def extracted_paths(changes):
    require(isinstance(changes, list))
    paths = set()
    for change in changes:
        name, kind = change["Path"], change["Kind"]
        require(name.startswith("/") and not name.startswith("//") and posixpath.normpath(name) == name and
                type(kind) is int and kind in (0, 1, 2))
        if code_path(name) or (kind != 0 and code_ancestor(name)):
            # The official entrypoint extracts /www.tar.gz. Only additions in
            # that tree qualify for subsequent content verification.
            require(kind == 1 and below(name, "/www") and name not in paths)
            paths.add(name)
    return sorted(paths)


def extracted_entry(proc, name, mount, budget, state=False):
    with root_path(proc, name, mount, final_link=True) as fd:
        info = os.fstat(fd)
        if stat.S_ISDIR(info.st_mode):
            return ["d", ""], 0
        if stat.S_ISLNK(info.st_mode):
            return ["l", os.readlink("", dir_fd=fd)], 0
        require(stat.S_ISREG(info.st_mode))
        if state:
            return ["r", ""], 0
        size = info.st_size
        require(0 <= size <= budget)
        left, digest = size, hashlib.sha256()
        with open("/proc/self/fd/" + str(fd), "rb") as stream:
            while left:
                block = stream.read(min(left, 1 << 20))
                require(block)
                digest.update(block)
                left -= len(block)
            require(not stream.read(1))
        after = os.fstat(fd)
        require((info.st_size, info.st_mtime_ns, info.st_ctime_ns) == (after.st_size, after.st_mtime_ns, after.st_ctime_ns))
        return ["f", digest.hexdigest()], size


def verify_extracted(proc, mount, names):
    paths = set(names)
    caches = set()
    for name in names:
        parent, base = posixpath.split(name)
        tag = re.fullmatch(r"(.+)\.cpython-37(?:\.opt-[12])?\.pyc", base)
        if tag and name.startswith(PANEL_DIR + "/") and posixpath.basename(parent) == "__pycache__":
            source = posixpath.join(posixpath.dirname(parent), tag[1] + ".py")
            if source in paths:
                caches.add(name)
    # Ignore generated cache directories only when they contain no retained
    # files. Sourceless bytecode remains part of the pinned fingerprint.
    empty_caches = {posixpath.dirname(name) for name in caches}
    for name in paths - caches:
        parent = posixpath.dirname(name)
        while parent.startswith(PANEL_DIR + "/"):
            empty_caches.discard(parent)
            parent = posixpath.dirname(parent)
    pinned = sorted(paths - caches - empty_caches)
    require(len(pinned) == EXTRACTED_COUNT)
    path_lines = (json.dumps(name, ensure_ascii=True, separators=(",", ":")).encode("ascii") + b"\n" for name in pinned)
    require(hashlib.sha256(b"".join(path_lines)).hexdigest() == EXTRACTED_NAMES)
    remaining, digest = EXTRACTED_BYTES, hashlib.sha256()
    for name in names:
        state = name in caches or name in EXTRACTED_RUNTIME
        record, size = extracted_entry(proc, name, mount, remaining, state)
        if name in caches:
            require(record == ["r", ""])
        elif name in empty_caches:
            require(record == ["d", ""])
        else:
            remaining -= size
            digest.update(json.dumps([name, *record], ensure_ascii=True, separators=(",", ":")).encode("ascii") + b"\n")
    require(remaining == 0 and digest.hexdigest() == EXTRACTED_TREE)


def same_container(proc, init, cid):
    require(container_id(proc["cgroup"]) == cid and proc["cgroup"] == init["cgroup"] and
            proc["namespaces"] == init["namespaces"] and proc["root"] == init["root"] and proc["ticks"] >= init["ticks"])


def sample(expected, check_contents=False):
    pid, ticks, path, mnt = expected
    with procdir(pid) as master_proc:
        master = proc_state(master_proc, pid)
        nginx = exe(master_proc)
        require(master["ticks"] == ticks and master["namespaces"][0] == mnt and nginx[0] == path == NGINX and
                read_cmdline(master_proc, 26).startswith(b"nginx: master process "))
        cid = container_id(master["cgroup"])
        base = "/containers/" + cid
        container = get(base + "/json")
        state, driver, host = container["State"], container["GraphDriver"], container["HostConfig"]
        init_pid, started = state["Pid"], state["StartedAt"]
        require(container["Id"] == cid and container["Image"] == IMAGE and driver["Name"] == "overlay2" and
                state["Running"] is True and state["Status"] == "running" and type(init_pid) is int and init_pid > 0 and started and
                host["Privileged"] is False and not host["PidMode"] and not host["CapAdd"])
        image = get("/images/" + IMAGE + "/json")
        require((image["Id"], image["Os"], image["Architecture"]) == (IMAGE, "linux", "amd64"))
        with procdir(init_pid) as init_proc:
            init = proc_state(init_proc, init_pid)
            require(init["inner_pid"] == 1 and all(a != b for a, b in zip(init["namespaces"], observer_namespaces())))
            same_container(master, init, cid)
            mount = init["root"][2]
            overlay = overlay_mount(init_proc, mount, driver["Data"])
            require(nginx[1] == root_file(init_proc, NGINX, mount))
            inner, pid_file = live_pid_file(init_proc, mount)
            top = get(base + TOP)
            require(top["Titles"] == ["PID"] and isinstance(top["Processes"], list))
            pids = set()
            for (value,) in top["Processes"]:
                require(re.fullmatch(r"[1-9][0-9]{0,9}", value) and int(value) not in pids)
                pids.add(int(value))
            require(pid in pids and init_pid in pids)
            matches = []
            for candidate in sorted(pids - {pid}):
                with procdir(candidate) as panel_proc:
                    if inner_pid(panel_proc, candidate) == inner:
                        matches.append(candidate)
            panel_pid, = matches
            with procdir(panel_pid) as panel_proc:
                panel = proc_state(panel_proc, panel_pid)
                same_container(panel, init, cid)
                require(panel["inner_pid"] == inner)
                python, interpreter = exe(panel_proc)
                require(re.fullmatch(re.escape(PYTHON) + r"(?:\.[0-9]+)?", python) and interpreter == root_file(init_proc, python, mount))
                args = read_cmdline(panel_proc, 4096).split(b"\0")
                require(len(args) == 3 and args[2] == b"" and args[0] in (PYTHON.encode(), python.encode()) and
                        args[1] in (PANEL.encode(), b"BT-Panel", b"./BT-Panel"))
                panel_cwd = cwd(panel_proc)
                require(panel_cwd == root_file(init_proc, PANEL_DIR, mount, directory=True))
                entry = root_file(init_proc, PANEL, mount)
            paths = extracted_paths(get(base + "/changes"))
            if check_contents:
                verify_extracted(init_proc, mount, paths)
    return (cid, started, init_pid, init, master, nginx, panel_pid, panel, entry, interpreter, args, panel_cwd, pid_file, overlay, paths)


def verify(expected):
    first = sample(expected, check_contents=True)
    require(first == sample(expected))


if __name__ == "__main__":
    # Bound the remote process even if the desktop closes its SSH channel.
    signal.alarm(20)
    try:
        pid, ticks, path, mnt = sys.argv[1:]
        verify((int(pid), int(ticks), path, mnt))
        sys.stdout.write("` + nginxBaoTaProof + `\n")
    except Exception:
        sys.exit(1)
`
