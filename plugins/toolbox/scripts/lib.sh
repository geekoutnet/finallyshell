# Shared by the toolbox's scripts, which main.js runs with this file in
# front of them. Every path is under TB_ROOT, empty on a server, a folder
# in the tests. The files the toolbox writes are its own, named
# 99-finallyshell*, so that removing one undoes what it set.
export LC_ALL=C
R=${TB_ROOT:-}
MARK="# finallyshell toolbox"

have() { command -v "$1" >/dev/null 2>&1; }

# put FILE [MODE] writes stdin to FILE atomically, with MODE (644). A
# file mounted on its own, as containers mount /etc/hosts, /etc/hostname
# and /etc/resolv.conf, cannot be replaced: it is written in place.
put() {
  mkdir -p "$(dirname "$1")" && cat > "$1.fstmp" && chmod "${2:-644}" "$1.fstmp" || return 1
  if ! mv -f "$1.fstmp" "$1" 2>/dev/null; then
    cat "$1.fstmp" > "$1" && rm -f "$1.fstmp" || {
      rm -f "$1.fstmp"
      return 1
    }
  fi
}

# active SERVICE reports whether systemd runs SERVICE.
active() { have systemctl && systemctl is-active --quiet "$1" 2>/dev/null; }

# kib sums the KiB of du's lines on stdin as bytes.
kib() { awk '{ s += $1 } END { printf "%.0f\n", s * 1024 }'; }

# dirbytes sums the files in the folders, not the folders themselves nor
# the package managers' lock files, which cleaning leaves.
dirbytes() {
  for d in "$@"; do
    if [ -d "$d" ]; then find "$d" -type f ! -name lock -exec du -k {} + 2>/dev/null; fi
  done | kib
}

pkgmgr() {
  for m in apt-get dnf yum apk pacman zypper; do
    if have "$m"; then
      echo "$m"
      return
    fi
  done
}

pkgcache() {
  case $(pkgmgr) in
  apt-get) dirbytes "$R/var/cache/apt/archives" ;;
  dnf) dirbytes "$R/var/cache/dnf" ;;
  yum) dirbytes "$R/var/cache/yum" ;;
  apk) dirbytes "$R/var/cache/apk" ;;
  pacman) dirbytes "$R/var/cache/pacman/pkg" ;;
  zypper) dirbytes "$R/var/cache/zypp/packages" ;;
  *) echo 0 ;;
  esac
}

journalbytes() { dirbytes "$R/var/log/journal" "$R/run/log/journal"; }

# oldlogs ARGS runs find with ARGS on the rotated logs of /var/log: the
# compressed ones and those numbered or dated by logrotate, never the
# journal nor a log being written.
oldlogs() {
  find "$R/var/log" -xdev -path "$R/var/log/journal" -prune -o -type f \( \
    -name '*.gz' -o -name '*.xz' -o -name '*.bz2' -o -name '*.zst' -o -name '*.old' -o \
    -name '*.[0-9]' -o -name '*.[0-9][0-9]' -o -name '*-[0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]' \) "$@"
}

# oldtmp ARGS runs find with ARGS on the files of /tmp and /var/tmp that
# nobody changed or read for ten days, outside services' private folders.
oldtmp() {
  find "$R/tmp" "$R/var/tmp" -xdev \( -name 'systemd-private-*' -o -name '.X11-unix' -o -name '.ICE-unix' \) -prune -o \
    -type f -mtime +10 -atime +10 "$@"
}

sumfiles() { "$@" -exec du -k {} + 2>/dev/null | kib; }

countfiles() { "$@" -print 2>/dev/null | wc -l | tr -d ' '; }

# reload FILE applies a sysctl file now.
reload() { sysctl -p "$1" >/dev/null; }

die() {
  echo "$2" >&2
  exit "$1"
}
