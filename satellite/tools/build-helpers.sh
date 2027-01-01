#!/bin/sh
# build-helpers.sh - the helper programs of a clockd package, built from their pinned sources:
#
#	tools/build-helpers.sh [HELPER...]           build them (default: all of them) into build/bin and
#	                                             build/aec, where the packages take them from, and
#	                                             compare them with helpers.lock
#	tools/build-helpers.sh --update [HELPER...]  the same, and write what was built into helpers.lock
#	tools/build-helpers.sh --check               build nothing: was every helper built from the
#	                                             sources as they are now? (release-check.sh asks)
#
# helpers.lock has the checksum of every helper that releases ship, and a digest of the files here it
# was made from. release.sh packs only those programs. So after a change to a helper's source, its
# build script or sources.sh: --update, test it on a clock, commit helpers.lock with the change.
#
# The same sources and the same zig give the same files, byte for byte (tried: other folders, meson
# 1.6 and 1.12, cmake 3.28 and 4.4): "identical" means that a program is what its source says.
#
# Needs zig 0.16.0 ($ZIG, default: zig on PATH) and, for all of them, what needs() below lists. About
# 5 minutes with 12 cores, most of it soundd. The work and the logs go to $WORK (default: build/helpers,
# 1.2 GB); a build starts afresh there, only the downloads are kept.
set -eu
S=$(cd "$(dirname "$0")/.." && pwd -P)
cd "$S"
LOCK=tools/helpers.lock
ALL="busybox dropbear iptables apmd apmd-armv7 soundd yamnet"
NEED_ZIG=0.16.0

# of a helper: the file it becomes, and the files here that it is made from
file() {
	case $1 in
	busybox) echo build/bin/busybox ;;
	dropbear) echo build/bin/dropbearmulti ;;
	iptables) echo build/bin/iptables ;;
	apmd) echo build/aec/apmd ;;
	apmd-armv7) echo build/aec-armv7/apmd ;;
	soundd) echo build/bin/soundd ;;
	yamnet) echo build/aec/yamnet.tflite ;;
	*) echo "no helper $1 (there are: $ALL)" >&2; return 2 ;;
	esac
}
sources() {
	case $1 in
	busybox) echo tools/toolbox/build.sh tools/sources.sh ;;
	dropbear) echo tools/toolbox/build.sh tools/toolbox/patches/dropbear-localoptions.h tools/sources.sh ;;
	iptables) echo tools/firewall/build-iptables.sh tools/sources.sh ;;
	apmd) echo tools/aec/build-apmd.sh tools/aec/apmd.cpp tools/aec/webrtc-cross-arm64.ini tools/sources.sh ;;
	apmd-armv7) echo tools/aec/build-apmd.sh tools/aec/apmd.cpp tools/aec/webrtc-cross-armv7.ini tools/sources.sh ;;
	soundd) echo tools/soundd/build-soundd.sh tools/soundd/CMakeLists.txt tools/soundd/soundd.cpp tools/sources.sh ;;
	yamnet) echo tools/soundd/fetch-model.sh ;;
	esac
}
needs() { # the tools its build runs, besides zig and what every Linux has
	case $1 in
	busybox) echo curl bzip2 make gcc ;;
	dropbear) echo curl bzip2 make ;;
	iptables) echo curl xz make ld ;;
	apmd|apmd-armv7) echo git meson ninja ;;
	soundd) echo git cmake ninja cc c++ ;;
	yamnet) echo curl ;;
	esac
}
digest() { cat $(sources "$1") | sha256sum | cut -c1-16; }
locked() { awk -v f="$(file "$1")" -v n="$2" '$1 == f { print $n }' "$LOCK"; } # its column n in helpers.lock

MODE=
case ${1:-} in
--check) MODE=check; shift ;;
--update) MODE=update; shift ;;
-*) sed -n '4,10s/^#	//p' "$0" >&2; exit 2 ;;
esac
HELPERS=${*:-$ALL}
for h in $HELPERS; do file "$h" >/dev/null; done

if [ "$MODE" = check ]; then
	old=
	for h in $HELPERS; do
		[ "$(digest "$h")" = "$(locked "$h" 3)" ] || { old="$old $h"; echo "$h: changed since it was built: one of $(sources "$h")"; }
	done
	[ -z "$old" ] || { echo "rebuild:$old (tools/build-helpers.sh --update$old)"; exit 1; }
	echo "all built from the sources as they are now"
	exit 0
fi

ZIG=$(command -v "${ZIG:-zig}") || { echo "zig not found: get $NEED_ZIG from https://ziglang.org/download/ and set ZIG=<its path>" >&2; exit 1; }
[ "$("$ZIG" version)" = $NEED_ZIG ] || { echo "$ZIG is $("$ZIG" version): only zig $NEED_ZIG gives the same files" >&2; exit 1; }
for h in $HELPERS; do
	for t in $(needs "$h"); do
		command -v "$t" >/dev/null || { echo "$t not found: $h needs $(needs "$h")" >&2; exit 1; }
	done
done
case " $HELPERS" in *" apmd"*)
	v=$(meson --version) || { echo "$(command -v meson) doesn't run" >&2; exit 1; }
	[ "$(printf '%s\n' 1.6 "$v" | sort -V | head -n 1)" = 1.6 ] ||
		{ echo "meson is $v: apmd needs 1.6 or newer (it can't ask zig for its settings before)" >&2; exit 1; }
esac
W=${WORK:-build/helpers}
mkdir -p "$W" build/bin build/aec build/aec-armv7
W=$(cd "$W" && pwd)
case $W in *[[:space:]]*) echo "$W has a space in it, which the programs' own makefiles can't take: set WORK=<another folder>" >&2; exit 1 ;; esac
export ZIG LC_ALL=C TZ=UTC
unset CC CXX CFLAGS CXXFLAGS CPPFLAGS LDFLAGS MAKEFLAGS SOURCE_DATE_EPOCH
umask 022

build() {
	aec=$W/aec/webrtc-audio-processing
	case $1 in
	busybox|dropbear) sh tools/toolbox/build.sh "$W/toolbox" "$1" ;;
	iptables) sh tools/firewall/build-iptables.sh "$W/iptables" ;;
	apmd) rm -rf "$aec/barm"; sh tools/aec/build-apmd.sh "$W/aec" && cp "$aec/barm/examples/apmd" build/aec/apmd ;;
	apmd-armv7) rm -rf "$aec/barmv7"; sh tools/aec/build-apmd.sh --armv7 "$W/aec" && cp "$aec/barmv7/examples/apmd" build/aec-armv7/apmd ;;
	soundd) rm -rf "$W/soundd/barm"; sh tools/soundd/build-soundd.sh "$W/soundd" && cp "$W/soundd/barm/soundd" build/bin/soundd ;;
	yamnet) sh tools/soundd/fetch-model.sh ;;
	esac
}

bad=0
for h in $HELPERS; do
	f=$(file "$h"); t=$(date +%s)
	if ! build "$h" >"$W/$h.log" 2>&1; then
		echo "$h: FAILED, see $W/$h.log:"
		# the errors first: with parallel jobs the end of the log can be another file's warnings
		grep -E -A 3 '(^|[^[:alnum:]_])(error|Error|ERROR|FAILED):|CMake Error|Killed' "$W/$h.log" | head -n 20 | cut -c1-300
		echo "the end of the log:"; tail -n 15 "$W/$h.log" | cut -c1-200; bad=1; continue
	fi
	new=$(sha256sum "$f" | cut -c1-64)
	if [ "$new" = "$(locked "$h" 2)" ]; then r=identical
	elif [ -n "$MODE" ]; then r="another file than before"
	else r="DIFFERS from helpers.lock"; bad=1; fi
	echo "$h: $r ($f, $(wc -c <"$f") bytes, $(( $(date +%s) - t )) s)"
	[ -n "$MODE" ] || continue
	line="$f $new $(digest "$h")"
	awk -v f="$f" -v l="$line" '$1 == f { print l; done = 1; next } { print } END { if (!done) print l }' "$LOCK" >"$LOCK.new"
	mv "$LOCK.new" "$LOCK"
done
[ $bad = 0 ] || exit 1
[ -n "$MODE" ] && echo "helpers.lock is written" || echo "all identical"
