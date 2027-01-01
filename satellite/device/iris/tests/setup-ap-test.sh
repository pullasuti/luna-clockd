#!/bin/sh
# setup-ap.sh's tests on the PC, with no clock: paths under a temporary
# directory and fake iw, hostapd, ifconfig, iptables, busybox, clockd, sleep,
# killall and pidof that write their calls down. The fake iptables keeps what
# it was asked for (the chain, the jump in INPUT, the drop in FORWARD), so the
# tests see what a failed start left behind. Nothing here runs the real
# programs. Usage: sh setup-ap-test.sh [shell]
#
# The shell is what setup-ap.sh runs with (default: sh); busybox sh runs it
# too, the shell the clock has. One line per test, "ok" or "FAIL" with what was
# wrong; exit 1 when one failed.
SRC=$(cd "$(dirname "$0")/.." && pwd)/setup-ap.sh
[ -f "$SRC" ] || { echo "missing $SRC" >&2; exit 2; }
SH=${1:-sh}
REAL_SLEEP=$(command -v sleep) # the fakes' own sleeps: not the short fake
OLDPATH=$PATH
fails=0
T=
# Addresses in two halves: no full one stands in the source (the leak check
# refuses one). W: wlan0's; U: the driver's own for uap0; LA: wlan0's with the
# locally administered bit set already.
W="d8:bb:c1:""dd:ee:ff"
U="02:bb:c1:""dd:ee:fe"
LA="02:bb:c1:""dd:ee:ff"
BSSID="00:11:22:""33:44:55"
# what the script makes of them: DA from W (the locally administered bit), LAD
# from LA (that bit was set: the last octet differs too)
DA="da:bb:c1:""dd:ee:ff"
LAD="02:bb:c1:""dd:ee:fd"
export U BSSID

ok() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1: $2"; fails=$((fails + 1)); fi; }
first() { grep -n "^$1" "$T/calls" | head -n 1 | cut -d: -f1; }
# calls: the lines of the record that start with the given words
calls() { grep "^$1" "$T/calls"; }

# ---- the scaffolding ----

# iptables_fake FILE MARK writes a fake iptables: it writes its calls down and
# keeps what it was asked for (the chain, the jump in INPUT, the drop in
# FORWARD) as files under $T; a delete succeeds once per rule that is there,
# as the real one; the IPT_FAILth call fails. MARK is touched on every call.
iptables_fake() {
	sed "s/@MARK@/$2/" > "$1" <<'EOF'
#!/bin/sh
n=$(( $(cat "$T/ipt-n") + 1 )); echo $n > "$T/ipt-n"
echo "iptables $*" >> "$T/calls"
touch "$T/@MARK@"
[ "$n" = "$IPT_FAIL" ] && { echo "iptables v1.8.3 (legacy): Problem with the rules"; exit 1; }
case "$1 $2" in
"-N CLOCKSETUP") touch "$T/ipt-chain" ;;
"-X CLOCKSETUP") [ -e "$T/ipt-chain" ] && rm -f "$T/ipt-chain" || exit 1 ;;
"-F CLOCKSETUP") [ -e "$T/ipt-chain" ] || exit 1 ;;
"-D INPUT") [ -e "$T/ipt-in" ] && rm -f "$T/ipt-in" || exit 1 ;;
"-D FORWARD") [ -e "$T/ipt-fw" ] && rm -f "$T/ipt-fw" || exit 1 ;;
"-I INPUT") touch "$T/ipt-in" ;;
"-I FORWARD") touch "$T/ipt-fw" ;;
"-A CLOCKSETUP") [ -e "$T/ipt-chain" ] || exit 1 ;;
esac
exit 0
EOF
}

teardown() {
	for p in "$T/tmp/clockd-ap/hostapd.pid" "$T/tmp/clockd-setup/udhcpd.pid" "$T/hostapd.seen"; do
		[ -f "$p" ] && kill "$(cat "$p")" 2>/dev/null
	done
	unset FREQ WFREQ IPT_FAIL
	PATH=$OLDPATH
	rm -rf "$T"
}

# setup: a fresh clock directory ($T/f, with our busybox and iptables in bin/
# and clockd for the channel fallback), RAM ($T/tmp), /sys/class/net with wlan0
# ($T/net), the IPv6 settings ($T/sys), the fakes ($T/path) and an empty record.
# wlan0's address is $W; uap0 gets the driver's own one ($U) unless
# $T/same-mac exists.
setup() {
	T=$(mktemp -d)
	export T
	mkdir -p "$T/f/bin" "$T/tmp" "$T/net/wlan0" "$T/sys/uap0" "$T/path"
	echo "$W" > "$T/net/wlan0/address"
	: > "$T/calls"
	echo 0 > "$T/ipt-n"
	export FREQ= WFREQ= IPT_FAIL=
	cat > "$T/path/iw" <<'EOF'
#!/bin/sh
echo "iw $*" >> "$T/calls"
case "$1 $2 $3 $4 $5" in
"dev wlan0 interface add uap0")
	[ -e "$T/no-uap0" ] && { echo "command failed: Device or resource busy (-16)"; exit 1; }
	[ -e "$T/uap0-never" ] && exit 0
	mkdir -p "$T/net/uap0"
	if [ -e "$T/same-mac" ]; then cp "$T/net/wlan0/address" "$T/net/uap0/address"; else echo "$U" > "$T/net/uap0/address"; fi
	;;
"dev uap0 del"*) rm -rf "$T/net/uap0" ;;
"dev wlan0 link"*) [ -n "$FREQ" ] && printf 'Connected to %s (on wlan0)\n\tSSID: home\n\tfreq: %s\n\tsignal: -50 dBm\n' "$BSSID" "$FREQ" ;;
"dev uap0 info"*) [ -e "$T/ap-up" ] && { echo "uap0 ifindex 5"; echo "	type AP"; } ;;
esac
exit 0
EOF
	cat > "$T/path/hostapd" <<EOF
#!/bin/sh
echo "hostapd \$*" >> "\$T/calls"
[ -e "$T/hostapd-fail" ] && { echo "hostapd: could not set up uap0"; exit 1; }
cp "\$3" "\$T/hostapd.conf"
echo \$\$ > "\$T/hostapd.seen"
touch "\$T/ap-up"
exec $REAL_SLEEP 60
EOF
	cat > "$T/path/ifconfig" <<'EOF'
#!/bin/sh
echo "ifconfig $*" >> "$T/calls"
case "$1 $2" in
"uap0 up") [ -e "$T/if-up-fail" ] && { echo "ifconfig: SIOCSIFFLAGS: Operation not permitted"; exit 1; } ;;
"uap0 hw") [ -e "$T/if-hw-fail" ] && { echo "ifconfig: SIOCSIFHWADDR: Operation not supported"; exit 1; }; echo "$4" > "$T/uap0-mac" ;;
esac
exit 0
EOF
	# iptables: the chain, the jump in INPUT and the drop in FORWARD are files;
	# a delete succeeds once per rule that is there (as the real one); the
	# IPT_FAILth call fails. iptables_fake FILE MARK: the mark is touched on
	# every call, to tell ours from the system's.
	iptables_fake "$T/path/iptables" stock-ipt
	iptables_fake "$T/f/bin/iptables" our-ipt
	# our busybox: udhcpd (like the real one it goes to the background at once,
	# its pid in the file its config names, and stays) and dumpleases
	cat > "$T/f/bin/busybox" <<EOF
#!/bin/sh
echo "busybox \$*" >> "\$T/calls"
case "\$1" in
udhcpd)
	[ -e "\$T/udhcpd-fail" ] && { echo "udhcpd: can't setup listening socket"; exit 1; }
	[ -e "\$T/udhcpd-silent" ] && exit 0
	( exec $REAL_SLEEP 60 ) &
	echo \$! > "\$(sed -n 's/^pidfile //p' "\$2")"
	;;
dumpleases) echo "Mac Address       IP-Address      Expires seconds"; echo "02:11:22: 192.168.255.250 900 900" ;;
esac
exit 0
EOF
	cat > "$T/f/clockd" <<'EOF'
#!/bin/sh
echo "clockd $*" >> "$T/calls"
[ "$1 $2" = "-wpa STATUS" ] && printf 'wpa_state=COMPLETED\nssid=home\n\nfreq=%s\n' "$WFREQ"
exit 0
EOF
	printf '#!/bin/sh\nexec %s 0.05\n' "$REAL_SLEEP" > "$T/path/sleep"
	for c in killall pidof; do printf '#!/bin/sh\necho "%s $*" >> "%s/calls"\nexit 1\n' $c "$T" > "$T/path/$c"; done
	chmod 755 "$T/path"/* "$T/f/bin"/* "$T/f/clockd"
	PATH=$T/path:$OLDPATH
	export PATH CLOCKD_DIR=$T/f CLOCKD_TMP=$T/tmp CLOCKD_NET=$T/net CLOCKD_SYSCTL=$T/sys
}

# run: setup-ap.sh on the fake clock, with the given shell (unquoted: "busybox
# sh" is two words); its output (stdout and stderr)
run() { $SH "$SRC" "$@" 2>&1; }
# firewall_off: the fake iptables has nothing of ours left
firewall_off() { [ ! -e "$T/ipt-chain" ] && [ ! -e "$T/ipt-in" ] && [ ! -e "$T/ipt-fw" ]; }
# nothing_started: no access point, hostapd, address or DHCP was asked for
nothing_started() { [ -z "$(calls iw)" ] && [ -z "$(calls hostapd)" ] && [ -z "$(calls ifconfig)" ] && [ -z "$(calls busybox)" ]; }

# ---- a first start: nothing saved, no client ----

setup
out=$(run start LenovoClock-1A2B); rc=$?
ok "start: the line clockd logs" '[ $rc = 0 ] && [ "$out" = "setup hotspot \"LenovoClock-1A2B\" on channel 6, 192.168.255.249, open" ]'
ok "the firewall goes up before the access point" '[ -n "$(first iptables)" ] && [ "$(first iptables)" -lt "$(first "iw dev wlan0 interface add")" ]'
ok "uap0 is made on wlan0" '[ -e "$T/net/uap0" ] && grep -qx "iw dev wlan0 interface add uap0 type __ap" "$T/calls"'
ok "hostapd runs with our config, from the RAM directory" 'grep -qx "hostapd -e $T/tmp/clockd-ap/entropy.bin $T/tmp/clockd-ap/hostapd.conf" "$T/calls" && [ -e "$T/ap-up" ]'
ok "hostapd's directory is root-only" '[ "$(stat -c %a "$T/tmp/clockd-ap")" = 700 ]'
ok "config: uap0, nl80211, channel 6, the name, open" 'grep -qx "interface=uap0" "$T/hostapd.conf" && grep -qx "driver=nl80211" "$T/hostapd.conf" && grep -qx "channel=6" "$T/hostapd.conf" && grep -qx "hw_mode=g" "$T/hostapd.conf" && grep -qx "ssid=LenovoClock-1A2B" "$T/hostapd.conf" && ! grep -q "^wpa\|^rsn" "$T/hostapd.conf"'
ok "uap0 up before hostapd, then its address" '[ "$(first "ifconfig uap0 up$")" -lt "$(first hostapd)" ] && grep -qx "ifconfig uap0 192.168.255.249 netmask 255.255.255.248 up" "$T/calls"'
ok "IPv6 off on uap0" '[ "$(cat "$T/sys/uap0/disable_ipv6" 2>/dev/null)" = 1 ]'
ok "DHCP: our busybox udhcpd, config and pid file in RAM, it runs" 'grep -qx "busybox udhcpd $T/tmp/clockd-setup/udhcpd.conf" "$T/calls" && grep -qx "interface uap0" "$T/tmp/clockd-setup/udhcpd.conf" && grep -qx "start 192.168.255.250" "$T/tmp/clockd-setup/udhcpd.conf" && grep -qx "end 192.168.255.254" "$T/tmp/clockd-setup/udhcpd.conf" && grep -qx "opt router 192.168.255.249" "$T/tmp/clockd-setup/udhcpd.conf" && grep -qx "opt dns 192.168.255.249" "$T/tmp/clockd-setup/udhcpd.conf" && grep -qx "pidfile $T/tmp/clockd-setup/udhcpd.pid" "$T/tmp/clockd-setup/udhcpd.conf" && kill -0 "$(cat "$T/tmp/clockd-setup/udhcpd.pid")" 2>/dev/null'
ok "the driver gave uap0 its own address: left alone" '! grep -q "^ifconfig uap0 hw" "$T/calls"'
ok "firewall: DHCP, DNS (udp, tcp), port 80 and ping in; the rest dropped; nothing forwarded" '[ $(calls "iptables -A CLOCKSETUP" | grep -c -- "-j ACCEPT$") = 5 ] && grep -qx "iptables -A CLOCKSETUP -p udp --dport 67 -j ACCEPT" "$T/calls" && grep -qx "iptables -A CLOCKSETUP -p udp --dport 53 -j ACCEPT" "$T/calls" && grep -qx "iptables -A CLOCKSETUP -p tcp --dport 53 -j ACCEPT" "$T/calls" && grep -qx "iptables -A CLOCKSETUP -p tcp --dport 80 -j ACCEPT" "$T/calls" && grep -qx "iptables -A CLOCKSETUP -p icmp -j ACCEPT" "$T/calls" && grep -qx "iptables -A CLOCKSETUP -j DROP" "$T/calls" && grep -qx "iptables -I INPUT 1 -i uap0 -j CLOCKSETUP" "$T/calls" && grep -qx "iptables -I FORWARD 1 -i uap0 -j DROP" "$T/calls"'
ok "firewall: uap0 only (usb0 and wlan0 in no rule), the filter table only" '! calls iptables | grep -q "usb0\|wlan0\| -t \| -P "'
ok "our iptables is preferred" '[ -e "$T/our-ipt" ] && [ ! -e "$T/stock-ipt" ]'
ok "nothing under /data but what was there" '[ "$(ls "$T/f" | tr "\n" " ")" = "bin clockd " ]'
ok "nothing is killed by name" '! grep -q "^killall\|^pidof" "$T/calls"'
ok "status: running, with the leases" '[ "$(run status | head -n 1)" = running ] && [ "$(run status | wc -l)" = 3 ]'
hpid=$(cat "$T/tmp/clockd-ap/hostapd.pid"); upid=$(cat "$T/tmp/clockd-setup/udhcpd.pid")
ok "the pid files name the running fakes" 'kill -0 "$hpid" 2>/dev/null && kill -0 "$upid" 2>/dev/null'
out=$(run stop); rc=$?
ok "stop: the line, hostapd and udhcpd end, uap0 goes, the firewall goes" '[ $rc = 0 ] && [ "$out" = "setup hotspot stopped" ] && ! kill -0 "$hpid" 2>/dev/null && ! kill -0 "$upid" 2>/dev/null && [ ! -e "$T/net/uap0" ] && firewall_off && [ ! -e "$T/tmp/clockd-ap" ] && [ ! -e "$T/tmp/clockd-setup/udhcpd.pid" ]'
ok "stop deletes uap0 after hostapd" 'grep -qx "iw dev uap0 del" "$T/calls" && [ "$(first "iw dev uap0 del")" -gt "$(first "ifconfig uap0 down")" ]'
ok "status: stopped" '[ "$(run status)" = stopped ]'
# a pid file without a pid is no running program (busybox's kill -0 "" says yes)
mkdir -p "$T/tmp/clockd-ap"; echo > "$T/tmp/clockd-ap/hostapd.pid"
ok "status with an empty pid file: stopped" '[ "$(run status)" = stopped ]'
echo 4d > "$T/tmp/clockd-ap/hostapd.pid"
ok "status with a damaged pid file: stopped" '[ "$(run status)" = stopped ]'
: > "$T/tmp/clockd-setup/udhcpd.pid"
out=$(run stop)
ok "stop with empty pid files: the line, the files gone, nothing touched" '[ "$out" = "setup hotspot stopped" ] && [ ! -e "$T/tmp/clockd-ap/hostapd.pid" ] && [ ! -e "$T/tmp/clockd-setup/udhcpd.pid" ] && [ "$(grep -c "^ifconfig uap0 down" "$T/calls")" = 1 ]'
c=$(grep -c "^ifconfig\|^iw\|^hostapd\|^busybox" "$T/calls")
out=$(run stop)
ok "stop again with nothing running: the line, nothing touched" '[ "$out" = "setup hotspot stopped" ] && [ "$(grep -c "^ifconfig\|^iw\|^hostapd\|^busybox" "$T/calls")" = "$c" ]'
teardown

# ---- the channel: the client's on 2.4 GHz, else 6 ----

for c in 2412:1 2437:6 2452:9 2462:11 2472:13 2484:14 5180:6 2410:6 5955:6; do
	f=${c%:*}; want=${c#*:}
	setup; export FREQ=$f
	out=$(run start LenovoClock-1A2B); rc=$?
	ok "client on $f MHz: channel $want" '[ $rc = 0 ] && grep -qx "channel=$want" "$T/hostapd.conf" && case "$out" in *"on channel $want, "*) true ;; *) false ;; esac'
	unset FREQ
	teardown
done
setup; export WFREQ=2457
out=$(run start LenovoClock-1A2B); rc=$?
ok "no link output: wpa_supplicant's status says channel 10" '[ $rc = 0 ] && grep -qx "channel=10" "$T/hostapd.conf" && grep -qx "clockd -wpa STATUS" "$T/calls"'
teardown
setup; export FREQ=2412 WFREQ=2457
out=$(run start LenovoClock-1A2B); rc=$?
ok "the link's frequency wins; wpa_supplicant not asked" '[ $rc = 0 ] && grep -qx "channel=1" "$T/hostapd.conf" && ! grep -q "^clockd" "$T/calls"'
teardown

# ---- the key: WPA2 with it, never open without a good one ----

K=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
setup; printf '%s\n' "$K" > "$T/f/hotspot.key"
out=$(run start LenovoClock-1A2B); rc=$?
ok "key file: WPA2 with the key, the line says so" '[ $rc = 0 ] && grep -qx "auth_algs=1" "$T/hostapd.conf" && grep -qx "wpa=2" "$T/hostapd.conf" && grep -qx "wpa_key_mgmt=WPA-PSK" "$T/hostapd.conf" && grep -qx "rsn_pairwise=CCMP" "$T/hostapd.conf" && grep -qx "wpa_psk=$K" "$T/hostapd.conf" && case "$out" in *"with a password"*) true ;; *) false ;; esac'
ok "the key file is the only thing under /data" '[ "$(ls "$T/f" | tr "\n" " ")" = "bin clockd hotspot.key " ]'
teardown
n=0
for bad in 1234 "$(printf '%063d' 0)" zz "$(printf '%064d' 0)"x ""; do
	n=$((n + 1))
	setup; printf '%s' "$bad" > "$T/f/hotspot.key"
	out=$(run start LenovoClock-1A2B); rc=$?
	ok "key file bad ($n): not starting the hotspot open, nothing started" '[ $rc = 1 ] && [ "$out" = "hotspot.key is not a 64-digit key: not starting the hotspot open (set it again with install-clock-alexa.sh --hotspot-password)" ] && nothing_started && ! grep -q "^iptables -N\|^iptables -I\|^iptables -A" "$T/calls" && firewall_off'
	teardown
done

# ---- no firewall, no busybox: no hotspot ----

# (a machine with an iptables of its own can't run the first one: the script
# would find it)
if (PATH=$OLDPATH:/usr/sbin:/sbin:/usr/bin:/bin command -v iptables) >/dev/null 2>&1; then
	echo "skip no iptables on the system: this machine has one"
else
	setup; rm "$T/f/bin/iptables" "$T/path/iptables"
	out=$(run start LenovoClock-1A2B); rc=$?
	ok "no iptables anywhere: no hotspot, nothing started" '[ $rc = 1 ] && [ "$out" = "missing $T/f/bin/iptables and no iptables on the system: not starting a hotspot without a firewall" ] && nothing_started'
	teardown
fi
setup; rm "$T/f/bin/iptables"
out=$(run start LenovoClock-1A2B); rc=$?
ok "no iptables of ours: the system's" '[ $rc = 0 ] && [ -e "$T/stock-ipt" ] && grep -qx "iptables -N CLOCKSETUP" "$T/calls"'
teardown
setup; rm "$T/f/bin/busybox"
out=$(run start LenovoClock-1A2B); rc=$?
ok "no busybox of ours: no hotspot, nothing started, no firewall" '[ $rc = 1 ] && [ "$out" = "missing $T/f/bin/busybox: the hotspot needs its DHCP server (udhcpd)" ] && nothing_started && ! grep -q "^iptables -N\|^iptables -I\|^iptables -A" "$T/calls"'
teardown

# ---- every failure cleans up ----

# IPT_FAIL counts every iptables call: the two clears at the start are 1-8, the
# chain is 9, the rules 10-15, the jump in INPUT 16, the drop in FORWARD 17.
for n in 9 13 16 17; do
	setup; export IPT_FAIL=$n
	out=$(run start LenovoClock-1A2B); rc=$?
	ok "iptables fails at call $n: firewall rules failed (after its own message), nothing started, firewall off" '[ $rc = 1 ] && case "$out" in *"firewall rules failed") true ;; *) false ;; esac && nothing_started && firewall_off'
	teardown
done
setup; touch "$T/no-uap0"
out=$(run start LenovoClock-1A2B); rc=$?
ok "uap0 can't be made: no hostapd, firewall off" '[ $rc = 1 ] && [ "$out" = "uap0 could not be made on wlan0: command failed: Device or resource busy (-16)" ] && ! grep -q "^hostapd\|^ifconfig\|^busybox" "$T/calls" && firewall_off'
teardown
setup; touch "$T/uap0-never"
out=$(run start LenovoClock-1A2B); rc=$?
ok "uap0 never appears: no hostapd, firewall off" '[ $rc = 1 ] && [ "$out" = "uap0 did not appear" ] && ! grep -q "^hostapd\|^ifconfig\|^busybox" "$T/calls" && firewall_off'
teardown
setup; touch "$T/if-up-fail"
out=$(run start LenovoClock-1A2B); rc=$?
ok "uap0 won't come up: no hostapd, firewall off" '[ $rc = 1 ] && case "$out" in *"uap0 would not come up"*) true ;; *) false ;; esac && ! grep -q "^hostapd\|^busybox" "$T/calls" && firewall_off && [ ! -e "$T/net/uap0" ]'
teardown
setup; touch "$T/hostapd-fail"
out=$(run start LenovoClock-1A2B); rc=$?
ok "hostapd fails: the log's last lines, uap0 gone, firewall off, no DHCP" '[ $rc = 1 ] && [ "$out" = "hostapd did not start the access point: hostapd: could not set up uap0" ] && ! grep -q "^busybox" "$T/calls" && [ ! -e "$T/net/uap0" ] && [ ! -e "$T/tmp/clockd-ap" ] && firewall_off'
teardown
setup; touch "$T/udhcpd-fail"
out=$(run start LenovoClock-1A2B); rc=$?
hpid=$(cat "$T/hostapd.seen")
ok "udhcpd fails: its log, hostapd ended, uap0 gone, firewall off" '[ $rc = 1 ] && [ "$out" = "udhcpd: can'"'"'t setup listening socket" ] && ! kill -0 "$hpid" 2>/dev/null && [ ! -e "$T/net/uap0" ] && firewall_off && [ ! -e "$T/tmp/clockd-ap" ] && [ ! -e "$T/tmp/clockd-setup/udhcpd.pid" ]'
teardown
setup; touch "$T/udhcpd-silent"
out=$(run start LenovoClock-1A2B); rc=$?
ok "udhcpd ends at once: its log, everything undone" '[ $rc = 1 ] && [ "$out" = "udhcpd did not start: " ] && [ ! -e "$T/net/uap0" ] && firewall_off'
teardown
setup; run start LenovoClock-1A2B >/dev/null; hpid=$(cat "$T/hostapd.seen"); touch "$T/udhcpd-fail"
out=$(run start LenovoClock-1A2B); rc=$?
ok "a start over a running hotspot that fails: the old one is gone too" '[ $rc = 1 ] && ! kill -0 "$hpid" 2>/dev/null && [ ! -e "$T/net/uap0" ] && firewall_off'
teardown

# ---- the address: wlan0's own on uap0 is changed ----

setup; touch "$T/same-mac"
out=$(run start LenovoClock-1A2B); rc=$?
ok "uap0 with wlan0's address: a locally administered one derived from it" '[ $rc = 0 ] && [ "$(cat "$T/uap0-mac")" = "$DA" ] && grep -qx "ifconfig uap0 down" "$T/calls" && grep -qx "ifconfig uap0 hw ether $DA" "$T/calls"'
teardown
setup; touch "$T/same-mac"; echo "$LA" > "$T/net/wlan0/address"
out=$(run start LenovoClock-1A2B); rc=$?
ok "wlan0's address is locally administered already: the last octet differs too" '[ $rc = 0 ] && [ "$(cat "$T/uap0-mac")" = "$LAD" ]'
teardown
setup; touch "$T/same-mac" "$T/if-hw-fail"
out=$(run start LenovoClock-1A2B); rc=$?
want="uap0 keeps wlan0's address $W"
ok "the address can't be set: a line, and the hotspot goes on" '[ $rc = 0 ] && case "$out" in *"$want"*) true ;; *) false ;; esac'
teardown

# ---- usage ----

setup; out=$(run); rc=$?
ok "no command: the usage, exit 2, nothing touched" '[ $rc = 2 ] && [ "$out" = "usage: $SRC start <ssid> | stop | status" ] && [ -z "$(calls iptables)" ] && nothing_started'
out=$(run start); rc=$?
ok "start without a name: the usage, exit 2" '[ $rc = 2 ] && [ "$out" = "usage: $SRC start <ssid>" ]'
out=$(run restart); rc=$?
ok "an unknown command: the usage, exit 2" '[ $rc = 2 ] && [ "$out" = "usage: $SRC start <ssid> | stop | status" ]'
teardown

[ $fails = 0 ] && echo "all ok" || echo "$fails failed"
[ $fails = 0 ]
