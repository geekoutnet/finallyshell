#!/bin/sh
# delete: stops tunnel NAME, takes it out of boot and removes its env
# file and its token with it.
f="$DIR/$NAME.env"
[ -e "$f" ] || fail 3 "没有名为 $NAME 的隧道" "There is no tunnel named $NAME"
remove_service "$NAME"
if [ "$(state "$NAME")" = active ]; then
	fail 4 "隧道 $NAME 未能停止，没有删除" "The tunnel $NAME did not stop and was not deleted"
fi
rm -f "$f" || fail 6 "无法删除 $f" "Cannot remove $f"
say "已删除隧道 $NAME" "Deleted the tunnel $NAME"
exit 0
