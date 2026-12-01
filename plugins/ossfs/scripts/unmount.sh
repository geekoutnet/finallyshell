#!/bin/sh
# BaoTa's oss_unmount, run as root. main.js sets B, the bucket, and P, the
# folder. It unmounts P, removes its line from the init script, and the
# bucket's keys from the passwd file when no other line or process uses
# them.
export LC_ALL=C
M=${OSSFS_MOUNTS:-/proc/mounts}
F=${OSSFS_PASSWD:-/etc/passwd-alioss_ossfs}
S=${OSSFS_INIT:-/etc/init.d/ossfs}

if awk -v p="$P" '$2 == p { found = 1 } END { exit !found }' "$M"; then
  fusermount -u "$P" 2>/dev/null || umount "$P" || {
    echo "$P is busy: close the programs using it and try again" >&2
    exit 4
  }
fi
if [ -f "$S" ]; then
  awk -v p="$P" '!($1 == "ossfs" && $3 == p)' "$S" > "$S.tmp" && cat "$S.tmp" > "$S" && rm -f "$S.tmp"
fi
if [ -n "$B" ] && [ -f "$F" ] &&
  ! awk -v b="$B" '$1 == "ossfs" && $2 == b { found = 1 } END { exit !found }' "$S" 2>/dev/null &&
  ! ps -eo args= 2>/dev/null | awk -v b="$B" '($1 == "ossfs" || $1 ~ /\/ossfs$/) && $2 == b { found = 1 } END { exit !found }'; then
  grep -v "^$B:" "$F" > "$F.tmp"
  chmod 600 "$F.tmp" && mv -f "$F.tmp" "$F"
fi
echo "unmounted $P"
