#!/bin/sh
# install: downloads cloudflared VERSION's ASSET from the first of URLS
# (the mirrors, GitHub last) that gives a file matching SHA (when known)
# and running as that version, and puts it at $BIN. Tunnels running are
# restarted on it when RESTART=1.
work=$(mktemp -d 2>/dev/null || mktemp -d -t cftunnel)
trap 'rm -rf "$work"' EXIT
trap 'exit 1' HUP INT TERM

download() {
	if have curl; then
		curl -fL --connect-timeout 10 --retry 1 -sS -o "$2" "$1"
	elif have wget; then
		wget -q -T 20 -t 2 -O "$2" "$1"
	else
		fail 2 "服务器上没有 curl 或 wget，无法下载" "There is neither curl nor wget to download with"
	fi
}

sha256() {
	if have sha256sum; then
		sha256sum "$1" | awk '{print $1}'
	elif have shasum; then
		shasum -a 256 "$1" | awk '{print $1}'
	elif have openssl; then
		openssl dgst -sha256 "$1" | awk '{print $NF}'
	fi
}

ok=0
for url in $URLS; do
	say "下载 $url" "Downloading $url"
	rm -f "$work/cloudflared"
	if ! download "$url" "$work/cloudflared"; then
		say "  失败，换下一个地址" "  failed, trying the next one"
		continue
	fi
	if [ -n "$SHA" ]; then
		got=$(sha256 "$work/cloudflared")
		if [ -n "$got" ] && [ "$got" != "$SHA" ]; then
			say "  SHA256 不符（$got），换下一个地址" "  wrong SHA256 ($got), trying the next one"
			continue
		fi
		[ -n "$got" ] && say "  SHA256 校验通过" "  SHA256 matches"
	fi
	chmod 755 "$work/cloudflared"
	got=$("$work/cloudflared" --version 2>/dev/null | head -n 1)
	case $got in
	*" $VERSION"*) ok=1; break ;;
	esac
	say "  不是 cloudflared $VERSION（$got），换下一个地址" "  not cloudflared $VERSION ($got), trying the next one"
done
[ $ok = 1 ] || fail 3 "所有下载地址都失败了" "Every download address failed"

mkdir -p "$(dirname "$BIN")" &&
	cp "$work/cloudflared" "$BIN.fsnew" && chmod 755 "$BIN.fsnew" && mv -f "$BIN.fsnew" "$BIN" ||
	{ rm -f "$BIN.fsnew"; fail 6 "无法写入 $BIN" "Cannot write $BIN"; }
say "已安装 $("$BIN" --version 2>/dev/null | head -n 1) → $BIN" "Installed $("$BIN" --version 2>/dev/null | head -n 1) at $BIN"

if [ "${SYSTEMD:-1}" = 1 ]; then
	ensure_unit
	if [ "$RESTART" = 1 ]; then
		for f in "$DIR"/*.env; do
			[ -f "$f" ] || continue
			unit="cftunnel@$(basename "$f" .env).service"
			if systemctl is-active --quiet "$unit"; then
				say "重启 $unit" "Restarting $unit"
				systemctl restart "$unit" || say "  重启失败" "  the restart failed"
			fi
		done
	fi
fi
exit 0
