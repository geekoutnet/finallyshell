#!/bin/sh
# delete: stops tunnel NAME, takes it out of boot and removes its env
# file and its token with it.
f="$DIR/$NAME.env"
unit="cftunnel@$NAME.service"
[ -e "$f" ] || fail 3 "没有名为 $NAME 的隧道" "There is no tunnel named $NAME"
systemctl disable --now "$unit" >/dev/null 2>&1
if systemctl is-active --quiet "$unit"; then
	fail 4 "$unit 未能停止，没有删除" "$unit did not stop and was not deleted"
fi
rm -f "$f" || fail 6 "无法删除 $f" "Cannot remove $f"
systemctl reset-failed "$unit" >/dev/null 2>&1
say "已删除隧道 $NAME" "Deleted the tunnel $NAME"
exit 0
