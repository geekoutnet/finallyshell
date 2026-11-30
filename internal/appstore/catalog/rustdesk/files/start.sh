#!/bin/sh
set -eu
component=$1
shift
if [ "$component" = hbbs ] && [ -n "$RELAY_HOST" ]; then
    set -- "$@" -r "$RELAY_HOST"
fi
if [ "$component" = hbbr ]; then
    # Both services use the same key pair. Let hbbs generate it first.
    while [ ! -s id_ed25519 ] || [ ! -s id_ed25519.pub ]; do sleep 1; done
fi
case "$ALLOW_ONLY_KEY" in true|1|yes) set -- "$@" -k _ ;; esac
exec "$component" "$@"
