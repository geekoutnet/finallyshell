#!/bin/sh
# Undoes what the toolbox set of W, run as root: "dns" takes away its
# drop-ins and puts back the system's own resolv.conf; "hosts" puts back
# /etc/hosts as it was before the last edit.
case "$W" in
dns)
  F="$R/etc/resolv.conf"
  B="$R/etc/resolv.conf.finallyshell.bak"
  if [ -f "$R/etc/systemd/resolved.conf.d/99-finallyshell.conf" ]; then
    rm -f "$R/etc/systemd/resolved.conf.d/99-finallyshell.conf"
    systemctl restart systemd-resolved 2>/dev/null
  fi
  if [ -L "$B" ]; then
    rm -f "$F" && mv -f "$B" "$F" || die 4 "cannot put back /etc/resolv.conf"
  elif [ -e "$B" ]; then
    if [ -L "$F" ]; then rm -f "$F"; fi
    put "$F" < "$B" && rm -f "$B" || die 4 "cannot put back /etc/resolv.conf"
  fi
  if [ -f "$R/etc/NetworkManager/conf.d/99-finallyshell-dns.conf" ]; then
    rm -f "$R/etc/NetworkManager/conf.d/99-finallyshell-dns.conf"
    systemctl reload NetworkManager 2>/dev/null
  fi
  echo "DNS restored"
  ;;
hosts)
  B="$R/etc/hosts.finallyshell.bak"
  [ -f "$B" ] || die 3 "no copy of /etc/hosts to restore"
  cat "$B" | put "$R/etc/hosts" && rm -f "$B" || die 4 "cannot write /etc/hosts"
  echo "/etc/hosts restored"
  ;;
*)
  die 2 "unknown W $W"
  ;;
esac
