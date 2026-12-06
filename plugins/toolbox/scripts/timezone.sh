#!/bin/sh
# Sets the time zone to Z, run as root; main.js checked its form.
Z0="$R/usr/share/zoneinfo/$Z"
[ -f "$Z0" ] || die 3 "unknown time zone: $Z"
if have timedatectl && timedatectl set-timezone "$Z" 2>/dev/null; then
  :
else
  ln -sf "/usr/share/zoneinfo/$Z" "$R/etc/localtime.fstmp" && mv -f "$R/etc/localtime.fstmp" "$R/etc/localtime" ||
    die 4 "cannot set /etc/localtime"
fi
# Debian's old name of it, which timedatectl leaves as it was.
if [ -f "$R/etc/timezone" ]; then printf '%s\n' "$Z" | put "$R/etc/timezone"; fi
echo "time zone: $Z, now $(date '+%Y-%m-%d %H:%M:%S %z')"
