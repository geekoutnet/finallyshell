#!/bin/sh
# Installs or updates Finallyshell on macOS, in one line:
#
#   curl -fsSL https://gh-raw.966788.xyz/finallyshell-release/latest/install-mac.sh | sh
#
# It downloads the latest release's disk image for this Mac (Apple silicon
# or Intel) through the same mirrors the app's updater uses, GitHub last,
# checks it against the release's SHA256SUMS and copies the app into
# /Applications (~/Applications when that is not writable). Files curl
# downloads carry no quarantine attribute, so macOS opens the app without
# "can't be verified" and nothing needs xattr. Run it again to update.
#
# FINALLYSHELL_MIRROR=<url> uses that mirror alone; FINALLYSHELL_INSTALL_DIR
# installs elsewhere; FINALLYSHELL_NO_OPEN=1 does not open the app.
set -eu

# The mirrors of updates.go's updateMirrors, in its order (a test checks).
mirrors="
https://gh-raw.966788.xyz/finallyshell-release
https://gh-raw.988669.xyz/finallyshell-release
https://mirrors.966788.xyz/finallyshell-release
https://mirrors.988669.xyz/finallyshell-release
https://gh-raw.s03.qzz.io/finallyshell-release
https://gh-raw.s04.qzz.io/finallyshell-release
https://gh-raw.s05.qzz.io/finallyshell-release
https://gh-raw.s06.qzz.io/finallyshell-release
https://gh-raw.s07.qzz.io/finallyshell-release
"
github=https://github.com/geekoutnet/finallyshell/releases

say() { printf '%s\n' "$*"; }
fail() { printf 'Finallyshell: %s\n' "$*" >&2; exit 1; }

[ "$(uname -s)" = Darwin ] || fail "this installs the macOS app. On Linux use install.sh of the release. / 这个脚本只用于 macOS。"

# Apple silicon even when this shell runs under Rosetta.
if [ "$(sysctl -n hw.optional.arm64 2>/dev/null || echo 0)" = 1 ]; then arch=arm64; else arch=amd64; fi

work=$(mktemp -d "${TMPDIR:-/tmp}/finallyshell-install.XXXXXX")
mount=
cleanup() {
	if [ -n "$mount" ]; then hdiutil detach -quiet "$mount" 2>/dev/null || hdiutil detach -quiet -force "$mount" 2>/dev/null || true; fi
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

get() { curl -fsSL --retry 2 --connect-timeout 10 "$@"; }

# The checksums say the latest version: the image's name holds it. The
# image then comes from that version's folder, so that a release published
# meanwhile cannot mix two.
version='' base=''
for m in ${FINALLYSHELL_MIRROR:-$mirrors} github; do
	case $m in
		github) sums=$github/latest/download/SHA256SUMS ;;
		*) sums=$m/latest/SHA256SUMS ;;
	esac
	get --max-time 30 -o "$work/SHA256SUMS" "$sums" 2>/dev/null || continue
	version=$(awk -v suffix="-$arch.dmg" '{ f = $2; sub(/^\*/, "", f) }
		f ~ /^finallyshell-/ && substr(f, length(f) - length(suffix) + 1) == suffix {
			print substr(f, 14, length(f) - 13 - length(suffix)); exit }' "$work/SHA256SUMS")
	[ -n "$version" ] || continue
	case $m in
		github) base=$github/download/v$version ;;
		*) base=$m/v$version ;;
	esac
	break
done
[ -n "$version" ] || fail "no mirror answered, nor GitHub. Check the network or the proxy, and try again. / 所有镜像和 GitHub 都连不上，检查网络或代理后重试。"
dmg=finallyshell-$version-$arch.dmg
say "Finallyshell $version ($arch) / 正在下载 $base/$dmg"
get --progress-bar -o "$work/$dmg" "$base/$dmg" || fail "the download failed. / 下载失败。"

# "<hash>  <name>", or "<hash> *<name>" as sha256sum -b writes it.
want=$(awk -v name="$dmg" '{ f = $2; sub(/^\*/, "", f) } f == name { print $1; exit }' "$work/SHA256SUMS")
have=$(shasum -a 256 "$work/$dmg" | cut -c1-64)
[ -n "$want" ] && [ "$want" = "$have" ] || fail "$dmg does not match SHA256SUMS: not installed. / 校验失败，未安装。"

mkdir "$work/mount"
hdiutil attach -quiet -nobrowse -readonly -noautoopen -mountpoint "$work/mount" "$work/$dmg" || fail "cannot open $dmg. / 无法打开安装镜像。"
mount=$work/mount
[ -x "$mount/Finallyshell.app/Contents/MacOS/Finallyshell" ] || fail "$dmg holds no Finallyshell.app."

# Where: as asked; else where it is, else /Applications, ~/Applications
# when that is not writable (no sudo: this runs through a pipe).
if [ -n "${FINALLYSHELL_INSTALL_DIR:-}" ]; then
	dir=$FINALLYSHELL_INSTALL_DIR
	mkdir -p "$dir" || fail "cannot create $dir."
elif [ -w /Applications ] && { [ ! -e /Applications/Finallyshell.app ] || [ -w /Applications/Finallyshell.app ]; }; then
	dir=/Applications
else
	dir=$HOME/Applications
	mkdir -p "$dir"
	[ -e /Applications/Finallyshell.app ] && say "/Applications is not writable: installing in $dir. / /Applications 没有写权限，改装到 $dir。"
fi
[ -w "$dir" ] || fail "$dir is not writable. / $dir 没有写权限。"
app=$dir/Finallyshell.app

# A running copy quits first, as an update does: its window is asked, never
# killed, and the install waits for it.
if pgrep -f "$app/Contents/MacOS/Finallyshell" >/dev/null 2>&1; then
	say "Quitting Finallyshell to replace it. / 正在退出运行中的 Finallyshell。"
	osascript -e 'tell application id "dev.finallyshell.app" to quit' >/dev/null 2>&1 || true
	i=0
	while pgrep -f "$app/Contents/MacOS/Finallyshell" >/dev/null 2>&1; do
		i=$((i + 1))
		[ $i -le 30 ] || fail "Finallyshell is still running: quit it, then run this again. / Finallyshell 仍在运行，退出后重新运行本命令。"
		sleep 1
	done
fi

# Copied next to it, then swapped in: a failed copy leaves the old one.
staged=$dir/.Finallyshell.app.installing
rm -rf "$staged"
ditto "$mount/Finallyshell.app" "$staged" || { rm -rf "$staged"; fail "the copy into $dir failed. / 复制到 $dir 失败。"; }
xattr -dr com.apple.quarantine "$staged" 2>/dev/null || true
if [ -e "$app" ]; then
	rm -rf "$app.old"
	mv "$app" "$app.old"
fi
mv "$staged" "$app"
rm -rf "$app.old"
say "Installed $app / 已安装到 $app"

if [ -z "${FINALLYSHELL_NO_OPEN:-}" ]; then open "$app"; fi
