# Shared by the Cloudflare Tunnel plugin's scripts, which main.js runs
# with this file in front of them. Each tunnel keeps its settings, its
# token among them, in /etc/cftunnel/<name>.env (mode 600), and runs as a
# service of whatever the system has:
#   systemd  an instance of the template unit cftunnel@.service; logs in
#            the journal
#   procd    (OpenWrt) /etc/init.d/cftunnel-<name>, respawned by procd
#   openrc   (Alpine, Gentoo) /etc/init.d/cftunnel-<name>, kept up by
#            supervise-daemon
#   none     (containers, SysV) a loop started in the background, run at
#            boot from /etc/rc.local or cron's @reboot
# All but systemd run /etc/cftunnel/run.sh, and cloudflared keeps their
# logs in /var/log/cftunnel/<name>, rotated at 1 MB, 5 files kept.
# The paths can be moved for the tests: CFT_DIR, CFT_BIN, CFT_UNIT,
# CFT_INITD, CFT_LOGS, CFT_RUNS; CFT_INIT names the service manager.
export LC_ALL=C
DIR=${CFT_DIR:-/etc/cftunnel}
BIN=${CFT_BIN:-/usr/local/bin/cloudflared}
TPL=${CFT_UNIT:-/etc/systemd/system/cftunnel@.service}
INITD=${CFT_INITD:-/etc/init.d}
LOGS=${CFT_LOGS:-/var/log/cftunnel}
RUNS=${CFT_RUNS:-/var/run}
RUNNER=$DIR/run.sh
HOOK="# finallyshell cftunnel"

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

# fetch URL [SECONDS] prints what URL answers. OpenWrt's wget
# (uclient-fetch) takes -T but not -t.
fetch() {
	if have curl; then
		curl -fsS -m "${2:-3}" "$1" 2>/dev/null
	elif have wget; then
		wget -q -T "${2:-3}" -O - "$1" 2>/dev/null
	else
		return 1
	fi
}

# init_kind names the service manager: systemd, procd, openrc or none.
init_kind() {
	if [ -n "${CFT_INIT:-}" ]; then
		echo "$CFT_INIT"
	elif [ -d /run/systemd/system ] && have systemctl; then
		echo systemd
	elif [ -f /etc/rc.common ] && { [ -x /sbin/procd ] || have procd; }; then
		echo procd
	elif [ -x /sbin/openrc-run ] && have rc-service; then
		echo openrc
	else
		echo none
	fi
}
INIT=$(init_kind)

# cloudflared is the binary the tunnels run: this plugin's, else the
# system's (a package's /usr/bin/cloudflared).
cloudflared_path() {
	if [ -x "$BIN" ]; then
		printf '%s\n' "$BIN"
	else
		command -v cloudflared 2>/dev/null
	fi
}

need_bin() {
	bin=$(cloudflared_path)
	[ -n "$bin" ] || fail 5 "服务器没有安装 cloudflared，请先安装" "cloudflared is not installed: install it first"
}

# envval FILE KEY prints KEY's value in an env file.
envval() { sed -n "s/^$2=//p" "$1" 2>/dev/null | head -n 1; }

# show UNIT PROP prints a property of a systemd unit (older systemd has
# no --value).
show() { systemctl show -p "$2" "$1" 2>/dev/null | sed -n "s/^$2=//p" | head -n 1; }

# token_of_exec prints the --token of a command line on stdin.
token_of_exec() { tr ' ' '\n' | awk 'p { print; exit } /^--token=/ { sub(/^--token=/, ""); print; exit } $0 == "--token" { p = 1 }'; }

# ---- writing the services ----

# ensure_runner writes run.sh, which runs a tunnel with its settings.
# (sh has no local variables: its text is in rwant, not want.)
ensure_runner() {
	rwant="#!/bin/sh
# Runs Cloudflare Tunnel \$1 of Finallyshell: cloudflared with its settings.
set -a
. \"$DIR/\$1.env\"
set +a
mkdir -p \"$LOGS/\$1\"
exec \"$bin\" --no-autoupdate tunnel --metrics \"\$TUNNEL_METRICS\" --log-directory \"$LOGS/\$1\" \$CFT_RUN"
	if [ "$(cat "$RUNNER" 2>/dev/null)" != "$rwant" ]; then
		printf '%s\n' "$rwant" | put "$RUNNER" 700 || fail 6 "无法写入 $RUNNER" "Cannot write $RUNNER"
	fi
}

# ensure_service NAME writes what runs tunnel NAME on this system.
ensure_service() {
	need_bin
	case $INIT in
	systemd)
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
		return 0
		;;
	procd)
		want="#!/bin/sh /etc/rc.common
# Cloudflare Tunnel $1, managed by Finallyshell.
START=99
STOP=10
USE_PROCD=1

start_service() {
	procd_open_instance
	procd_set_param command /bin/sh $RUNNER $1
	procd_set_param respawn 3600 5 0
	procd_close_instance
}"
		;;
	openrc)
		want="#!/sbin/openrc-run
# Cloudflare Tunnel $1, managed by Finallyshell.
description=\"Cloudflare Tunnel $1 (Finallyshell)\"
supervisor=supervise-daemon
command=/bin/sh
command_args=\"$RUNNER $1\"
respawn_delay=5
respawn_max=0

depend() {
	need net
	after firewall
}"
		;;
	*)
		ensure_runner
		return 0
		;;
	esac
	ensure_runner
	initf="$INITD/cftunnel-$1"
	if [ "$(cat "$initf" 2>/dev/null)" != "$want" ]; then
		printf '%s\n' "$want" | put "$initf" 755 || fail 6 "无法写入 $initf" "Cannot write $initf"
	fi
}

# ---- running them ----

# tunnel_pid NAME prints the pid of tunnel NAME's cloudflared, found by
# the metrics address on its command line.
tunnel_pid() {
	m=$(envval "$DIR/$1.env" TUNNEL_METRICS)
	[ -n "$m" ] || return 1
	for d in /proc/[0-9]*; do
		c=$(tr '\0' ' ' < "$d/cmdline" 2>/dev/null) || continue
		case $c in
		*cloudflared" --no-autoupdate tunnel --metrics $m "*)
			echo "${d#/proc/}"
			return 0
			;;
		esac
	done
	return 1
}

# loop_pid NAME prints the pid of the loop running tunnel NAME (none).
loop_pid() {
	p=$(cat "$RUNS/cftunnel-$1.pid" 2>/dev/null)
	[ -n "$p" ] && kill -0 "$p" 2>/dev/null && echo "$p"
}

# start_loop NAME starts tunnel NAME in a loop that runs it again 5 s
# after it ends, apart from the session.
start_loop() {
	loop_pid "$1" >/dev/null && return 0
	mkdir -p "$RUNS"
	cmd="while :; do sh '$RUNNER' '$1'; sleep 5; done"
	if have setsid; then
		setsid sh -c "$cmd" >/dev/null 2>&1 </dev/null &
	else
		nohup sh -c "$cmd" >/dev/null 2>&1 </dev/null &
	fi
	echo $! > "$RUNS/cftunnel-$1.pid"
}

stop_loop() {
	p=$(loop_pid "$1")
	[ -n "$p" ] && kill "$p" 2>/dev/null
	rm -f "$RUNS/cftunnel-$1.pid"
	p=$(tunnel_pid "$1") && kill "$p" 2>/dev/null
	wait_gone "$1"
}

# wait_gone NAME waits for tunnel NAME's cloudflared to end, which takes
# up to its 30 s grace period for requests in flight, 15 s at most, then
# kills it. procd and OpenRC return from stop before it ends.
wait_gone() {
	n=0
	while [ $n -lt 15 ] && tunnel_pid "$1" >/dev/null; do
		sleep 1
		n=$((n + 1))
	done
	p=$(tunnel_pid "$1") && kill -9 "$p" 2>/dev/null
	return 0
}

# boot_hook adds the line that starts the tunnels marked to run at boot
# (none) to /etc/rc.local or root's crontab, or takes it out when none is
# marked.
boot_hook() {
	any=0
	for b in "$DIR"/*.boot; do [ -f "$b" ] && any=1; done
	rc=${CFT_RCLOCAL:-/etc/rc.local}
	line="sh $DIR/boot.sh >/dev/null 2>&1 & $HOOK"
	if [ $any = 1 ]; then
		printf '%s\n' "#!/bin/sh" "# Starts the Cloudflare Tunnels of Finallyshell that run at boot." \
			"for f in $DIR/*.boot; do" "	[ -f \"\$f\" ] || continue" "	n=\$(basename \"\$f\" .boot)" \
			"	setsid sh -c \"while :; do sh $RUNNER \$n; sleep 5; done\" >/dev/null 2>&1 </dev/null &" \
			"	echo \$! > $RUNS/cftunnel-\$n.pid" "done" | put "$DIR/boot.sh" 700
	fi
	if [ -f "$rc" ]; then
		grep -v "$HOOK" "$rc" > "$rc.fstmp"
		if [ $any = 1 ]; then
			# Before a last "exit 0".
			awk -v l="$line" '{ a[NR] = $0 } END { e = 0; for (i = NR; i > 0; i--) if (a[i] ~ /^[ \t]*exit 0/) { e = i; break }
				for (i = 1; i <= NR; i++) { if (i == e) print l; print a[i] } if (!e) print l }' "$rc.fstmp" > "$rc.fstmp2"
			mv -f "$rc.fstmp2" "$rc.fstmp"
		fi
		cat "$rc.fstmp" > "$rc" && rm -f "$rc.fstmp"
		chmod +x "$rc" 2>/dev/null
	elif have crontab; then
		old=$(crontab -l 2>/dev/null | grep -v "$HOOK")
		if [ $any = 1 ]; then
			printf '%s\n%s\n' "$old" "@reboot $line" | sed '/^$/d' | crontab -
		else
			printf '%s\n' "$old" | sed '/^$/d' | crontab -
		fi
	elif [ $any = 1 ]; then
		say "这个系统没有 /etc/rc.local 和 crontab，无法开机自启" "This system has neither /etc/rc.local nor crontab: tunnels cannot run at boot"
	fi
	[ $any = 1 ] || rm -f "$DIR/boot.sh"
	return 0
}

# wait_gone_if NAME OP waits for the old cloudflared after a stop.
wait_gone_if() { [ "$2" = stop ] && wait_gone "$1"; return 0; }

# svc NAME OP: start, stop, restart, enable or disable tunnel NAME.
svc() {
	if [ "$2" = restart ] && [ "$INIT" != systemd ]; then
		svc "$1" stop
		svc "$1" start
		return
	fi
	case $INIT in
	systemd)
		u="cftunnel@$1.service"
		case $2 in
		start | restart)
			systemctl reset-failed "$u" >/dev/null 2>&1
			systemctl "$2" "$u"
			;;
		stop) systemctl stop "$u" ;;
		*) systemctl "$2" "$u" >/dev/null 2>&1 ;;
		esac
		;;
	procd)
		"$INITD/cftunnel-$1" "$2" </dev/null >/dev/null 2>&1
		r=$?
		case $2 in stop | restart) wait_gone_if "$1" "$2" ;; esac
		return $r
		;;
	openrc)
		case $2 in
		enable) rc-update add "cftunnel-$1" default </dev/null >/dev/null 2>&1 ;;
		disable) rc-update del "cftunnel-$1" default </dev/null >/dev/null 2>&1 || true ;;
		*)
			rc-service "cftunnel-$1" "$2" </dev/null >/dev/null 2>&1
			r=$?
			wait_gone_if "$1" "$2"
			return $r
			;;
		esac
		;;
	*)
		case $2 in
		start) start_loop "$1" ;;
		stop) stop_loop "$1" ;;
		restart) stop_loop "$1" && start_loop "$1" ;;
		enable) touch "$DIR/$1.boot" && boot_hook ;;
		disable) rm -f "$DIR/$1.boot" && boot_hook ;;
		esac
		;;
	esac
}

# state NAME prints active, activating, failed or inactive.
state() {
	if [ "$INIT" = systemd ]; then
		s=$(systemctl is-active "cftunnel@$1.service" 2>/dev/null)
		echo "${s:-unknown}"
	elif tunnel_pid "$1" >/dev/null; then
		echo active
	elif [ "$INIT" = none ] && loop_pid "$1" >/dev/null; then
		echo activating
	else
		echo inactive
	fi
}

# enabled NAME prints enabled or disabled: whether it runs at boot.
enabled() {
	case $INIT in
	systemd)
		s=$(systemctl is-enabled "cftunnel@$1.service" 2>/dev/null)
		echo "${s:-disabled}"
		;;
	procd) if "$INITD/cftunnel-$1" enabled 2>/dev/null; then echo enabled; else echo disabled; fi ;;
	openrc) if rc-update show default 2>/dev/null | grep -qw "cftunnel-$1"; then echo enabled; else echo disabled; fi ;;
	*) if [ -f "$DIR/$1.boot" ]; then echo enabled; else echo disabled; fi ;;
	esac
}

# remove_service NAME stops tunnel NAME and removes what runs it.
remove_service() {
	svc "$1" stop
	svc "$1" disable
	case $INIT in
	systemd) systemctl reset-failed "cftunnel@$1.service" >/dev/null 2>&1 ;;
	procd | openrc) rm -f "$INITD/cftunnel-$1" ;;
	esac
	rm -rf "${LOGS:?}/$1"
}

# ---- logs ----

# plain turns cloudflared's JSON log lines into its console's form:
# time, level and message, then the error.
plain() {
	awk 'function f(k,   s) { if (match($0, "\"" k "\":\"[^\"]*\"")) return substr($0, RSTART + length(k) + 4, RLENGTH - length(k) - 5); return "" }
	/^\{/ { l = f("level"); v = (l == "debug") ? "DBG" : (l == "info") ? "INF" : (l == "warn") ? "WRN" : (l == "error") ? "ERR" : (l == "fatal") ? "FTL" : l
		e = f("error"); print f("time") " " v " " f("message") (e != "" ? " error=\"" e "\"" : ""); fflush(); next }
	{ print; fflush() }'
}

# logs NAME LINES prints the last LINES lines of tunnel NAME's log.
logs() {
	if [ "$INIT" = systemd ]; then
		journalctl -u "cftunnel@$1.service" -n "$2" --no-pager -o short-iso 2>&1
	elif [ -f "$LOGS/$1/cloudflared.log" ]; then
		tail -n "$2" "$LOGS/$1/cloudflared.log" | plain
	fi
}

# follow NAME SECONDS prints tunnel NAME's log as it comes, for SECONDS.
follow() {
	if [ "$INIT" = systemd ]; then
		set -- journalctl -u "cftunnel@$1.service" -f -n 0 --no-pager -o short-iso
	else
		mkdir -p "$LOGS/$1" && touch "$LOGS/$1/cloudflared.log"
		set -- tail -n 0 -f "$LOGS/$1/cloudflared.log"
	fi
	if have timeout; then
		timeout "$SECS" "$@" 2>&1 | plain
	else
		# No timeout (OpenWrt): stop the reader itself, by its pid, which
		# ends the pipe.
		pf="$RUNS/cftunnel-follow.$$"
		( "$@" 2>&1 & echo $! > "$pf"; wait ) | plain &
		w=$!
		sleep "$SECS"
		kill "$(cat "$pf" 2>/dev/null)" 2>/dev/null
		wait "$w" 2>/dev/null
		rm -f "$pf"
	fi
}

# ---- waiting ----

# waitactive NAME waits a few seconds for tunnel NAME to stay up; when it
# does not, it prints the end of its log and fails.
waitactive() {
	n=0
	while [ $n -lt "${WAIT:-4}" ]; do
		sleep 1
		n=$((n + 1))
		[ "$(state "$1")" = active ] || [ "$(state "$1")" = activating ] || break
	done
	s=$(state "$1")
	if [ "$s" != active ] && [ "$s" != activating ]; then
		last=$(logs "$1" 15)
		printf '%s\n' "$last"
		# A quick tunnel trycloudflare.com does not give: cloudflared says
		# why (429, too many requests) on its terminal only, before its log.
		if printf '%s\n' "$last" | tail -n 1 | grep -q 'Requesting new quick Tunnel'; then
			fail 4 "trycloudflare.com 没有分配快速隧道，cloudflared 已退出：多为短时间内请求过多被限流（429），过一段时间再启动；长期使用请改用令牌隧道" \
				"trycloudflare.com gave no quick tunnel and cloudflared ended: most often too many requests in a short time (429); start it again later, or use a token tunnel to keep"
		fi
		fail 4 "隧道 $1 未能启动，上面是它最后的日志" "The tunnel $1 did not start: its last log lines are above"
	fi
}

# waitready NAME waits up to READY seconds for tunnel NAME to hold a
# connection to Cloudflare's edge, as its metrics say. cloudflared keeps
# retrying a token Cloudflare refuses rather than exit, so running is not
# enough: when none comes, it prints the errors of its log and fails,
# leaving it running to be fixed or deleted.
waitready() {
	waitactive "$1"
	m=$(envval "$DIR/$1.env" TUNNEL_METRICS)
	[ -n "$m" ] || return 0
	have curl || have wget || return 0
	n=0
	while [ $n -lt "${READY:-30}" ]; do
		c=$(fetch "http://$m/ready" | sed -n 's/.*"readyConnections":\([0-9]*\).*/\1/p')
		if [ -n "$c" ] && [ "$c" -gt 0 ]; then
			say "已连接 Cloudflare（$c 个连接）" "Connected to Cloudflare ($c connections)"
			return 0
		fi
		# A first connection that fails ends cloudflared; its service
		# starts it again in 5 s: wait through that.
		sleep 1
		n=$((n + 1))
	done
	errs=$(logs "$1" 200 | grep -E ' ERR |level=error' | tail -n 6)
	# journald keeps what cloudflared says on its terminal, as this.
	if logs "$1" 200 | grep -q 'quick tunnel provisioning failed'; then
		logs "$1" 200 | grep 'quick tunnel provisioning failed' | tail -n 1
		fail 4 "trycloudflare.com 没有分配快速隧道：多为短时间内请求过多被限流（429），过一段时间再启动；长期使用请改用令牌隧道" \
			"trycloudflare.com gave no quick tunnel: most often too many requests in a short time (429); start it again later, or use a token tunnel to keep"
	fi
	running=0
	{ [ "$(state "$1")" = active ] || [ "$(state "$1")" = activating ]; } && running=1
	if [ -n "$errs" ]; then
		printf '%s\n' "$errs"
	fi
	# Cloudflare refusing the token: a failure, whatever network errors
	# come after it. Anything else (a network slow or blocking, Cloudflare
	# slow to name a quick tunnel) cloudflared goes on trying by itself.
	if logs "$1" 200 | grep -E ' ERR |level=error' | grep -qiE 'Failed to get tunnel|Unauthorized|tunnel secret|invalid token|credentials'; then
		fail 8 "隧道 $1 已运行，但 Cloudflare 拒绝了它的令牌：检查令牌是否正确、隧道是否已在控制台删除" \
			"The tunnel $1 runs, but Cloudflare refuses its token: check the token, and whether the tunnel was deleted in the dashboard"
	fi
	if [ $running = 1 ]; then
		if [ -n "$errs" ]; then
			say "隧道 $1 已运行，仍在重试连接 Cloudflare（上面是网络错误）：稍后刷新查看；一直连不上可运行网络诊断，或在“编辑”里改用 http2" \
				"The tunnel $1 runs and is still trying to reach Cloudflare (network errors above): refresh in a while; if it never connects, run Diagnose, or switch to http2 under Edit"
		else
			say "隧道 $1 已运行，仍在连接 Cloudflare（没有报错），稍后刷新查看状态" \
				"The tunnel $1 runs and is still connecting to Cloudflare (no errors): refresh in a while"
		fi
		return 0
	fi
	fail 8 "隧道 $1 没有连上 Cloudflare 就退出了：检查上面的错误，或运行网络诊断" \
		"The tunnel $1 ended without reaching Cloudflare: see the errors above, or run Diagnose"
}

# ---- services of the system ----

# sys_list prints "UNIT ACTIVE ENABLED TOKEN DESCRIPTION" for the
# cloudflared services not made by this plugin: `cloudflared service
# install`'s on systemd, the cloudflared package's on OpenWrt.
sys_list() {
	case $INIT in
	systemd)
		systemctl list-unit-files --type=service --no-legend 2>/dev/null | awk '{print $1}' | grep '^cloudflared' |
			grep -v '^cloudflared-update' | while IFS= read -r unit; do
			printf '%s\t%s\t%s\t%s\t%s\n' "$unit" "$(systemctl is-active "$unit" 2>/dev/null)" \
				"$(systemctl is-enabled "$unit" 2>/dev/null)" "$(show "$unit" ExecStart | token_of_exec)" "$(show "$unit" Description | tr '\t' ' ')"
		done
		;;
	procd)
		[ -x "$INITD/cloudflared" ] || return 0
		a=inactive
		"$INITD/cloudflared" running >/dev/null 2>&1 && a=active
		e=disabled
		"$INITD/cloudflared" enabled 2>/dev/null && e=enabled
		printf '%s\t%s\t%s\t%s\t%s\n' cloudflared "$a" "$e" "$(uci -q get cloudflared.config.token 2>/dev/null)" "OpenWrt cloudflared"
		;;
	esac
}

# sys_token UNIT prints the token a system service runs with.
sys_token() {
	case $INIT in
	systemd) show "$1" ExecStart | token_of_exec ;;
	procd) uci -q get cloudflared.config.token 2>/dev/null ;;
	esac
}

# sys_do UNIT OP does OP to a service of the system.
sys_do() {
	case $INIT in
	systemd)
		case $2 in
		start | restart) systemctl reset-failed "$1" >/dev/null 2>&1 && systemctl "$2" "$1" ;;
		stop) systemctl stop "$1" ;;
		*) systemctl "$2" "$1" >/dev/null 2>&1 ;;
		esac
		;;
	procd) "$INITD/$1" "$2" </dev/null >/dev/null 2>&1 ;;
	*) return 1 ;;
	esac
}

sys_logs() {
	case $INIT in
	systemd) journalctl -u "$1" -n "$2" --no-pager -o short-iso 2>&1 ;;
	procd) logread -e cloudflared 2>/dev/null | tail -n "$2" ;;
	esac
}
