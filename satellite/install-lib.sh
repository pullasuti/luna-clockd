# install-lib.sh - what install-clock.sh and install-clock-alexa.sh share (read by
# both with "."; it does nothing by itself). $S is the satellite folder, $YES and
# $CHECK are the installers' options.

# where releases come from (the public repository)
PROJECT=${CLOCKD_PROJECT:-https://github.com/pullasuti/luna-clockd}

# offer_latest: no choice was made on a PC without the helper programs: yes (0) to
# the latest release, or a build from source anyway (1)
offer_latest() {
	echo "Recommended: the latest release from $PROJECT/releases"
	echo "(built and signed, with every helper). A build from source here would have no setup"
	echo "hotspot, ssh or WebRTC microphone: their helpers aren't built on this PC."
	if [ -n "$YES" ]; then
		ok=y
	else
		printf 'Download and install the latest release? [Y/n] (n: build from source anyway) '
		read -r ok || ok=
	fi
	case "$ok" in n|N|no) return 1 ;; esac
}

# fetch URL FILE [ACCEPT]
fetch() {
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL ${GITHUB_TOKEN:+-H "Authorization: Bearer $GITHUB_TOKEN"} -H "Accept: ${3:-application/vnd.github+json}" -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q ${GITHUB_TOKEN:+--header="Authorization: Bearer $GITHUB_TOKEN"} --header="Accept: ${3:-application/vnd.github+json}" -O "$2" "$1"
	else
		echo "Neither curl nor wget is installed; install one (e.g. sudo apt install curl), or download the package by hand and use --release."; exit 1
	fi
}

# fetch_latest TAG: the newest release's clockd-<version>-TAG.tar.gz and its
# SHA256SUMS into build/downloads; $RELEASE is then the package (GitHub API; JSON
# read without jq)
fetch_latest() {
	API=https://api.github.com/repos/${PROJECT#https://github.com/}
	mkdir -p "$S/build/downloads"
	J=$S/build/downloads/latest.json
	echo "Looking up the latest release ..."
	fetch "$API/releases/latest" "$J" ||
		{ echo "Could not reach $PROJECT/releases (offline, or the repository is private: set GITHUB_TOKEN). Nothing was installed."; exit 1; }
	# one "key": value per line
	tr ',{}[]' '\n\n\n\n\n' <"$J" | sed 's/^ *//; s/^\("[^"]*"\): */\1: /' >"$J.lines"
	TAG=$(sed -n 's/^"tag_name": *"\(.*\)"$/\1/p' "$J.lines" | head -n 1)
	V=${TAG#v}
	PKG=clockd-$V-$1.tar.gz
	[ -n "$V" ] && grep -q "\"name\": *\"$PKG\"" "$J.lines" ||
		{ echo "The latest release ($TAG) has no $PKG. Nothing was installed."; exit 1; }
	D=$S/build/downloads/$V
	mkdir -p "$D"
	for n in "$PKG" SHA256SUMS; do
		[ -f "$D/$n" ] && [ "$n" = "$PKG" ] && continue
		# each asset's API url comes before its name; the API url works for private repositories too
		u=$(awk -v n="\"name\": \"$n\"" '/^"url": "https:\/\/api\.github\.com\/.*\/releases\/assets\//{u=$0} $0 == n {print u; exit}' "$J.lines" |
			sed 's/^"url": *"\(.*\)"$/\1/')
		[ -n "$u" ] || { echo "The latest release ($TAG) has no $n. Nothing was installed."; exit 1; }
		echo "Downloading $n ..."
		fetch "$u" "$D/$n.part" application/octet-stream && mv -f "$D/$n.part" "$D/$n" ||
			{ rm -f "$D/$n.part"; echo "Downloading $n failed. Nothing was installed; try again."; exit 1; }
	done
	RELEASE=$D/$PKG
}

# ---- Wi-Fi and hotspot passwords: they stay on this PC, the clock gets the keys ----

# need_python: the keys are derived with it; checked before anything changes
need_python() {
	python3 -c 'import hashlib' >/dev/null 2>&1 || { echo "python3 is needed to derive the Wi-Fi key on this PC. Install it and run this again. Nothing was changed."; exit 1; }
}
# ask_hidden PROMPT: reads a line into $ANSWER without showing it
ask_hidden() {
	printf '%s' "$1"
	stty -echo 2>/dev/null || true
	read -r ANSWER || true
	stty echo 2>/dev/null || true
	echo
}
# wpa_length PASSWORD: stops when it can't be a WPA password
wpa_length() {
	[ ${#1} -ge 8 ] && [ ${#1} -le 63 ] || { echo "A Wi-Fi (WPA) password is 8 to 63 characters. Nothing was changed; run this again."; exit 2; }
}
# wpa_key NAME PASSWORD: the network's 64-digit key
wpa_key() {
	SSID="$1" PASS="$2" python3 -c 'import hashlib,os; print(hashlib.pbkdf2_hmac("sha1", os.environ["PASS"].encode(), os.environ["SSID"].encode(), 4096, 32).hex())'
}
# ask_hotspot_password: $HOTSPOT_PASSWORD, or asked for twice, into $HOTPASS
ask_hotspot_password() {
	need_python
	if [ -n "${HOTSPOT_PASSWORD+x}" ]; then
		HOTPASS=$HOTSPOT_PASSWORD
	else
		ask_hidden 'Password for the setup hotspot (hidden while you type): '
		HOTPASS=$ANSWER
		ask_hidden 'Once more: '
		[ "$HOTPASS" = "$ANSWER" ] || { echo "The two don't match. Nothing was changed; run this again."; exit 2; }
	fi
	wpa_length "$HOTPASS"
}
# ask_wifi_password SSID: $WIFI_PASSWORD, or asked for, into $PASS (empty: an open network)
ask_wifi_password() {
	[ -n "$1" ] || { echo "--wifi needs a network name"; exit 2; }
	if [ -n "${WIFI_PASSWORD+x}" ]; then
		PASS=$WIFI_PASSWORD
	else
		ask_hidden "Password for Wi-Fi \"$1\" (hidden while you type; just Enter for an open network): "
		PASS=$ANSWER
	fi
	[ -z "$PASS" ] || { need_python; wpa_length "$PASS"; }
}

# ---- the clock's hardware, read-only ----
# The probes are scripts for the clock's shell; $B there is its busybox ("" where
# the commands stand alone). The verdicts read their output here.

# the flash's health, read-only: a failing NAND turns /data read-only halfway through an
# install. UBI's bad block counts and spares, read errors, and the kernel's UBI/UBIFS/NAND
# error lines (messages from the vendor kernel: drivers/mtd/ubi, fs/ubifs, amlogic aml_nand.c)
FLASHPROBE='for d in /sys/class/ubi/ubi*; do
	$B test -f $d/bad_peb_count || continue
	m=$($B cat $d/mtd_num)
	echo "ubi $($B cat /sys/class/mtd/mtd$m/name) $($B cat $d/bad_peb_count) $($B cat $d/reserved_for_bad) $($B cat $d/max_ec) $($B cat $d/ro_mode 2>/dev/null)"
done
for d in /sys/class/mtd/mtd*; do
	$B test -f $d/ecc_failures || continue
	echo "mtd $($B cat $d/name) $($B cat $d/bad_blocks) $($B cat $d/ecc_failures)"
done
$B grep " /data " /proc/mounts | $B sed "s/^/mount /"
dmesg | $B grep -E "corrupted PEBs: [1-9]|ubi[0-9]+ (error|warning):|UBIFS (error|warning)|read-only mode|in the reserve|reserve was used|no reserved/available|read ecc.*fail|uncorrect" | $B sed "s/^/log /"
echo end'
# prints "stop <text>", "warn <text>" and one "ok <summary>"
flash_verdict() {
	awk '
	$1 == "ubi" { n = $2; sub(/_[ab]$/, "", n)
		if ($6 == 1) print "stop " n ": the flash has switched to read-only (a write failed)"
		if ($3 > 0 && $4 == 0) print "stop " n ": " $3 " bad blocks and no spare blocks left"
		else if ($3 > 0 && $4 < 10) print "warn " n ": " $3 " bad blocks, only " $4 " spare blocks left"
		bad += $3; if ($5 > wear) wear = $5; next }
	$1 == "mtd" && $4 > 0 { print "stop " $2 ": " $4 " reads failed (the flash lost data)"; next }
	$1 == "mount" { if ($5 ~ /(^|,)ro(,|$)/) print "stop data: mounted read-only"; next }
	$1 == "log" { sub(/^log (\[[^]]*\] *)?/, "")
		if ($0 ~ /warning|in the reserve|uncorrect/ && $0 !~ /read-only mode|reserve was used/) w[++nw] = $0; else e[++ne] = $0; next }
	$1 == "end" { done = 1 }
	END {
		if (!done) { print "ok not checked (the clock did not answer)"; exit }
		if (ne) { print "stop the kernel log has flash errors:"; for (i = 1; i <= ne && i <= 5; i++) print "stop   " e[i] }
		if (nw) { print "warn the kernel log has flash warnings:"; for (i = 1; i <= nw && i <= 5; i++) print "warn   " w[i] }
		if (wear >= 48000) print "warn heavily worn: some blocks were erased " wear " times (rated for about 60000)"
		printf "ok %s bad blocks, blocks erased up to %d times\n", bad ? bad : "no", wear
	}'
}
# stop_on_bad_flash: says what is wrong in $FLASH and stops, unless told not to
stop_on_bad_flash() {
	echo "$FLASH" | grep -q '^stop' || return 0
	echo "This clock's flash memory is failing:"
	echo "$FLASH" | sed -n -E 's/^(stop|warn) /  /p'
	echo "Installing would most likely stop halfway: the clock can't save files any more, and"
	echo "its storage turns read-only."
	if [ -n "$CHECK" ]; then
		echo "Checked only (--check); nothing was changed on the clock."
		exit 1
	fi
	if [ -z "$NOFLASHCHECK" ]; then
		echo "Nothing was installed; the clock keeps working as before."
		echo "(--ignore-flash-check installs anyway.)"
		exit 1
	fi
	echo "Going on anyway (--ignore-flash-check)."
	echo
}
# the Wi-Fi chip: without wlan0 the clock can't join Wi-Fi or open its setup hotspot. A
# dead chip: the driver (dhd) gives up about 57 s after boot
WIFIPROBE='echo "net $($B ls /sys/class/net | $B tr "\n" " ")"
echo "up $($B cut -d. -f1 /proc/uptime)"
dmesg | $B grep -E "dhd_module_init: Exit err=-|Failed to load driver|whilst initialising SDIO" | $B head -n 3 | $B sed "s/^/log /"
echo end'
# prints "ok", "starting" or "dead <why>"
wifi_verdict() {
	awk '
	$1 == "net" { for (i = 2; i <= NF; i++) if ($i == "wlan0") wl = 1; next }
	$1 == "up" { up = $2; next }
	$1 == "log" { sub(/^log (\[[^]]*\] *)?/, ""); if (!l) l = $0; next }
	$1 == "end" { done = 1 }
	END {
		if (!done || wl) print "ok"
		else if (l) print "dead " l
		else if (up < 90) print "starting"
		else print "dead no Wi-Fi interface " up " s after boot"
	}'
}
