#!/bin/sh
# status: the system, cloudflared, this plugin's tunnels and other
# cloudflared services, as tab-separated records:
#   os      ID VERSION_ID ARCH SYSTEMD(1|0)
#   bin     PATH VERSION        the binary the tunnels run
#   local   VERSION             this plugin's binary ($BIN), when there
#   t       NAME MODE ACTIVE ENABLED SINCE TUNNEL_ID ACCOUNT URL PROTOCOL EDGE LOGLEVEL METRICS READY QUICKHOST REGION CREATED
#   sys     UNIT ACTIVE ENABLED TOKEN DESCRIPTION
# Run as root without log: a system service's token can be on its line.
osrel=${CFT_OSREL:-/etc/os-release}
id=$(. "$osrel" 2>/dev/null && printf '%s' "$ID")
ver=$(. "$osrel" 2>/dev/null && printf '%s' "$VERSION_ID")
sysd=0
if [ -n "${CFT_SYSTEMD:-}" ]; then sysd=$CFT_SYSTEMD; elif [ -d /run/systemd/system ] && have systemctl; then sysd=1; fi
printf 'os\t%s\t%s\t%s\t%s\n' "$id" "$ver" "$(uname -m)" "$sysd"

version() { "$1" --version 2>/dev/null | head -n 1 | sed -n 's/^cloudflared version \([^ ]*\).*/\1/p'; }
bin=$(cloudflared_path)
if [ -n "$bin" ]; then printf 'bin\t%s\t%s\n' "$bin" "$(version "$bin")"; fi
if [ -x "$BIN" ]; then printf 'local\t%s\n' "$(version "$BIN")"; fi

[ "$sysd" = 1 ] || exit 0

for f in "$DIR"/*.env; do
	[ -f "$f" ] || continue
	name=$(basename "$f" .env)
	unit="cftunnel@$name.service"
	active=$(systemctl is-active "$unit" 2>/dev/null)
	enabled=$(systemctl is-enabled "$unit" 2>/dev/null)
	since=""
	ready=""
	quick=""
	metrics=$(envval "$f" TUNNEL_METRICS)
	if [ "$active" = active ]; then
		since=$(show "$unit" ActiveEnterTimestamp)
		if [ -n "$metrics" ]; then
			ready=$(fetch "http://$metrics/ready" | sed -n 's/.*"readyConnections":\([0-9]*\).*/\1/p')
			if [ "$(envval "$f" CFT_MODE)" = quick ]; then
				quick=$(fetch "http://$metrics/quicktunnel" | sed -n 's/.*"hostname":"\([^"]*\)".*/\1/p')
			fi
		fi
	fi
	printf 't\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$name" "$(envval "$f" CFT_MODE)" \
		"${active:-unknown}" "${enabled:-unknown}" "$since" "$(envval "$f" CFT_TUNNEL_ID)" "$(envval "$f" CFT_ACCOUNT)" \
		"$(envval "$f" TUNNEL_URL)" "$(envval "$f" TUNNEL_TRANSPORT_PROTOCOL)" "$(envval "$f" TUNNEL_EDGE_IP_VERSION)" \
		"$(envval "$f" TUNNEL_LOGLEVEL)" "$metrics" "$ready" "$quick" "$(envval "$f" TUNNEL_REGION)" "$(envval "$f" CFT_CREATED)"
done

# Services made by `cloudflared service install` or by hand.
systemctl list-unit-files --type=service --no-legend 2>/dev/null | awk '{print $1}' | grep '^cloudflared' |
	grep -v '^cloudflared-update' | while IFS= read -r unit; do
	exec=$(show "$unit" ExecStart)
	token=$(printf '%s\n' "$exec" | tr ' ' '\n' | awk 'p { print; exit } /^--token=/ { sub(/^--token=/, ""); print; exit } $0 == "--token" { p = 1 }')
	printf 'sys\t%s\t%s\t%s\t%s\t%s\n' "$unit" "$(systemctl is-active "$unit" 2>/dev/null)" \
		"$(systemctl is-enabled "$unit" 2>/dev/null)" "$token" "$(show "$unit" Description | tr '\t' ' ')"
done
exit 0
