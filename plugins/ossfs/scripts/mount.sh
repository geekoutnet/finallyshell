#!/bin/sh
# BaoTa's oss_mount, run as root. main.js sets before it:
#   B the bucket, P the mount folder, U the endpoint URL,
#   K the AccessKey ID, Z the AccessKey secret (never printed).
# It keeps the bucket's keys in the passwd file, mounts it, checks it
# mounted, then adds its line to the init script, creating and enabling
# that first if needed: BaoTa's files and format, so either sees the
# other's mounts.
export LC_ALL=C
umask 077
M=${OSSFS_MOUNTS:-/proc/mounts}
F=${OSSFS_PASSWD:-/etc/passwd-alioss_ossfs}
S=${OSSFS_INIT:-/etc/init.d/ossfs}
# R prefixes the folder for the tests only.
R=${OSSFS_ROOT:-}
line="ossfs $B $P -o passwd_file=$F -o url=$U"

mounted() {
  awk -v p="$1" '$2 == p && $3 == "fuse.ossfs" { found = 1 } END { exit !found }' "$M"
}

command -v ossfs >/dev/null 2>&1 || { echo 'ossfs is not installed' >&2; exit 3; }
if awk -v p="$P" '$2 == p { found = 1 } END { exit !found }' "$M"; then
  echo "$P is already a mount point" >&2
  exit 4
fi
mkdir -p "$R$P" || exit 5
if [ -n "$(ls -A "$R$P" 2>/dev/null)" ]; then
  echo "$P is not empty: ossfs mounts on an empty folder only" >&2
  exit 5
fi
touch "$F" && chmod 600 "$F" || exit 6
# undo takes back the bucket's keys after a failed mount, unless they were
# there before.
had=
if grep -q "^$B:" "$F"; then had=1; fi
undo() {
  if [ -z "$had" ]; then
    grep -v "^$B:" "$F" > "$F.tmp"
    chmod 600 "$F.tmp" && mv -f "$F.tmp" "$F"
  fi
}
{ grep -v "^$B:" "$F"; printf '%s:%s:%s\n' "$B" "$K" "$Z"; } > "$F.tmp" && chmod 600 "$F.tmp" && mv -f "$F.tmp" "$F" || exit 6

echo "\$ $line"
# The fields are checked (no spaces nor shell characters): split on purpose.
$line || { undo; exit 7; }
i=0
while ! mounted "$P"; do
  i=$((i + 1))
  if [ "$i" -gt 15 ]; then
    echo "ossfs did not mount $P: check the AccessKey, the region and the bucket name" >&2
    tail -n 20 /var/log/messages /var/log/syslog 2>/dev/null | grep -i ossfs | tail -n 5 >&2
    undo
    exit 8
  fi
  sleep 1
done

if [ ! -f "$S" ] || ! grep -q '^#MOUNT#' "$S"; then
  cat > "$S" <<'FINALLYSHELL_OSSFS'
#!/bin/bash
# chkconfig: 2345 90 10
# description: Activates/Deactivates ossfs configured to start at boot time.

### BEGIN INIT INFO
# Provides:          Ossfs
# Required-Start:    $all
# Required-Stop:     $all
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: starts ossfs
# Description:       starts ossfs
### END INIT INFO

case "$1" in
        start)
            echo "start Ossfs Service"
            ;;
        *)
            echo "ignore."
            exit 0
            ;;
esac
##
#MOUNT#
FINALLYSHELL_OSSFS
fi
chmod 755 "$S"
awk -v p="$P" '!($1 == "ossfs" && $3 == p)' "$S" > "$S.tmp" && printf '%s\n' "$line" >> "$S.tmp" && cat "$S.tmp" > "$S" && rm -f "$S.tmp"
if command -v chkconfig >/dev/null 2>&1; then
  chkconfig --add ossfs >/dev/null 2>&1
  chkconfig ossfs on >/dev/null 2>&1
elif command -v update-rc.d >/dev/null 2>&1; then
  update-rc.d ossfs defaults >/dev/null 2>&1
elif command -v systemctl >/dev/null 2>&1; then
  systemctl daemon-reload >/dev/null 2>&1
  systemctl enable ossfs >/dev/null 2>&1
fi
echo "mounted $P"
