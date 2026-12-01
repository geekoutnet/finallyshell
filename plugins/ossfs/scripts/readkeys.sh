#!/bin/sh
# Prints, as root, the AccessKeys kept on the server for ossfs: BaoTa's
# file of its ossfs plugin, then ossfs's default one, as "bucket:id:secret"
# lines ("id:secret" for all buckets). main.js reads them; nothing shows
# them. Exits 3 when there is neither.
export LC_ALL=C
found=
for f in "${OSSFS_PASSWD:-/etc/passwd-alioss_ossfs}" /etc/passwd-ossfs; do
  if [ -r "$f" ]; then
    cat "$f"
    echo
    found=1
  fi
done
[ -n "$found" ] || exit 3
