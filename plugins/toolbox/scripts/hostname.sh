#!/bin/sh
# Sets the host name to N, run as root; main.js checked N. The lines of
# /etc/hosts for this computer (127.0.0.1, 127.0.1.1) that named the old
# name name the new one, or one is added, so that sudo still resolves it;
# cloud-init is told to keep the name at boot.
old=$(hostname 2>/dev/null || cat "$R/etc/hostname" 2>/dev/null)
if have hostnamectl && hostnamectl set-hostname "$N" 2>/dev/null; then
  :
else
  printf '%s\n' "$N" | put "$R/etc/hostname" || die 3 "cannot write /etc/hostname"
  hostname "$N" || die 3 "cannot set the host name"
fi
H="$R/etc/hosts"
if [ -f "$H" ]; then
  cp -p "$H" "$R/etc/hosts.finallyshell.bak"
  awk -v old="$old" -v new="$N" '
    ($1 == "127.0.0.1" || $1 == "127.0.1.1") && old != "" {
      for (i = 2; i <= NF; i++) if ($i == old) { $i = new; changed = 1 }
    }
    { for (i = 2; i <= NF; i++) if ($i == new && $1 !~ /^#/) found = 1; print }
    END { if (!found) print "127.0.1.1\t" new }
  ' "$H" | put "$H" || die 4 "cannot write /etc/hosts"
fi
if [ -d "$R/etc/cloud" ]; then
  printf '%s\npreserve_hostname: true\n' "$MARK" | put "$R/etc/cloud/cloud.cfg.d/99-finallyshell.cfg"
fi
echo "host name: $N"
