#!/bin/sh
# install-clock-alexa.sh - install (or update) clockd on a rooted Lenovo Smart
# Clock with Alexa (CD-4N342Y) in one go, from the PC over adb: build, push,
# install, start at boot.
#
#	satellite/install-clock-alexa.sh [-s CLOCK] [--latest | --release FILE | --build | --no-build]
#	                                 [--wifi SSID] [--hotspot-password] [--no-start] [--yes]
#	satellite/install-clock-alexa.sh [-s CLOCK] --check
#	satellite/install-clock-alexa.sh [-s CLOCK] --uninstall
#
# Without --latest, --release, --build or --no-build: a PC with the helpers built
# (satellite/build/bin, aec) builds from source; any other PC is offered the
# latest release instead (asks first; --yes takes it).
#
# The clock must be rooted: adb has to work as root on it (uid 0). How adb
# root is got is not this script's topic.
#
#	-s CLOCK      which clock, as adb names it: over Wi-Fi its address with
#	              the port (192.0.2.10:5555, after adb connect 192.0.2.10:5555),
#	              over USB the serial 'adb devices' shows. Needed only when
#	              adb sees more than one device (default: $ADB_SERIAL, or the
#	              only one)
#	--wifi SSID   also save this Wi-Fi network on the clock. The password is
#	              asked for (not echoed), or taken from $WIFI_PASSWORD; empty
#	              = an open network. Only the derived WPA key is sent to the
#	              clock, never the password itself. Needs python3 here
#	--hotspot-password     give the clock's setup hotspot a password (WPA2)
#	              instead of leaving it open. Asked for (not echoed), or
#	              taken from $HOTSPOT_PASSWORD; 8 to 63 characters. Only the
#	              derived key is stored on the clock, so keep the password:
#	              the clock cannot show it, and without it the hotspot can't
#	              be joined (set a new one with this option over adb)
#	--no-hotspot-password  remove it: the setup hotspot is open again
#	--latest      download the latest release from the project's Releases page
#	              (package + SHA256SUMS, into build/downloads/) and install it as
#	              with --release. Needs curl or wget. $GITHUB_TOKEN, if set, is
#	              sent along (a private repository, or API rate limits)
#	--release F   install a release package (clockd-<version>-cd4n342y.tar.gz
#	              from the project's Releases page) instead of building: no Go
#	              needed, and it has every helper (ssh, WebRTC microphone). This
#	              PC checks each file against the package's manifest (and its
#	              signature when Go is installed; else SHA256SUMS next to the
#	              file, if there), as install-clock.sh does. A package made for
#	              another clock is refused. Update: the installed clockd checks
#	              and installs it (clockd -install), and run.sh rolls back if
#	              the new one doesn't start
#	--allow-downgrade  with --release: accept an older version
#	--build       build clockd from source here (Go 1.21+), without asking
#	--no-build    use the existing build/clockd-arm64
#	--check       only look: find the clock, check what an install needs
#	              (root, the board, its flash memory, room on /data, a writable
#	              root file system), show what it found, and stop. Changes nothing, needs
#	              no package or Go
#	--ignore-flash-check   install even when the clock's flash memory looks
#	              failing (bad blocks with no spares left, read errors, read-only
#	              storage); the check runs first and stops the install otherwise
#	--yes         don't ask before installing, nor before restarting
#	--no-start    don't restart anything at the end (a first install: clockd
#	              starts at the next boot by itself)
#	--recreate-data
#	              make /data as large as the clock's flash allows, then install.
#	              ERASES everything on /data (settings, clockd, the Alexa app's
#	              data); a copy goes to build/ here first. For a clock whose
#	              rooting tool made the volume too small; without the option
#	              the script offers it when there is no room. USB cable only.
#	              With --yes it doesn't ask
#	--uninstall   remove the start at boot: the stock software comes back at
#	              the next restart. Nothing else is touched: clockd's files,
#	              settings, keys and wake word models stay in /data/local/clockd
#
# It only installs on a Lenovo Smart Clock with Alexa (the board id in the
# device tree is axg_s420_v03; the Essential's starts with the same words and
# has its own install-clock.sh), shows which clock it found (MAC, name,
# installed version) and asks first. Then: the files go to a staging folder
# in the clock's RAM (on /data when that has no room) with every file's size
# checked, install.sh puts them into /data/local/clockd (settings, keys and
# wake word models already there stay; no stock file is changed), S46clockd
# goes into /etc/init.d last, sync.
#
# A first install restarts the clock after asking (clockd starts at boot in
# place of Alexa; without S46clockd the stock software boots); an update
# restarts clockd only, and a new run.sh takes effect at the next boot.
set -e
S=$(cd "$(dirname "$0")" && pwd -P) # the real folder, as in release.sh
SERIAL=${ADB_SERIAL:-}
BUILD=1 START=1 YES= RELEASE= CHECK= UNINST= UNCHANGED= RECREATE= SSID= WIFI= HOTPW= DOWN= LATEST= CHOSE= NOFLASHCHECK=
. "$S/install-lib.sh"
while [ $# -gt 0 ]; do
	case "$1" in
	-s) SERIAL=$2; shift 2 ;;
	--wifi) SSID=$2; WIFI=1; shift 2 ;;
	--hotspot-password) HOTPW=set; shift ;;
	--no-hotspot-password) HOTPW=remove; shift ;;
	--latest) LATEST=1; BUILD=; CHOSE=1; shift ;;
	--release) RELEASE=$2; BUILD=; CHOSE=1; shift 2 ;;
	--allow-downgrade) DOWN=" -allow-downgrade"; shift ;;
	--build) BUILD=1; CHOSE=1; shift ;;
	--no-build) BUILD=; CHOSE=1; shift ;;
	--ignore-flash-check) NOFLASHCHECK=1; shift ;;
	--no-start) START=; shift ;;
	--yes) YES=1; shift ;;
	--check) CHECK=1; shift ;;
	--recreate-data) RECREATE=1; shift ;;
	--uninstall) UNINST=1; shift ;;
	-h|--help) sed -n "2,$(($(grep -n "^set -e" "$0" | cut -d: -f1) - 1))p" "$0"; exit 0 ;;
	*) echo "unknown option $1 (see --help)" >&2; exit 2 ;;
	esac
done
[ -z "$CHECK" ] || CHOSE=1 BUILD= RELEASE= LATEST=
[ -z "$UNINST" ] || CHOSE=1 BUILD= RELEASE= LATEST= START= RECREATE=
[ -z "$WIFI" ] || [ -n "$SSID" ] || { echo "--wifi needs a network name" >&2; exit 2; }
# no choice made: offer the latest release unless this PC has the helpers to build with
if [ -z "$CHOSE" ] && { [ ! -f "$S/build/bin/busybox" ] || [ ! -f "$S/build/bin/iptables" ] || [ ! -f "$S/build/aec/apmd" ]; }; then
	if offer_latest; then LATEST=1 BUILD=; fi
fi
NOBUILD=; [ -n "$BUILD$RELEASE$LATEST" ] || NOBUILD=1 # for the second run after /data was made again
[ -z "$RELEASE$LATEST" ] || [ -z "$BUILD" ] || { echo "--release and --build: one of them (a package is installed as it is)" >&2; exit 2; }
[ -z "$LATEST" ] || fetch_latest cd4n342y

if [ -n "$RELEASE" ]; then
	[ -f "$RELEASE" ] || { echo "no such package: $RELEASE" >&2; exit 2; }
	RELEASE=$(cd "$(dirname "$RELEASE")" && pwd)/${RELEASE##*/} # the checks below run elsewhere
	case "${RELEASE##*/}" in clockd-*-cd4n342y.tar.gz) ;; *)
		echo "${RELEASE##*/} is not a package for the Smart Clock with Alexa (its name ends in -cd4n342y.tar.gz)."
		case "${RELEASE##*/}" in clockd-*-arm64.tar.gz|clockd-*-armv7.tar.gz) echo "That one is for the Smart Clock Essential or an Echo Dot: install-clock.sh (the Essential), or the clock's web UI." ;; esac
		echo "Nothing was installed."
		exit 1 ;;
	esac
fi
# the PC tools, before anything touches the clock
if ! command -v adb >/dev/null 2>&1; then
	cat <<-EOF
	adb (Android platform tools) is not installed; it talks to the clock. Install it with:
	  Debian, Ubuntu:  sudo apt install adb
	  Fedora:          sudo dnf install android-tools
	  Arch:            sudo pacman -S android-tools
	  macOS:           brew install android-platform-tools
	  or Google's download: https://developer.android.com/tools/releases/platform-tools
	Then run this again. Nothing was installed.
	EOF
	exit 1
fi
if [ -n "$BUILD" ]; then
	GOV=$(go env GOVERSION 2>/dev/null || true) # go1.24.4
	GOMIN=$(echo "$GOV" | sed -n 's/^go1\.\([0-9]*\).*/\1/p')
	if [ -z "$GOMIN" ] || [ "$GOMIN" -lt 21 ]; then
		[ -n "$GOV" ] && echo "Go is too old here ($GOV); clockd needs Go 1.21 or newer to build."
		[ -z "$GOV" ] && echo "Go is not installed; it builds clockd on this PC (or install a release package: --release FILE)."
		cat <<-EOF
			Install it with:
			  Debian, Ubuntu:  sudo apt install golang-go
			  Fedora:          sudo dnf install golang
			  Arch:            sudo pacman -S go
			  macOS:           brew install go
			  or the official download: https://go.dev/dl/
			Any Go from 1.21 on works: the first build fetches the exact version this project uses
			($(sed -n 's/^go //p' "$S/go.mod")) by itself. Then run this again. Nothing was installed.
		EOF
		exit 1
	fi
fi
adb() { command adb ${SERIAL:+-s "$SERIAL"} "$@" </dev/null; } # adb shell would eat the answers on stdin
# on_clock runs a command line in the clock's shell and gives its output
# (lines come back with \r). adb shell doesn't carry exit codes on every
# system: the clock says "yes" instead (says_yes).
on_clock() { adb shell "$@" 2>/dev/null | tr -d '\r'; }
says_yes() { [ "$(on_clock "$1 && echo yes")" = yes ]; }
md5() { if command -v md5sum >/dev/null 2>&1; then md5sum "$1"; else md5 -q "$1"; fi | cut -d' ' -f1; }

# a release package: unpack and check it here first (also before an update)
PKGDIR= PKGVER=
if [ -n "$RELEASE" ]; then
	sha() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1; }
	PKGDIR=$(mktemp -d "${TMPDIR:-/tmp}/clockd-pkg.XXXXXX")
	trap 'rm -rf "$PKGDIR"' EXIT
	tar -xzf "$RELEASE" -C "$PKGDIR" 2>/dev/null && [ -f "$PKGDIR/manifest.json" ] || \
		{ echo "$RELEASE is not a clockd release package (no manifest). Nothing was installed." >&2; exit 1; }
	M=$PKGDIR/manifest.json
	PKGVER=$(sed -n 's/^  "version": "\(.*\)",$/\1/p' "$M")
	if ! grep -q '"product": "clockd"' "$M" || ! grep -q '"model": "CD-4N342Y"' "$M" || [ -z "$PKGVER" ]; then
		SAID=$(sed -n 's/^  "model": "\(.*\)",$/its model is \1/p' "$M")
		echo "$RELEASE is not a clockd package for the Smart Clock with Alexa (${SAID:-no clockd manifest}). Nothing was installed." >&2
		case "$SAID" in *"CD-4N341Y"*) echo "It is for the Smart Clock Essential (or an Echo Dot): install-clock.sh, or the clock's web UI." >&2 ;; esac
		exit 1
	fi
	# every file in the manifest, with its SHA-256; nothing else gets installed
	awk '/^      "path": /{sub(/^ *"path": "/, ""); sub(/",?$/, ""); p=$0} /^      "sha256": /{sub(/^ *"sha256": "/, ""); sub(/",?$/, ""); print $0, p}' "$M" >"$PKGDIR/sums"
	[ -s "$PKGDIR/sums" ] || { echo "$RELEASE: empty manifest. Nothing was installed." >&2; exit 1; }
	while read -r want f; do
		case "$f" in /*|*..*) echo "$RELEASE: bad path $f. Nothing was installed." >&2; exit 1 ;; esac
		[ -f "$PKGDIR/files/$f" ] && [ "$(sha "$PKGDIR/files/$f")" = "$want" ] || \
			{ echo "$RELEASE is damaged ($f does not match its manifest). Download it again. Nothing was installed." >&2; exit 1; }
	done <"$PKGDIR/sums"
	if command -v go >/dev/null 2>&1; then
		(cd "$S" && GOTOOLCHAIN=auto go run ./tools/release verify "$RELEASE" >/dev/null 2>&1) || \
			{ echo "$RELEASE: the signature does not check out. Nothing was installed." >&2; exit 1; }
		PKGCHECK="signature and files checked"
	elif [ -f "$(dirname "$RELEASE")/SHA256SUMS" ]; then
		(cd "$(dirname "$RELEASE")" && grep " ${RELEASE##*/}\$" SHA256SUMS >"$PKGDIR/s1" && [ -s "$PKGDIR/s1" ] && \
			[ "$(sha "${RELEASE##*/}")" = "$(cut -d' ' -f1 "$PKGDIR/s1")" ]) || \
			{ echo "$RELEASE does not match the SHA256SUMS next to it. Download both again. Nothing was installed." >&2; exit 1; }
		PKGCHECK="files checked; matches SHA256SUMS (no Go here for the signature)"
	else
		PKGCHECK="files checked (no Go here for the signature, no SHA256SUMS next to it)"
	fi
fi
step() { printf '\n== %s\n' "$*"; }

step "Looking for the clock"
# the -s hint, with what adb sees (when several devices or the wrong one answered)
which_clock() {
	echo "Choose the clock with -s: over Wi-Fi its address and port (-s <clock address>:5555),"
	echo "over USB its serial. adb sees these:"
	command adb devices -l </dev/null | sed -n '2,$p' | sed '/^$/d; s/^/  /'
}
if ! adb get-state >/dev/null 2>&1; then
	if [ -z "$SERIAL" ] && [ "$(command adb devices </dev/null | awk 'NR > 1 && $2 == "device"' | wc -l)" -gt 1 ]; then
		echo "adb sees more than one device. Nothing was installed."
		which_clock
		exit 1
	fi
	echo "No clock found over adb${SERIAL:+ (looked for $SERIAL)}."
	echo "Connect the clock with its USB cable, or over Wi-Fi with: adb connect <clock address>:5555"
	echo "Then check that 'adb devices' lists it, and run this script again${SERIAL:+ (-s takes the name it shows there)}."
	exit 1
fi
case "$(on_clock id)" in
	*uid=0*) ;;
	*) echo "adb works, but not as root on this clock: clockd needs root (its start at boot is a file in /etc/init.d, and it stops the stock's programs)."
	echo "Get adb root on it first, then run this again. Nothing was installed."
	exit 1 ;;
esac
DTID=$(on_clock "cat /proc/device-tree/amlogic-dt-id 2>/dev/null" | tr -d '\0\n')
if [ "$DTID" != axg_s420_v03 ]; then
	echo "This device is not a Lenovo Smart Clock with Alexa (its board id in the device tree is ${DTID:-not readable})."
	case "$DTID" in axg_s420_v03gva) echo "It is the Lenovo Smart Clock Essential: use satellite/install-clock.sh for it." ;; esac
	echo "Nothing was installed."
	which_clock
	exit 1
fi
# a failing flash turns read-only halfway through an install; a dead Wi-Fi chip is said
FLASH=$(on_clock "B=; $FLASHPROBE" | flash_verdict)
[ -n "$UNINST" ] || stop_on_bad_flash
WIFI_STATE=$(on_clock "B=; $WIFIPROBE" | wifi_verdict)
NOWIFI=
case "$WIFI_STATE" in
dead*) NOWIFI=1 ;;
starting)
	if [ -z "$UNINST" ]; then
		echo "The clock is still starting up (its Wi-Fi isn't up yet). Wait a minute and run this again. Nothing was changed."
		exit 1
	fi ;;
esac
if [ -n "$NOWIFI" ] && [ -n "$WIFI" ] && [ -z "$CHECK$UNINST" ]; then
	echo "This clock's Wi-Fi chip doesn't work, so --wifi can't be saved. Run this again without --wifi. Nothing was changed."
	exit 1
fi
if ! says_yes "touch /etc/init.d/.clockd-write-test && rm -f /etc/init.d/.clockd-write-test"; then
	echo "The clock's root file system is not writable over adb (/etc/init.d): clockd's start at boot is a file there."
	echo "Nothing was installed."
	exit 1
fi
# the room on /data, in KB (busybox df: the fourth number is "Available")
FREE_KB=$(on_clock "df -k /data 2>/dev/null" | awk 'NR == 2 && $4 ~ /^[0-9]+$/ { print $4 }')
MAC=$(on_clock "cat /sys/class/net/wlan0/address 2>/dev/null" | tr -d ' \n')
IP=$(on_clock "ifconfig wlan0 2>/dev/null" | sed -n 's/.*inet addr:\([0-9.]*\).*/\1/p' | head -n 1)
NAME=$(on_clock "cat /data/local/clockd/state.json 2>/dev/null" | sed -n 's/.*"device_name": *"\([^"]*\)".*/\1/p')
VER=$(on_clock "grep 'clockd running' /tmp/clockd.log 2>/dev/null" | tail -n 1 | sed -n 's/.*version=\([^ ]*\).*/\1/p') # the clock's tail ignores -1
INSTALLED=$(on_clock "ls /data/local/clockd/clockd 2>/dev/null")
HOOK=$(on_clock "ls /etc/init.d/S46clockd 2>/dev/null")
RUNNING=
if [ -n "$INSTALLED" ] && [ -n "$(on_clock 'cat /tmp/clockd.launcher 2>/dev/null')" ] && says_yes 'kill -0 "$(cat /tmp/clockd.launcher)"'; then
	RUNNING=1
fi
echo "Found a Lenovo Smart Clock with Alexa:"
echo "  Board id:  $DTID"
echo "  adb:       ${SERIAL:-$(command adb devices </dev/null | awk 'NR == 2 {print $1}')}"
if [ -n "$NOWIFI" ]; then
	echo "  Wi-Fi:     NOT WORKING: the Wi-Fi chip was not found (a hardware fault)"
	echo "             (${WIFI_STATE#dead })"
	echo "             clockd still runs as a clock, but it can't join Wi-Fi, open its setup"
	echo "             hotspot or reach Home Assistant. Its web page works only over the"
	echo "             USB cable (adb forward)."
else
	[ -z "$MAC" ] || echo "  Wi-Fi MAC: $MAC"
	echo "  Address:   ${IP:-not on Wi-Fi}"
fi
echo "$FLASH" | sed -n 's/^ok /  Flash:     /p'
echo "$FLASH" | sed -n 's/^warn /             warning: /p'
if [ -n "$FREE_KB" ]; then
	echo "  /data:     $((FREE_KB / 1024)) MB free"
else
	echo "  /data:     free space not readable (df said something else): the install goes on without that check"
fi
if [ -n "$INSTALLED" ]; then
	echo "  clockd:    installed (${NAME:-lenovo-clock}, version ${VER:-? - not running})${RUNNING:+, running}"
else
	echo "  clockd:    not installed"
fi
if [ -n "$HOOK" ]; then
	echo "  Boot:      clockd starts at boot (S46clockd is in /etc/init.d)"
else
	echo "  Boot:      the stock software starts at boot (no S46clockd in /etc/init.d)"
fi

if [ -n "$UNINST" ]; then
	if [ -z "$HOOK" ]; then
		echo
		echo "S46clockd is not in /etc/init.d: the stock software already starts at boot. Nothing was changed."
		exit 0
	fi
	if [ -z "$YES" ]; then
		printf 'Remove the start at boot? The stock software comes back at the next restart; a running clockd runs on until then. Type y and press Enter: '
		read -r ok || ok=
		case "$ok" in y|Y|yes) ;; *) echo "Stopped. Nothing was changed on the clock."; exit 1 ;; esac
	fi
	step "Removing the start at boot"
	adb push "$S/device/iris/uninstall.sh" /tmp/clockd-uninstall.sh >/dev/null 2>&1 || { echo "Copying failed. Nothing was changed; check the connection and try again."; exit 1; }
	OUT=$(on_clock "sh /tmp/clockd-uninstall.sh")
	adb shell "rm -f /tmp/clockd-uninstall.sh" >/dev/null 2>&1
	echo "$OUT" | sed 's/^/  /'
	[ -z "$(on_clock "ls /etc/init.d/S46clockd 2>/dev/null")" ] || { echo "S46clockd is still there. Check the connection and try again."; exit 1; }
	echo
	echo "The stock software (Alexa) comes back at the next restart of the clock. A running clockd runs on until then;"
	echo "to stop it now:  adb${SERIAL:+ -s $SERIAL} shell sh /data/local/clockd/run.sh stop"
	echo "Back to clockd: run this script again (its settings, keys and wake word models are still there)."
	exit 0
fi

# ---- a /data volume that is too small ----
# /data is a UBI volume ("data" on ubi1). The stock makes it as large as its
# partition, about 190 MB; a rooting tool may have made it again with 16 MB,
# and nothing can enlarge it: the running system's root lies on it, and UBI
# resizes only a volume nobody uses. But the stock's own boot script
# (/etc/datamount) formats the partition and makes a full-size volume when it
# finds none named "data", before anything uses it. So the volume gets another
# name (the kernel allows that while it is mounted) and the clock restarts.
# A script of ours in /etc/init.d couldn't do it: that folder is on the volume.
VOLS=$(on_clock 'cd /sys/class/ubi/ && echo "$(cat ubi1/total_eraseblocks) $(cat ubi1/eraseblock_size)" && for v in ubi1_*; do echo "$(cat $v/name) $(cat $v/reserved_ebs)"; done')
VOL_MB= PART_MB= OTHERS=
eval "$(printf '%s\n' "$VOLS" | awk '
	NR == 1 && $1 ~ /^[0-9]+$/ && $2 ~ /^[0-9]+$/ { total = $1; leb = $2; next }
	leb && $1 == "data" && $2 ~ /^[0-9]+$/ { size = $2; next }
	leb && $1 ~ /^[A-Za-z0-9_.-]+$/ { others = others " " $1 }
	END { if (size) printf "VOL_MB=%d PART_MB=%d OTHERS=\"%s\"\n", size * leb / 1048576, total * leb / 1048576, others }')"
# small: under half the partition
small_volume() { [ -n "$VOL_MB" ] && [ $((VOL_MB * 2)) -lt "$PART_MB" ]; }

boot_id() { on_clock "cat /proc/sys/kernel/random/boot_id" | tr -d '\n'; }
# recreate_data: the copy, the new name, the restart, and the wait for the new
# volume. Everything that can be checked is checked before the name changes.
recreate_data() {
	case "$(adb get-serialno 2>/dev/null)" in
	*:*|*._adb*) echo "This needs the USB cable: the Wi-Fi settings are on /data too, so the clock would not come back over Wi-Fi. Nothing was changed."; exit 1 ;;
	esac
	if ! says_yes "grep -q 'ubimkvol /dev/ubi1 -m -N data' /rom/etc/datamount && grep -q datamount /rom/etc/init.d/S02overlayfs" || ! says_yes "command -v ubirename >/dev/null"; then
		echo "This clock's own boot script is not the one this relies on: it might not make /data again. Nothing was changed."
		exit 1
	fi
	step "Copying /data to this PC"
	mkdir -p "$S/build"
	COPY=$S/build/clock-data-$(date +%Y%m%d-%H%M%S).tar
	on_clock "umask 077; cd /data/ && tar -cf /tmp/clockd-data.tar ." >/dev/null || true
	(umask 077; : >"$COPY") # the settings and keys in it are private
	SUM=$(on_clock "md5sum /tmp/clockd-data.tar" | cut -d' ' -f1)
	adb pull /tmp/clockd-data.tar "$COPY" >/dev/null 2>&1 || true
	adb shell "rm -f /tmp/clockd-data.tar" >/dev/null 2>&1 || true
	if [ -z "$SUM" ] || [ "$(md5 "$COPY")" != "$SUM" ] || ! tar -tf "$COPY" >/dev/null 2>&1; then
		rm -f "$COPY"
		echo "The copy did not arrive whole. Nothing was changed on the clock; check the cable and try again."
		exit 1
	fi
	chmod 600 "$COPY"
	echo "  $COPY"

	step "Making /data again"
	OLDBOOT=$(boot_id)
	[ -n "$OLDBOOT" ] || { echo "The clock doesn't answer. Nothing was changed."; exit 1; }
	on_clock "sync; ubirename /dev/ubi1 data data-small; sync" >/dev/null || true
	case "$(on_clock 'cat /sys/class/ubi/ubi1_*/name' | tr '\n' ' ')" in
	*data-small*) ;;
	*) echo "The volume could not be renamed. Nothing was changed on the clock; its /data is as it was."; exit 1 ;;
	esac
	echo "  The clock restarts and formats the partition. Leave it plugged in; this takes a minute or two."
	adb shell "reboot" >/dev/null 2>&1 || adb reboot >/dev/null 2>&1 || true
	i=0
	while :; do
		i=$((i + 1))
		if [ $i -gt "${CLOCKD_REBOOT_TRIES:-100}" ]; then
			echo "The clock did not come back over adb. Unplug its power, plug it in again and wait two minutes; /data is made"
			echo "again at the next start if it wasn't yet. When 'adb devices' lists it, run this script again. If it stays away,"
			echo "run the tool you rooted it with again. The copy of the old /data: $COPY"
			exit 1
		fi
		sleep 3
		NOW=$(boot_id) || NOW=
		[ -n "$NOW" ] && [ "$NOW" != "$OLDBOOT" ] && says_yes "[ -d /data/local ] || [ -d /data/overlay ]" && break
	done
	NEW_KB=$(on_clock "df -k /data 2>/dev/null" | awk 'NR == 2 && $4 ~ /^[0-9]+$/ { print $4 }')
	if [ -z "$NEW_KB" ] || [ "$NEW_KB" -lt "$NEED_KB" ]; then
		echo "The clock is back, but /data has only $((${NEW_KB:-0} / 1024)) MB free. Nothing was installed."
		echo "The copy of the old /data: $COPY"
		exit 1
	fi
	echo "  /data has $((NEW_KB / 1024)) MB free now."
	# from the start again: what was found above is no longer true
	rm -rf "$PKGDIR"
	set --
	[ -z "$SERIAL" ] || set -- "$@" -s "$SERIAL"
	[ -z "$RELEASE" ] || set -- "$@" --release "$RELEASE"
	[ -z "$NOBUILD" ] || set -- "$@" --no-build
	[ -z "$BUILD" ] || set -- "$@" --build
	[ -z "$WIFI" ] || set -- "$@" --wifi "$SSID"
	[ "$HOTPW" != set ] || set -- "$@" --hotspot-password
	[ -z "$NOFLASHCHECK" ] || set -- "$@" --ignore-flash-check
	[ -n "$START" ] || set -- "$@" --no-start
	[ -z "$YES" ] || set -- "$@" --yes
	exec sh "$S/install-clock-alexa.sh" "$@"
}
# offer_recreate says what it does and what it costs, and asks
offer_recreate() {
	echo "The volume behind /data has $VOL_MB MB of the $PART_MB MB its partition has. A clock from the shop uses all of it;"
	echo "some rooting tools make it smaller. The clock's own start-up can make it again at full size."
	echo "That ERASES everything on /data: ${INSTALLED:+clockd with its settings, }the Wi-Fi settings and the Alexa app's data."
	[ -z "$OTHERS" ] || echo "It also erases the other volumes in that partition:$OTHERS"
	if [ -n "$CHECK" ]; then
		echo "To do that, run this without --check${RECREATE:+ (with --recreate-data)}. Checked only (--check); nothing was changed on the clock."
		exit 0
	fi
	if [ -z "$YES" ]; then
		printf 'A copy goes to this PC first. Erase /data and make it larger? Type erase and press Enter: '
		read -r ok || ok=
		[ "$ok" = erase ] || { echo "Stopped. Nothing was changed on the clock."; exit 1; }
	elif [ -z "$RECREATE" ]; then
		echo "--yes alone does not erase anything: add --recreate-data for it. Nothing was installed."
		exit 1
	fi
	recreate_data
}

# what an install needs on /data: the files once (the staging folder is in the
# clock's RAM), a package's install its package beside what it changes
NEED_KB=32768 # a build with every helper and model is about 25 MB
[ -z "$RELEASE" ] || NEED_KB=$(( $(wc -c < "$RELEASE" | tr -d ' ') / 1024 + 16384 ))
if [ -n "$FREE_KB" ] && [ "$FREE_KB" -lt "$NEED_KB" ]; then
	echo
	echo "Not enough room on /data: $((FREE_KB / 1024)) MB free, $((NEED_KB / 1024)) MB needed."
	! small_volume || offer_recreate
	echo "Remove wake word models you don't use (the clock's web page) or sound files, and run this again. Nothing was installed."
	exit 1
fi
if [ -n "$RECREATE" ]; then
	echo
	if small_volume; then offer_recreate; fi
	echo "--recreate-data is not needed: ${VOL_MB:+the volume behind /data has $VOL_MB of $PART_MB MB, and }there is room for the install."
fi
# an update through the installed clockd: it is installed, runs, and starts at
# boot; anything else puts the files in place (install.sh)
UPDATE=
[ -n "$INSTALLED" ] && [ -n "$HOOK" ] && [ -n "$RUNNING" ] && UPDATE=1
VIA= # a package goes through it; a build is put in place by install.sh, and restart.sh switches
[ -n "$UPDATE" ] && [ -n "$RELEASE" ] && VIA=1
if [ -n "$CHECK" ]; then
	echo
	if [ -n "$UPDATE" ]; then
		echo "Ready for an update (with --release through the installed clockd: its checks, trial and rollback). Checked only (--check); nothing was changed on the clock."
	elif [ -n "$INSTALLED" ]; then
		echo "Ready to put clockd's files in place (it is not running). Checked only (--check); nothing was changed on the clock."
	else
		echo "Ready for a first install: clockd starts at boot in place of Alexa, and the clock restarts at the end. Checked only (--check); nothing was changed on the clock."
	fi
	exit 0
fi
if [ -z "$RELEASE" ] && { [ ! -x "$S/build/bin/busybox" ] || [ ! -x "$S/build/bin/iptables" ] || [ ! -x "$S/build/bin/dropbearmulti" ] || [ ! -x "$S/build/aec/apmd" ]; }; then
	echo
	echo "NOTE: the helper programs are not built on this PC (satellite/build/bin and build/aec), so this install"
	echo "has no setup hotspot, no SSH and no echo canceller: the clock hears much worse while it plays."
	echo "To get them, run satellite/tools/build-helpers.sh first (it needs zig 0.16.0; its --help says the rest)."
fi
echo
if [ -z "$INSTALLED" ]; then
	echo "This is a FIRST INSTALL: clockd replaces Alexa at boot, and the clock restarts at the end."
elif [ -n "$UPDATE" ]; then
	echo "This will UPDATE clockd. Settings, keys and wake words stay; clockd restarts."
else
	echo "This will update clockd's files in place (clockd is not running at the moment). Settings, keys and wake words stay."
fi
if [ -n "$RELEASE" ]; then
	echo "Package: $RELEASE (clockd $PKGVER; $PKGCHECK)"
	REPOVER=$(sed -n 's/^const version = "\(.*\)"$/\1/p' "$S/cmd/clockd/main.go")
	[ "$REPOVER" = "$PKGVER" ] || [ -n "$UPDATE" ] || echo "Note: the install scripts come from this checkout ($REPOVER), the package is $PKGVER."
fi
if [ -z "$YES" ]; then
	printf 'Install on this clock? Type y and press Enter: '
	read -r ok || ok=
	case "$ok" in y|Y|yes) ;; *) echo "Stopped. Nothing was changed on the clock."; exit 1 ;; esac
fi

HOTPASS= PASS=
[ "$HOTPW" != set ] || ask_hotspot_password
[ -z "$WIFI" ] || ask_wifi_password "$SSID"

if [ -n "$BUILD" ]; then
	step "Building clockd"
	# GOTOOLCHAIN=auto: an older Go (distro packages often set "local") fetches the one go.mod names
	echo "(the first build downloads Go $(sed -n 's/^go //p' "$S/go.mod") if needed, and the libraries: a minute or two)"
	(cd "$S" && GOTOOLCHAIN=auto CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o build/clockd-arm64 ./cmd/clockd)
fi
STAGE=$S/build/clockd-iris
hook_new=
if [ -n "$VIA" ]; then
	step "Installing the release package"
	# into RAM when it fits there: the flash keeps its room for the install itself
	COPIED=
	for P in /tmp/clockd-release.tar.gz /data/local/tmp/clockd-release.tar.gz; do
		adb push "$RELEASE" $P >/dev/null 2>&1 && { COPIED=1; break; }
		adb shell "rm -f $P" >/dev/null 2>&1
	done
	[ -n "$COPIED" ] || { echo "Copying the package to the clock failed. Nothing was installed; check the connection and try again."; exit 1; }
	[ "$(on_clock "wc -c < $P" | tr -d ' ')" = "$(wc -c < "$RELEASE" | tr -d ' ')" ] || { echo "The package arrived incomplete. Nothing was installed; try again (USB is more reliable than Wi-Fi)."; adb shell "rm -f $P" >/dev/null 2>&1; exit 1; }
	OUT=$(on_clock "/data/local/clockd/clockd$DOWN -install $P 2>&1")
	adb shell "rm -f $P" >/dev/null 2>&1
	echo "$OUT" | sed 's/^/  /'
	case "$OUT" in # errors first: their text can contain the success words
		*"not defined: -install"*) echo "Not installed: the clockd on the clock is older than its packages. Install once without --release."; exit 1 ;;
		*"older than the installed"*) echo "Not installed: this package is older than the clockd on the clock. Add --allow-downgrade to go back."; exit 1 ;;
		*"restart clockd to switch"*) OUT="$OUT restart.sh" ;;
		*"nothing changed"*) START=; UNCHANGED=1 ;;
		*) echo "Not installed (reason above). The clock keeps its current clockd."; exit 1 ;;
		esac
	# the boot hook is the installer's, not the package's: this checkout's, when it changed
	[ "$(on_clock "md5sum /etc/init.d/S46clockd" | cut -d' ' -f1)" = "$(md5 "$S/device/iris/S46clockd")" ] || hook_new=1
else
	if [ -n "$RELEASE" ]; then
		# a first install from a package: this checkout's install scripts and boot
		# hook, the package's files (what device/iris/stage.sh collects, without
		# the license texts, which clockd has built in)
		step "Packaging (from the release package)"
		rm -rf "$STAGE" && mkdir -p "$STAGE"
		cp "$S"/device/iris/install.sh "$S"/device/iris/uninstall.sh "$S"/device/iris/S46clockd "$STAGE/"
		while read -r want f; do
			mkdir -p "$STAGE/$(dirname "$f")"
			cp "$PKGDIR/files/$f" "$STAGE/$f"
		done <"$PKGDIR/sums"
		echo "  ready: clockd $PKGVER, $(wc -l <"$PKGDIR/sums" | tr -d ' ') files"
	else
		step "Packaging"
		sh "$S/device/iris/stage.sh" | grep -v -e '^  ' -e '^staged in' | sed 's/^/  /'
		echo "  ready"
	fi

	step "Copying to the clock and installing"
	# the staging folder goes to the clock's RAM, where there is room for it, else to /data
	(cd "$STAGE" && find . -type f | sed 's|^\./||' | LC_ALL=C sort) > "$STAGE.list"
	COPIED=
	for P in /tmp/clockd-iris /data/local/tmp/clockd-iris; do
		adb shell "rm -rf $P" >/dev/null 2>&1
		adb push "$STAGE" $P >/dev/null 2>&1 && { COPIED=$P; break; }
	done
	[ -n "$COPIED" ] || { echo "Copying to the clock failed. Nothing was installed; check the connection and try again."; exit 1; }
	# every file arrived whole: its size on the clock is its size here
	SIZES=$(on_clock "cd $COPIED && wc -c $(tr '\n' ' ' < "$STAGE.list")")
	BAD=
	while read -r f; do
		got=$(printf '%s\n' "$SIZES" | awk -v f="$f" '$2 == f { print $1 }')
		[ "$got" = "$(wc -c < "$STAGE/$f" | tr -d ' ')" ] || BAD="$BAD $f(${got:-missing})"
	done <"$STAGE.list"
	rm -f "$STAGE.list"
	if [ -n "$BAD" ]; then
		echo "Some files arrived incomplete on the clock:$BAD. Nothing was installed; try again (USB is more reliable than Wi-Fi)."
		adb shell "rm -rf $COPIED" >/dev/null 2>&1
		exit 1
	fi
	OUT=$(on_clock "sh $COPIED/install.sh")
	adb shell "rm -rf $COPIED" >/dev/null 2>&1
	echo "$OUT" | grep -v '^installed;' | sed 's/^/  /' # the last line names what this script does itself
	case "$OUT" in
	*"installed;"*) ;;
	*) echo "The install on the clock failed (output above). The clock keeps running what it had."; exit 1 ;;
	esac
	case "$OUT" in *"restart.sh"*) OUT="$OUT restart.sh" ;; esac
fi
if [ -n "$hook_new" ]; then
	adb push "$S/device/iris/S46clockd" /etc/init.d/S46clockd.tmp >/dev/null 2>&1 && says_yes "chmod 755 /etc/init.d/S46clockd.tmp && mv -f /etc/init.d/S46clockd.tmp /etc/init.d/S46clockd && sync" || { echo "S46clockd could not be renewed (the update itself is installed; the hook works on as it is)."; exit 1; }
	echo "  boot hook renewed"
fi

HOT=LenovoClock-$(printf '%s' "$MAC" | tr -d ':' | tail -c 4 | tr a-f A-F) # clockd names.go hotspotName
if [ -n "$WIFI" ]; then
	step "Saving Wi-Fi network \"$SSID\" on the clock"
	# through clockd's own -wpa (it need not be running). The network's name in hex
	# (any characters), its key derived here: the password stays on the PC
	wpa() { on_clock "/data/local/clockd/clockd -wpa '$*'" | tail -n 1; }
	wifi_failed() { echo "  Not saved: $1. clockd itself is installed; save the network on the clock's setup page or web page."; exit 1; }
	[ "$(wpa PING)" = PONG ] || wifi_failed "the clock's Wi-Fi program doesn't answer"
	HEX=$(printf '%s' "$SSID" | od -An -v -tx1 | tr -d ' \n')
	# a network of this name gets the new key in place: removing it could cut the
	# connection this script runs over
	ID=
	for i in $(on_clock "/data/local/clockd/clockd -wpa LIST_NETWORKS" | awk '$1 ~ /^[0-9]+$/ { print $1 }'); do
		case "$(wpa "GET_NETWORK $i ssid")" in "\"$SSID\""|"$HEX") ID=$i; break ;; esac
	done
	NEW=
	[ -n "$ID" ] || { ID=$(wpa ADD_NETWORK); NEW=1; }
	case "$ID" in ''|*[!0-9]*) wifi_failed "ADD_NETWORK: ${ID:-no answer}" ;; esac
	set_net() {
		r=$(wpa "SET_NETWORK $ID $1 $2")
		[ "$r" = OK ] && return 0
		[ -z "$NEW" ] || wpa "REMOVE_NETWORK $ID" >/dev/null
		wifi_failed "$1: ${r:-no answer}"
	}
	[ -z "$NEW" ] || set_net ssid "$HEX"
	if [ -n "$PASS" ]; then
		set_net psk "$(wpa_key "$SSID" "$PASS")"
		set_net key_mgmt WPA-PSK
	else
		set_net key_mgmt NONE
	fi
	set_net scan_ssid 1 # a hidden network too
	wpa "ENABLE_NETWORK $ID" >/dev/null
	[ "$(wpa SAVE_CONFIG)" = OK ] || wifi_failed "SAVE_CONFIG"
	adb shell sync >/dev/null 2>&1 || true
	echo "  Saved. The clock joins it by itself (unless it is already on another saved network)."
fi
if [ "$HOTPW" = set ]; then
	step "Setting the setup hotspot's password"
	# the key depends on the hotspot's name; derived here, the password stays on the PC
	K=/data/local/clockd/hotspot.key
	HOTKEY=
	[ -z "$MAC" ] || HOTKEY=$(wpa_key "$HOT" "$HOTPASS")
	[ ${#HOTKEY} -eq 64 ] || { echo "  The key could not be made (the clock's Wi-Fi address is its name's end). The hotspot is unchanged."; exit 1; }
	on_clock "umask 077; echo $HOTKEY > $K.tmp && mv -f $K.tmp $K && sync" >/dev/null || true
	[ "$(on_clock "cat $K")" = "$HOTKEY" ] || { echo "  Writing the key to the clock failed."; exit 1; }
	echo "  Done. The setup hotspot \"$HOT\" now asks for that password (from its next start)."
	echo "  Keep the password: the clock can't show it."
elif [ "$HOTPW" = remove ]; then
	step "Removing the setup hotspot's password"
	on_clock "rm -f /data/local/clockd/hotspot.key && sync" >/dev/null || true
	echo "  Done. The setup hotspot is open (from its next start)."
fi

if [ -n "$UNCHANGED" ]; then
	step "Already installed"
	echo "  The clock runs this version's files already; nothing changed, nothing restarted."
elif [ -z "$START" ]; then
	step "Installed, not started (--no-start)"
	if echo "$OUT" | grep -q "restart.sh"; then
		echo "  Switch to the new clockd with:  adb${SERIAL:+ -s $SERIAL} shell sh /data/local/clockd/restart.sh"
	else
		echo "  clockd starts at the next boot, or now by hand:  adb${SERIAL:+ -s $SERIAL} shell setsid sh /data/local/clockd/run.sh"
	fi
elif echo "$OUT" | grep -q "restart.sh"; then
	step "Restarting clockd"
	on_clock "sh /data/local/clockd/restart.sh" | tail -n 1 | cut -c1-100 | sed 's/^/  /'
else
	FIRST=1
	if [ -n "$YES" ]; then ok=y; else printf 'Restart the clock now? clockd starts about half a minute after it has booted. Type y and press Enter: '; read -r ok || ok=; fi
	case "$ok" in
	y|Y|yes) step "Restarting the clock"; adb shell "reboot" >/dev/null 2>&1 || adb reboot; echo "  The clock is restarting." ;;
	*) step "Not restarted"; echo "  clockd starts at the next boot, or now by hand:  adb${SERIAL:+ -s $SERIAL} shell setsid sh /data/local/clockd/run.sh" ;;
	esac
fi
step "Done. What to do next"
n=1
SFX=$(printf '%s' "$MAC" | tr -d ':' | tail -c 4)
WEB=http://${NAME:-lenovo-clock-$SFX}.local/
[ -z "$WIFI" ] || [ -n "$UNCHANGED" ] || IP= # it may move to the new network
if [ -n "$IP" ]; then
	echo "$n. Open the clock's web page: http://$IP/ or $WEB"
elif [ -n "$WIFI" ]; then
	echo "$n. Open the clock's web page: $WEB"
	echo "   (about a minute after the restart; if the name doesn't open, look for the clock in your router's"
	echo "   list of devices, or use the USB cable: adb${SERIAL:+ -s $SERIAL} forward tcp:8080 tcp:80, then http://127.0.0.1:8080/)"
elif [ -n "$NOWIFI" ]; then
	echo "$n. This clock's Wi-Fi chip doesn't work. Its web page works over the USB cable:"
	echo "     adb${SERIAL:+ -s $SERIAL} forward tcp:8080 tcp:80   then   http://127.0.0.1:8080/"
else
	echo "$n. Put the clock on your Wi-Fi from its web page over the USB cable:"
	echo "     adb${SERIAL:+ -s $SERIAL} forward tcp:8080 tcp:80   then   http://127.0.0.1:8080/"
	if says_yes "[ -x /data/local/clockd/bin/busybox ]"; then # its DHCP server
		echo "   or join its setup Wi-Fi \"$HOT\" from a phone once the clock is up, and open http://192.168.255.249/"
		[ -z "$(on_clock "ls /data/local/clockd/hotspot.key 2>/dev/null")" ] || echo "   (it asks for the hotspot password you set)"
	fi
	echo "   After that the page is at $WEB"
fi
echo "   The login page shows which button on the clock to press."
n=$((n + 1))
KEY=$(on_clock "cat /data/local/clockd/api.key 2>/dev/null" | tr -d '\n')
echo "$n. Add it to Home Assistant: Settings > Devices & services. The clock shows up as a discovered"
echo "   ESPHome device; HA then asks for the ESPHome encryption key. Find the key on the clock's web page"
echo "   (Home Assistant tab), or print it with:  adb${SERIAL:+ -s $SERIAL} shell cat /data/local/clockd/api.key"
[ -n "$KEY" ] || echo "   (on a first install the key is created when clockd first starts)"
n=$((n + 1))
echo "$n. Back to the stock software:  satellite/install-clock-alexa.sh${SERIAL:+ -s $SERIAL} --uninstall, then restart the clock."
