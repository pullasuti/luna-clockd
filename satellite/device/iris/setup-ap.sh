#!/bin/sh
# setup-ap.sh - the first-time setup hotspot on the Smart Clock with Alexa
# (clockd starts and stops it):
#
#	setup-ap.sh start <ssid>    access point on uap0 (192.168.255.249/29) and
#	                            DHCP (clockd answers DNS: phones open the setup page)
#	setup-ap.sh stop
#	setup-ap.sh status
#
# Open, unless /data/local/clockd/hotspot.key holds a WPA2 key (64 hex digits,
# derived from the hotspot password and name by install-clock-alexa.sh
# --hotspot-password; the password itself is not on the clock). With a key the
# hotspot never starts open: a bad key file is an error.
#
# This clock's system makes no uap0 (the Essential's init does): the access
# point is a second interface on wlan0, made here with iw and deleted on stop.
# The Broadcom driver runs it next to the client on up to two channels: on
# the client's channel when that is 2.4 GHz, else on 6. ("iw dev wlan0 info"
# shows no channel on this driver: the frequency comes from the link, or from
# wpa_supplicant's status.) hostapd is the stock's (/usr/sbin/hostapd 2.9,
# root), so its config and control socket are in a root-only directory in RAM:
# /data is flash, and the run-time files (pid, leases, logs) stay in RAM too.
# DHCP is our busybox udhcpd and DNS is clockd, as on the Essential; the
# stock's dnsmasq (a DHCP server on wlan0) is neither used nor touched.
#
# Anyone in range may be on it (open, or the password got around), so the
# clock is shielded on uap0: only DHCP, DNS and the setup page (port 80) are
# reachable from it (adb over usb0 is unauthenticated root and must never be),
# IPv6 is off there and nothing is forwarded. Without iptables (ours from the
# package, else the stock's) the hotspot does not start, and the rules go up
# before the access point does.
F=${CLOCKD_DIR:-/data/local/clockd}
R=${CLOCKD_TMP:-/tmp}
NET=${CLOCKD_NET:-/sys/class/net}
SYSCTL=${CLOCKD_SYSCTL:-/proc/sys/net/ipv6/conf}
S=$R/clockd-setup # udhcpd's config, leases, pid file and log
A=$R/clockd-ap # hostapd's config, control socket, pid file and log (root only)
BB=$F/bin/busybox
UDHCPD="$BB udhcpd" # forks into the background (pidfile in its config)
IPT=$F/bin/iptables
[ -x $IPT ] || IPT=$(command -v iptables 2>/dev/null) # the stock's (1.8.3, legacy)
export XTABLES_LOCKFILE=$R/xtables.lock
IP=192.168.255.249
PATH=$PATH:/usr/sbin:/sbin:/usr/bin:/bin # hostapd and iw live in the sbin directories
mkdir -p $S
chmod 700 $S

# freq: wlan0's frequency in MHz, from the link ("freq: 2452"); wpa_supplicant's
# status (freq=) when the link shows none.
freq() {
	set -- $(iw dev wlan0 link 2>/dev/null)
	while [ $# -gt 1 ]; do
		[ "$1" = freq: ] && { echo "$2"; return 0; }
		shift
	done
	for w in $($F/clockd -wpa STATUS 2>/dev/null); do
		case "$w" in freq=*) echo "${w#freq=}"; return 0 ;; esac
	done
	return 0
}

# channel: wlan0's when it is on 2.4 GHz, else 6 (channel 14 is off the grid).
channel() {
	f=$(freq)
	case "$f" in
	2484) ch=14 ;;
	24[0-9][0-9]) ch=$(( (f - 2407) / 5 )) ;;
	*) ch=6 ;;
	esac
	case "$ch" in [1-9]|1[0-4]) echo "$ch" ;; *) echo 6 ;; esac
}

# ap_ready: hostapd has the access point up.
ap_ready() { case "$(iw dev uap0 info 2>/dev/null)" in *"type AP"*) return 0 ;; esac; return 1; }

# uap_add makes uap0 (an access point on wlan0) and sees to its address: the
# driver may give it wlan0's own, and two interfaces with one address are
# nothing anyone should run, so uap0 gets one derived from wlan0's (the first
# octet's locally administered bit set; one more change when that bit was set
# already). Not verified on the clock that the driver takes the change: when it
# doesn't, uap0 keeps what it got and the hotspot goes on.
uap_add() {
	r=$(iw dev wlan0 interface add uap0 type __ap 2>&1) || { echo "uap0 could not be made on wlan0: $r"; return 1; }
	n=0
	until [ -e $NET/uap0 ]; do
		n=$((n + 1))
		[ $n -gt 20 ] && { echo "uap0 did not appear"; return 1; }
		sleep 0.5
	done
	m=$(cat $NET/uap0/address 2>/dev/null)
	w=$(cat $NET/wlan0/address 2>/dev/null)
	[ -n "$m" ] && [ "$m" = "$w" ] || return 0
	set -- $(echo "$w" | tr ':' ' ')
	o0=$(( (0x$1 | 2) & 0xfe ))
	o5=$(( 0x$6 ))
	[ $o0 -ne $((0x$1)) ] || o5=$(( o5 ^ 2 ))
	new=$(printf '%02x:%s:%s:%s:%s:%02x' $o0 $2 $3 $4 $5 $o5)
	ifconfig uap0 down 2>/dev/null
	ifconfig uap0 hw ether $new 2>/dev/null || echo "uap0 keeps wlan0's address $w (ifconfig hw ether failed)"
}

# own_up: uap0 and hostapd, then the address on uap0.
own_up() {
	ch=$(channel)
	uap_add || return 1
	: > $A/hostapd.conf
	# printf, not echo: the SSID is ours (LenovoClock-XXXX) but keep it literal
	printf 'interface=uap0\ndriver=nl80211\nctrl_interface=%s/ctrl\nchannel=%s\nhw_mode=g\nieee80211n=1\nssid=%s\nignore_broadcast_ssid=0\n' \
		$A "$ch" "$1" >> $A/hostapd.conf
	if [ -n "$KEY" ]; then
		printf 'auth_algs=1\nwpa=2\nwpa_key_mgmt=WPA-PSK\nrsn_pairwise=CCMP\nwpa_psk=%s\n' "$KEY" >> $A/hostapd.conf
	fi
	echo 1 > $SYSCTL/uap0/disable_ipv6 2>/dev/null # before it is up: the firewall is IPv4 only
	ifconfig uap0 up || { echo "uap0 would not come up"; return 1; }
	setsid hostapd -e $A/entropy.bin $A/hostapd.conf </dev/null >$A/hostapd.log 2>&1 &
	echo $! > $A/hostapd.pid
	n=0
	until ap_ready; do
		n=$((n + 1))
		[ $n -gt 20 ] && { echo "hostapd did not start the access point: $(tail -n 3 $A/hostapd.log 2>/dev/null)"; return 1; }
		sleep 0.5
	done
	ifconfig uap0 $IP netmask 255.255.255.248 up
}

own_down() {
	if p=$(read_pid $A/hostapd.pid); then
		kill "$p" 2>/dev/null
		sleep 0.5
		ifconfig uap0 down 2>/dev/null
	fi
	[ -e $NET/uap0 ] && iw dev uap0 del 2>/dev/null
	rm -rf $A
}

own_running() { running $A/hostapd.pid; }

# read_pid FILE: the pid in a pid file; nothing (and false) for an empty or
# damaged file. Checked before every kill: busybox's kill takes an empty pid
# as "nothing to do" and answers yes to -0, so a missing pid would pass for a
# running program.
read_pid() {
	p=$(cat "$1" 2>/dev/null)
	case "$p" in '' | *[!0-9]*) return 1 ;; esac
	echo "$p"
}

# running FILE: the process the pid file names runs.
running() { p=$(read_pid "$1") && kill -0 "$p" 2>/dev/null; }

fw_on() {
	fw_off
	$IPT -N CLOCKSETUP || return 1
	$IPT -A CLOCKSETUP -p udp --dport 67 -j ACCEPT &&
	$IPT -A CLOCKSETUP -p udp --dport 53 -j ACCEPT &&
	$IPT -A CLOCKSETUP -p tcp --dport 53 -j ACCEPT &&
	$IPT -A CLOCKSETUP -p tcp --dport 80 -j ACCEPT &&
	$IPT -A CLOCKSETUP -p icmp -j ACCEPT &&
	$IPT -A CLOCKSETUP -j DROP &&
	$IPT -I INPUT 1 -i uap0 -j CLOCKSETUP &&
	$IPT -I FORWARD 1 -i uap0 -j DROP
}

# fw_off removes the rules (bounded: an iptables that keeps answering "yes"
# to a delete must not hold clockd's start or stop for good).
fw_off() {
	[ -n "$IPT" ] && [ -x $IPT ] || return 0
	n=0
	while [ $n -lt 10 ] && $IPT -D INPUT -i uap0 -j CLOCKSETUP 2>/dev/null; do n=$((n + 1)); done
	n=0
	while [ $n -lt 10 ] && $IPT -D FORWARD -i uap0 -j DROP 2>/dev/null; do n=$((n + 1)); done
	$IPT -F CLOCKSETUP 2>/dev/null
	$IPT -X CLOCKSETUP 2>/dev/null
	return 0
}

stop() {
	if p=$(read_pid $S/udhcpd.pid); then kill "$p" 2>/dev/null; fi
	rm -f $S/udhcpd.pid # also a damaged one: no pid, nothing running
	own_down
	fw_off
}

case "$1" in
start)
	SSID="$2"
	[ -n "$SSID" ] || { echo "usage: $0 start <ssid>"; exit 2; }
	stop
	KEY=
	if [ -e $F/hotspot.key ]; then
		KEY=$(tr -d ' \r\n' < $F/hotspot.key)
		case "$KEY" in *[!0-9a-fA-F]*) KEY=bad ;; esac
		[ ${#KEY} -eq 64 ] || { echo "hotspot.key is not a 64-digit key: not starting the hotspot open (set it again with install-clock-alexa.sh --hotspot-password)"; exit 1; }
	fi
	[ -n "$IPT" ] || { echo "missing $F/bin/iptables and no iptables on the system: not starting a hotspot without a firewall"; exit 1; }
	[ -x $BB ] || { echo "missing $BB: the hotspot needs its DHCP server (udhcpd)"; exit 1; }
	fw_on || { echo "firewall rules failed"; stop; exit 1; }
	mkdir -p $A/ctrl
	chmod 700 $A
	own_up "$SSID" || { stop; exit 1; }
	[ -n "$KEY" ] && KIND="with a password" || KIND=open
	# DHCP: our busybox udhcpd; DNS: clockd itself (every name is the clock)
	printf 'interface uap0\nstart 192.168.255.250\nend 192.168.255.254\nmax_leases 5\nauto_time 0\nlease_file %s/udhcpd.leases\npidfile %s/udhcpd.pid\nopt subnet 255.255.255.248\nopt router %s\nopt dns %s\nopt lease 900\n' \
		$S $S $IP $IP > $S/udhcpd.conf
	: > $S/udhcpd.leases
	$UDHCPD $S/udhcpd.conf </dev/null >$S/udhcpd.log 2>&1 || { cat $S/udhcpd.log; stop; exit 1; }
	sleep 0.3
	running $S/udhcpd.pid || { echo "udhcpd did not start: $(cat $S/udhcpd.log)"; stop; exit 1; }
	echo "setup hotspot \"$SSID\" on channel $ch, $IP, $KIND"
	;;
stop)
	stop
	echo "setup hotspot stopped"
	;;
status)
	if own_running; then
		echo "running"
		$BB dumpleases -f $S/udhcpd.leases 2>/dev/null
	else
		echo "stopped"
	fi
	;;
*)
	echo "usage: $0 start <ssid> | stop | status"
	exit 2
	;;
esac
