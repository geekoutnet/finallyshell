#!/bin/sh
# ctl: does OP (start, stop, restart, enable, disable) to UNIT, one of
# this plugin's tunnels or a cloudflared service of the system.
case $OP in
start | restart)
	systemctl reset-failed "$UNIT" >/dev/null 2>&1
	systemctl "$OP" "$UNIT" || fail 4 "$UNIT 未能启动" "$UNIT did not start"
	case $UNIT in
	cftunnel@*) waitready "$UNIT" "$DIR/$(printf '%s' "$UNIT" | sed 's/^cftunnel@//; s/\.service$//').env" ;;
	*) waitactive "$UNIT" ;;
	esac
	;;
stop)
	systemctl stop "$UNIT" || fail 4 "$UNIT 未能停止" "$UNIT did not stop"
	;;
enable | disable)
	systemctl "$OP" "$UNIT" >/dev/null 2>&1 || fail 4 "无法更改 $UNIT 的开机自启" "Could not change whether $UNIT runs at boot"
	;;
*)
	fail 2 "未知操作 $OP" "Unknown operation $OP"
	;;
esac
exit 0
