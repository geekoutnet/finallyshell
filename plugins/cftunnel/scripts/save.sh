#!/bin/sh
# save: writes tunnel NAME's env file and starts or enables it.
#   MODE      token | quick
#   TOKEN     the tunnel's token (token); KEEP=1 keeps the one there
#   ADOPT     a system unit (cloudflared.service) whose token to take; it
#             is stopped and disabled once this tunnel runs
#   URL       the local service of a quick tunnel
#   PROTO EDGE LEVEL REGION   cloudflared's options, empty for its default
#   PORT      the metrics port, on 127.0.0.1
#   TID ACC   the tunnel's ID and account, from its token
#   NEW=1     refuses a NAME that is there
#   AUTOSTART=1 runs it at boot; START=1 (re)starts it now
f="$DIR/$NAME.env"
unit="cftunnel@$NAME.service"
if [ "$NEW" = 1 ] && [ -e "$f" ]; then
	fail 3 "已有名为 $NAME 的隧道" "A tunnel named $NAME is there already"
fi
[ "$NEW" = 1 ] || [ -e "$f" ] || fail 3 "没有名为 $NAME 的隧道" "There is no tunnel named $NAME"

if [ -n "$ADOPT" ]; then
	TOKEN=$(show "$ADOPT" ExecStart | tr ' ' '\n' | awk 'p { print; exit } /^--token=/ { sub(/^--token=/, ""); print; exit } $0 == "--token" { p = 1 }')
	[ -n "$TOKEN" ] || fail 7 "$ADOPT 的启动命令里没有 --token，无法接管" "$ADOPT does not run with --token: it cannot be taken over"
fi
if [ "$MODE" = token ] && [ "$KEEP" = 1 ]; then
	TOKEN=$(envval "$f" TUNNEL_TOKEN)
fi
if [ "$MODE" = token ]; then
	case $TOKEN in
	'' | *[!A-Za-z0-9+/=_-]*) fail 7 "令牌无效" "The token is not valid" ;;
	esac
fi
created=$(envval "$f" CFT_CREATED)
[ -n "$created" ] || created=$(date -u +%Y-%m-%dT%H:%M:%SZ)

mkdir -p "$DIR" && chmod 700 "$DIR" || fail 6 "无法创建 $DIR" "Cannot make $DIR"
{
	echo "# Cloudflare Tunnel $NAME, managed by Finallyshell"
	echo "CFT_MODE=$MODE"
	echo "CFT_CREATED=$created"
	if [ "$MODE" = token ]; then
		echo "CFT_RUN=run"
		echo "CFT_TUNNEL_ID=$TID"
		echo "CFT_ACCOUNT=$ACC"
		echo "TUNNEL_TOKEN=$TOKEN"
	else
		echo "CFT_RUN="
		echo "TUNNEL_URL=$URL"
	fi
	echo "TUNNEL_METRICS=127.0.0.1:$PORT"
	[ -n "$PROTO" ] && echo "TUNNEL_TRANSPORT_PROTOCOL=$PROTO"
	[ -n "$EDGE" ] && echo "TUNNEL_EDGE_IP_VERSION=$EDGE"
	[ -n "$LEVEL" ] && echo "TUNNEL_LOGLEVEL=$LEVEL"
	[ -n "$REGION" ] && echo "TUNNEL_REGION=$REGION"
	:
} | put "$f" 600 || fail 6 "无法写入 $f" "Cannot write $f"
ensure_unit

if [ "$AUTOSTART" = 1 ]; then
	systemctl enable "$unit" >/dev/null 2>&1 || say "无法设为开机自启" "Could not make it run at boot"
else
	systemctl disable "$unit" >/dev/null 2>&1
fi
if [ "$START" = 1 ]; then
	systemctl reset-failed "$unit" >/dev/null 2>&1
	systemctl restart "$unit" || fail 4 "$unit 未能启动" "$unit did not start"
	waitready "$unit" "$f"
fi
if [ -n "$ADOPT" ]; then
	systemctl disable --now "$ADOPT" >/dev/null 2>&1
	say "已停止并禁用原来的 $ADOPT" "Stopped and disabled $ADOPT"
fi
exit 0
