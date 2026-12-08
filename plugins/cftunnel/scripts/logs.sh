#!/bin/sh
# logs: the last LINES lines of UNIT's journal, only warnings and errors
# when ONLY=1, then FOLLOW more seconds of it as it comes.
pattern='.'
[ "$ONLY" = 1 ] && pattern=' (WRN|ERR|FTL) |level=(warn|error|fatal)|failed|Failed'
out=$(journalctl -u "$UNIT" -n "$LINES" --no-pager -o short-iso 2>&1)
printf '%s\n' "$out" | grep -E "$pattern" || say "（没有匹配的日志）" "(no matching lines)"
if [ "${FOLLOW:-0}" -gt 0 ]; then
	say "—— 继续跟踪 $FOLLOW 秒 ——" "-- following for $FOLLOW seconds --"
	if have timeout; then
		timeout "$FOLLOW" journalctl -u "$UNIT" -f -n 0 --no-pager -o short-iso 2>&1 | grep --line-buffered -E "$pattern"
	else
		journalctl -u "$UNIT" -f -n 0 --no-pager -o short-iso 2>&1 &
		pid=$!
		sleep "$FOLLOW"
		kill "$pid" 2>/dev/null
	fi
fi
exit 0
