#!/bin/sh
# Sets vm.swappiness to N (0 to 100, which main.js checked), run as
# root, now and at boot.
f="$R/etc/sysctl.d/99-finallyshell-swap.conf"
printf '%s\nvm.swappiness = %s\n' "$MARK" "$N" | put "$f" || die 3 "cannot write $f"
reload "$f" || die 4 "the kernel refused vm.swappiness"
echo "vm.swappiness = $N"
