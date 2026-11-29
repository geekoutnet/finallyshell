# The toolchain of native/rdpcore/build.sh: Rust, Zig and cargo-zigbuild,
# which build libfinallyrdp for macOS without an Apple SDK, and mingw-w64's
# dlltool for Windows. docker.sh builds and runs it.
FROM rust:1.94-bookworm
RUN apt-get update \
 && apt-get install -y --no-install-recommends python3-pip mingw-w64 file \
 && rm -rf /var/lib/apt/lists/*
# Zig 0.13 refuses the --fix-cortex-a53-843419 that rustc passes for
# aarch64 Linux; 0.17 takes it.
RUN pip3 install --break-system-packages ziglang==0.17.1 cargo-zigbuild==0.24.1
RUN rustup target add aarch64-apple-darwin x86_64-apple-darwin aarch64-unknown-linux-gnu x86_64-pc-windows-gnu
