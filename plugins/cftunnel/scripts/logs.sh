#!/bin/sh
# logs: the last LINES lines of tunnel NAME's log (or of UNIT, a service
# of the system), only warnings and errors when ONLY=1, then SECS more
# seconds of it as it comes.
pattern='.'
[ "$ONLY" = 1 ] && pattern=' (WRN|ERR|FTL) |level=(warn|error|fatal)|failed|Failed'
if [ -n "$UNIT" ]; then
	out=$(sys_logs "$UNIT" "$LINES")
else
	out=$(logs "$NAME" "$LINES")
fi
printf '%s\n' "$out" | grep -E "$pattern" || say "（没有匹配的日志）" "(no matching lines)"
if [ "${SECS:-0}" -gt 0 ] && [ -z "$UNIT" ]; then
	say "—— 继续跟踪 $SECS 秒 ——" "-- following for $SECS seconds --"
	follow "$NAME" | grep -E "$pattern"
fi
exit 0
