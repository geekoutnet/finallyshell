import gzip
import os
import shutil
import stat
import sys
import tarfile
import zlib
from pathlib import Path


class InvalidArchive(ValueError):
    pass


def snapshot(source, dest):
    # Open path components without following links. The upload account may
    # replace entries under the backup root. Only this one open file is copied.
    flags = os.O_RDONLY | os.O_NOFOLLOW
    parent = os.open("/", os.O_RDONLY | os.O_DIRECTORY)
    try:
        for part in source.parent.parts[1:]:
            child = os.open(part, flags | os.O_DIRECTORY, dir_fd=parent)
            os.close(parent)
            parent = child
        fd = os.open(source.name, flags | os.O_NONBLOCK, dir_fd=parent)
    finally:
        os.close(parent)

    with os.fdopen(fd, "rb") as stream:
        before = os.fstat(stream.fileno())
        if not stat.S_ISREG(before.st_mode) or before.st_size <= 0:
            raise InvalidArchive("expected a nonempty regular file")
        remaining = before.st_size
        with dest.open("xb") as copy:
            while remaining:
                block = stream.read(min(remaining, 1024 * 1024))
                if not block:
                    raise InvalidArchive("archive length changed during copying")
                copy.write(block)
                remaining -= len(block)
            after = os.fstat(stream.fileno())
            if stream.read(1) or (before.st_size, before.st_mtime_ns, before.st_ctime_ns) != (
                after.st_size, after.st_mtime_ns, after.st_ctime_ns
            ):
                raise InvalidArchive("archive changed during copying")


def entry_path(member):
    name = member.name
    if name == "." and member.isdir():
        return None  # GNU tar -C project -- . includes the project root.
    if name.startswith("./"):
        name = name[2:]
    parts = name.split("/")
    if any(part in ("", ".", "..") for part in parts) or any(c in name for c in "\\:\r\n\0"):
        raise InvalidArchive("expected a canonical relative path")
    return name


def unpack(archive, tree, project, compose_files):
    tree.mkdir(mode=0o700)
    required = {".env", ".finallyshell-app.json", "compose.yaml", *compose_files}
    seen = set()
    directories = {}
    with gzip.open(archive, "rb") as stream, tarfile.open(fileobj=stream, mode="r:") as tar:
        for member in tar:
            if member.type not in (tarfile.REGTYPE, tarfile.AREGTYPE, tarfile.DIRTYPE) or member.issparse():
                raise InvalidArchive("only regular files and directories are supported")
            if member.size < 0 or (member.isdir() and member.size != 0):
                raise InvalidArchive("invalid entry length")
            name = entry_path(member)
            if name in seen:
                raise InvalidArchive("duplicate archive entry")
            seen.add(name)
            dst = tree / name if name is not None else tree
            if member.isdir():
                dst.mkdir(parents=True, exist_ok=True)
                directories[dst] = (member.mode & 0o755) | 0o700
            else:
                dst.parent.mkdir(parents=True, exist_ok=True)
                with tar.extractfile(member) as source, dst.open("xb") as target:
                    shutil.copyfileobj(source, target)
                    if target.tell() != member.size:
                        raise InvalidArchive("incomplete archive entry")
                mode = 0o600
                if name not in (".env", ".finallyshell-app.json"):
                    mode |= member.mode & 0o755
                os.chmod(dst, mode)
                required.discard(name)

        # TarFile can stop at a damaged header. Require the actual tar end
        # marker and read through the gzip footer so its checksum is verified.
        stream.seek(tar.offset)
        if stream.read(1024) != bytes(1024):
            raise InvalidArchive("missing tar end marker")
        while True:
            padding = stream.read(1024 * 1024)
            if not padding:
                break
            if padding.count(0) != len(padding):
                raise InvalidArchive("unexpected data after tar end marker")

    if required:
        raise InvalidArchive("required application files are missing")
    with (tree / ".env").open("rb") as env:
        value = ("APP_NAME='" + project + "'").encode()
        # Read only the bounded dotenv used by the application UI.
        data = env.read((1 << 20) + 1)
        names = [line for line in data.split(b"\n") if line.startswith(b"APP_NAME=")]
        if len(data) > (1 << 20) or names != [value]:
            raise InvalidArchive("backup does not identify the selected application")
    for dst, mode in directories.items():
        os.chmod(dst, mode)


source, stage, project, *compose_files = sys.argv[1:]
try:
    private = Path(stage)
    archive = private / "archive.tar.gz"
    snapshot(Path(source), archive)
    unpack(archive, private / "tree", project, compose_files)
except InvalidArchive as error:
    sys.exit("Invalid application archive: " + str(error))
except (OSError, EOFError, ValueError, tarfile.TarError, zlib.error, RecursionError):
    sys.exit("Invalid application archive: could not read or stage the archive")
