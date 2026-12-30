#!/bin/sh
# run.sh - clockd's supervisor on the Smart Clock with Alexa. S46clockd starts
# it at boot; by hand on a running stock system it works too (it stops the
# stock programs first):
#
#	setsid sh /data/local/clockd/run.sh </dev/null >/dev/null 2>&1 &
#	sh /data/local/clockd/run.sh stop
#
# It restarts clockd when it exits: after 3 s for a restart on purpose (exit
# 0), and with a doubling pause (up to 60 s) while it keeps failing. After 5
# failures within a minute of starting it runs clockd -rescue (web UI, SSH and
# buttons) until the next restart of the clock. The log is in RAM.
F=${CLOCKD_DIR:-/data/local/clockd}
R=${CLOCKD_TMP:-/tmp}
LOG=$R/clockd.log
PID=$R/clockd.launcher
CPID=$R/clockd.pid
NET=${CLOCKD_NET:-/sys/class/net}
LOG_MAX=${CLOCKD_LOG_MAX:-2000000}
TICK=${CLOCKD_TICK:-1} # seconds per second (tests: 0)

say() { echo "$(date) run.sh: $*" >> "$LOG"; }
nap() { sleep $(($1 * TICK)); }
alive() { [ -f "$1" ] && kill -0 "$(cat "$1")" 2>/dev/null; }
uptime_s() { read -r up _ < /proc/uptime; echo "${up%.*}"; }

if [ "$1" = stop ]; then
	alive "$PID" && kill "$(cat "$PID")"
	rm -f "$PID"
	alive "$CPID" && kill "$(cat "$CPID")"
	for i in 1 2 3 4 5; do alive "$CPID" || break; sleep 1; done
	rm -f "$CPID"
	exit 0
fi

alive "$PID" && exit 0 # one supervisor
echo $$ > "$PID"

# The stock programs: the updater first, then the loops that start others again,
# then the rest. At boot S46clockd has kept most of them from starting. wifisvc,
# dhcpcd and dnsmasq: clockd does the Wi-Fi, and a DHCP server has no business
# on a home network. Kept: adbd, wpa_supplicant, dbus, bluetoothd, syslogd.
STOCK="tonly_ota avs_moniter.sh ffsd-check.sh SampleApp ffsd_test ledscreen ledmngr tonly_button tonly_base
 StateMach tonly_program lpsensor gsensor MRMApp tl_miniplayer intercom ace_eventmgr ffs_test_server
 wifisvc dhcpcd dnsmasq"
quiet() { for p in $STOCK; do killall "$p" 2>/dev/null; done; }

# The address: our udhcpc, once wpa_supplicant runs (the stock's S42wifi loads
# the Wi-Fi driver in the background and starts it last). dhcp.sh does nothing
# when udhcpc runs already; clockd has it ask again after each join.
address() {
	[ -x "$F/bin/busybox" ] && pidof wpa_supplicant >/dev/null || return 0
	sh "$F/udhcpc.sh" start >> "$LOG" 2>&1
}

say "supervisor started"
quiet
# the boot is still going on: again until it has settled
( for i in 1 2 3 4 5 6 7 8 9 10 11 12; do nap 5; quiet; address; nap 5; done ) &

# clockd takes its identity (the MAC address Home Assistant knows the clock by)
# from wlan0 as it starts, and at boot the Wi-Fi driver is a few seconds behind:
# wait until the stock has brought it up. Not for ever: with a dead Wi-Fi chip
# the clock still shows the time.
i=0
while ! { [ -e "$NET/wlan0" ] && pidof wpa_supplicant >/dev/null; }; do
	i=$((i + 1))
	[ $i -gt 30 ] && say "no Wi-Fi after 30 s: starting without it" && break
	nap 1
done

n=0
short=0
pause=3
mode=
while :; do
	[ "$(wc -c < "$LOG")" -gt "$LOG_MAX" ] && mv -f "$LOG" "$LOG.1" # no stat in this system
	say "starting clockd $mode (run $n)"
	( cd "$F" && exec ./clockd $mode >> "$LOG" 2>&1 ) &
	pid=$!
	echo $pid > "$CPID"
	t0=$(uptime_s)
	wait $pid
	rc=$?
	say "clockd $mode exited with $rc"
	if [ $rc -ne 0 ] && [ $(($(uptime_s) - t0)) -lt 60 ]; then
		short=$((short + 1))
	else
		short=0
		pause=3
	fi
	if [ $short -ge 5 ] && [ -z "$mode" ]; then
		say "clockd failed $short times within a minute of starting: rescue mode until the clock restarts"
		mode=-rescue
	fi
	n=$((n + 1))
	nap $pause
	[ $short -gt 0 ] && pause=$((pause * 2))
	[ $pause -gt 60 ] && pause=60
done
