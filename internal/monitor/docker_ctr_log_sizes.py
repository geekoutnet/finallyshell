import json
import os
import posixpath
import re
import socket
import stat
import struct
import subprocess
import sys


ENGINE_UNVERIFIED = 67
DATA_UNVERIFIED = 69


class Unverified(Exception):
    pass


def engine_json(command, *args):
    output = subprocess.check_output(command + list(args), stderr=subprocess.DEVNULL)
    return [json.loads(line) for line in output.splitlines()]


def absolute_path(path):
    return (isinstance(path, str) and path.startswith("/") and not path.startswith("//")
            and path != "/" and path.isprintable() and posixpath.normpath(path) == path)


def controlled(metadata, uid):
    return metadata.st_uid in (0, uid) and not metadata.st_mode & 0o022


def local_daemon(path):
    original = path
    # The usual /var/run alias is the only allowed socket path redirection.
    if path.startswith("/var/run/") and os.path.islink("/var/run"):
        var = os.lstat("/var")
        if (not stat.S_ISDIR(var.st_mode) or not controlled(var, 0)
                or os.readlink("/var/run") not in ("/run", "../run")):
            raise Unverified()
        path = path[4:]
    if os.path.realpath(original) != path:
        raise Unverified()
    metadata = os.lstat(path)
    if not stat.S_ISSOCK(metadata.st_mode) or metadata.st_uid not in (0, os.geteuid()):
        raise Unverified()
    parent = os.path.dirname(path)
    while True:
        directory = os.lstat(parent)
        if not stat.S_ISDIR(directory.st_mode) or not controlled(directory, metadata.st_uid):
            raise Unverified()
        if parent == "/":
            break
        parent = os.path.dirname(parent)

    # Check the process replying to Docker's read-only ping. SO_PEERCRED can
    # identify systemd instead of dockerd when the socket is activated by systemd.
    creds = struct.Struct("3i")
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as conn:
        conn.settimeout(2)
        conn.setsockopt(socket.SOL_SOCKET, socket.SO_PASSCRED, 1)
        conn.connect(path)
        conn.sendall(b"HEAD /_ping HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
        first, ancillary, flags, _ = conn.recvmsg(1, socket.CMSG_SPACE(creds.size))
    if first != b"H" or flags & socket.MSG_CTRUNC or len(ancillary) != 1:
        raise Unverified()
    level, kind, data = ancillary[0]
    if (level, kind) != (socket.SOL_SOCKET, socket.SCM_CREDENTIALS) or len(data) != creds.size:
        raise Unverified()
    pid, uid, _ = creds.unpack(data)
    proc = f"/proc/{pid}"
    if (pid <= 1 or uid != metadata.st_uid or posixpath.basename(os.readlink(proc + "/exe")) != "dockerd"
            or not os.path.samefile(proc + "/ns/mnt", "/proc/self/ns/mnt")
            or not os.path.samefile(proc + "/root", "/")):
        raise Unverified()
    if os.path.realpath(original) != path or not os.path.samestat(metadata, os.lstat(path)):
        raise Unverified()
    return pid, uid, metadata.st_dev, metadata.st_ino


def mount_id(fd):
    with open(f"/proc/self/fdinfo/{fd}", encoding="ascii") as info:
        for line in info:
            if line.startswith("mnt_id:"):
                return int(line.split()[1])
    raise Unverified()


def file_size(root, log, uid):
    # Walk using directory descriptors and never follow symlinks. A data-root
    # mount is fine; a redirected container directory or log is not.
    flags = os.O_PATH | os.O_NOFOLLOW
    fd = os.open("/", flags | os.O_DIRECTORY)
    try:
        data_mount = None
        prefix = ""
        for component in log[1:].split("/"):
            prefix += "/" + component
            next_fd = os.open(component, flags | (0 if prefix == log else os.O_DIRECTORY), dir_fd=fd)
            os.close(fd)
            fd = next_fd
            metadata = os.fstat(fd)
            if not controlled(metadata, uid):
                raise Unverified()
            if prefix == root:
                data_mount = mount_id(fd)
            elif data_mount is not None and mount_id(fd) != data_mount:
                raise Unverified()
        if not stat.S_ISREG(metadata.st_mode) or metadata.st_nlink != 1:
            raise Unverified()
        return metadata.st_size
    finally:
        os.close(fd)


def size_rows(root, uid, rows):
    for row in rows:
        if not isinstance(row, list) or len(row) != 3 or not all(isinstance(field, str) for field in row):
            raise Unverified()
        container_id, driver, log = row
        if not re.fullmatch(r"[a-f0-9]{64}", container_id) or not re.fullmatch(r"[a-zA-Z0-9_.-]*", driver):
            raise Unverified()
        directory = f"{root}/containers/{container_id}"
        expected = {"json-file": f"{directory}/{container_id}-json.log",
                    "local": f"{directory}/local-logs/container.log"}
        size = "-"
        if driver in expected and log == expected[driver]:
            try:
                size = file_size(root, log, uid)
            except (OSError, Unverified):
                pass
        yield f"{container_id}\t{driver}\t{size}"


def main(argv):
    separator = argv.index("--")
    command, ids = argv[:separator], argv[separator + 1:]
    try:
        # Let Docker resolve its environment and context in the same identity
        # as info/inspect, then pin those queries to the verified endpoint.
        endpoint, = engine_json(command, "context", "inspect", "--format", "{{json .Endpoints.docker.Host}}")
        if not isinstance(endpoint, str) or not endpoint.startswith("unix://"):
            raise Unverified()
        path = endpoint[len("unix://"):]
        if not absolute_path(path) or "://" in path or path != path.strip():
            raise Unverified()
        peer = local_daemon(path)
    except (AttributeError, OSError, ValueError, subprocess.CalledProcessError, Unverified):
        return ENGINE_UNVERIFIED

    command += ["--host", endpoint]
    try:
        root, = engine_json(command, "info", "--format", "{{json .DockerRootDir}}")
        if not absolute_path(root):
            raise Unverified()
        format_row = '[{{json .Id}},{{json .HostConfig.LogConfig.Type}},{{json .LogPath}}]'
        rows = engine_json(command, "container", "inspect", "--format", format_row, "--", *ids)
        if len(rows) != len(ids) or peer != local_daemon(path):
            raise Unverified()
        output = list(size_rows(root, peer[1], rows))
    except (AttributeError, OSError, TypeError, ValueError, subprocess.CalledProcessError, Unverified):
        return DATA_UNVERIFIED
    print("\n".join(output))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
