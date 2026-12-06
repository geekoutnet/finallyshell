#!/bin/sh
# Cleans C, run as root: pkg (the package manager's downloads), journal
# (systemd's journal, down to its newest 200 MB), logs (rotated logs of
# /var/log), tmp (files of /tmp and /var/tmp untouched for ten days),
# docker (dangling images and the build cache), or all but docker. Its
# last line is "freed <bytes>".

pkg() {
  before=$(pkgcache)
  case $(pkgmgr) in
  apt-get) apt-get clean ;;
  dnf) dnf clean all ;;
  yum) yum clean all ;;
  apk) rm -rf "$R/var/cache/apk/"* ;;
  pacman) pacman -Sc --noconfirm ;;
  zypper) zypper clean -a ;;
  esac
  freed=$((freed + before - $(pkgcache)))
}

journal() {
  have journalctl || return 0
  before=$(journalbytes)
  journalctl --vacuum-size=200M 2>&1 | tail -n 1
  freed=$((freed + before - $(journalbytes)))
}

logs() {
  before=$(sumfiles oldlogs)
  echo "removing $(countfiles oldlogs) rotated logs"
  oldlogs -exec rm -f {} + 2>/dev/null
  freed=$((freed + before - $(sumfiles oldlogs)))
}

tmp() {
  before=$(sumfiles oldtmp)
  echo "removing $(countfiles oldtmp) old temporary files"
  oldtmp -exec rm -f {} + 2>/dev/null
  freed=$((freed + before - $(sumfiles oldtmp)))
}

dockerclean() {
  have docker || die 3 "Docker is not installed"
  docker image prune -f | tail -n 1
  docker builder prune -f 2>/dev/null | tail -n 1
}

freed=0
case "$C" in
pkg) pkg ;;
journal) journal ;;
logs) logs ;;
tmp) tmp ;;
docker) dockerclean ;;
all)
  pkg
  journal
  logs
  tmp
  ;;
*) die 2 "unknown C $C" ;;
esac
[ "$freed" -ge 0 ] || freed=0
echo "freed $freed"
