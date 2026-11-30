#!/bin/sh
set -eu
if [ -z "$N8N_HOST" ]; then unset N8N_HOST; fi
if [ -z "$WEBHOOK_URL" ]; then unset WEBHOOK_URL; fi
exec /docker-entrypoint.sh
