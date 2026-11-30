#!/bin/sh
set -eu
case "$SCRAPE_INTERVAL" in
    ''|*[!0-9smhdwy]*) exit 1 ;;
esac
sed "s/15s/$SCRAPE_INTERVAL/" /etc/finallyshell/prometheus.yml > /tmp/prometheus.yml
exec /bin/prometheus --config.file=/tmp/prometheus.yml --storage.tsdb.path=/prometheus --storage.tsdb.retention.time="$RETENTION"
