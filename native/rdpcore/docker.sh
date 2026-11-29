#!/bin/sh
# Runs build.sh in the Dockerfile's toolchain, for machines without Rust
# and Zig (as Windows): the libraries land in resources/ of this checkout.
# Arguments go to build.sh. Named volumes keep the crates and the build
# between runs.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
image=finallyshell-rdpcore:$(sha256sum "$here/Dockerfile" | cut -c1-12)
docker image inspect "$image" >/dev/null 2>&1 || docker build -t "$image" "$here"
src=$root
if command -v cygpath >/dev/null 2>&1; then
	src=$(cygpath -w "$root")
fi
MSYS_NO_PATHCONV=1 docker run --rm \
	-v "$src:/src" \
	-v finallyshell-rdpcore-cargo:/usr/local/cargo/registry \
	-v finallyshell-rdpcore-target:/target \
	-e CARGO_TARGET_DIR=/target \
	-e CARGO_TERM_COLOR=never \
	-w /src \
	"$image" sh native/rdpcore/build.sh "$@"
