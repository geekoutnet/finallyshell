#!/bin/sh
# Adds a swap file of M MiB at P, run as root; main.js checked both. It
# is turned on at once and at boot (/etc/fstab); a failure takes back
# what it did.
F="$R$P"
T="$R/etc/fstab"
[ -e "$F" ] && die 3 "$P exists already"
dir=$(dirname "$F")
mkdir -p "$dir" || die 3 "cannot make $(dirname "$P")"
case $(stat -f -c %T "$dir" 2>/dev/null) in
btrfs) die 4 "$(dirname "$P") is on btrfs, which needs a swap file made with btrfs filesystem mkswapfile" ;;
tmpfs | ramfs) die 4 "$(dirname "$P") is in memory: choose a folder on a disk" ;;
esac
free=$(df -Pk "$dir" | awk 'NR == 2 { print $4 }')
[ "${free:-0}" -gt $((M * 1024 + 524288)) ] || die 5 "not enough free space: $M MiB and 512 MiB to spare are needed"

undo() {
  swapoff "$F" 2>/dev/null
  rm -f "$F"
  die "$1" "$2"
}

echo "creating $P ($M MiB)"
if ! fallocate -l "${M}M" "$F" 2>/dev/null; then
  rm -f "$F"
  dd if=/dev/zero of="$F" bs=1M count="$M" 2>&1 | tail -n 1
  [ "$(stat -c %s "$F" 2>/dev/null || echo 0)" -ge $((M * 1048576)) ] || undo 6 "cannot write $P: is the disk full?"
fi
chmod 600 "$F"
mkswap "$F" >/dev/null || undo 6 "mkswap failed"
swapon "$F" || undo 7 "swapon failed: this server (a container, or its file system) cannot swap to a file"
if ! awk -v p="$P" '$1 == p && $3 == "swap" { found = 1 } END { exit !found }' "$T" 2>/dev/null; then
  { cat "$T" 2>/dev/null; printf '%s swap swap defaults 0 0\n' "$P"; } | put "$T" || undo 8 "cannot write /etc/fstab"
fi
echo "swap on: $P"
