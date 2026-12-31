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
# buttons) until the next restart of the clock, or until an update is
# installed from its web UI. The log is in RAM.
#
# Updates (clockd -install, internal/release): the replaced files wait in
# update/prev and update/trial marks the new version until clockd has run a
# minute (it then removes the marker). If clockd keeps exiting before that,
# or the clock lost power in the middle of the swap (update/swapping), the
# old files go back, as the Essential's start.sh and the Echo Dot's halo-run
# do it.
#
# run.sh is part of the release package, so an update replaces it: the new
# one is written beside it and renamed over it (the running shell keeps its
# old copy open), and the whole script is main below, read before any of it
# runs, so nothing is read from the file after that. A new run.sh takes
# effect at the next boot. S46clockd is not in the package: an update can
# never break the start at boot.
#
# Everything is plain sh for the stock's busybox (no stat): the tests run it
# on the PC with fakes (device/iris/tests).
F=${CLOCKD_DIR:-/data/local/clockd}
R=${CLOCKD_TMP:-/tmp}
LOG=$R/clockd.log
PID=$R/clockd.launcher
CPID=$R/clockd.pid
NET=${CLOCKD_NET:-/sys/class/net}
RFKILL=${CLOCKD_RFKILL:-/sys/class/rfkill}
LOG_MAX=${CLOCKD_LOG_MAX:-2000000}
TICK=${CLOCKD_TICK:-1} # seconds per second (tests: 0)
U=$F/update
TRIAL_KILL=${CLOCKD_TRIAL_KILL:-300} # an update on trial still running: killed (0: never)

main() {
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
# on a home network. inetd: its config offers telnetd as root. input_eventd
# reads the stock's keys and tee-supplicant serves Alexa's secure storage:
# clockd uses neither. Kept: adbd, usb_monitor (it sets up the USB port adb
# runs over), wpa_supplicant, mdev, syslogd, klogd. adb itself is never
# touched (/data/disable_adb, adbd): it is the way in when nothing else runs.
STOCK="tonly_ota avs_moniter.sh ffsd-check.sh SampleApp ffsd_test ledscreen ledmngr tonly_button tonly_base
 StateMach tonly_program lpsensor gsensor MRMApp tl_miniplayer intercom ace_eventmgr ffs_test_server
 wifisvc dhcpcd dnsmasq inetd input_eventd tee-supplicant"
# Bluetooth: the radio is clockd's (its Bluetooth proxy, off by default), so
# the stock's programs for it stop: first its boot script, which waits in the
# background and would start them later. dbus runs only for them.  To keep the
# stock's instead:  touch /data/local/clockd/use-bluetooth
BLUETOOTH="S44bluetooth bluetoothd brcm_patchram_plus dbus-daemon"
# Without our busybox (a build from source without the helper programs) there is
# no udhcpc of ours: the stock's dhcpcd stays, or the clock would get no address.
quiet() {
	for p in $STOCK; do
		[ "$p" = dhcpcd ] && [ ! -x "$F/bin/busybox" ] && continue
		killall "$p" 2>/dev/null
	done
	[ -e "$F/use-bluetooth" ] && return 0
	for p in $BLUETOOTH; do killall "$p" 2>/dev/null; done
}
# The radio off (bt-dev: the Wi-Fi half of the chip has a switch of its own):
# once, before clockd starts, which switches it on for the proxy.
radio_off() {
	[ -e "$F/use-bluetooth" ] && return 0
	for r in "$RFKILL"/*; do
		[ "$(cat "$r/name" 2>/dev/null)" = bt-dev ] && echo 0 > "$r/state"
	done
}

# The address: our udhcpc, once wpa_supplicant runs (the stock's S42wifi loads
# the Wi-Fi driver in the background and starts it last). dhcp.sh does nothing
# when udhcpc runs already; clockd has it ask again after each join.
address() {
	[ -x "$F/bin/busybox" ] && pidof wpa_supplicant >/dev/null || return 0
	sh "$F/udhcpc.sh" start >> "$LOG" 2>&1
}

# Our dropbear (key-only logins as root, port 22) beside adb, as the
# Essential's start.sh runs it: there whenever keys are installed, so ssh
# does not depend on clockd running (clockd starts and stops it too, as the
# web UI's setting says, by the same pid file). Host keys are made on first
# start (-R).
ssh_up() {
	[ -s "$F/ssh/authorized_keys" ] && [ -x "$F/bin/dropbearmulti" ] && [ ! -e "$F/ssh/disabled" ] || return 0
	[ -f "$R/dropbear.pid" ] && kill -0 "$(cat "$R/dropbear.pid")" 2>/dev/null && return 0
	"$F/bin/dropbearmulti" dropbear -R -s -g -D "$F/ssh" -P "$R/dropbear.pid" </dev/null >>"$LOG" 2>&1
}

# Updates: the replaced files wait in update/prev and update/trial marks the
# new version until clockd has run a minute (it then removes the marker). If
# clockd keeps exiting before that, or the power went in the middle of the
# swap (update/swapping), the old files go back.
rollback() {
	say "update $(cat $U/trial $U/swapping 2>/dev/null) failed ($1): rolling back"
	if [ -d $U/prev ]; then
		( cd $U/prev && find . -type f ) | while read -r f; do
			f=${f#./}
			case $f in */*) mkdir -p "$F/${f%/*}" ;; esac
			mv -f "$U/prev/$f" "$F/$f"
		done
	fi
	# files the update added (the old version had none)
	[ -f $U/added ] && while read -r f; do
		[ -n "$f" ] && rm -f "$F/$f"
	done < $U/added
	# "from to date reason" (the web UI shows it)
	echo "$(cat $U/trial $U/swapping 2>/dev/null) $(date +%Y-%m-%dT%H:%M) $1" > $U/failed
	rm -rf $U/prev $U/added $U/trial $U/swapping $U/tries
	sync
	short=0 # the old version gets its own tries
}
check_update() {
	if [ -f $U/swapping ]; then
		rollback "interrupted"
	elif [ -f $U/trial ]; then
		t=$(( $(cat $U/tries 2>/dev/null || echo 0) + 1 ))
		if [ $t -gt 3 ]; then
			rollback "clockd exited 3 times"
		else
			echo $t > $U/tries
		fi
	fi
}

say "supervisor started"
quiet
radio_off
ssh_up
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
	check_update
	[ "$(wc -c < "$LOG")" -gt "$LOG_MAX" ] && mv -f "$LOG" "$LOG.1" # no stat in this system
	if [ $short -ge 5 ] && [ -z "$mode" ]; then
		say "clockd failed $short times within a minute of starting: rescue mode until the clock restarts"
		mode=-rescue
	fi
	note=
	[ -f $U/trial ] && note=" (update $(cat $U/trial) on trial)"
	say "starting clockd $mode (run $n)$note"
	( cd "$F" && exec ./clockd $mode >> "$LOG" 2>&1 ) &
	pid=$!
	echo $pid > "$CPID"
	timer=
	if [ -f $U/trial ] && [ "$TRIAL_KILL" -gt 0 ]; then
		# an update on trial that hangs instead of exiting: clockd confirms a
		# healthy update after a minute and exits by itself if its health check
		# still fails after four; a frozen process gets killed here after
		# TRIAL_KILL (each kill counts as a try, the third rolls back; 0: never)
		( nap $TRIAL_KILL
		  if [ -f $U/trial ] && kill -0 $pid 2>/dev/null; then
			  say "update $(cat $U/trial) still not confirmed after $TRIAL_KILL s: killing clockd"
			  kill -9 $pid
		  fi ) &
		timer=$!
	fi
	t0=$(uptime_s)
	wait $pid
	rc=$?
	[ -n "$timer" ] && kill $timer 2>/dev/null
	say "clockd $mode exited with $rc"
	if [ $rc -ne 0 ] && [ $(($(uptime_s) - t0)) -lt 60 ]; then
		short=$((short + 1))
	else
		short=0
		pause=3
	fi
	# an update installed from rescue mode's web UI: the next start tries it,
	# with its own tries (as the Dot's halo-run does)
	if [ -n "$mode" ] && [ -f $U/trial ]; then
		say "update $(cat $U/trial) installed from rescue mode: trying it"
		mode=
		short=0
		pause=3
	fi
	n=$((n + 1))
	nap $pause
	[ $short -gt 0 ] && pause=$((pause * 2))
	[ $pause -gt 60 ] && pause=60
done
}

main "$@"
