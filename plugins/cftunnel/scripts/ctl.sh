#!/bin/sh
# ctl: does OP (start, stop, restart, enable, disable) to tunnel NAME of
# this plugin, or to UNIT, a cloudflared service of the system.
case $OP in
start | stop | restart | enable | disable) ;;
*) fail 2 "未知操作 $OP" "Unknown operation $OP" ;;
esac
if [ -n "$UNIT" ]; then
	case $OP in
	start | restart)
		sys_do "$UNIT" "$OP" || fail 4 "$UNIT 未能启动" "$UNIT did not start"
		;;
	*)
		sys_do "$UNIT" "$OP" || fail 4 "$UNIT 操作失败" "$UNIT: the operation failed"
		;;
	esac
	exit 0
fi
[ -f "$DIR/$NAME.env" ] || fail 3 "没有名为 $NAME 的隧道" "There is no tunnel named $NAME"
case $OP in
start | restart)
	ensure_service "$NAME"
	svc "$NAME" "$OP" || fail 4 "隧道 $NAME 未能启动" "The tunnel $NAME did not start"
	waitready "$NAME"
	;;
stop)
	svc "$NAME" stop || fail 4 "隧道 $NAME 未能停止" "The tunnel $NAME did not stop"
	;;
*)
	svc "$NAME" "$OP" || fail 4 "无法更改隧道 $NAME 的开机自启" "Could not change whether the tunnel $NAME runs at boot"
	;;
esac
exit 0
