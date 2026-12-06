#!/bin/sh
# Lists the time zones the server has, one a line.
if have timedatectl && timedatectl list-timezones 2>/dev/null | grep -q /; then
  timedatectl list-timezones 2>/dev/null
  exit 0
fi
cd "$R/usr/share/zoneinfo" 2>/dev/null || exit 0
find . -type f 2>/dev/null | sed 's#^\./##' | grep -E '^(Africa|America|Antarctica|Asia|Atlantic|Australia|Europe|Indian|Pacific)/|^UTC$' | sort
