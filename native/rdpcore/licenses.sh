#!/bin/sh
# Prints the licenses of the Rust crates libfinallyrdp is made of, as
# tools/release prints those of the Go modules: each crate with its
# version and license, then the license files it ships.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
cd "$here"
echo "libfinallyrdp (native/rdpcore) is built from these Rust crates."
echo
# No platform filter: include the Windows-only Media Foundation decoder.
cargo metadata --locked --format-version 1 |
	python3 -c '
import json, os, sys, glob
m = json.load(sys.stdin)
used = set()
nodes = {n["id"]: n for n in m["resolve"]["nodes"]}
todo = [m["resolve"]["root"]]
while todo:
    i = todo.pop()
    if i in used:
        continue
    used.add(i)
    for d in nodes[i]["deps"]:
        if any(k["kind"] in (None, "normal") for k in d["dep_kinds"]):
            todo.append(d["pkg"])
pkgs = sorted((p for p in m["packages"] if p["id"] in used and p["source"]), key=lambda p: (p["name"], p["version"]))
for p in pkgs:
    print("-" * 72)
    print(p["name"], p["version"], "--", p.get("license") or "see the files below")
    d = os.path.dirname(p["manifest_path"])
    for f in sorted(glob.glob(os.path.join(d, "LICEN[CS]E*")) + glob.glob(os.path.join(d, "COPYING*"))):
        print()
        print(open(f, encoding="utf-8", errors="replace").read().rstrip())
    print()
'
