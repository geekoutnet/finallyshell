#!/bin/sh
# Reads what the window shows of section S (system, network, swap or
# clean), one record a line, its fields separated by tabs. It changes
# nothing; main.js runs the clean section as root, to see /var/log.

case "$S" in
system)
  printf 'hostname\t%s\n' "$(hostname 2>/dev/null || cat "$R/etc/hostname" 2>/dev/null)"
  tz=""
  if have timedatectl; then tz=$(timedatectl show -p Timezone --value 2>/dev/null); fi
  [ -n "$tz" ] || tz=$(cat "$R/etc/timezone" 2>/dev/null)
  [ -n "$tz" ] || tz=$(readlink "$R/etc/localtime" 2>/dev/null | sed 's#.*zoneinfo/##')
  printf 'timezone\t%s\n' "$tz"
  printf 'now\t%s\t%s\n' "$(date +%s)" "$(date '+%Y-%m-%d %H:%M:%S %z')"
  if have timedatectl; then
    printf 'ntp\t%s\t%s\n' "$(timedatectl show -p NTP --value 2>/dev/null)" "$(timedatectl show -p NTPSynchronized --value 2>/dev/null)"
  fi
  # The first that runs: chrony's unit answers to both its names.
  for s in chronyd chrony systemd-timesyncd ntpd ntp; do
    if active "$s"; then
      printf 'timesvc\t%s\n' "$s"
      break
    fi
  done
  for f in "$R/etc/chrony.conf" "$R/etc/chrony/chrony.conf"; do
    if [ -f "$f" ]; then awk -v m="$MARK" 'mark && $1 == "server" { print "ntpserver\t" $2 } { mark = $0 == m }' "$f"; fi
  done
  f="$R/etc/systemd/timesyncd.conf.d/99-finallyshell.conf"
  if [ -f "$f" ]; then awk -F= '$1 == "NTP" { print "ntpserver\t" $2 }' "$f"; fi
  printf 'nofile\t%s\t%s\n' "$(ulimit -n)" "$(ulimit -Hn)"
  printf 'filemax\t%s\n' "$(cat "$R/proc/sys/fs/file-max" 2>/dev/null)"
  for f in "$R/etc/security/limits.conf" "$R/etc/security/limits.d/"*.conf; do
    if [ -f "$f" ]; then
      awk '$1 !~ /^#/ && $3 == "nofile" && ($1 == "*" || $1 == "root") { print "nofileconf\t" $1 "\t" $2 "\t" $4 }' "$f"
    fi
  done
  ;;
network)
  awk '$1 == "nameserver" { print "ns\t" $2 }' "$R/etc/resolv.conf" 2>/dev/null
  if [ -L "$R/etc/resolv.conf" ]; then printf 'resolvlink\t%s\n' "$(readlink "$R/etc/resolv.conf")"; fi
  if active systemd-resolved; then printf 'resolved\t1\n'; fi
  if active NetworkManager; then printf 'nm\t1\n'; fi
  f="$R/etc/systemd/resolved.conf.d/99-finallyshell.conf"
  if [ -f "$f" ]; then awk -F= '$1 == "DNS" { print "dnsconf\t" $2 }' "$f"; fi
  if [ -e "$R/etc/resolv.conf.finallyshell.bak" ] || [ -L "$R/etc/resolv.conf.finallyshell.bak" ]; then printf 'dnsbackup\t1\n'; fi
  if active systemd-resolved && have resolvectl; then
    resolvectl dns 2>/dev/null | awk '{ print "upstream\t" $0 }'
  fi
  printf 'hosts\t%s\n' "$(awk '!/^[ \t]*(#|$)/' "$R/etc/hosts" 2>/dev/null | wc -l | tr -d ' ')"
  if [ -f "$R/etc/hosts.finallyshell.bak" ]; then printf 'hostsbackup\t1\n'; fi
  printf 'kernel\t%s\n' "$(uname -r)"
  p="$R/proc/sys/net"
  printf 'cc\t%s\t%s\t%s\n' "$(cat "$p/ipv4/tcp_congestion_control" 2>/dev/null)" \
    "$(cat "$p/ipv4/tcp_available_congestion_control" 2>/dev/null)" "$(cat "$p/core/default_qdisc" 2>/dev/null)"
  if [ -f "$R/etc/sysctl.d/99-finallyshell-bbr.conf" ]; then printf 'bbrconf\t1\n'; fi
  if [ -d "$R/lib/modules/$(uname -r)" ] && find "$R/lib/modules/$(uname -r)" -name 'tcp_bbr.ko*' 2>/dev/null | grep -q .; then
    printf 'bbrmodule\t1\n'
  fi
  ;;
swap)
  awk 'NR > 1 { print "swap\t" $1 "\t" $2 "\t" $3 "\t" $4 }' "$R/proc/swaps" 2>/dev/null
  awk '$1 !~ /^#/ && $3 == "swap" { print "fstab\t" $1 }' "$R/etc/fstab" 2>/dev/null
  awk '$1 == "MemTotal:" || $1 == "MemAvailable:" { print "mem\t" $1 "\t" $2 }' "$R/proc/meminfo" 2>/dev/null
  printf 'swappiness\t%s\n' "$(cat "$R/proc/sys/vm/swappiness" 2>/dev/null)"
  if [ -f "$R/etc/sysctl.d/99-finallyshell-swap.conf" ]; then printf 'swappinessconf\t1\n'; fi
  if [ -d "$R/www/server/panel" ]; then printf 'baota\t1\n'; fi
  df -Pk "$R/" 2>/dev/null | awk 'NR == 2 { print "rootfree\t" $4 }'
  ;;
clean)
  printf 'pkg\t%s\t%s\n' "$(pkgmgr)" "$(pkgcache)"
  if have journalctl; then printf 'journal\t%s\n' "$(journalbytes)"; fi
  printf 'logs\t%s\t%s\n' "$(countfiles oldlogs)" "$(sumfiles oldlogs)"
  printf 'tmp\t%s\t%s\n' "$(countfiles oldtmp)" "$(sumfiles oldtmp)"
  if have docker && docker info >/dev/null 2>&1; then
    printf 'docker\t%s\t%s\n' "$(docker images -f dangling=true -q 2>/dev/null | wc -l | tr -d ' ')" \
      "$(docker system df --format '{{.Type}}={{.Reclaimable}}' 2>/dev/null | awk -F= '$1 == "Build Cache" { print $2 }')"
  fi
  ;;
*)
  die 2 "unknown section $S"
  ;;
esac
exit 0
