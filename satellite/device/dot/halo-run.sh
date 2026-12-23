#!/bin/sh
# halo-run - the Echo Dot 2's supervisor for clockd ("halo"). It lives in the
# base image as /usr/local/sbin/halo-run and never changes with a clockd
# release: a package cannot break its own rollback (the clock's is
# device/start.sh; this is it without the Android parts).
#
# How it is started: techo5's init respawns techo5-run, which execs
# /usr/local/bin/echod; in halo's base that is a two-line script execing this
# one. So clockd is the respawned "echod", and nothing of techo5's slot
# system changes. techo5-run's argument ("run") is ignored here.
#
# The program and its state are one directory, F=/data/halo (clockd -state
# /data/halo): clockd's updater installs there (internal/release).
#
# What it does (the clock's start.sh, and halo's own safeguard):
#   - restarts clockd when it exits: 3 s later for a restart on purpose (exit
#     0: the web UI, restart.sh, a new time zone, a settings reset), and for
#     a crash the delay doubles each time (3, 6, 12 ... up to
#     HALO_BACKOFF_MAX, 60 s) until a run lasts a minute
#   - the update trial, as start.sh: update/prev goes back after 3 exits
#     while update/trial exists, a trial still running after 5 min is killed,
#     a half-finished swap (update/swapping) is undone at the next start
#   - rescue mode after 5 exits within a minute of starting: clockd -rescue
#     (on the Dot: the web UI, SSH and the ring's error cue, no audio) until
#     the next power cycle, or until a package is installed from its web UI
#   - the boot count in F/boot/count: one more at every real boot (not when
#     only this supervisor restarts), back to 0 once clockd marks the boot
#     good (/run/halo/boot-good: written by clockd after 3 minutes with its
#     lock free, the web UI answering, the API listening, the audio streams
#     open; cmd/clockd/bootgood.go). Then techo5's slot logic is told the
#     same: with halo's base (M7b) through its script halo-mark-good
#     (slotctl commit and /run/halo/healthy, which that base's boot.sh
#     completes); otherwise the two lines techo5-dot's boot.sh runs once
#     its pidof echod check passes (tools/linux/rootfs/etc/techo5/
#     boot.sh:509-510): slotctl commit, and the try counter in MISC cleared.
#     Either way that check is never needed. More than HALO_BAD_BOOTS (3)
#     boots without the mark: the next one starts in rescue mode (web UI and
#     SSH up) and the count starts over. Behind all that stays techo5's own
#     counter (5 unhealthy boots in MISC: the initramfs rescue environment),
#     which the mark keeps clearing as long as rescue mode itself runs.
#   - a slot on trial that never gets the mark: reboot after HALO_TRIAL_MAX
#     (10 min) to spend its try, as boot.sh does for echod (halo's base at
#     8 min, so there this one never comes first), so a bad base falls back
#     to the other slot (HALO_TRIAL_MAX=0 turns it off)
#   - the log: live in RAM (/run/halo/clockd.log), copied to F/log/clockd.log
#     every HALO_FLUSH (600 s) and at every exit of clockd, rotated there at
#     HALO_LOG_MAX (1 MB, one old copy kept), in RAM at 2 MB. The last 64 KB
#     before a crash (the Go panic trace is at its end) are kept as
#     F/log/last-crash.txt. Flash writes: one append per 10 min and per exit.
#   - the hardware watchdog, OFF unless HALO_WDT or the flag file
#     F/use-watchdog names the device (/dev/watchdog is not in the Dot 2's
#     device list; nothing of techo5's opens it): fed every 5 s with a 60 s
#     timeout while clockd's heartbeat is fresh (/run/halo/alive holds
#     /proc/uptime's first number, touched by clockd every 10 s). Stale for
#     HALO_WEDGE (120 s) while clockd's process is there: wedged. clockd is
#     killed (and started again) and the feeding stops, so a kernel that is
#     wedged too gets its reset.
#
# Maintenance, as techo5-run: while /run/techo5/hold exists clockd is not
# started (the microphones and the ring are free):
#     touch /run/techo5/hold; pkill clockd; ...; rm /run/techo5/hold
# Only one supervisor runs (the pid file in /run/halo): a second copy exits.
#
# Everything below the knobs is plain busybox ash (Alpine). The HALO_*
# variables are the test rig's (device/dot/tests): paths, the time scale
# (HALO_MS: milliseconds per "second"), the thresholds.

F=${HALO_DIR:-/data/halo}           # the program and its state
R=${HALO_RUN:-/run/halo}            # RAM: the live log, the marks (tmpfs)
BB=${HALO_BB-/bin/busybox.static}   # the busybox whose applets are used (tests: a fake)
[ -n "$BB" ] && [ ! -x "$BB" ] && BB=/bin/busybox
CLOCKD=${HALO_CLOCKD:-$F/clockd}
ARGS=${HALO_ARGS:-}                 # more arguments for clockd
WEB=${HALO_WEB:-:80}                # the web UI's address
SLOTCTL=${HALO_SLOTCTL:-/usr/local/sbin/slotctl}
SLOTCTL_ON=${HALO_SLOTCTL_ON-1}
MARKGOOD=${HALO_MARKGOOD:-/usr/local/sbin/halo-mark-good} # halo's base's mark script (M7b), when there
STORE=${HALO_STORE:-/store/techo5}  # where slotctl keeps slots/<x>.state
SLOTF=${HALO_SLOT_FILE:-/run/techo5/slot} # the slot booted from
MISC=${HALO_MISC:-/dev/mmcblk0p8}   # the bootloader message and the try counter (block 14)
MISC_ON=${HALO_MISC_ON-1}
HOLD=${HALO_HOLD:-/run/techo5/hold}
REBOOT=${HALO_REBOOT:-reboot}
MS=${HALO_MS:-1000}                 # ms per "second" (tests: 20)
BACKOFF_MAX=${HALO_BACKOFF_MAX:-60}
SHORT_MAX=${HALO_SHORT_MAX:-5}      # exits within a minute of starting, then rescue
BAD_BOOTS=${HALO_BAD_BOOTS:-3}      # boots without the good mark, then rescue at boot
TRIAL_MAX=${HALO_TRIAL_MAX:-600}    # a trial slot without the mark: reboot (0 = never)
FLUSH=${HALO_FLUSH:-600}            # the live log goes to flash this often
LIVE_MAX=${HALO_LIVE_MAX:-2000000}
LOG_MAX=${HALO_LOG_MAX:-1000000}
CRASH_KB=${HALO_CRASH_KB:-64}
WEDGE=${HALO_WEDGE:-120}            # a stale heartbeat this old: wedged
WDT=${HALO_WDT:-}
export MS

BACKOFF_MIN=3
SHORT_RUN=60     # a run shorter than this is a crash
TRIAL_KILL=${HALO_TRIAL_KILL:-300}   # an update on trial still running: killed
TICK=5
WDT_FEED=5
WDT_TIMEOUT=60

LIVE=$R/clockd.log
LOG=$F/log/clockd.log
U=$F/update
GOOD=$R/boot-good
ALIVE=$R/alive
PIDF=$R/clockd.pid

# b runs a busybox applet (or, with BB empty, the system's command).
b() { if [ -n "$BB" ]; then "$BB" "$@"; else "$@"; fi; }

# nap sleeps n "seconds" on the rig's time scale.
nap() {
	ms=$(( $1 * MS ))
	b sleep "$(printf '%d.%03d' $((ms / 1000)) $((ms % 1000)))"
}

# uptime_ms is /proc/uptime in milliseconds (monotonic: the wall clock may
# still be in 2010, or step when Home Assistant sets it). The tenths of the
# fraction lose a leading zero first: 08 is not a number to the shell.
uptime_ms() {
	read -r up _ < /proc/uptime
	sec=${up%.*}
	frac=${up#*.}
	frac=${frac#0}
	case "$frac" in '') frac=0 ;; esac
	echo $(( sec * 1000 + frac * 10 ))
}

# say logs a line of the supervisor's into the live log, with the wall clock
# (the Dot's zone once clockd saved it) and the uptime.
say() {
	up=$(uptime_ms)
	echo "$(b date '+%Y-%m-%d %H:%M:%S') halo-run[$((up / MS))s]: $*" >> "$LIVE"
}

# int is a file's content as a non-negative integer (0 for anything else).
int() {
	v=$(b sed -n 's/^\([0-9]\{1,9\}\)$/\1/p' "$1" 2>/dev/null)
	case "$v" in '') echo 0 ;; *) echo "$v" ;; esac
}

# locked NAME FN... runs FN under the lock directory R/NAME.lock (the watcher
# and the supervisor both write the log files). A lock whose holder is gone
# (killed) is cleared after five seconds.
locked() {
	name=$1
	shift
	i=0
	while ! b mkdir "$R/$name.lock" 2>/dev/null; do
		i=$((i + 1))
		if [ $i -ge 50 ]; then
			rmdir "$R/$name.lock" 2>/dev/null
			return 1
		fi
		b sleep 0.1
	done
	"$@"
	lrc=$?
	rmdir "$R/$name.lock"
	return $lrc
}

# ---- the log ----

log_size() { b stat -c %s "$1" 2>/dev/null || echo 0; }

# rotate_log keeps the persistent log near LOG_MAX: one old copy.
rotate_log() {
	if [ "$(log_size "$LOG")" -gt "$LOG_MAX" ]; then
		b mv -f "$LOG" "$LOG.1"
	fi
}

# flush_log copies what the live log gained since the last copy to the
# persistent one (the offset is kept in RAM).
flush_log() {
	size=$(log_size "$LIVE")
	off=$(int "$R/log.flushed")
	[ "$size" -gt "$off" ] || return 0
	b mkdir -p "$F/log"
	if b tail -c +"$((off + 1))" "$LIVE" >> "$LOG"; then
		echo "$size" > "$R/log.flushed"
		rotate_log
	fi
}

# rotate_live keeps the RAM log bounded: what is new goes to flash first,
# then the live log starts over (clockd's open handle follows: O_APPEND).
rotate_live() {
	[ "$(log_size "$LIVE")" -gt "$LIVE_MAX" ] || return 0
	locked live rotate_live_
}

rotate_live_() {
	flush_log
	: > "$LIVE"
	echo 0 > "$R/log.flushed"
}

# keep_crash keeps the last CRASH_KB of the live log as the crash record
# (written under a temporary name and renamed: complete or absent).
keep_crash() {
	b mkdir -p "$F/log"
	if b tail -c "$((CRASH_KB * 1024))" "$LIVE" > "$F/log/last-crash.tmp" 2>/dev/null; then
		b mv -f "$F/log/last-crash.tmp" "$F/log/last-crash.txt"
	fi
}

# ---- halo's own safeguard ----

# boot_count counts this boot, once (the mark in RAM tells a real boot from
# a restart of this supervisor), and decides rescue mode at boot.
boot_count() {
	b mkdir -p "$R" "$F/boot"
	if [ -e "$R/booted" ]; then
		say "supervisor restarted in the same boot (boot $(cat "$F/boot/count" 2>/dev/null))"
		return
	fi
	touch "$R/booted"
	cnt=$(( $(int "$F/boot/count") + 1 ))
	echo "$cnt" > "$F/boot/count"
	b sync
	if [ "$cnt" -gt "$BAD_BOOTS" ]; then
		echo 0 > "$F/boot/count"
		b sync
		say "boot $cnt: $BAD_BOOTS boots in a row without a healthy clockd: rescue mode for this boot (the count starts over)"
		BOOT_RESCUE=1
	else
		say "boot $cnt of $((BAD_BOOTS + 1)) before rescue mode"
	fi
}

# check_good acts on clockd's mark once it is there: our count back to 0,
# and techo5 told the boot is good. With halo's base (M7b) that is its
# script halo-mark-good: slotctl commit and /run/halo/healthy, which the
# base's boot.sh completes (the try counter in MISC, the "halo boot:
# healthy" line the installer waits for). Without it, the two lines of
# techo5-dot's boot.sh (509-510) are run here: slotctl commit, and
# "TECHO5-TRIES 0 healthy" into MISC block 14.
check_good() {
	[ -e "$GOOD" ] || return 0
	how=$(b sed -n 's/^\([a-z]\{1,12\}\)$/\1/p' "$GOOD" 2>/dev/null)
	case "$how" in '') how=ok ;; esac
	b rm -f "$GOOD" "$GOOD.tmp"
	b mkdir -p "$F/boot"
	echo 0 > "$F/boot/count"
	if [ -x "$MARKGOOD" ]; then
		"$MARKGOOD" >> "$LIVE" 2>&1
	else
		if [ "$SLOTCTL_ON" != 0 ] && [ -x "$SLOTCTL" ]; then
			"$SLOTCTL" commit >> "$LIVE" 2>&1
		fi
		if [ "$MISC_ON" != 0 ] && [ -e "$MISC" ]; then
			printf 'TECHO5-TRIES 0 healthy\n' | b dd of="$MISC" bs=512 seek=14 count=1 conv=notrunc,sync 2>/dev/null
		fi
	fi
	touch "$R/good"
	say "clockd marked the boot good ($how): boot count reset, slot committed, techo5's try counter cleared"
}

# trial_slot: the booted slot is on trial (a base that still has to prove itself).
trial_slot() {
	s=$(cat "$SLOTF" 2>/dev/null)
	case "$(cat "$STORE/slots/$s.state" 2>/dev/null)" in trial*) return 0 ;; esac
	return 1
}

# slot_deadline: a trial slot that never gets the mark reboots after
# TRIAL_MAX, as boot.sh does for echod, so the try is spent and the other
# slot boots next.
slot_deadline() {
	trial_slot || return 0
	[ -e "$R/good" ] && return 0
	say "slot $(cat "$SLOTF") is on trial and clockd never marked the boot good after $TRIAL_MAX s: rebooting to spend the try"
	b sync
	"$REBOOT" >> "$LIVE" 2>&1
}

# ---- the hardware watchdog (off unless asked) ----

wdpid=
start_wdt() {
	[ -n "$WDT" ] || return 0
	if [ ! -e "$WDT" ]; then
		say "hardware watchdog: no $WDT on this unit: running without"
		return
	fi
	b watchdog -F -t "$WDT_FEED" -T "$WDT_TIMEOUT" "$WDT" >/dev/null 2>&1 &
	wdpid=$!
	nap 1
	if ! kill -0 $wdpid 2>/dev/null; then
		say "hardware watchdog: busybox watchdog left at once (no applet, or $WDT refused): running without"
		wdpid=
		return
	fi
	say "hardware watchdog $WDT: fed every $WDT_FEED s, timeout $WDT_TIMEOUT s; a heartbeat stale over $WEDGE s stops the feeding"
}

stop_wdt() {
	[ -n "$wdpid" ] || return 0
	kill "$wdpid" 2>/dev/null
	wdpid=
	say "hardware watchdog: feeding stopped (the reset comes in $WDT_TIMEOUT s unless the unit is rebooted first)"
}

# hb_ms is the heartbeat's time (/proc/uptime as clockd wrote it), in ms.
hb_ms() {
	hb=$(b cut -d' ' -f1 "$ALIVE" 2>/dev/null) || return 1
	case "$hb" in ''|*[!0-9.]*) return 1 ;; esac
	sec=${hb%.*}
	frac=${hb#*.}
	frac=${frac#0}
	case "$frac" in '') frac=0 ;; esac
	echo $(( sec * 1000 + frac * 10 ))
}

# wedge_check: clockd's process is there and its heartbeat is stale: wedged
# (the whole process frozen, or a kernel call it cannot leave). Kill it; the
# watchdog, if on, is left to fire on a kernel that is wedged too. A clockd
# without the heartbeat (a build from before it) is never judged.
wedge_check() {
	p=$(cat "$PIDF" 2>/dev/null)
	[ -n "$p" ] || return 0
	kill -0 "$p" 2>/dev/null || return 0
	[ -e "$ALIVE" ] || return 0
	hb=$(hb_ms) || return 0
	[ $(( $(uptime_ms) - hb )) -gt $(( WEDGE * MS )) ] || return 0
	say "clockd's heartbeat is stale for over $WEDGE s with its process there: wedged, killing it"
	locked crash keep_crash
	stop_wdt
	kill -9 "$p" 2>/dev/null
}

# watcher: the marks and the deadlines, every TICK (a process of its own: it
# reads the pid file and the marks, never the supervisor's variables).
watcher() {
	last_flush=$(uptime_ms)
	t0=$last_flush
	while :; do
		nap "$TICK"
		check_good
		wedge_check
		now=$(uptime_ms)
		if [ $(( (now - last_flush) / MS )) -ge "$FLUSH" ]; then
			locked flush flush_log
			rotate_live
			last_flush=$now
		fi
		if [ "$TRIAL_MAX" -gt 0 ] && [ $(( (now - t0) / MS )) -ge "$TRIAL_MAX" ]; then
			t0=$now
			slot_deadline
		fi
	done
}

# ---- updates (clockd -install, internal/release): as the clock's start.sh ----
# The replaced files wait in update/prev and update/trial marks the new
# version until clockd has run a minute (it then removes the marker). If
# clockd keeps exiting before that, or the power went in the middle of the
# swap (update/swapping), the old files go back.

rollback() {
	say "update $(cat $U/trial $U/swapping 2>/dev/null) failed ($1): rolling back"
	if [ -d $U/prev ]; then
		( cd $U/prev && b find . -type f ) | while read -r f; do
			f=${f#./}
			case $f in */*) b mkdir -p "$F/${f%/*}" ;; esac
			b mv -f "$U/prev/$f" "$F/$f"
		done
	fi
	# files the update added (the old version had none)
	if [ -f $U/added ]; then
		while read -r f; do
			[ -n "$f" ] && b rm -f "$F/$f"
		done < $U/added
	fi
	# "from to date reason" (the web UI shows it)
	echo "$(cat $U/trial $U/swapping 2>/dev/null) $(b date +%Y-%m-%dT%H:%M) $1" > $U/failed
	b rm -rf $U/prev $U/added $U/trial $U/swapping $U/tries
	b sync
	short=0 # the old version gets its own tries
}

check_update() {
	if [ -f $U/swapping ]; then
		rollback "interrupted"
	elif [ -f $U/trial ]; then
		tries=$(( $(int $U/tries) + 1 ))
		if [ $tries -gt 3 ]; then
			rollback "clockd exited 3 times"
		else
			echo $tries > $U/tries
		fi
	fi
}

# ---- clockd ----

run_clockd() { # $1: "" or -rescue
	b rm -f "$ALIVE" "$ALIVE.tmp"
	# log in the Dot's zone (clockd saves the one Home Assistant sends), not the base's
	T=$(b sed -n 's/.*"timezone": *"\([^"]*\)".*/\1/p' $F/state.json 2>/dev/null)
	if [ -n "$T" ]; then export TZ="$T"; else unset TZ; fi
	label=clockd
	[ -n "$1" ] && label="clockd $1"
	note=
	[ -f $U/trial ] && note=" (update $(cat $U/trial) on trial)"
	say "starting $label (run $runs)$note"
	( cd $F && exec "$CLOCKD" -state $F -web "$WEB" $1 $ARGS >> $LIVE 2>&1 ) &
	pid=$!
	echo $pid > "$PIDF"
	timer=
	if [ -f $U/trial ]; then
		# an update on trial that hangs instead of exiting: clockd confirms a
		# healthy update after a minute and gives up itself after four; a
		# frozen process gets killed here after five (each kill counts as a
		# try, the third rolls back)
		( nap $TRIAL_KILL
		  if [ -f $U/trial ] && kill -0 $pid 2>/dev/null; then
			  say "update $(cat $U/trial) still not confirmed after $TRIAL_KILL s: killing clockd"
			  locked crash keep_crash
			  kill -9 $pid
		  fi ) &
		timer=$!
	fi
	t0=$(uptime_ms)
	wait $pid
	rc=$?
	ran=$(( ( $(uptime_ms) - t0 ) / MS ))
	[ -n "$timer" ] && kill $timer 2>/dev/null
	rm -f "$PIDF"
	say "$label exited with $rc after $ran s"
}

# supervise: clockd, again and again.
supervise() {
	runs=0
	short=0
	grew=
	backoff=$BACKOFF_MIN
	while :; do
		while [ -e "$HOLD" ]; do nap "$TICK"; done
		check_update
		rotate_live
		run_clockd
		locked flush flush_log
		case $rc in
		0) short=0; backoff=$BACKOFF_MIN; grew= ;; # a restart on purpose
		*)
			locked crash keep_crash
			if [ "$ran" -lt "$SHORT_RUN" ]; then
				short=$((short + 1))
				grew=1
			else
				short=0
				backoff=$BACKOFF_MIN
				grew=
			fi ;;
		esac
		runs=$((runs + 1))
		[ $short -ge $SHORT_MAX ] && rescue_mode
		say "next start in $backoff s"
		nap $backoff
		# a crash's pause doubles for the next one (3, 6, 12 ... up to the cap)
		if [ -n "$grew" ]; then
			backoff=$((backoff * 2))
			[ $backoff -gt $BACKOFF_MAX ] && backoff=$BACKOFF_MAX
		fi
	done
}

# rescue_mode: clockd -rescue until the next power cycle, or until a package
# was installed from its web UI (then that one gets its tries). The buttons
# and the web UI are what rescue mode keeps: a settings reset (action +
# volume down held 10 s) works there too.
rescue_mode() {
	say "clockd exited $short times within a minute of starting: rescue mode until the next power cycle (clockd -rescue: the web UI, SSH and the ring)"
	short=0
	runs=0
	backoff=$BACKOFF_MIN
	while :; do
		while [ -e "$HOLD" ]; do nap "$TICK"; done
		rotate_live
		run_clockd -rescue
		locked flush flush_log
		if [ -f $U/trial ]; then
			say "update $(cat $U/trial) installed from rescue mode: trying it"
			return
		fi
		[ $rc -ne 0 ] && locked crash keep_crash
		nap 10
	done
}

# ---- main ----

b mkdir -p "$R" "$F/log" "$U"
if [ -f "$R/halo-run.pid" ] && kill -0 "$(cat "$R/halo-run.pid")" 2>/dev/null; then
	exit 0 # the one supervisor is running
fi
echo $$ > "$R/halo-run.pid"
trap 'exit 0' TERM INT HUP
trap 'stop_wdt; [ -n "$watcher_pid" ] && kill $watcher_pid 2>/dev/null; rm -f "$R/halo-run.pid"' EXIT
[ -f "$LIVE" ] || : > "$LIVE"
[ -f "$R/log.flushed" ] || echo 0 > "$R/log.flushed"
[ -z "$WDT" ] && [ -f "$F/use-watchdog" ] && WDT=$(cat "$F/use-watchdog")
BOOT_RESCUE=
boot_count
say "halo-run: supervisor for $CLOCKD in $F (time scale ${MS} ms/s)"
start_wdt
watcher &
watcher_pid=$!
if [ -n "$BOOT_RESCUE" ]; then
	rescue_mode
fi
supervise
