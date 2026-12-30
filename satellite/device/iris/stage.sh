#!/bin/sh
# stage.sh - collect everything for the Smart Clock with Alexa into one folder
# (on the PC):
#
#	satellite/device/iris/stage.sh          -> satellite/build/clockd-iris/
#
# That folder is the release package (release.sh alexa packs the files the
# package may carry: clockd, the scripts, bin/, aec/, models/; Pack leaves
# the rest: the boot hook S46clockd and the install scripts are the
# installer's, so an update can never break the start at boot), and what
# install-clock-alexa.sh pushes for a first install.
#
# Needs (in satellite/build/, git-ignored):
#	clockd-arm64          go build (see README)
#	bin/*, aec/*          the helpers that tools/helpers.lock lists (tools/build-helpers.sh)
# and the wake word models from satellite/models/ (required: clockd won't start
# without them). Missing optional pieces are skipped with a note: the clock
# then falls back (no ssh, no WebRTC microphone).
set -e
S=$(cd "$(dirname "$0")/../.." && pwd)
B=$S/build
O=$B/clockd-iris
[ -f "$B/clockd-arm64" ] || { echo "missing $B/clockd-arm64 (build clockd first)"; exit 1; }
rm -rf "$O"
mkdir -p "$O"
cp "$S"/device/iris/run.sh "$S"/device/iris/restart.sh "$S"/device/iris/udhcpc.sh "$S"/device/iris/noop.sh "$S"/device/iris/S46clockd "$S"/device/iris/install.sh "$S"/device/iris/uninstall.sh "$O/"
# the setup hotspot (device/iris/setup-ap.sh) is a package's file too, when it is there
[ -f "$S/device/iris/setup-ap.sh" ] && cp "$S/device/iris/setup-ap.sh" "$O/"
cp "$B/clockd-arm64" "$O/clockd"
# the license texts beside the files (a --build install); the signed update
# package can't carry them, so clockd has them built in (satellite/notices.go)
[ -f "$S/THIRD_PARTY_LICENSES" ] || { echo "missing $S/THIRD_PARTY_LICENSES (run tools/licenses/gen.sh)"; exit 1; }
cp "$S/../LICENSE" "$O/LICENSE"
cp "$S/THIRD_PARTY_LICENSES" "$O/THIRD_PARTY_LICENSES"
# helpers and models: their license texts and where their sources are (licenses/README.txt)
cp -r "$S/licenses" "$O/licenses"
ls "$S"/models/*.json >/dev/null 2>&1 || { echo "missing $S/models/*.json (wake word models)"; exit 1; }
mkdir -p "$O/models"
cp "$S"/models/*.json "$S"/models/*.tflite "$O/models/"
# the helpers of the arm64 packages (bin/, aec/), and our DHCP script
for f in $(awk '$1 ~ /^build\/(bin|aec)\// { sub(/^build\//, "", $1); print $1 }' "$S/tools/helpers.lock"); do
	if [ -f "$B/$f" ]; then
		mkdir -p "$O/$(dirname $f)"
		cp "$B/$f" "$O/$f"
	else
		echo "note: no $B/$f (skipped)"
	fi
done
mkdir -p "$O/bin"
cp "$S/device/bin/dhcp.sh" "$O/bin/dhcp.sh"
echo "staged in $O:"
(cd "$O" && find . -type f | sort | sed 's/^\.\//  /')
