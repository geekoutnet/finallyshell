#!/bin/sh
set -eu
if [ -z "$PMA_HOST" ]; then
    export PMA_ARBITRARY=1
    unset PMA_HOST
fi
exec /docker-entrypoint.sh apache2-foreground
