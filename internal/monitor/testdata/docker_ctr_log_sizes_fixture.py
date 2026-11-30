import contextlib
import io
import json
import os
import socket
import stat
import struct
import subprocess
import sys
import unittest
from types import SimpleNamespace
from unittest.mock import MagicMock, Mock, patch

helper = {"__name__": "log_size_fixture"}
exec(compile(sys.stdin.read(), "<log size helper>", "exec"), helper)

SOCKET = "unix:///run/docker.sock"
ROOT = "/docker-data"
ID = "a" * 64
LOG = f"{ROOT}/containers/{ID}/{ID}-json.log"
PEER = (2, 0, 3, 4)


class LogSizes(unittest.TestCase):
    def run_script(self, replies, peers=(PEER, PEER)):
        self.output = io.StringIO()
        self.peer = Mock(side_effect=peers)
        self.size = Mock(return_value=42)
        runner = patch.object(subprocess, "check_output", side_effect=[
            item if isinstance(item, Exception) else (json.dumps(item) + "\n").encode()
            for item in replies
        ])
        with runner as self.cli, patch.dict(helper, local_daemon=self.peer, file_size=self.size):
            with contextlib.redirect_stdout(self.output):
                return helper["main"](["sudo", "-n", "docker", "--", ID])

    def test_verified_local_engine(self):
        self.assertEqual(self.run_script([SOCKET, ROOT, [ID, "json-file", LOG]]), 0)
        self.assertEqual(self.output.getvalue(), f"{ID}\tjson-file\t42\n")
        self.size.assert_called_once_with(ROOT, LOG, 0)
        self.assertEqual(self.peer.call_count, 2)
        expected = (["context", "inspect"], ["--host", SOCKET, "info"],
                    ["--host", SOCKET, "container", "inspect"])
        self.assertEqual(self.cli.call_count, len(expected))
        for call, args in zip(self.cli.call_args_list, expected):
            self.assertEqual(call.args[0][:3 + len(args)], ["sudo", "-n", "docker", *args])

    def test_external_and_unknown_engines_stop_before_inspect(self):
        for endpoint in ("ssh://engine.invalid", "tcp://127.0.0.1:2375", None,
                         "unix://relative.sock", subprocess.CalledProcessError(1, "docker")):
            with self.subTest(endpoint=endpoint):
                self.assertEqual(self.run_script([endpoint]), 67)
                self.assertEqual(self.cli.call_count, 1)
                self.peer.assert_not_called()
                self.size.assert_not_called()

    def test_unverified_socket_stops_before_inspect(self):
        self.assertEqual(self.run_script([SOCKET], (helper["Unverified"](),)), 67)
        self.assertEqual(self.cli.call_count, 1)
        self.size.assert_not_called()

    def test_changed_peer_stops_before_filesystem_read(self):
        self.assertEqual(self.run_script([SOCKET, ROOT, [ID, "json-file", LOG]], (PEER, (3, 0, 3, 4))), 69)
        self.size.assert_not_called()

    def test_unknown_data_root_stops_before_inspect(self):
        self.assertEqual(self.run_script([SOCKET, ""]), 69)
        self.assertEqual(self.cli.call_count, 2)
        self.size.assert_not_called()

    def test_path_must_match_engine_root_and_container(self):
        for driver, log in (("json-file", ""), ("json-file", LOG.replace(ROOT, "/other-data")),
                            ("json-file", LOG.replace(ID + "-json.log", "archive.log")),
                            ("journald", LOG), ("local", ""), ("", "")):
            with self.subTest(driver=driver, log=log):
                self.assertEqual(self.run_script([SOCKET, ROOT, [ID, driver, log]]), 0)
                self.assertEqual(self.output.getvalue(), f"{ID}\t{driver}\t-\n")
                self.size.assert_not_called()


class LocalDaemon(unittest.TestCase):
    def test_socket_peer_and_filesystem_namespace(self):
        uid = 1000
        path = "/run/docker.sock"
        endpoint = SimpleNamespace(st_mode=stat.S_IFSOCK | 0o660, st_uid=uid, st_dev=2, st_ino=3)
        directory = SimpleNamespace(st_mode=stat.S_IFDIR | 0o755, st_uid=0)
        creds = struct.pack("3i", 2, uid, 0)
        for executable, same_fs, accepted in (("dockerd", True, True), ("relay", True, False),
                                              ("dockerd", False, False)):
            with self.subTest(executable=executable, same_fs=same_fs):
                conn = MagicMock()
                conn.__enter__.return_value = conn
                conn.recvmsg.return_value = b"H", [(socket.SOL_SOCKET, 2, creds)], 0, None
                with (patch.object(socket, "AF_UNIX", 1, create=True),
                      patch.object(socket, "SO_PASSCRED", 16, create=True),
                      patch.object(socket, "SCM_CREDENTIALS", 2, create=True),
                      patch.object(socket, "MSG_CTRUNC", 8, create=True),
                      patch.object(socket, "CMSG_SPACE", return_value=32, create=True),
                      patch.object(socket, "socket", return_value=conn),
                      patch.object(os, "geteuid", return_value=uid, create=True),
                      patch.object(os.path, "realpath", return_value=path),
                      patch.object(os, "lstat", side_effect=lambda name: endpoint if name == path else directory),
                      patch.object(os, "readlink", return_value=f"/usr/bin/{executable}"),
                      patch.object(os.path, "samefile", return_value=same_fs)):
                    if accepted:
                        self.assertEqual(helper["local_daemon"](path), (2, uid, 2, 3))
                    else:
                        with self.assertRaises(helper["Unverified"]):
                            helper["local_daemon"](path)


class FileSize(unittest.TestCase):
    def test_only_controlled_regular_files_on_data_root_mount(self):
        dirs = [SimpleNamespace(st_mode=stat.S_IFDIR | 0o700, st_uid=0)] * 3
        for mode, links, mount, accepted in ((stat.S_IFREG, 1, 2, True), (stat.S_IFLNK, 1, 2, False),
                                             (stat.S_IFREG, 2, 2, False), (stat.S_IFREG, 1, 3, False)):
            with self.subTest(mode=mode, links=links, mount=mount):
                file = SimpleNamespace(st_mode=mode | 0o600, st_uid=0, st_nlink=links, st_size=42)
                with (patch.dict(helper, mount_id=Mock(side_effect=[2, 2, 2, mount])),
                      patch.object(os, "O_PATH", 0x200000, create=True),
                      patch.object(os, "O_NOFOLLOW", 0x20000, create=True),
                      patch.object(os, "O_DIRECTORY", 0x10000, create=True),
                      patch.object(os, "open", side_effect=range(5)) as opened,
                      patch.object(os, "fstat", side_effect=[*dirs, file]),
                      patch.object(os, "close")):
                    if accepted:
                        self.assertEqual(helper["file_size"](ROOT, LOG, 0), 42)
                    else:
                        with self.assertRaises(helper["Unverified"]):
                            helper["file_size"](ROOT, LOG, 0)
                    for index, call in enumerate(opened.call_args_list[1:]):
                        self.assertEqual(call.kwargs, {"dir_fd": index})
                        self.assertTrue(call.args[1] & os.O_NOFOLLOW)


unittest.main()
