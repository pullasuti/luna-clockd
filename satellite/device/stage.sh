#!/bin/sh
# stage.sh - collect everything install.sh needs into one folder (on the PC):
#
#	satellite/device/stage.sh            -> satellite/build/clockd-device/
#	adb push satellite/build/clockd-device /data/local/tmp/clockd-device
#	adb shell /sbin/busybox sh /data/local/tmp/clockd-device/install.sh
#
# Needs (in satellite/build/, git-ignored):
#	clockd-arm64          go build (see README)
#	bin/iptables          tools/firewall/build-iptables.sh  (setup hotspot firewall)
#	bin/busybox, bin/dropbearmulti  tools/toolbox/build.sh  (current busybox; key-only ssh)
#	aec/apmd              tools/aec/build-apmd.sh           (WebRTC microphone source)
#	bin/soundd            tools/soundd/build-soundd.sh      (sound events; copy <workdir>/barm/soundd)
#	aec/yamnet.tflite     tools/soundd/fetch-model.sh       (its model)
# and the wake word models from satellite/models/ (required: clockd won't start
# without them).
# Missing optional pieces are skipped with a note: the clock then falls back
# (no setup hotspot / the Original microphone source).
set -e
S=$(cd "$(dirname "$0")/.." && pwd)
B=$S/build
O=$B/clockd-device
[ -f "$B/clockd-arm64" ] || { echo "missing $B/clockd-arm64 (build clockd first)"; exit 1; }
rm -rf "$O"
mkdir -p "$O"
cp -r "$S/device/." "$O/"
rm -f "$O/stage.sh"
rm -rf "$O/dot" # the Echo Dot 2's files (its supervisor, restart.sh, tests) are not the clock's
cp "$B/clockd-arm64" "$O/clockd"
# the license texts beside the files (a --build install); the signed update
# package can't carry them (older clocks refuse unknown paths), so clockd
# has them built in (satellite/notices.go; MIT/BSD/Apache-2.0 require them
# with every copy; tools/licenses/gen.sh writes THIRD_PARTY_LICENSES,
# release-check keeps it current)
[ -f "$S/THIRD_PARTY_LICENSES" ] || { echo "missing $S/THIRD_PARTY_LICENSES (run tools/licenses/gen.sh)"; exit 1; }
cp "$S/../LICENSE" "$O/LICENSE"
cp "$S/THIRD_PARTY_LICENSES" "$O/THIRD_PARTY_LICENSES"
# helpers and models: their license texts and where their sources are (licenses/README.txt)
cp -r "$S/licenses" "$O/licenses"
ls "$S"/models/*.json >/dev/null 2>&1 || { echo "missing $S/models/*.json (wake word models)"; exit 1; }
mkdir -p "$O/models"
cp "$S"/models/*.json "$S"/models/*.tflite "$O/models/"
for f in bin/iptables bin/busybox bin/dropbearmulti aec/apmd bin/soundd aec/yamnet.tflite; do
	if [ -f "$B/$f" ]; then
		mkdir -p "$O/$(dirname $f)"
		cp "$B/$f" "$O/$f"
	else
		echo "note: no $B/$f (skipped)"
	fi
done
echo "staged in $O:"
(cd "$O" && find . -type f | sort | sed 's/^\.\//  /')
