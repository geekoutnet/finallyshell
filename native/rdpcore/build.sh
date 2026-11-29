#!/bin/sh
# Builds libfinallyrdp, the built-in Remote Desktop client's library, for
# the platforms the app is built for, with cargo-zigbuild: no Apple SDK,
# Xcode or Windows toolchain. Each goes into resources/<goos>-<goarch>/,
# where `mygo build` ships it inside the app, signed with it, and where
# `go run` and `go test` find it (internal/rdpnative.LibraryPath).
#
#   native/rdpcore/build.sh                 all five platforms
#   native/rdpcore/build.sh linux/amd64     some of them
#
# It needs Rust (rustup), Zig and cargo-zigbuild, and mingw-w64's dlltool
# for Windows: native/rdpcore/Dockerfile has them, and docker.sh runs this
# script in it. It also writes resources/THIRD_PARTY_LICENSES_RDP.txt, the
# licenses of the Rust crates the library is made of.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
targets=${*:-"darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64"}

# The library's C functions, which the linker keeps and exports: without
# the list, Zig's Mach-O linker exports every symbol and strips no code.
exports=$(mktemp)
grep -o 'extern "C" fn frdp_[a-z0-9_]*' "$here/src/lib.rs" | sed 's/.* fn /_/' >"$exports"
trap 'rm -f "$exports"' EXIT

mac="-C link-arg=-Wl,-dead_strip -C link-arg=-Wl,-exported_symbols_list,$exports -C link-arg=-Wl,-install_name,@rpath/libfinallyrdp.dylib"
export CARGO_TARGET_AARCH64_APPLE_DARWIN_RUSTFLAGS="$mac"
export CARGO_TARGET_X86_64_APPLE_DARWIN_RUSTFLAGS="$mac"
# The macOS the app runs on, as MyGo's LSMinimumSystemVersion: without it
# the library would need the newest one.
export MACOSX_DEPLOYMENT_TARGET=12.0
export CARGO_TARGET_X86_64_PC_WINDOWS_GNU_RUSTFLAGS="-C link-arg=-Wl,--gc-sections -C link-arg=-s"

for t in $targets; do
	case $t in
	darwin/arm64) rust=aarch64-apple-darwin zig=aarch64-apple-darwin file=libfinallyrdp.dylib ;;
	darwin/amd64) rust=x86_64-apple-darwin zig=x86_64-apple-darwin file=libfinallyrdp.dylib ;;
	linux/amd64) rust=x86_64-unknown-linux-gnu zig=x86_64-unknown-linux-gnu.2.28 file=libfinallyrdp.so ;;
	linux/arm64) rust=aarch64-unknown-linux-gnu zig=aarch64-unknown-linux-gnu.2.28 file=libfinallyrdp.so ;;
	windows/amd64) rust=x86_64-pc-windows-gnu zig=x86_64-pc-windows-gnu file=finallyrdp.dll ;;
	*)
		echo "build.sh: no target $t" >&2
		exit 2
		;;
	esac
	echo "== $t"
	cargo zigbuild --release --locked --manifest-path "$here/Cargo.toml" --target "$zig"
	dir="$root/resources/${t%/*}-${t#*/}"
	mkdir -p "$dir"
	cp "${CARGO_TARGET_DIR:-$here/target}/$rust/release/$file" "$dir/$file"
	ls -l "$dir/$file"
done

"$here/licenses.sh" >"$root/resources/THIRD_PARTY_LICENSES_RDP.txt"
