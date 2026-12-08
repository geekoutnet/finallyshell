#!/bin/sh
# diag: what a tunnel needs from the network, checked from the server:
# the names of Cloudflare's edge, TCP 7844 to it, its API over HTTPS, the
# clock, and how fast each download mirror (MIRRORS) answers.
mark() { if [ "$1" = 0 ]; then say "  ✓ $2" "  ✓ $3"; else say "  ✗ $2" "  ✗ $3"; fi; }

say "== cloudflared ==" "== cloudflared =="
bin=$(cloudflared_path)
if [ -n "$bin" ]; then "$bin" --version 2>/dev/null | head -n 1 | sed 's/^/  /'; else say "  未安装" "  not installed"; fi

say "== 域名解析 ==" "== Name lookups =="
for h in region1.v2.argotunnel.com region2.v2.argotunnel.com api.cloudflare.com; do
	addr=$(getent ahosts "$h" 2>/dev/null | awk 'NR == 1 { print $1 }')
	if [ -n "$addr" ]; then mark 0 "$h → $addr" "$h → $addr"; else mark 1 "$h 解析失败" "$h does not resolve"; fi
done

say "== 边缘节点 TCP 7844（http2 协议用）==" "== Edge TCP 7844 (for http2) =="
if have curl; then
	for h in region1.v2.argotunnel.com region2.v2.argotunnel.com; do
		if curl -sv --connect-timeout 5 -m 6 "telnet://$h:7844" </dev/null 2>&1 | grep -q 'Connected to'; then
			mark 0 "$h:7844 可连接" "$h:7844 connects"
		else
			mark 1 "$h:7844 连不上" "$h:7844 does not connect"
		fi
	done
	say "  QUIC 协议走 UDP 7844，无法在这里测试；隧道连不上时可在“编辑”里改用 http2" \
		"  QUIC uses UDP 7844, which cannot be tested here: when a tunnel cannot connect, switch it to http2 under Edit"
else
	say "  没有 curl，跳过" "  no curl, skipped"
fi

say "== Cloudflare API ==" "== Cloudflare API =="
code=$(curl -s -o /dev/null -m 8 -w '%{http_code}' https://api.cloudflare.com/client/v4/ 2>/dev/null)
case $code in
'' | 000) mark 1 "api.cloudflare.com 无法访问" "api.cloudflare.com cannot be reached" ;;
*) mark 0 "api.cloudflare.com 可访问（HTTP $code）" "api.cloudflare.com answers (HTTP $code)" ;;
esac

say "== 时间 ==" "== Clock =="
say "  服务器 UTC 时间：$(date -u '+%Y-%m-%d %H:%M:%S')（相差过大会导致 TLS 失败）" \
	"  The server's UTC time: $(date -u '+%Y-%m-%d %H:%M:%S') (far off, TLS fails)"

say "== 下载镜像 ==" "== Download mirrors =="
for m in $MIRRORS; do
	t=$(curl -s -o /dev/null -m 8 -w '%{http_code} %{time_total}' "$m/latest/" 2>/dev/null)
	case $t in
	200\ *) mark 0 "$m  ${t#* }s" "$m  ${t#* }s" ;;
	*) mark 1 "$m  不可用" "$m  unavailable" ;;
	esac
done
exit 0
