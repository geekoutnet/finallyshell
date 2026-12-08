#!/bin/sh
# diag: what a tunnel needs from the network, checked from the server:
# the names of Cloudflare's edge, TCP 7844 to it, its API over HTTPS, the
# clock, and the download mirrors (MIRRORS). Works with what the system
# has: curl or wget, getent or nslookup, curl or nc.
mark() { if [ "$1" = 0 ]; then say "  ✓ $2" "  ✓ $3"; else say "  ✗ $2" "  ✗ $3"; fi; }

say "== 系统 ==" "== System =="
say "  $(uname -m)，服务管理：$INIT" "  $(uname -m), services: $INIT"
bin=$(cloudflared_path)
if [ -n "$bin" ]; then "$bin" --version 2>/dev/null | head -n 1 | sed 's/^/  /'; else say "  未安装 cloudflared" "  cloudflared is not installed"; fi

resolve() {
	if have getent; then
		getent ahosts "$1" 2>/dev/null | awk 'NR == 1 { print $1 }'
	elif have nslookup; then
		nslookup "$1" 2>/dev/null | awk '/^Name:/ { n = 1; next } n && /^Address/ { sub(/^Address[^:]*:[ \t]*/, ""); print; exit }'
	fi
}

say "== 域名解析 ==" "== Name lookups =="
for h in region1.v2.argotunnel.com region2.v2.argotunnel.com api.cloudflare.com; do
	addr=$(resolve "$h")
	if [ -n "$addr" ]; then mark 0 "$h → $addr" "$h → $addr"; else mark 1 "$h 解析失败" "$h does not resolve"; fi
done

tcp() {
	if have curl; then
		curl -sv --connect-timeout 5 -m 6 "telnet://$1:$2" </dev/null 2>&1 | grep -q 'Connected to'
	elif have nc; then
		nc -w 5 "$1" "$2" </dev/null >/dev/null 2>&1
	else
		return 2
	fi
}

say "== 边缘节点 TCP 7844（http2 协议用）==" "== Edge TCP 7844 (for http2) =="
for h in region1.v2.argotunnel.com region2.v2.argotunnel.com; do
	tcp "$h" 7844
	case $? in
	0) mark 0 "$h:7844 可连接" "$h:7844 connects" ;;
	2) say "  没有 curl 或 nc，跳过" "  no curl or nc, skipped"; break ;;
	*) mark 1 "$h:7844 连不上" "$h:7844 does not connect" ;;
	esac
done
say "  QUIC 协议走 UDP 7844，无法在这里测试；隧道连不上时可在“编辑”里改用 http2" \
	"  QUIC uses UDP 7844, which cannot be tested here: when a tunnel cannot connect, switch it to http2 under Edit"

say "== Cloudflare API ==" "== Cloudflare API =="
if have curl; then
	code=$(curl -s -o /dev/null -m 8 -w '%{http_code}' https://api.cloudflare.com/client/v4/ 2>/dev/null)
else
	# wget fails on the API's 400 but says so only after reaching it.
	code=$(wget -q -T 8 -O /dev/null https://api.cloudflare.com/client/v4/ 2>&1 | grep -o '[0-9][0-9][0-9]' | head -n 1)
	[ -z "$code" ] && wget -q -T 8 -O /dev/null https://api.cloudflare.com/cdn-cgi/trace 2>/dev/null && code=200
fi
case $code in
'' | 000) mark 1 "api.cloudflare.com 无法访问" "api.cloudflare.com cannot be reached" ;;
*) mark 0 "api.cloudflare.com 可访问（HTTP $code）" "api.cloudflare.com answers (HTTP $code)" ;;
esac

say "== 时间 ==" "== Clock =="
say "  服务器 UTC 时间：$(date -u '+%Y-%m-%d %H:%M:%S')（相差过大会导致 TLS 失败）" \
	"  The server's UTC time: $(date -u '+%Y-%m-%d %H:%M:%S') (far off, TLS fails)"

say "== 下载镜像 ==" "== Download mirrors =="
for m in $MIRRORS; do
	s=$(date +%s)
	if fetch "$m/latest/" 8 >/dev/null; then
		mark 0 "$m  $(($(date +%s) - s)) 秒内" "$m  within $(($(date +%s) - s)) s"
	else
		mark 1 "$m  不可用" "$m  unavailable"
	fi
done
exit 0
