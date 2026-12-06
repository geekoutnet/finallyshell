#!/bin/sh
# Sets the open-file limit to N, run as root; main.js checked N. It goes
# for new logins (pam_limits) and for services systemd starts after a
# reboot or daemon-reexec; the kernel's fs.file-max is raised to twice
# N when it is lower.
printf '%s\n* soft nofile %s\n* hard nofile %s\nroot soft nofile %s\nroot hard nofile %s\n' "$MARK" "$N" "$N" "$N" "$N" |
  put "$R/etc/security/limits.d/99-finallyshell.conf" || die 3 "cannot write limits.d"
if [ -d "$R/etc/systemd" ]; then
  printf '%s\n[Manager]\nDefaultLimitNOFILE=%s\n' "$MARK" "$N" |
    put "$R/etc/systemd/system.conf.d/99-finallyshell.conf" || die 3 "cannot write system.conf.d"
fi
max=$(cat "$R/proc/sys/fs/file-max" 2>/dev/null || echo 0)
f="$R/etc/sysctl.d/99-finallyshell-filemax.conf"
if [ "$max" -lt $((N * 2)) ] 2>/dev/null; then
  printf '%s\nfs.file-max = %s\n' "$MARK" $((N * 2)) | put "$f" && reload "$f"
fi
echo "open files: $N for new logins"
