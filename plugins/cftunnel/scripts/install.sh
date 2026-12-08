#!/bin/sh
# install: downloads cloudflared VERSION's ASSET from the first of URLS
# (the mirrors, GitHub last) that gives a file matching SHA (when known)
# and running as that version, and puts it at $BIN. Running tunnels are
# restarted on it when RESTART=1.
dest=$(dirname "$BIN")
mkdir -p "$dest" || fail 6 "无法创建 $dest" "Cannot make $dest"
# The download goes next to its place, not into /tmp, which is memory on
# routers: about 40 MB is needed there.
free=$(df -Pk "$dest" 2>/dev/null | awk 'NR == 2 { print $4 }')
if [ -n "$free" ] && [ "$free" -lt 51200 ]; then
	fail 9 "$dest 所在分区只剩 $((free / 1024)) MB，安装 cloudflared 至少需要 50 MB" \
		"The partition of $dest has $((free / 1024)) MB free: cloudflared needs 50 MB"
fi
dl="$dest/.cloudflared.fsdl"
trap 'rm -f "$dl"' EXIT
trap 'exit 1' HUP INT TERM

download() {
	# A mirror slower than 10 KB/s for 30 s gives way to the next one.
	if have curl; then
		curl -fL --connect-timeout 10 --speed-limit 10240 --speed-time 30 -sS -o "$2" "$1"
	elif have wget; then
		wget -q -T 30 -O "$2" "$1"
	else
		fail 2 "服务器上没有 curl 或 wget，无法下载（OpenWrt 可安装 wget-ssl 或 curl，Debian 可 apt install curl）" \
			"There is neither curl nor wget to download with (apt install curl, or opkg install curl)"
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
	rm -f "$dl"
	if ! download "$url" "$dl"; then
		say "  失败，换下一个地址" "  failed, trying the next one"
		continue
	fi
	if [ -n "$SHA" ]; then
		got=$(sha256 "$dl")
		if [ -n "$got" ] && [ "$got" != "$SHA" ]; then
			say "  SHA256 不符（$got），换下一个地址" "  wrong SHA256 ($got), trying the next one"
			continue
		fi
		[ -n "$got" ] && say "  SHA256 校验通过" "  SHA256 matches"
	fi
	chmod 755 "$dl"
	got=$("$dl" --version 2>/dev/null | head -n 1)
	case $got in
	*" $VERSION"*) ok=1; break ;;
	esac
	say "  不是 cloudflared $VERSION（$got），换下一个地址" "  not cloudflared $VERSION ($got), trying the next one"
done
[ $ok = 1 ] || fail 3 "所有下载地址都失败了" "Every download address failed"

mv -f "$dl" "$BIN" || fail 6 "无法写入 $BIN" "Cannot write $BIN"
say "已安装 $("$BIN" --version 2>/dev/null | head -n 1) → $BIN" "Installed $("$BIN" --version 2>/dev/null | head -n 1) at $BIN"

# The tunnels' services name the binary: write them again for this one.
for f in "$DIR"/*.env; do
	[ -f "$f" ] || continue
	name=$(basename "$f" .env)
	ensure_service "$name"
	if [ "$RESTART" = 1 ] && [ "$(state "$name")" = active ]; then
		say "重启隧道 $name" "Restarting the tunnel $name"
		svc "$name" restart || say "  重启失败" "  the restart failed"
	fi
done
exit 0
