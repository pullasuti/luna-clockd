#!/bin/sh
# Build soundd (YAMNet sound classifier, a pipe filter for clockd's sound
# events) as a static aarch64 binary with zig, like tools/aec/build-apmd.sh.
#
#	tools/soundd/build-soundd.sh <workdir>          for the clock:
#	                                               <workdir>/barm/soundd
#	tools/soundd/build-soundd.sh --host <workdir>   for this machine (offline
#	                                               checks): <workdir>/bhost/soundd
#
# Clones tensorflow v2.20.0 (Apache-2.0; only tensorflow/lite is built, its
# CMake fetches ruy, cpuinfo, abseil, eigen, flatbuffers, gemmlowp, farmhash,
# fft2d, ml_dtypes, FP16: all Apache-2.0/BSD/MIT/MPL-2.0 (eigen)), and builds
# soundd.cpp against it with cmake + ninja; JOBS sets the parallel jobs
# (default: one per core, 12 at most).
#
# Built for size, 1.4 MB: -Os, no XNNPACK, and soundd.cpp's own list of ops.
# ruy does the matrix work (TFLite's choice on ARM; its CMake only turns it on
# by itself for Android).
set -eu
HOST=
case "${1:-}" in
--host) HOST=1; shift ;;
esac
[ $# = 1 ] || { echo "usage: $0 [--host] <workdir>" >&2; exit 2; }
mkdir -p "$1"
W=$(realpath "$1"); HERE=$(dirname "$(realpath "$0")"); ZIG=${ZIG:-zig}
CORES=$(nproc); JOBS=${JOBS:-$((CORES < 12 ? CORES : 12))}
cd "$W"
# the tensorflow checkout has Go packages: a go.mod here makes the workdir its own
# module, so "go vet/test ./..." in satellite/ skip it (workdir under build/)
[ -f go.mod ] || printf 'module soundd-work\n' > go.mod
. "$HERE/../sources.sh"
[ -d tensorflow ] || git clone -q --depth 1 --branch "$TENSORFLOW_TAG" "$TENSORFLOW_GIT"
[ "$(git -C tensorflow rev-parse HEAD)" = "$TENSORFLOW_COMMIT" ] || { echo "$W/tensorflow is not at $TENSORFLOW_COMMIT: delete it to get it again" >&2; exit 1; }
COMMON="-G Ninja -DCMAKE_BUILD_TYPE=MinSizeRel -DTENSORFLOW_SOURCE_DIR=$W/tensorflow
 -DCMAKE_POLICY_VERSION_MINIMUM=3.5 -DTFLITE_ENABLE_XNNPACK=OFF -DTFLITE_ENABLE_RUY=ON
 -DTFLITE_ENABLE_GPU=OFF -DTFLITE_ENABLE_INSTALL=OFF -DABSL_PROPAGATE_CXX_STD=ON"
if [ -n "$HOST" ]; then
	cmake -S "$HERE" -B bhost $COMMON
	cmake --build bhost --target soundd -j "$JOBS"
	ls -la bhost/soundd
	exit 0
fi
# flatc runs on this machine during the build (TFLite's native-tools project)
if [ ! -x flatc-native/flatbuffers-flatc/bin/flatc ]; then
	cmake -S tensorflow/tensorflow/lite/tools/cmake/native_tools/flatbuffers -B flatc-native -G Ninja \
		-DCMAKE_POLICY_VERSION_MINIMUM=3.5
	cmake --build flatc-native -j "$JOBS"
fi
mkdir -p zbin
# zig takes the CPU as -mcpu, not GCC's -march: abseil's crc asks for
# -march=armv8-a+crypto, which the A53 has. The prefix maps take this machine's
# folders out of the error messages, so every build gives the same file.
for t in cc c++; do cat > zbin/$t <<W
#!/bin/sh
for a; do
	shift
	case "\$a" in -march=armv8-a+crypto) continue ;; esac
	set -- "\$@" "\$a"
done
exec $ZIG $t -target aarch64-linux-musl -mcpu=cortex_a53 "-ffile-prefix-map=$W=." "-ffile-prefix-map=$HERE=soundd" "\$@"
W
done
for t in ar ranlib; do printf '#!/bin/sh\nexec %s %s "$@"\n' "$ZIG" $t > zbin/$t; done
chmod +x zbin/*
cat > zig-aarch64.cmake <<EOF
set(CMAKE_SYSTEM_NAME Linux)
set(CMAKE_SYSTEM_PROCESSOR aarch64)
set(CMAKE_C_COMPILER $W/zbin/cc)
set(CMAKE_CXX_COMPILER $W/zbin/c++)
set(CMAKE_AR $W/zbin/ar)
set(CMAKE_RANLIB $W/zbin/ranlib)
set(CMAKE_FIND_ROOT_PATH_MODE_PROGRAM NEVER)
# musl hides POSIX calls (clock_gettime) under -std=c99 unless asked
set(CMAKE_C_FLAGS_INIT "-D_GNU_SOURCE")
# on a PC with lld, cmake 3.31 and newer would link with --dependency-file: zig 0.16.0 crashes on it
set(CMAKE_LINK_DEPENDS_USE_LINKER OFF)
EOF
# configured every time (2 s): an old workdir gets the options above
cmake -S "$HERE" -B barm $COMMON -DCMAKE_TOOLCHAIN_FILE="$W/zig-aarch64.cmake" \
	-DTFLITE_HOST_TOOLS_DIR="$W/flatc-native/flatbuffers-flatc/bin"
cmake --build barm --target soundd -j "$JOBS"
ls -la barm/soundd
