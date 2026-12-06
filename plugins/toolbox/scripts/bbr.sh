#!/bin/sh
# Turns BBR on (E=1) or off (E=0), run as root. On: the fq queue and BBR
# in the toolbox's sysctl file, tcp_bbr loaded at boot. Off: the file
# goes, and the kernel goes back to cubic.
f="$R/etc/sysctl.d/99-finallyshell-bbr.conf"
m="$R/etc/modules-load.d/99-finallyshell-bbr.conf"
p="$R/proc/sys/net"
if [ "$E" = 1 ]; then
  grep -qw bbr "$p/ipv4/tcp_available_congestion_control" 2>/dev/null || modprobe tcp_bbr 2>/dev/null
  grep -qw bbr "$p/ipv4/tcp_available_congestion_control" 2>/dev/null ||
    die 3 "kernel $(uname -r) has no BBR: it needs Linux 4.9 or later with tcp_bbr"
  printf '%s\nnet.core.default_qdisc = fq\nnet.ipv4.tcp_congestion_control = bbr\n' "$MARK" | put "$f" || die 4 "cannot write $f"
  if [ -d "$R/etc/modules-load.d" ]; then printf 'tcp_bbr\n' | put "$m"; fi
  reload "$f" || {
    rm -f "$f" "$m"
    die 5 "the kernel refused the settings: a container cannot change them"
  }
else
  rm -f "$f" "$m"
  sysctl -w net.ipv4.tcp_congestion_control=cubic >/dev/null || die 5 "the kernel refused cubic"
fi
echo "congestion control: $(cat "$p/ipv4/tcp_congestion_control"), queue: $(cat "$p/core/default_qdisc")"
