#!/bin/sh
# Double-clicked in Finallyshell's disk image: it lets macOS open the app,
# which it blocks ("can't be verified") as the app is not notarized yet. It
# copies the app from this image into Applications if it is not there,
# removes the quarantine attribute (xattr -dr com.apple.quarantine) and
# opens it. macOS blocks this script once too: open System Settings ›
# Privacy & Security and click "Open Anyway", then double-click it again.
# Without that step, install with the one-line command of the release
# notes, which needs none.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
say() { printf '%s\n' "$*"; }
done_() {
	say ""
	say "$*"
	say "You can close this window. / 可以关闭这个窗口了。"
	exit "${status:-0}"
}

app=
if [ -n "${FINALLYSHELL_APP_DIR:-}" ]; then set -- "$FINALLYSHELL_APP_DIR"; else set -- /Applications "$HOME/Applications"; fi
for candidate in "$@"; do
	if [ -d "$candidate/Finallyshell.app" ]; then
		app=$candidate/Finallyshell.app
		break
	fi
done

if [ -z "$app" ]; then
	[ -d "$here/Finallyshell.app" ] || { status=1; done_ "Finallyshell.app is not installed, nor next to this script. / 没找到 Finallyshell.app。"; }
	if [ -n "${FINALLYSHELL_APP_DIR:-}" ]; then
		dir=$FINALLYSHELL_APP_DIR
		mkdir -p "$dir" || { status=1; done_ "Cannot create $dir. / 无法创建 $dir。"; }
	else
		dir=/Applications
		[ -w "$dir" ] || { dir=$HOME/Applications; mkdir -p "$dir"; }
	fi
	say "Copying Finallyshell.app to $dir… / 正在复制到 $dir…"
	ditto "$here/Finallyshell.app" "$dir/Finallyshell.app" || { status=1; done_ "The copy failed. / 复制失败。"; }
	app=$dir/Finallyshell.app
fi

xattr -dr com.apple.quarantine "$app" 2>/dev/null || true
if xattr -r "$app" 2>/dev/null | grep -q com.apple.quarantine; then
	status=1
	done_ "Could not clear $app: run in Terminal: xattr -dr com.apple.quarantine \"$app\" / 无法处理，请在终端运行上面的命令。"
fi
[ -n "${FINALLYSHELL_NO_OPEN:-}" ] || open "$app"
done_ "Finallyshell can open now: $app / 已解除限制，可以直接打开了：$app"
