#!/bin/sh
# Turns on time sync, run as root, with V, an NTP server main.js checked,
# or the system's own servers when V is empty: chrony when it is there,
# else systemd-timesyncd, else chrony installed with the package manager.
# The server goes in chrony's file after a line of its own marking it
# (chrony takes no comment at the end of a line), or a drop-in of
# timesyncd's, and the clock is set at once.

unit() { have systemctl && systemctl list-unit-files "$1.service" 2>/dev/null | grep -q "^$1\.service"; }

restart() {
  if have systemctl; then
    systemctl enable "$1" >/dev/null 2>&1
    systemctl restart "$1"
  elif have rc-service; then
    rc-update add "$1" default >/dev/null 2>&1
    rc-service "$1" restart
  fi
}

chrony() {
  for f in "$R/etc/chrony.conf" "$R/etc/chrony/chrony.conf"; do
    [ -f "$f" ] || continue
    awk -v m="$MARK" '$0 == m { skip = 1; next } skip && $1 == "server" { skip = 0; next } { skip = 0; print }' "$f" > "$f.fstmp" ||
      die 4 "cannot write $f"
    if [ -n "$V" ]; then printf '%s\nserver %s iburst\n' "$MARK" "$V" >> "$f.fstmp"; fi
    chmod 644 "$f.fstmp" && mv -f "$f.fstmp" "$f"
  done
  svc=chronyd
  if unit chrony; then svc=chrony; fi
  restart "$svc" || die 5 "cannot start $svc"
  sleep 3
  chronyc -a makestep >/dev/null 2>&1
  chronyc tracking 2>/dev/null | grep -E '^(Reference ID|System time|Leap status)'
  echo "time sync: $svc${V:+, server $V}"
}

if have chronyc; then
  chrony
elif unit systemd-timesyncd; then
  d="$R/etc/systemd/timesyncd.conf.d"
  if [ -n "$V" ]; then
    printf '%s\n[Time]\nNTP=%s\n' "$MARK" "$V" | put "$d/99-finallyshell.conf" || die 4 "cannot write $d"
  else
    rm -f "$d/99-finallyshell.conf"
  fi
  timedatectl set-ntp true 2>/dev/null
  restart systemd-timesyncd || die 5 "cannot start systemd-timesyncd"
  sleep 3
  timedatectl timesync-status 2>/dev/null | grep -E 'Server|Offset' || timedatectl 2>/dev/null | grep -i synchron
  echo "time sync: systemd-timesyncd${V:+, server $V}"
else
  echo "installing chrony"
  case $(pkgmgr) in
  apt-get)
    # A fresh image's package lists may be empty or old: refreshed once.
    export DEBIAN_FRONTEND=noninteractive
    apt-get install -y chrony || { apt-get update && apt-get install -y chrony; }
    ;;
  dnf) dnf -y install chrony ;;
  yum) yum -y install chrony ;;
  apk) apk add chrony || { apk update && apk add chrony; } ;;
  pacman) pacman -S --noconfirm chrony ;;
  zypper) zypper -n in chrony ;;
  *) die 6 "no package manager to install chrony with" ;;
  esac || die 6 "cannot install chrony"
  have chronyc || die 6 "chrony did not install"
  chrony
fi
