#!/bin/sh
set -eu
printf 'upload_max_filesize=%s\npost_max_size=%s\n' "$UPLOAD_MAX" "$UPLOAD_MAX" > /usr/local/etc/php/conf.d/finallyshell-uploads.ini
exec /usr/local/bin/docker-entrypoint.sh apache2-foreground
