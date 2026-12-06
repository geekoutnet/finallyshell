#!/bin/sh
# Sets the DNS servers to D (up to three addresses, which main.js
# checked), run as root. Under systemd-resolved they go in a drop-in as
# the global servers, used for every name; else into /etc/resolv.conf,
# its other lines kept, NetworkManager told to leave it alone. The
# system's own resolv.conf is kept once, for restore.sh.
F="$R/etc/resolv.conf"
B="$R/etc/resolv.conf.finallyshell.bak"
if active systemd-resolved && [ -L "$F" ] && readlink "$F" | grep -q systemd/resolve; then
  printf '%s\n[Resolve]\nDNS=%s\nDomains=~.\n' "$MARK" "$D" |
    put "$R/etc/systemd/resolved.conf.d/99-finallyshell.conf" || die 3 "cannot write resolved.conf.d"
  systemctl restart systemd-resolved || die 5 "cannot restart systemd-resolved"
  echo "systemd-resolved: DNS=$D"
else
  if [ ! -e "$B" ] && [ ! -L "$B" ] && { [ -e "$F" ] || [ -L "$F" ]; }; then cp -P "$F" "$B"; fi
  if active NetworkManager; then
    printf '%s\n[main]\ndns=none\n' "$MARK" | put "$R/etc/NetworkManager/conf.d/99-finallyshell-dns.conf" ||
      die 3 "cannot write NetworkManager's conf.d"
    systemctl reload NetworkManager 2>/dev/null
  fi
  # A link (to resolvconf's or NetworkManager's file) becomes a file.
  if [ -L "$F" ]; then rm -f "$F"; fi
  {
    if [ -f "$F" ]; then awk -v m="$MARK" '$1 != "nameserver" && $0 != m' "$F"; fi
    echo "$MARK"
    for s in $D; do echo "nameserver $s"; done
  } | put "$F" || die 4 "cannot write /etc/resolv.conf"
  echo "/etc/resolv.conf: $D"
fi
if have getent; then
  if getent hosts mirrors.aliyun.com >/dev/null 2>&1 || getent hosts www.cloudflare.com >/dev/null 2>&1; then
    echo "a test lookup works"
  else
    echo "warning: a test lookup failed: check that the servers answer from this server"
  fi
fi
