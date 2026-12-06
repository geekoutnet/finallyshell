#!/bin/sh
# Removes the swap file P, run as root: off, out of /etc/fstab, deleted.
# Partitions and zram are left alone, and a swap file whose pages the
# free memory could not take back stays.
F="$R$P"
T="$R/etc/fstab"
type=$(awk -v p="$P" '$1 == p { print $2 }' "$R/proc/swaps" 2>/dev/null)
[ -z "$type" ] || [ "$type" = file ] || die 3 "$P is a $type: only swap files are removed"
[ ! -e "$F" ] || [ -f "$F" ] || die 3 "$P is not a file"
if [ -n "$type" ]; then
  used=$(awk -v p="$P" '$1 == p { print $4 }' "$R/proc/swaps")
  avail=$(awk '$1 == "MemAvailable:" { print $2 }' "$R/proc/meminfo")
  [ "${used:-0}" -lt "${avail:-0}" ] || die 4 "not enough free memory to take back the $used KiB in $P"
  echo "turning off $P"
  swapoff "$P" || die 5 "swapoff failed"
fi
if [ -f "$T" ]; then
  awk -v p="$P" '!($1 == p && $3 == "swap")' "$T" | put "$T" || die 6 "cannot write /etc/fstab"
fi
rm -f "$F"
echo "removed $P"
