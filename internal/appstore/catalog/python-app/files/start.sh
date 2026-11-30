#!/bin/sh
set -eu
case "$INSTALL_REQUIREMENTS" in
    true|1|yes) python -m pip install -r requirements.txt ;;
esac
exec sh -ec "$START_COMMAND"
