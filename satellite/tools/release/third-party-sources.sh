#!/bin/sh
# third-party-sources.sh - the source archive that goes beside every clockd package:
#
#	tools/release/third-party-sources.sh <version> <outdir>
#	  -> <outdir>/clockd-<version>-third-party-sources.tar.gz
#
# The package ships GPL-2.0 programs (BusyBox, iptables), so each release offers
# their complete source from the same place (GPL-2.0 section 3). The archive has
# the exact upstream files the helpers are built from (tools/sources.sh, the list
# the build scripts use too), the build scripts and options, and the license
# folder: the programs can be built from it alone. Not in it: TensorFlow Lite and
# what its build fetches, for soundd (hundreds of MB, no GPL code): its build
# script gets them at the pinned versions, and licenses/README.txt says where from.
set -eu
V=${1:?usage: $0 <version> <outdir>}
S=$(cd "$(dirname "$0")/../.." && pwd -P)
OUT=$(mkdir -p "${2:?usage: $0 <version> <outdir>}" && cd "$2" && pwd)
N=clockd-$V-third-party-sources
T=$(mktemp -d "${TMPDIR:-/tmp}/clockd-src.XXXXXX")
trap 'rm -rf "$T"' EXIT
A=$T/$N
mkdir -p "$A/upstream" "$A/satellite/tools"
. "$S/tools/sources.sh"
for f in $(packaged | cut -d' ' -f2); do get "$f" "$A/upstream"; done
# webrtc-audio-processing comes from git: here as a snapshot of the pinned commit
W=webrtc-audio-processing-$WEBRTC_COMMIT
C=${SOURCES_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/clockd-sources}
if [ ! -f "$C/$W.tar.gz" ]; then
	git clone -q "$WEBRTC_GIT" "$T/webrtc"
	git -C "$T/webrtc" archive --format=tar.gz --prefix="$W/" -o "$C/$W.tar.gz" "$WEBRTC_COMMIT"
fi
cp "$C/$W.tar.gz" "$A/upstream/"
for d in toolbox firewall aec soundd build-helpers.sh helpers.lock sources.sh; do cp -r "$S/tools/$d" "$A/satellite/tools/"; done
cp -r "$S/licenses" "$A/satellite/licenses"
cat >"$A/README.txt" <<EOF
Sources of the third-party programs in clockd $V
================================================

upstream/            the exact upstream sources (their checksums: satellite/tools/sources.sh)
satellite/tools/     the build scripts, configuration and options used
satellite/licenses/  the license texts and what each covers

To build a program from these files and compare it with the one in the package:

  SOURCES_DIR=\$PWD/upstream ZIG=<path to zig 0.16.0> satellite/tools/build-helpers.sh busybox iptables

busybox, dropbear and iptables need nothing from the internet that way. The build of
apmd clones webrtc-audio-processing, which the tarball here is a snapshot of at the
pinned commit. The build of soundd clones TensorFlow $TENSORFLOW_TAG, whose own build fetches the
rest at the commits it pins; those sources are not in upstream/
(satellite/licenses/README.txt says where they come from). clockd's own source is the
clockd repository at tag v$V.
EOF
# the same input gives the same archive: fixed order, owner, permissions and time
tar -C "$T" --sort=name --owner=0 --group=0 --numeric-owner --mode=u+rwX,go+rX,go-w \
	--mtime="@${SOURCE_DATE_EPOCH:-$(date +%s)}" -cf - "$N" | gzip -9n >"$OUT/$N.tar.gz"
echo "wrote $OUT/$N.tar.gz ($(wc -c <"$OUT/$N.tar.gz" | tr -d " ") bytes)"
