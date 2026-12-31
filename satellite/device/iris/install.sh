# install.sh - put clockd on the Smart Clock with Alexa and make it start at
# boot instead of Alexa (run on the clock as root, from the folder that
# install-clock-alexa.sh pushed; F=<dir> INITD=<dir> installs elsewhere, as
# the tests do):
#
#	sh /data/local/tmp/clockd-iris/install.sh
#
# Settings, keys and wake word models already in /data/local/clockd stay:
# missing models are added, nothing else there is touched. No stock file is
# changed: the start at boot is one new file in /etc/init.d, written last.
# Idempotent; also the way to update the helpers and the scripts by hand.
# Every file is written beside its place and renamed over it: a running
# program keeps its old copy whole (run.sh reads itself whole before it runs).
set -e
umask 022 # adb shell's is 0: every program could write what is made here
D=$(cd "$(dirname "$0")" && pwd)
F=${CLOCKD_DIR:-/data/local/clockd}
INITD=${CLOCKD_INITD:-/etc/init.d}
R=${CLOCKD_TMP:-/tmp}
# only on a Lenovo Smart Clock with Alexa: Amlogic's board id in the device
# tree, the whole of it (the Essential's starts with the same words)
ID=$(cat /proc/device-tree/amlogic-dt-id 2>/dev/null | tr -d '\0\r\n')
if [ "$ID" != axg_s420_v03 ]; then
	echo "not a Lenovo Smart Clock with Alexa (board id: ${ID:-none read}): not installing"
	exit 1
fi
mkdir -p "$F/bin" "$F/models" "$INITD"
# root only, as on the Essential; also a folder made before with open rights
chmod 700 "$F"
chmod go-w "$F/bin" "$F/models"
# a running clockd is replaced by restart.sh; a first install just puts it in place
running=
if [ -f "$F/clockd" ] && [ -f "$R/clockd.launcher" ] && kill -0 "$(cat "$R/clockd.launcher")" 2>/dev/null; then
	running=1
fi
# put SRC DST MODE: written under a temporary name, then renamed
put() {
	mkdir -p "$(dirname "$2")"
	cp "$1" "$2.tmp"
	chmod "$3" "$2.tmp"
	mv -f "$2.tmp" "$2"
}
if [ -f "$D/clockd" ]; then
	if [ -n "$running" ]; then
		put "$D/clockd" "$F/clockd.new" 755
	else
		put "$D/clockd" "$F/clockd" 755
	fi
fi
[ -x "$F/clockd" ] || [ -f "$F/clockd.new" ] || { echo "missing clockd (run device/iris/stage.sh on the PC, or push the arm64 build to $F/clockd)"; exit 1; }
for f in run.sh restart.sh udhcpc.sh noop.sh setup-ap.sh; do
	[ -f "$D/$f" ] && put "$D/$f" "$F/$f" 755
done
[ -f "$F/run.sh" ] || { echo "missing run.sh (the supervisor; stage.sh collects it)"; exit 1; }
[ -x "$F/noop.sh" ] || { echo "missing noop.sh (covers the stock's boot scripts)"; exit 1; }
# wake word models: add the missing ones (the user's own, and ones downloaded
# in the web UI, stay as they are)
if [ -d "$D/models" ]; then
	mkdir -p "$F/models"
	n=0
	for m in "$D"/models/*; do
		[ -f "$F/models/${m##*/}" ] && continue
		put "$m" "$F/models/${m##*/}" 644 && n=$((n + 1))
	done
	[ $n -gt 0 ] && echo "installed $n wake word model files"
fi
ls "$F"/models/*.json >/dev/null 2>&1 || { echo "no wake word models in $F/models (stage.sh collects them)"; exit 1; }
# helpers: ssh, microphone processing, our DHCP script's busybox, the setup
# hotspot's firewall (optional: the clock falls back without them)
for f in bin/busybox bin/dropbearmulti bin/iptables bin/dhcp.sh bin/soundd aec/apmd aec/yamnet.tflite; do
	if [ -f "$D/$f" ]; then
		case $f in *.tflite) put "$D/$f" "$F/$f" 644 ;; *) put "$D/$f" "$F/$f" 755 ;; esac
		echo "installed $f"
	fi
done
# ssh (dropbear): host keys and authorized_keys live here; root only
mkdir -p "$F/ssh" && chmod 700 "$F/ssh"
# clockd starts at boot again (use-stock had switched it off)
if [ -e "$F/use-stock" ]; then
	rm -f "$F/use-stock"
	echo "clockd was switched off at boot (use-stock): switched on again"
fi
# last: the boot hook, one new file in /etc/init.d, never a package's
put "$D/S46clockd" "$INITD/S46clockd" 755
sync
if [ -f "$F/clockd.new" ]; then
	echo "installed; switch to the new clockd with: sh $F/restart.sh"
else
	echo "installed; clockd starts at the next boot (sh $F/run.sh by hand starts it now)"
fi
