#!/bin/sh
# Build apmd (WebRTC audio processing pipe filter) as a static aarch64 binary with zig.
#
#	tools/aec/build-apmd.sh <workdir>
#	tools/aec/build-apmd.sh --armv7 <workdir>  for the Echo Dot 2 (32-bit ARM, Cortex-A7
#	                                           tuning, hard float, NEON; static musl):
#	                                           <workdir>/webrtc-audio-processing/barmv7/examples/apmd
#	tools/aec/build-apmd.sh --host <workdir>   for this machine (cmd/micbench, the
#	                                           offline bench): <workdir>/webrtc-audio-processing/bhost/examples/apmd
#	                                           needs meson, ninja and a C++ compiler; no zig
#
# Clones freedesktop webrtc-audio-processing (BSD-3), cross-builds it with meson
# (abseil as a subproject) and links tools/aec/apmd.cpp (and apmtool.cpp for the
# workstation tests, see apmsweep.sh). Output: <workdir>/webrtc-audio-processing/barm/examples/apmd
set -eu
HOST=
# the target: compiler wrappers (zbin*), cross file and build directory
ZB=zbin TARGET="aarch64-linux-musl -mcpu=cortex_a53" INI=arm64 BD=barm
case "${1:-}" in
--host) HOST=1; shift ;;
--armv7) shift; ZB=zbin-armv7 TARGET="arm-linux-musleabihf -mcpu=cortex_a7" INI=armv7 BD=barmv7 ;;
esac
[ $# = 1 ] || { echo "usage: $0 [--host|--armv7] <workdir>" >&2; exit 2; }
mkdir -p "$1"
W=$(realpath "$1"); HERE=$(dirname "$(realpath "$0")"); ZIG=${ZIG:-zig}
mkdir -p "$W/$ZB" && cd "$W"
for t in cc c++; do printf '#!/bin/sh\nexec %s %s -target %s "$@"\n' "$ZIG" $t "$TARGET" > $ZB/$t; done
for t in ar ranlib; do printf '#!/bin/sh\nexec %s %s "$@"\n' "$ZIG" $t > $ZB/$t; done
chmod +x $ZB/*
sed "s|ZBIN|$W/$ZB|g" "$HERE/webrtc-cross-$INI.ini" > cross-$INI.ini
[ -d webrtc-audio-processing ] || git clone -q https://gitlab.freedesktop.org/pulseaudio/webrtc-audio-processing.git
git -C webrtc-audio-processing checkout -q d0569cf  # tested 2026-11-03
cd webrtc-audio-processing
cp "$HERE/apmd.cpp" "$HERE/apmtool.cpp" examples/
grep -q "'apmd'" examples/meson.build || cat >> examples/meson.build <<'M'
executable('apmtool', 'apmtool.cpp', install: false, include_directories: top_incdir, dependencies: [audio_processing_dep, absl_dep])
executable('apmd', 'apmd.cpp', install: false, include_directories: top_incdir, dependencies: [audio_processing_dep, absl_dep], link_args: meson.is_cross_build() ? ['-static', '-s'] : [])
M
if [ -n "$HOST" ]; then
	[ -d bhost ] || meson setup bhost --buildtype=release --default-library=static -Dforce_fallback_for=abseil-cpp >/dev/null
	ninja -C bhost examples/apmd examples/apmtool >/dev/null
	ls -la bhost/examples/apmd
	exit 0
fi
[ -d $BD ] || meson setup $BD --cross-file ../cross-$INI.ini --buildtype=release --default-library=static -Dforce_fallback_for=abseil-cpp >/dev/null
ninja -C $BD examples/apmd >/dev/null
ls -la $BD/examples/apmd
