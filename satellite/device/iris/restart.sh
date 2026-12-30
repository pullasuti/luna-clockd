#!/bin/sh
# restart.sh - put a pushed clockd.new (if any) in place and restart clockd on
# the Smart Clock with Alexa. run.sh starts it again 3 s later.
#	adb push build/clockd-arm64 /data/local/clockd/clockd.new
#	adb shell sh /data/local/clockd/restart.sh
F=${CLOCKD_DIR:-/data/local/clockd}
R=${CLOCKD_TMP:-/tmp}
if [ -f "$F/clockd.new" ]; then
	chmod 755 "$F/clockd.new"
	mv -f "$F/clockd.new" "$F/clockd"
fi
[ -f "$R/clockd.pid" ] && kill "$(cat "$R/clockd.pid")"
sleep 8
grep "clockd running" "$R/clockd.log" | tail -n 1 | cut -c1-100
