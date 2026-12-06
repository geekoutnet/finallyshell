#!/bin/sh
# Writes H, a /etc/hosts main.js checked, run as root, keeping the one
# it replaces for restore.sh.
F="$R/etc/hosts"
if [ -f "$F" ]; then cp -p "$F" "$R/etc/hosts.finallyshell.bak" || die 3 "cannot copy /etc/hosts"; fi
printf '%s\n' "$H" | put "$F" || die 4 "cannot write /etc/hosts"
echo "/etc/hosts: $(awk '!/^[ \t]*(#|$)/' "$F" | wc -l | tr -d ' ') entries"
