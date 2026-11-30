#!/bin/sh
set -eu
export COREPACK_NPM_REGISTRY="$NPM_CONFIG_REGISTRY"
case "$PACKAGE_MANAGER" in
    npm) ;;
    pnpm|yarn) corepack enable "$PACKAGE_MANAGER" ;;
    *) exit 2 ;;
esac
exec sh -ec "$START_COMMAND"
