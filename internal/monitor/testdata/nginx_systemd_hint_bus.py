# Synthetic busctl output: no D-Bus, server or Nginx is used.
import json
import os
import sys

mode, proc = sys.argv[1:3]
options = ["--system", "--json=short", "--no-pager", "--allow-interactive-authorization=no",
           "--auto-start=no", "--timeout=2s", "call"]
assert "DBUS_SYSTEM_BUS_ADDRESS" not in os.environ
address, *args = sys.argv[3:]
assert address.startswith("--address=unix:path=/proc/self/fd/")
addr = address.split("=unix:path=", 1)[1]
assert os.path.samestat(os.stat(addr), os.stat(os.path.join(proc, "b")))
assert args[:7] == options
service, *args = args[7:]
unit = "/org/freedesktop/systemd1/unit/custom_2dinstance_2eservice"
exe = "/opt/nginx/sbin/nginx"
conf = "/opt/nginx/conf/site's nginx.conf"


def output(signature, value, variant=False):
    obj = {"type": signature, "data": value}
    print(json.dumps({"type": "v", "data": [obj]} if variant else obj))


def seen_before(key):
    mark = os.path.join(proc, key)
    try:
        with open(mark, "x"):
            return False
    except FileExistsError:
        return True


if mode == "oldBusctl":
    sys.exit("unrecognized JSON option: secret details")
if service == "org.freedesktop.DBus":
    assert args[:2] == ["/org/freedesktop/DBus", "org.freedesktop.DBus"]
    if args[2:] == ["GetNameOwner", "s", "org.freedesktop.systemd1"]:
        output("s", [":1.2"])
    else:
        assert args[2:] == ["GetConnectionUnixProcessID", "s", ":1.2"]
        output("u", [501 if mode == "wrongBusOwner" else 1])
    sys.exit(0)
assert service == ":1.2"
if args == ["/org/freedesktop/systemd1", "org.freedesktop.systemd1.Manager", "GetUnitByPID", "u", "501"]:
    output("o", [unit + "_other" if mode == "changedUnit" and seen_before("unit-query") else unit])
else:
    assert args[:4] == [unit, "org.freedesktop.DBus.Properties", "Get", "ss"]
    if args[4:] == ["org.freedesktop.systemd1.Unit", "Id"]:
        output("s", "session.scope" if mode == "wrongUnitType" else "custom-instance.service", True)
    elif args[4:] == ["org.freedesktop.systemd1.Service", "MainPID"]:
        output("u", 601 if mode == "wrongPID" else 501, True)
    elif args[4:] == ["org.freedesktop.systemd1.Service", "ExecStart"]:
        if mode == "denied":
            sys.exit("access denied: secret details")
        if mode == "tooLarge":
            print(" " * 65536)
        if mode == "pidChanged":
            with open(os.path.join(proc, "501/stat"), "w") as f:
                f.write("501 (nginx) S" + " 0" * 18 + " 124 0\n")
        if mode == "exited":
            os.unlink(os.path.join(proc, "501/stat"))
        if mode == "wrapper":
            exe = "/usr/bin/env"
        if mode == "changedExecStart" and seen_before("exec-start-query"):
            conf = "/private/new.conf"
        argv = [exe] + {
            "wrapper": ["-c", conf],
            "relative": ["-c", "conf/nginx.conf"],
            "unclean": ["-c", "/etc/../etc/nginx.conf"],
            "variable": ["-c", "/private/${CREDENTIAL}.conf"],
            "specifier": ["-c", "/etc/%i.conf"],
            "prefix": ["-c", conf, "-p", "/opt/other"],
            "global": ["-g", "daemon off;", "-c", conf],
            "attached": ["-c" + conf],
            "duplicate": ["-c", conf, "-c", "/private/override"],
            "noConfig": [],
        }.get(mode, ["-c", conf])
        if mode == "argv0Override":
            argv[0] = "nginx"
        entry = [exe, argv, mode == "ignoreFailure", 0, 0, 0, 0, 0, 0, 0]
        output("a(sasbttttuii)" if mode != "incompatible" else "s",
               [entry, entry] if mode == "multipleCommands" else [entry], True)
        if mode == "partialError":
            sys.exit("private error after JSON")
        if mode == "diagnostic":
            print("private warning after JSON", file=sys.stderr)
    else:
        sys.exit("unexpected property")
