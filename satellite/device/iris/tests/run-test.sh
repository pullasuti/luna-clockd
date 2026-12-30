#!/bin/sh
# Tests of S46clockd and run.sh on the PC: a temporary directory, a fake clockd
# and fake mount, killall, pidof and setsid. Usage: sh run-test.sh [shell]
SRC=$(cd "$(dirname "$0")/.." && pwd)
SH=${1:-sh}
fails=0
ok() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1: $2"; fails=$((fails + 1)); fi; }

setup() {
	T=$(mktemp -d)
	mkdir -p "$T/f/bin" "$T/init" "$T/tmp" "$T/path"
	cp "$SRC/run.sh" "$SRC/noop.sh" "$SRC/udhcpc.sh" "$SRC/restart.sh" "$T/f/"
	chmod 755 "$T/f/noop.sh"
	for s in S42wifi S47kvs S48avs S80dnsmasq; do echo stock > "$T/init/$s"; done
	for c in mount killall setsid; do printf '#!/bin/sh\necho "%s $*" >> %s/calls\n' $c "$T" > "$T/path/$c"; done
	printf '#!/bin/sh\n[ -e %s/wpa ]\n' "$T" > "$T/path/pidof"
	mkdir -p "$T/net/wlan0"; : > "$T/wpa"
	chmod 755 "$T"/path/*
	: > "$T/calls"
	export CLOCKD_DIR=$T/f CLOCKD_TMP=$T/tmp CLOCKD_INITD=$T/init CLOCKD_NET=$T/net CLOCKD_TICK=0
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

[ $fails = 0 ] && echo "all ok" || echo "$fails failed"
[ $fails = 0 ]
