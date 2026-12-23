#!/bin/sh
# halo-run.sh's tests on the PC, with no Dot: fake paths under a temporary
# directory, a fake clockd that follows a plan, a fake slotctl, and the time
# scale at 60 ms per second (a 3 s pause is 180 ms).
#
#     sh device/dot/tests/halo-run-test.sh [name...]
#
# Runs every test, or the ones named. One line per test, "ok" or "FAIL" with
# what was wrong; exit 1 when one failed. busybox sh runs it too (the shell
# the Dot has), and the watchdog test goes through a fake busybox that
# answers its watchdog applet.
#
# The plan files (one line per run of the fake clockd, the first line is
# taken at each start):
#     <exit code> <seconds> [word...]
#         say TEXT     writes TEXT to stderr at start (a crash's trace)
#         good N       touches the boot-good mark after N s ("ok"; "rescue"
#                      with -rescue)
#         commit N     removes update/trial after N s (a confirmed update)
#         freeze N     touches the heartbeat for N s, then never again
#         noalive      never touches the heartbeat
# With -rescue the lines come from rplan instead of plan.

SRC=$(cd "$(dirname "$0")/.." && pwd)/halo-run.sh
[ -f "$SRC" ] || { echo "missing $SRC" >&2; exit 2; }
MS=60
fails=0
ran=0
only="$*"

# ---- the scaffolding ----

T=
SUP=

cleanup() {
	[ -n "$SUP" ] && kill "$SUP" 2>/dev/null
	[ -n "$T" ] && [ -f "$T/run/clockd.pid" ] && kill "$(cat "$T/run/clockd.pid")" 2>/dev/null
	[ -n "$SUP" ] && wait "$SUP" 2>/dev/null
	[ -n "$T" ] && rm -rf "$T"
}
trap cleanup EXIT INT TERM

# fake clockd: the plan's first line says what this run does.
write_clockd() {
	cat > "$T/data/clockd" <<EOF
#!/bin/sh
# the fake clockd of halo-run's tests (written by the harness)
T=$T
R=\$HALO_RUN
plan=\$T/plan
case " \$* " in *" -rescue "*) plan=\$T/rplan; how=rescue ;; esac
line=\$(head -n 1 "\$plan" 2>/dev/null)
tail -n +2 "\$plan" > "\$plan.new" 2>/dev/null && mv -f "\$plan.new" "\$plan"
case "\$line" in '') line="0 3600" ;; esac
rc=\${line%% *}
rest=\${line#* }
secs=\${rest%% *}
words=\${rest#* }
text=
case \$words in *" say "*) text=\${words#* say }; words=\${words%% say *} ;; esac
[ -n "\$text" ] && echo "\$text" >&2
nap() { ms=\$(( \$1 * \$MS )); sleep \$(printf '%d.%03d' \$((ms / 1000)) \$((ms % 1000))); }
hb() { read -r up _ < /proc/uptime; echo "\$up" > "\$R/alive"; }
for w in \$words; do
	case \$w in
	good|commit|freeze) mode=\$w; next=1; continue ;;
	noalive) alive=no ;;
	rescue) how=rescue ;;
	esac
	if [ -n "\$next" ]; then
		case \$mode in
		good) goodat=\$w ;;
		commit) commitat=\$w ;;
		freeze) freeze=\$w ;;
		esac
		mode=; next=
		continue
	fi
	done
[ -n "\$freeze" ] && alive=yes
echo "clockd \$*: plan '\$line', \$secs s" >&2
t=0
while [ \$t -lt \$secs ]; do
	if [ "\$alive" != no ] && { [ -z "\$freeze" ] || [ \$t -lt \$freeze ]; }; then hb; fi
	if [ -n "\$goodat" ] && [ \$t -ge \$goodat ]; then echo "\${how:-ok}" > "\$R/boot-good"; goodat=; fi
	if [ -n "\$commitat" ] && [ \$t -ge \$commitat ] && [ -f "\$HALO_DIR/update/trial" ]; then rm -f "\$HALO_DIR/update/trial" "\$HALO_DIR/update/tries"; commitat=; fi
	nap 1
	t=\$((t + 1))
done
exit \$rc
EOF
	chmod 755 "$T/data/clockd"
}

# bb: a fake busybox: the watchdog applet is a sleeper that records its
# call; every other applet is the system's command.
write_bb() {
	cat > "$T/bin/bb" <<EOF
#!/bin/sh
case "\$1" in
watchdog) echo "watchdog \$*" >> "$T/wdt.log"; shift; exec sleep 10000 ;;
*) exec "\$@" ;;
esac
EOF
	chmod 755 "$T/bin/bb"
}

# setup makes a fresh Dot: F=data/halo, R=run/halo, a store with slot a
# (committed), MISC as a file with "TECHO5-TRIES 2" in block 14.
setup() {
	T=$(mktemp -d)
	mkdir -p "$T/data/log" "$T/data/update" "$T/data/models" "$T/run" "$T/bin" "$T/store/slots"
	echo a > "$T/slot"
	echo good > "$T/store/slots/a.state"
	echo '{  "timezone": "Europe/Helsinki"}' > "$T/data/state.json"
	head -c 16384 /dev/zero > "$T/misc"
	printf 'TECHO5-TRIES 2 whatever  \n' | dd of="$T/misc" bs=512 seek=14 count=1 conv=notrunc 2>/dev/null
	write_clockd
	write_bb
	cat > "$T/bin/slotctl" <<EOF
#!/bin/sh
echo "slotctl \$*" >> "$T/slotctl.log"
echo "slotctl: slot a committed (good)"
EOF
	chmod 755 "$T/bin/slotctl"
	cat > "$T/bin/reboot" <<EOF
#!/bin/sh
echo "reboot \$*" >> "$T/reboot.log"
EOF
	chmod 755 "$T/bin/reboot"
	: > "$T/plan"
	: > "$T/rplan"
}

# start runs the supervisor with the rig's paths and scale; extra
# variables come from the environment the test set (HALO_*).
start() {
	HALO_DIR="$T/data" HALO_RUN="$T/run" HALO_MS=$MS HALO_SLOTCTL="$T/bin/slotctl" \
	HALO_STORE="$T/store" HALO_SLOT_FILE="$T/slot" HALO_MISC="$T/misc" HALO_HOLD="$T/hold" \
	HALO_REBOOT="$T/bin/reboot" HALO_TRIAL_MAX=0 HALO_BB="${HALO_BB-}" env "$@" sh "$SRC" &
	SUP=$!
}

# stop ends the supervisor and whatever it runs.
stop() {
	[ -n "$SUP" ] || return 0
	{ kill "$SUP" 2>/dev/null; p=$(cat "$T/run/clockd.pid" 2>/dev/null); [ -n "$p" ] && kill "$p" 2>/dev/null; wait "$SUP" 2>/dev/null; } 2>/dev/null
	SUP=
	sleep 0.05
}

# log is the live log.
log() { cat "$T/run/clockd.log" 2>/dev/null; }

# see greps the live log for $1 (up to $2 seconds of real time).
see() {
	i=0
	max=$(( ${2:-5} * 20 ))
	while ! log | grep -q -- "$1"; do
		i=$((i + 1))
		if [ $i -ge $max ]; then return 1; fi
		sleep 0.05
	done
	return 0
}

# file waits for a file to show up (up to $2 seconds of real time).
file() {
	i=0
	max=$(( ${2:-3} * 20 ))
	while [ ! -e "$1" ]; do
		i=$((i + 1))
		if [ $i -ge $max ]; then return 1; fi
		sleep 0.05
	done
	return 0
}

ok() { ran=$((ran + 1)); echo "ok   $1"; }
fail() {
	fails=$((fails + 1))
	ran=$((ran + 1))
	echo "FAIL $1: $2" >&2
	log | tail -n 12 | sed 's/^/       | /' >&2
}
check() { # check NAME CONDITION-DESC CMD...
	name=$1
	shift
	desc=$1
	shift
	if "$@"; then ok "$name: $desc"; else fail "$name" "$desc"; fi
}
is() { [ "$(cat "$1" 2>/dev/null)" = "$2" ]; }
has() { grep -q -- "$2" "$1" 2>/dev/null; }
count() { grep -c -- "$1" "$T/run/clockd.log" 2>/dev/null || true; }

wants() { # wants NAME: every test when nothing is named
	[ -z "$only" ] || case " $only " in *" $1 "*) return 0 ;; esac
	[ -z "$only" ]
}

# ---- the tests ----

# boot count, the good mark, and what the supervisor does with it
t_boot() {
	setup
	printf '0 30 good 1\n0 3600\n' > "$T/plan"
	start
	check boot "the boot is announced" see "boot 1 of 4 before rescue mode" 2
	check boot "the first boot is counted" is "$T/data/boot/count" 1
	check boot "the good mark is acted on" see "marked the boot good (ok)" 4
	check boot "the count is back to 0" is "$T/data/boot/count" 0
	check boot "slotctl commit was asked" has "$T/slotctl.log" "commit"
	check boot "techo5's try counter is cleared" has "$T/misc" "TECHO5-TRIES 0 healthy"
	stop
	# the supervisor restarted in the same boot: nothing counted again
	start
	check boot "a restart in the same boot is not a boot" see "restarted in the same boot" 2
	check boot "the count stayed 0" is "$T/data/boot/count" 0
	stop
	# the next boot: counted, and over the limit it is rescue at boot
	echo 3 > "$T/data/boot/count"
	rm -f "$T/run/booted"
	printf '0 30 good 1 rescue\n0 30 good 1 rescue\n0 3600\n' > "$T/rplan"
	printf '0 3600\n' > "$T/plan"
	start
	check boot "the fourth boot starts in rescue mode" see "3 boots in a row without a healthy clockd: rescue mode" 2
	check boot "rescue mode's clockd runs (-rescue)" see "starting clockd -rescue" 2
	check boot "the count starts over" is "$T/data/boot/count" 0
	check boot "rescue mode's mark counts as good" see "marked the boot good (rescue)" 4
	stop
}

# with halo's base (M7b): the mark goes through its halo-mark-good, which
# leaves /run/halo/healthy for that base's boot.sh to complete
t_markgood() {
	setup
	cat > "$T/bin/halo-mark-good" <<EOF
#!/bin/sh
# the base's mark script, as M7b's (a fake): slotctl commit, then the mark boot.sh watches
echo "halo-mark-good \$*" >> "$T/markgood.log"
echo "slotctl commit" >> "$T/slotctl.log"
mkdir -p "\$HALO_RUN" && : > "\$HALO_RUN/healthy"
EOF
	chmod 755 "$T/bin/halo-mark-good"
	printf '0 30 good 1\n0 3600\n' > "$T/plan"
	start "HALO_MARKGOOD=$T/bin/halo-mark-good"
	check markgood "the mark went through the base's script" file "$T/run/healthy" 4
	n=$(grep -c halo-mark-good "$T/markgood.log" 2>/dev/null)
	check markgood "the script was run once (got $n)" test "$n" = 1
	check markgood "the script did the commit (as M7b's does)" has "$T/slotctl.log" "commit"
	check markgood "the count is back to 0" is "$T/data/boot/count" 0
	check markgood "boot.sh's part (MISC) is left to boot.sh" sh -c "! grep -q 'TECHO5-TRIES 0 healthy' '$T/misc'"
	stop
}

# crash backoff, the crash record, the persistent log
t_backoff() {
	setup
	printf '1 1 say panic: one\n1 1 say panic: two\n1 1 say panic: three\n1 1 say panic: four\n0 3600\n' > "$T/plan"
	start
	check backoff "five runs were started" see "starting clockd (run 4)" 6
	stop
	n=$(count 'exited with 1 after')
	check backoff "every crash was logged (got $n)" test "$n" = 4
	# the gaps between the starts: the run (1 s) plus 3, 6, 12 s on the rig's scale
	gaps=$(log | grep 'halo-run\[' | grep 'starting clockd' | sed 's/.*halo-run\[\([0-9]*\)s\].*/\1/' | awk 'NR > 1 { print $1 - prev } { prev = $1 }' | tr '\n' ' ')
	pauses=$(log | grep 'next start in' | sed 's/.*next start in \([0-9]*\) s/\1/' | tr '\n' ' ')
	check backoff "the pause doubles: 3 6 12 24 s (got: $pauses; gaps $gaps)" test "$pauses" = "3 6 12 24 "
	check backoff "the last crash's trace is the record's end" sh -c "tail -c 300 '$T/data/log/last-crash.txt' | grep -q 'panic: four'"
	check backoff "the persistent log has the crashes" has "$T/data/log/clockd.log" "exited with 1 after 1 s"
}

# an update on trial that is confirmed: kept
t_trial_keep() {
	setup
	echo "1.0.0 1.1.0" > "$T/data/update/trial"
	echo "old" > "$T/data/models/old.json"
	mkdir -p "$T/data/update/prev"
	echo "new" > "$T/data/models/old.json"
	printf '0 60 commit 2\n0 3600\n' > "$T/plan"
	start
	check trial_keep "the trial run starts" see "update 1.0.0 1.1.0 on trial" 2
	check trial_keep "the confirmed update is left alone" sh -c "sleep 1.2; [ ! -e '$T/data/update/failed' ] && [ ! -e '$T/data/update/trial' ]"
	check trial_keep "the new file stays" sh -c "grep -q new '$T/data/models/old.json'"
	stop
}

# an update on trial that crashes: rolled back after three exits
t_trial_rollback() {
	setup
	echo "1.0.0 1.1.0" > "$T/data/update/trial"
	mkdir -p "$T/data/update/prev/models" "$T/data/bin"
	echo "old" > "$T/data/update/prev/models/x.json"
	echo "new" > "$T/data/models/x.json"
	echo "bin/tool" > "$T/data/update/added"
	echo "tool" > "$T/data/bin/tool"
	printf '1 1\n1 1\n1 1\n0 3600\n' > "$T/plan"
	start
	check trial_rollback "the rollback ran" see "failed (clockd exited 3 times): rolling back" 5
	check trial_rollback "the old file is back" sh -c "grep -q old '$T/data/models/x.json'"
	check trial_rollback "the added file is gone" sh -c "[ ! -e '$T/data/bin/tool' ]"
	check trial_rollback "the web UI's note is written" has "$T/data/update/failed" "1.0.0 1.1.0"
	check trial_rollback "the markers are gone" sh -c "[ ! -e '$T/data/update/trial' ] && [ ! -e '$T/data/update/tries' ] && [ ! -e '$T/data/update/prev' ] && [ ! -e '$T/data/update/added' ]"
	check trial_rollback "the old version runs after it" see "starting clockd (run 3)" 3
	stop
	# a swap cut by a power loss: undone at the next start
	setup
	echo "1.0.0 1.1.0" > "$T/data/update/swapping"
	mkdir -p "$T/data/update/prev/models"
	echo "old" > "$T/data/update/prev/models/x.json"
	printf '0 3600\n' > "$T/plan"
	start
	check trial_rollback "an interrupted swap is undone" see "failed (interrupted): rolling back" 2
	check trial_rollback "the old file is back after the swap" sh -c "grep -q old '$T/data/models/x.json'"
	stop
}

# an update on trial that hangs: killed after the time, counted as a try
t_trial_kill() {
	setup
	echo "1.0.0 1.1.0" > "$T/data/update/trial"
	printf '0 600\n0 3600\n' > "$T/plan"
	start "HALO_TRIAL_KILL=20"
	check trial_kill "the hanging trial is killed" see "still not confirmed after 20 s: killing clockd" 4
	check trial_kill "the kill counted as a try" is "$T/data/update/tries" 1
	check trial_kill "the crash record has the kill" has "$T/data/log/last-crash.txt" "killing clockd"
	stop
}

# rescue mode after five crashes, and the way out through its web UI
t_rescue() {
	setup
	printf '1 1\n1 1\n1 1\n1 1\n1 1\n1 1\n0 3600\n' > "$T/plan"
	printf '0 60 good 1\n0 60\n' > "$T/rplan"
	start
	check rescue "rescue mode after the fifth crash" see "rescue mode until the next power cycle" 8
	check rescue "clockd -rescue runs" see "starting clockd -rescue" 2
	check rescue "rescue mode marks the boot good" see "marked the boot good (rescue)" 3
	# a package installed from the rescue web UI: the next start tries it
	echo "1.1.0 1.2.0" > "$T/data/update/trial"
	{ kill "$(cat "$T/run/clockd.pid")"; } 2>/dev/null
	check rescue "an update installed in rescue mode is tried" see "installed from rescue mode: trying it" 3
	check rescue "the normal clockd runs the update" see "update 1.1.0 1.2.0 on trial" 2
	check rescue "it was counted as the first try" is "$T/data/update/tries" 1
	stop
}

# the hold pause: no clockd while the file is there
t_hold() {
	setup
	printf '0 3600\n' > "$T/plan"
	touch "$T/hold"
	start
	sleep 0.3
	check hold "nothing starts under the hold" sh -c "[ ! -e '$T/run/clockd.pid' ]"
	rm -f "$T/hold"
	check hold "it starts once the hold goes" see "starting clockd (run 0)" 2
	stop
}

# a restart on purpose (exit 0): quick, no crash record
t_planned() {
	setup
	printf '0 2\n0 3600\n' > "$T/plan"
	start
	check planned "the restart comes 3 s later" see "starting clockd (run 1)" 2
	check planned "the next start is 3 s later (not a backoff)" sh -c "grep -q 'next start in 3 s' '$T/run/clockd.log' && [ \"\$(grep -c 'next start in' '$T/run/clockd.log')\" = 1 ]"
	check planned "no crash record for it" sh -c "[ ! -e '$T/data/log/last-crash.txt' ]"
	stop
}

# the log: RAM live, flash persistent, both rotated
t_log() {
	setup
	big=$(head -c 400 /dev/zero | tr '\0' x)
	printf '0 2 say %s\n0 2 say %s\n0 2 say %s\n0 3600\n' "$big" "$big" "$big" > "$T/plan"
	start "HALO_LOG_MAX=500" "HALO_LIVE_MAX=900"
	check log "every run happened" see "starting clockd (run 3)" 4
	check log "the persistent log is kept near its size" sh -c "s=\$(stat -c %s '$T/data/log/clockd.log' 2>/dev/null || echo 0); [ \$s -le 500 ]"
	check log "the old copy is there" sh -c "[ -e '$T/data/log/clockd.log.1' ]"
	check log "the live log stays bounded" sh -c "[ \"\$(stat -c %s '$T/run/clockd.log')\" -le 900 ]"
	check log "what was rotated is on flash (the supervisor's lines and clockd's output)" sh -c "cat '$T/data/log/clockd.log.1' '$T/data/log/clockd.log' 2>/dev/null | grep -q 'starting clockd (run 2)' && cat '$T/data/log/clockd.log.1' '$T/data/log/clockd.log' 2>/dev/null | grep -q xxxxx"
	stop
}

# a wedged clockd (its heartbeat stops): killed; the watchdog, when on, is
# left to fire
t_wedge() {
	setup
	printf '0 600 freeze 2\n0 3600\n' > "$T/plan"
	: > "$T/wdt"
	start "HALO_WEDGE=3" "HALO_WDT=$T/wdt" "HALO_BB=$T/bin/bb"
	check wedge "the watchdog is on" see "hardware watchdog $T/wdt: fed every 5 s" 2
	check wedge "busybox watchdog got the device and the times" has "$T/wdt.log" "watchdog -F -t 5 -T 60 $T/wdt"
	check wedge "the wedged clockd is killed" see "wedged, killing it" 4
	check wedge "the feeding stopped" see "feeding stopped" 2
	check wedge "the crash record says why" has "$T/data/log/last-crash.txt" "stale"
	check wedge "clockd runs again" see "exited with 137" 2
	stop
	# without a watchdog the kill alone is the whole story
	setup
	printf '0 600 noalive\n0 3600\n' > "$T/plan"
	start "HALO_WEDGE=3"
	check wedge "no heartbeat is never judged wedged (a build from before it)" sh -c "sleep 0.8; ! grep -q wedged '$T/run/clockd.log'"
	stop
}

# a trial slot that never gets the mark: a reboot to spend its try
t_slot() {
	setup
	echo "trial 1" > "$T/store/slots/a.state"
	printf '0 3600\n' > "$T/plan"
	start "HALO_TRIAL_MAX=10"
	check slot "the trial slot is rebooted" see "on trial and clockd never marked the boot good after 10 s" 3
	check slot "reboot was called" file "$T/reboot.log" 3
	stop
	# a committed slot never reboots for it; the mark stops it for a trial one too
	setup
	echo "trial 1" > "$T/store/slots/a.state"
	printf '0 3600 good 1\n' > "$T/plan"
	start "HALO_TRIAL_MAX=10"
	check slot "a marked trial slot stays up" sh -c "sleep 1.5; [ ! -e '$T/reboot.log' ] && grep -q 'marked the boot good' '$T/run/clockd.log'"
	stop
}

# one supervisor at a time
t_single() {
	setup
	printf '0 3600\n' > "$T/plan"
	start
	see "starting clockd (run 0)" 2
	sh -c "HALO_DIR='$T/data' HALO_RUN='$T/run' HALO_BB= sh '$SRC'" 2>/dev/null
	check single "a second copy exits at once (rc $?)" test $? -eq 0
	n=$(count 'starting clockd')
	check single "and started nothing" test "$n" = 1
	stop
}

for t in boot markgood backoff trial_keep trial_rollback trial_kill rescue hold planned log wedge slot single; do
	if wants $t; then
		"t_$t"
	fi
done
rm -f "$T/plan.new" 2>/dev/null
echo "$((ran - fails)) of $ran checks passed"
[ $fails -eq 0 ]
