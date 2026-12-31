#!/bin/sh
# Tests of S46clockd and run.sh on the PC: a temporary directory, a fake clockd
# and fake mount, killall, pidof and setsid. Usage: sh run-test.sh [shell]
SRC=$(cd "$(dirname "$0")/.." && pwd)
SH=${1:-sh}
fails=0
ok() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1: $2"; fails=$((fails + 1)); fi; }
# a run cut short (a timeout) must not leave a supervisor behind
trap '[ -n "${T:-}" ] && [ -f "$T/tmp/clockd.launcher" ] && kill "$(cat "$T/tmp/clockd.launcher")" 2>/dev/null; [ -n "${T:-}" ] && [ -f "$T/tmp/clockd.pid" ] && kill "$(cat "$T/tmp/clockd.pid")" 2>/dev/null; :' EXIT

setup() {
	T=$(mktemp -d)
	mkdir -p "$T/f/bin" "$T/f/update" "$T/init" "$T/tmp" "$T/path"
	cp "$SRC/run.sh" "$SRC/noop.sh" "$SRC/udhcpc.sh" "$SRC/restart.sh" "$T/f/"
	chmod 755 "$T/f/noop.sh"
	for s in S42wifi S47kvs S48avs S80dnsmasq; do echo stock > "$T/init/$s"; done
	for c in mount killall setsid; do printf '#!/bin/sh\necho "%s $*" >> %s/calls\n' $c "$T" > "$T/path/$c"; done
	printf '#!/bin/sh\n[ -e %s/wpa ]\n' "$T" > "$T/path/pidof"
	mkdir -p "$T/net/wlan0"; : > "$T/wpa"
	for r in bt-dev:0 phy0:1 wifi:2; do
		mkdir -p "$T/rfkill/rfkill${r#*:}"; echo "${r%:*}" > "$T/rfkill/rfkill${r#*:}/name"; echo 1 > "$T/rfkill/rfkill${r#*:}/state"
	done
	chmod 755 "$T"/path/*
	: > "$T/calls"
	export CLOCKD_RFKILL=$T/rfkill CLOCKD_DIR=$T/f CLOCKD_TMP=$T/tmp CLOCKD_INITD=$T/init CLOCKD_NET=$T/net CLOCKD_TICK=0
	OLDPATH=$PATH PATH=$T/path:$PATH
}
teardown() { $SH "$T/f/run.sh" stop; PATH=$OLDPATH; rm -rf "$T"; }
clockd() { printf '#!/bin/sh\necho "run $*" >> %s/runs\n%s\n' "$T" "$1" > "$T/f/clockd"; chmod 755 "$T/f/clockd"; }

# the boot script covers the scripts that are there, only those, and starts run.sh
setup; clockd 'sleep 30'
$SH "$SRC/S46clockd" start; sleep 0.3
ok "covers S48avs" 'grep -q "mount -o bind $T/f/noop.sh $T/init/S48avs" "$T/calls"'
ok "covers three" '[ $(grep -c ^mount "$T/calls") = 3 ]'
ok "leaves the Wi-Fi script" '! grep -q S42wifi "$T/calls"'
ok "starts the supervisor" 'grep -q "setsid sh $T/f/run.sh" "$T/calls"'
ok "stock files unchanged" '[ "$(cat "$T/init/S48avs")" = stock ]'
teardown

# use-stock, or a missing part: the stock boots untouched
for how in 'touch $T/f/use-stock' 'rm $T/f/clockd' 'rm $T/f/run.sh' 'rm $T/f/noop.sh'; do
	setup; clockd 'sleep 30'; eval "$how"
	$SH "$SRC/S46clockd" start; rc=$?; sleep 0.1
	ok "hands off after: $how" '[ $rc = 0 ] && [ ! -s "$T/calls" ]'
	PATH=$OLDPATH; rm -rf "$T"
done

# Bluetooth stops and only its radio goes off; the USB port's program and adb stay
setup; clockd 'exec sleep 30'
$SH "$T/f/run.sh" & sleep 0.5
ok "its boot script first" 'grep -A1 -x "killall S44bluetooth" "$T/calls" | grep -qx "killall bluetoothd"'
ok "bluetooth stopped" 'grep -qx "killall bluetoothd" "$T/calls" && grep -qx "killall dbus-daemon" "$T/calls"'
ok "bluetooth radio off, Wi-Fi on" '[ "$(cat "$T"/rfkill/rfkill*/state | tr -d "\n")" = 011 ]'
echo 1 > "$T/rfkill/rfkill0/state"; $SH "$T/f/restart.sh" >/dev/null 2>&1
ok "clockd's radio stays on after that" '[ "$(cat "$T/rfkill/rfkill0/state")" = 1 ]'
ok "adb and its USB port left alone" '! grep -qE "adbd|usb_monitor|wpa_supplicant" "$T/calls"'
teardown
setup; clockd 'exec sleep 30'; : > "$T/f/use-bluetooth"
$SH "$T/f/run.sh" & sleep 0.5
ok "use-bluetooth keeps it" '! grep -qE "bluetoothd|patchram|dbus" "$T/calls" && [ "$(cat "$T/rfkill/rfkill0/state")" = 1 ] && grep -qx "killall tonly_ota" "$T/calls"'
teardown

# the address: ours with our busybox, else the stock's dhcpcd goes on
setup; clockd 'exec sleep 30'
$SH "$T/f/run.sh" & sleep 0.5
ok "no busybox of ours: dhcpcd stays" '! grep -q dhcpcd "$T/calls" && grep -qx "killall wifisvc" "$T/calls" && grep -qx "killall dnsmasq" "$T/calls"'
teardown
setup; clockd 'exec sleep 30'; printf '#!/bin/sh\n' > "$T/f/bin/busybox"; chmod 755 "$T/f/bin/busybox"
$SH "$T/f/run.sh" & sleep 0.5
ok "with it: dhcpcd stops" 'grep -qx "killall dhcpcd" "$T/calls"'
teardown

# the updater is the first program stopped; one supervisor only; stop ends both
setup; clockd 'exec sleep 30'
$SH "$T/f/run.sh" & sleep 0.5
ok "updater first" '[ "$(head -n 1 "$T/calls")" = "killall tonly_ota" ]'
ok "clockd runs" '[ "$(cat "$T/runs")" = "run " ]'
$SH "$T/f/run.sh"; ok "a second supervisor leaves" '[ $(wc -l < "$T/runs") = 1 ]'
p=$(cat "$T/tmp/clockd.pid"); s=$(cat "$T/tmp/clockd.launcher")
$SH "$T/f/run.sh" stop
ok "stop ends clockd and the supervisor" '! kill -0 $p 2>/dev/null && ! kill -0 $s 2>/dev/null'
teardown

# a restart on purpose is never a crash; five crashes in a row are
setup; clockd '[ $(wc -l < '"$T"'/runs) -ge 9 ] && exec sleep 30; exit 0'
$SH "$T/f/run.sh" & sleep 1.5
ok "nine restarts, no rescue" '[ $(grep -c "^run $" "$T/runs") = 9 ] && ! grep -q rescue "$T/runs"'
teardown
setup; clockd '[ "$1" = -rescue ] && exec sleep 30; exit 3'
$SH "$T/f/run.sh" & sleep 1.5
ok "rescue after five crashes" '[ $(grep -c "^run $" "$T/runs") = 5 ] && [ "$(tail -n 1 "$T/runs")" = "run -rescue" ]'
teardown

# clockd waits for the Wi-Fi interface and wpa_supplicant, but not for ever
setup; clockd 'exec sleep 30'; rmdir "$T/net/wlan0"; rm "$T/wpa"
CLOCKD_TICK=1 $SH "$T/f/run.sh" & sleep 1.5
ok "waits without Wi-Fi" '[ ! -e "$T/runs" ]'
mkdir "$T/net/wlan0"; sleep 1.2
ok "waits for wpa_supplicant" '[ ! -e "$T/runs" ]'
: > "$T/wpa"; sleep 1.5
ok "starts once Wi-Fi is up" '[ -e "$T/runs" ]'
teardown
setup; clockd 'exec sleep 30'; rm "$T/wpa"
$SH "$T/f/run.sh" & sleep 0.7
ok "starts without Wi-Fi in the end" '[ -e "$T/runs" ] && grep -q "no Wi-Fi after 30 s" "$T/tmp/clockd.log"'
teardown

# the log is moved aside once it is big (the clock has no stat program)
setup; clockd 'exec sleep 30'; head -c 5000 /dev/zero > "$T/tmp/clockd.log"
printf '#!/bin/sh\nexit 127\n' > "$T/path/stat"; chmod 755 "$T/path/stat"
CLOCKD_LOG_MAX=4000 $SH "$T/f/run.sh" & sleep 0.5
ok "big log moved aside" '[ -f "$T/tmp/clockd.log.1" ] && [ $(wc -c < "$T/tmp/clockd.log") -lt 1000 ]'
teardown

# ---- the boot script's way back (run.sh and clockd missing or broken) ----

# a broken run.sh: the previous version's, when the update kept it
setup; clockd 'exec sleep 30'
cp "$T/f/run.sh" "$T/run.sh"; mkdir -p "$T/f/update/prev"; cp "$T/run.sh" "$T/f/update/prev/run.sh"
echo 'if [ then' > "$T/f/run.sh"
$SH "$SRC/S46clockd" start; sleep 0.3
ok "a broken run.sh: the previous one starts" 'grep -q "setsid sh $T/f/update/prev/run.sh" "$T/calls" && grep -q "run.sh is broken" "$T/tmp/clockd.log"'
ok "the stock scripts are covered all the same" '[ $(grep -c ^mount "$T/calls") = 3 ]'
$SH "$T/f/update/prev/run.sh" stop; PATH=$OLDPATH; rm -rf "$T"

# nothing to run: hands off, the stock boots untouched (the log says why)
for how in 'echo "if [ then" > $T/f/run.sh; echo "if [" > $T/f/update/prev/run.sh' 'rm $T/f/run.sh $T/f/update/prev/run.sh'; do
	setup; clockd 'exec sleep 30'; mkdir -p "$T/f/update/prev"; cp "$T/f/run.sh" "$T/f/update/prev/run.sh"
	eval "$how"
	$SH "$SRC/S46clockd" start; rc=$?; sleep 0.1
	ok "hands off after: $how" '[ $rc = 0 ] && [ ! -s "$T/calls" ] && grep -q "S46clockd: no run.sh" "$T/tmp/clockd.log"'
	PATH=$OLDPATH; rm -rf "$T"
done

# clockd missing: cut off in the middle of an update's swap, run.sh is
# started to put it back; otherwise nothing starts
setup; clockd 'exec sleep 30'; rm "$T/f/clockd"
$SH "$SRC/S46clockd" start; sleep 0.1
ok "no clockd, no update: hands off" '[ ! -s "$T/calls" ] && grep -q "S46clockd: no clockd" "$T/tmp/clockd.log"'
mkdir -p "$T/f/update"; : > "$T/f/update/swapping"
$SH "$SRC/S46clockd" start; sleep 0.3
ok "no clockd under a swap: run.sh starts" 'grep -q "setsid sh $T/f/run.sh" "$T/calls"'
teardown

# ---- the update trial (device/iris/run.sh, as the Essential's start.sh) ----
# With the time scale at a second: the fake clockd of each test is written
# per run through plan files, as the Dot's tests do (device/dot/tests).
plan_clockd() { # plan_clockd FILE: the fake clockd takes the first line of FILE at each start: "<exit> <seconds> [commit N]"
	cat > "$T/f/clockd" <<EOF
#!/bin/sh
plan=\$1
[ -n "\$plan" ] || plan=$T/plan
line=\$(head -n 1 "\$plan" 2>/dev/null)
tail -n +2 "\$plan" > "\$plan.new" 2>/dev/null && mv -f "\$plan.new" "\$plan"
case "\$line" in '') line="0 3600" ;; esac
rc=\${line%% *}
rest=\${line#* }
secs=\${rest%% *}
words=\${rest#* }
commitat=
for w in \$words; do
	case \$w in commit) next=1; continue ;; esac
	[ -n "\$next" ] && commitat=\$w && next=
done
t=0
while [ \$t -lt \$secs ]; do
	if [ -n "\$commitat" ] && [ \$t -ge "\$commitat" ] && [ -f "$T/f/update/trial" ]; then rm -f "$T/f/update/trial" "$T/f/update/tries"; commitat=; fi
	sleep 1
	t=\$((t + 1))
done
exit \$rc
EOF
	chmod 755 "$T/f/clockd"
}
# start_trial runs the supervisor at a second per second with the trial kill at KILL seconds
start_trial() { ( CLOCKD_TICK=1 CLOCKD_TRIAL_KILL=${1:-3} $SH "$T/f/run.sh" 2>/dev/null & ); sleep 0.3; }
log_has() { grep -q -- "$1" "$T/tmp/clockd.log" 2>/dev/null; }
wait_log() { # wait_log TEXT SECONDS
	i=0; max=$((${2:-6} * 10))
	while ! log_has "$1"; do i=$((i + 1)); [ $i -ge $max ] && return 1; sleep 0.1; done
}

# an update on trial that clockd confirms: kept, the kill timer fires at nothing
setup; plan_clockd
echo "1.0.0 1.1.0" > "$T/f/update/trial"; : > "$T/f/update/tries"
echo "old" > "$T/f/models_old"; mkdir -p "$T/f/update/prev"; echo "older" > "$T/f/update/prev/clockd"
printf '0 4 commit 1\n0 3600\n' > "$T/plan"
start_trial 2
ok "the trial is announced" 'wait_log "update 1.0.0 1.1.0 on trial" 3'
ok "the trial counts its tries" '[ "$(cat "$T/f/update/tries" 2>/dev/null)" = 1 ]'
ok "a confirmed update is kept" 'sleep 2.5; [ ! -e "$T/f/update/trial" ] && [ ! -e "$T/f/update/failed" ] && [ -f "$T/f/update/prev/clockd" ]'
ok "a running trial is not killed" '! log_has "killing clockd"'
teardown

# an update on trial that keeps exiting: rolled back after three exits
setup; plan_clockd
echo "1.0.0 1.1.0" > "$T/f/update/trial"
mkdir -p "$T/f/update/prev/bin"; echo "old" > "$T/f/update/prev/models_x"; echo "bin" > "$T/f/update/prev/bin/tool"
echo "new" > "$T/f/models_x"; echo "tool" > "$T/f/bin/tool"; mkdir -p "$T/f/bin"
echo "models_y" > "$T/f/update/added"; echo "y" > "$T/f/models_y"
printf '1 0\n1 0\n1 0\n0 3600\n' > "$T/plan"
( $SH "$T/f/run.sh" 2>/dev/null & ); sleep 0.5
ok "the rollback ran after three exits" 'log_has "update 1.0.0 1.1.0 failed (clockd exited 3 times): rolling back"'
ok "the old files are back" '[ "$(cat "$T/f/models_x")" = old ] && [ "$(cat "$T/f/bin/tool")" = bin ]'
ok "the added file is gone" '[ ! -e "$T/f/models_y" ]'
ok "the web UI's note is written" 'grep -q "^1.0.0 1.1.0 .* clockd exited 3 times" "$T/f/update/failed"'
ok "the markers are gone" '[ ! -e "$T/f/update/trial" ] && [ ! -e "$T/f/update/tries" ] && [ ! -e "$T/f/update/prev" ] && [ ! -e "$T/f/update/added" ]'
ok "the old version runs after it" 'log_has "starting clockd  (run 3)"'
teardown

# a swap cut by a power loss: undone at the next start, before clockd (the
# old clockd goes back in place, the markers go)
setup; plan_clockd
echo "1.0.0 1.1.0" > "$T/f/update/swapping"
mkdir -p "$T/f/update/prev"; cp "$T/f/clockd" "$T/f/update/prev/clockd"; echo "new" > "$T/f/clockd"
printf '0 3600\n' > "$T/plan"
( $SH "$T/f/run.sh" 2>/dev/null & ); sleep 0.5
ok "an interrupted swap is undone" 'log_has "update 1.0.0 1.1.0 failed (interrupted): rolling back" && grep -q "^#!/bin/sh" "$T/f/clockd"'
ok "the markers are gone after it" '[ ! -e "$T/f/update/prev" ] && [ ! -e "$T/f/update/swapping" ]'
ok "the old clockd runs after it" 'log_has "starting clockd  (run 0)" && ! log_has "exited with 126"'
teardown

# an update on trial that hangs: killed after the time, counted as a try
setup; plan_clockd
echo "1.0.0 1.1.0" > "$T/f/update/trial"
printf '0 600\n0 3600\n' > "$T/plan"
start_trial 1
ok "the hanging trial is killed after the time" 'wait_log "still not confirmed after 1 s: killing clockd" 4'
ok "it was a kill" 'log_has "exited with 137"'
ok "the kill counted as a try: the second run starts under the trial" 'wait_log "starting clockd  (run 1) (update 1.0.0 1.1.0 on trial)" 6 && [ "$(cat "$T/f/update/tries")" = 2 ]'
teardown

# the kill timer off (0): a hanging trial runs on
setup; plan_clockd
echo "1.0.0 1.1.0" > "$T/f/update/trial"
printf '0 600\n0 3600\n' > "$T/plan"
( CLOCKD_TRIAL_KILL=0 $SH "$T/f/run.sh" 2>/dev/null & ); sleep 0.5
ok "no kill with the timer off" '! log_has "killing clockd" && [ ! -e "$T/f/update/failed" ]'
teardown

# an update installed from rescue mode's web UI: the next start tries it
setup; plan_clockd
printf '1 0\n1 0\n1 0\n1 0\n1 0\n0 3600 commit 1\n' > "$T/plan"
( CLOCKD_TRIAL_KILL=0 $SH "$T/f/run.sh" 2>/dev/null & ); sleep 0.5
ok "rescue mode runs" 'log_has "starting clockd -rescue (run 5)" && ! log_has "run 6"'
echo "1.1.0 1.2.0" > "$T/f/update/trial"
kill "$(cat "$T/tmp/clockd.pid")"
ok "the update from rescue mode is tried by the normal clockd" 'wait_log "installed from rescue mode: trying it" 3 && log_has "starting clockd  (run 6) (update 1.1.0 1.2.0 on trial)"'
ok "with its own tries, not rescue mode again" '! log_has "failed 6 times" && ! log_has "starting clockd -rescue (run 6)"'
ok "and confirmed by the normal clockd" 'sleep 1.5; [ ! -e "$T/f/update/trial" ] && [ ! -e "$T/f/update/failed" ]'
teardown

# the stock's inetd (telnetd as root) is stopped with the others; our
# dropbear runs by keys only, once
setup; clockd 'exec sleep 30'
mkdir -p "$T/f/ssh"; echo "key" > "$T/f/ssh/authorized_keys"; mkdir -p "$T/f/bin"
printf '#!/bin/sh\necho "dropbearmulti $*" >> %s/calls\n' "$T" > "$T/f/bin/dropbearmulti"; chmod 755 "$T/f/bin/dropbearmulti"
( $SH "$T/f/run.sh" 2>/dev/null & ); sleep 0.5
ok "inetd is stopped" 'grep -q "killall inetd" "$T/calls"'
ok "dropbear runs with keys only" 'grep -q "dropbearmulti dropbear -R -s -g -D $T/f/ssh -P $T/tmp/dropbear.pid" "$T/calls"'
$SH "$T/f/run.sh" stop
ok "dropbear started once" '[ $(grep -c "^dropbearmulti" "$T/calls") = 1 ]'
teardown

[ $fails = 0 ] && echo "all ok" || echo "$fails failed"
[ $fails = 0 ]
