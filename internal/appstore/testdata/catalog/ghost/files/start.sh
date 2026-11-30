#!/bin/sh
set -eu
if [ -n "$SMTP_HOST" ]; then
    export mail__transport=SMTP mail__options__host="$SMTP_HOST" mail__options__port="$SMTP_PORT"
    export mail__options__auth__user="$SMTP_USER" mail__options__auth__pass="$SMTP_PASSWORD"
fi
exec docker-entrypoint.sh node current/index.js
