#!/bin/sh
# uninstall: removes this plugin's cloudflared ($BIN) and what runs its
# tunnels, when no tunnel of it is left. A package's cloudflared stays.
for f in "$DIR"/*.env; do
	[ -f "$f" ] && fail 3 "还有隧道（$(basename "$f" .env)），请先删除所有隧道再卸载" "Tunnels are left ($(basename "$f" .env)): delete them all first"
done
[ -e "$BIN" ] || fail 4 "$BIN 不存在（系统包安装的 cloudflared 请用包管理器卸载）" "$BIN is not there (remove a package's cloudflared with the package manager)"
rm -f "$BIN" || fail 6 "无法删除 $BIN" "Cannot remove $BIN"
say "已删除 $BIN" "Removed $BIN"
if [ -f "$TPL" ]; then
	rm -f "$TPL"
	systemctl daemon-reload 2>/dev/null
	say "已删除 $TPL" "Removed $TPL"
fi
rm -f "$RUNNER" "$DIR/boot.sh"
rmdir "$DIR" "$LOGS" 2>/dev/null
exit 0
