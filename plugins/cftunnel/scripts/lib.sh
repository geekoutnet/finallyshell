# Shared by the Cloudflare Tunnel plugin's scripts, which main.js runs
# with this file in front of them. Each tunnel is an instance of one
# systemd template unit, cftunnel@<name>.service, and keeps its settings,
# its token among them, in /etc/cftunnel/<name>.env (mode 600), so that
# any number of tunnels run side by side. The paths can be moved for the
# tests: CFT_DIR, CFT_BIN, CFT_UNIT.
export LC_ALL=C
DIR=${CFT_DIR:-/etc/cftunnel}
BIN=${CFT_BIN:-/usr/local/bin/cloudflared}
TPL=${CFT_UNIT:-/etc/systemd/system/cftunnel@.service}

have() { command -v "$1" >/dev/null 2>&1; }

# say prints its Chinese or its English text, as main.js's L says.
say() {
	if [ "${L:-en}" = zh ]; then printf '%s\n' "$1"; else printf '%s\n' "$2"; fi
}

# fail CODE ZH EN says why on stderr and exits with CODE.
fail() {
	code=$1
	shift
	say "$@" >&2
	exit "$code"
}

# put FILE MODE writes stdin to FILE atomically, with MODE.
put() {
	mkdir -p "$(dirname "$1")" && (umask 077 && cat > "$1.fstmp") && chmod "$2" "$1.fstmp" && mv -f "$1.fstmp" "$1" || {
		rm -f "$1.fstmp"
		return 1
	}
}

# fetch URL prints what URL answers, within a few seconds.
fetch() {
	if have curl; then
		curl -fsS -m "${2:-3}" "$1" 2>/dev/null
	elif have wget; then
		wget -qO- -T "${2:-3}" "$1" 2>/dev/null
	else
		return 1
	fi
}

# cloudflared is the binary the units run: this plugin's, else the
# system's (a package's /usr/bin/cloudflared).
cloudflared_path() {
	if [ -x "$BIN" ]; then
		printf '%s\n' "$BIN"
	else
		command -v cloudflared 2>/dev/null
	fi
}

# ensure_unit writes the template unit for the binary there is, and has
# systemd read it again when it changed.
ensure_unit() {
	bin=$(cloudflared_path)
	[ -n "$bin" ] || fail 5 "服务器没有安装 cloudflared，请先安装" "cloudflared is not installed: install it first"
	want="[Unit]
Description=Cloudflare Tunnel %i (Finallyshell)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=$DIR/%i.env
ExecStart=$bin --no-autoupdate tunnel \$CFT_RUN
Restart=on-failure
RestartSec=5s
TimeoutStartSec=0

[Install]
WantedBy=multi-user.target"
	if [ "$(cat "$TPL" 2>/dev/null)" != "$want" ]; then
		printf '%s\n' "$want" | put "$TPL" 644 || fail 6 "无法写入 $TPL" "Cannot write $TPL"
		systemctl daemon-reload
	fi
}

# envval FILE KEY prints KEY's value in an env file.
envval() { sed -n "s/^$2=//p" "$1" 2>/dev/null | head -n 1; }

# show UNIT PROP prints a property of a unit (older systemd has no --value).
show() { systemctl show -p "$2" "$1" 2>/dev/null | sed -n "s/^$2=//p" | head -n 1; }

# waitactive UNIT waits a few seconds for UNIT to stay up; when it does
# not, it prints the end of its log and fails.
waitactive() {
	n=0
	while [ $n -lt "${WAIT:-4}" ]; do
		sleep 1
		n=$((n + 1))
		systemctl is-active --quiet "$1" || break
	done
	if ! systemctl is-active --quiet "$1"; then
		journalctl -u "$1" -n 15 --no-pager -o cat 2>/dev/null
		fail 4 "$1 未能启动，上面是它最后的日志" "$1 did not start: its last log lines are above"
	fi
}

# waitready UNIT ENVFILE waits up to READY seconds for a tunnel of this
# plugin to hold a connection to Cloudflare's edge, as its metrics say.
# cloudflared keeps retrying a token Cloudflare refuses rather than exit,
# so running is not enough: when none comes, it prints the errors of its
# log and fails, leaving it running to be fixed or deleted.
waitready() {
	waitactive "$1"
	m=$(envval "$2" TUNNEL_METRICS)
	[ -n "$m" ] || return 0
	have curl || have wget || return 0
	n=0
	while [ $n -lt "${READY:-25}" ]; do
		c=$(fetch "http://$m/ready" | sed -n 's/.*"readyConnections":\([0-9]*\).*/\1/p')
		if [ -n "$c" ] && [ "$c" -gt 0 ]; then
			say "已连接 Cloudflare（$c 个连接）" "Connected to Cloudflare ($c connections)"
			return 0
		fi
		systemctl is-active --quiet "$1" || break
		sleep 1
		n=$((n + 1))
	done
	journalctl -u "$1" -n 200 --no-pager -o cat 2>/dev/null | grep -E ' ERR |level=error' | tail -n 6
	fail 8 "$1 已运行，但没有连上 Cloudflare：检查上面的错误（令牌错误、网络屏蔽 7844 端口时可换 http2 协议），或运行网络诊断" \
		"$1 runs but has not connected to Cloudflare: see the errors above (a wrong token; with port 7844 blocked, try http2), or run Diagnose"
}
