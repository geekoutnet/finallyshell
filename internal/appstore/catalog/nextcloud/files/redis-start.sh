#!/bin/sh
set -eu
# Store the ACL password as a hash so arbitrary credentials never become Redis config syntax.
hash=$(printf '%s' "$REDIS_PASSWORD" | sha256sum)
umask 077
printf 'user default on #%s ~* &* +@all\n' "${hash%% *}" > /data/finallyshell-users.acl
case "$APPENDONLY" in true|1|yes) persistence=yes ;; *) persistence=no ;; esac
exec redis-server /etc/finallyshell/redis.conf --appendonly "$persistence" --maxmemory "$MAXMEMORY"
