#!/bin/sh
# Runs build.sh in the Dockerfile's toolchain, for machines without Rust
# and Zig (as Windows): the libraries land in resources/ of this checkout.
# Arguments go to build.sh. Named volumes keep the crates and the build
# between runs.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
image=finallyshell-rdpcore:$(sha256sum "$here/Dockerfile" | cut -c1-12)
# Docker on Windows needs Windows paths; MSYS_NO_PATHCONV, which the
# packaging sets, keeps Git Bash from converting them.
ctx=$here src=$root
if command -v cygpath >/dev/null 2>&1; then
	ctx=$(cygpath -w "$here") src=$(cygpath -w "$root")
fi
docker image inspect "$image" >/dev/null 2>&1 || MSYS_NO_PATHCONV=1 docker build -t "$image" "$ctx"
MSYS_NO_PATHCONV=1 docker run --rm \
	-v "$src:/src" \
	-v finallyshell-rdpcore-cargo:/usr/local/cargo/registry \
	-v finallyshell-rdpcore-target:/target \
	-e CARGO_TARGET_DIR=/target \
	-e CARGO_TERM_COLOR=never \
	-w /src \
	"$image" sh native/rdpcore/build.sh "$@"
