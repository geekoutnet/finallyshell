#!/bin/sh
# Reads, as any user, what the window shows: the system (for the ossfs
# package), ossfs's version, the ossfs mounts, the ossfs processes'
# command lines (bucket and endpoint of each mount) and the boot lines of
# BaoTa's init script. One record per line, fields separated by tabs.
export LC_ALL=C
if [ -r /etc/os-release ]; then . /etc/os-release; fi
M=${OSSFS_MOUNTS:-/proc/mounts}
S=${OSSFS_INIT:-/etc/init.d/ossfs}
printf 'os\t%s\t%s\t%s\t%s\n' "${ID:-}" "${VERSION_ID:-}" "${ID_LIKE:-}" "$(uname -m)"
if command -v ossfs >/dev/null 2>&1; then printf 'ossfs\t%s\n' "$(ossfs --version 2>/dev/null | head -n 1)"; fi
awk '$3 == "fuse.ossfs" { print "mounted\t" $2 }' "$M" 2>/dev/null
ps -eo args= 2>/dev/null | awk '$1 == "ossfs" || $1 ~ /\/ossfs$/ { print "proc\t" $0 }'
if [ -r "$S" ]; then awk 'seen && $1 == "ossfs" { print "boot\t" $0 } /^#MOUNT#/ { seen = 1 }' "$S"; fi
exit 0
