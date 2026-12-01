#!/bin/sh
# Installs ossfs, run as root. main.js sets U, the URL of Alibaba Cloud's
# package for this system, and D=1 for a .deb. The package manager brings
# fuse with it. Nothing happens when ossfs is installed.
export LC_ALL=C
if command -v ossfs >/dev/null 2>&1; then
  ossfs --version 2>/dev/null | head -n 1
  echo 'ossfs is already installed'
  exit 0
fi
f="/tmp/finallyshell-${U##*/}"
echo "downloading $U"
if command -v curl >/dev/null 2>&1; then
  curl -fL --retry 2 -o "$f" "$U" || exit 3
elif command -v wget >/dev/null 2>&1; then
  wget -O "$f" "$U" || exit 3
else
  echo 'neither curl nor wget is installed' >&2
  exit 3
fi
if [ "$D" = 1 ]; then
  export DEBIAN_FRONTEND=noninteractive
  apt-get update -q || true
  apt-get install -y "$f"
elif command -v dnf >/dev/null 2>&1; then
  dnf -y install "$f"
else
  yum -y install "$f"
fi
status=$?
rm -f "$f"
[ "$status" -eq 0 ] || exit "$status"
command -v ossfs >/dev/null 2>&1 || { echo 'ossfs was not installed' >&2; exit 4; }
ossfs --version 2>/dev/null | head -n 1
