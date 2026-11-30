#!/bin/sh
set -eu
db=/database/filebrowser.db
if [ ! -s "$db" ]; then
    umask 077
    filebrowser config init --database "$db" >/dev/null
    filebrowser users add admin "$ADMIN_PASSWORD" --perm.admin --database "$db" >/dev/null
fi
exec filebrowser --address 0.0.0.0 --port 80 --root /srv --database "$db"
