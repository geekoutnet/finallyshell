#!/bin/sh
set -eu
if [ -n "$PUBLIC_URL" ]; then
    export GF_SERVER_ROOT_URL="$PUBLIC_URL"
fi
exec /run.sh "$@"
