#!/bin/sh
# Build a static aarch64 iptables (legacy, IPv4) for the clock with zig.
# The clock's kernel has iptables (filter, conntrack/state, tcp/udp) but no
# userspace tool; the setup hotspot's firewall (device/setup-ap.sh) needs it.
# No multiport in the kernel: one rule per port.
#
#	tools/firewall/build-iptables.sh <workdir>     -> build/bin/iptables
#
# ZIG (default: zig on PATH) must be 0.12+. ../build-helpers.sh runs this for the package.
set -e
W=$(mkdir -p "${1:?usage: $0 <workdir>}" && cd "$1" && pwd)
V=1.8.10
ZIG=${ZIG:-zig}
T=$(cd "$(dirname "$0")/.." && pwd)
OUT=$(dirname "$T")/build/bin
mkdir -p "$OUT"
. "$T/sources.sh"
get iptables-$V.tar.xz "$W"
cd "$W"
rm -rf iptables-$V
tar --no-same-owner -xf iptables-$V.tar.xz # as root in a container the owner may not exist
for t in cc ar ranlib; do
	case $t in cc) a='cc -target aarch64-linux-musl -mcpu=cortex_a53' ;; *) a=$t ;; esac
	printf '#!/bin/sh\nexec %s %s "$@"\n' "$ZIG" "$a" > z$t
	chmod +x z$t
done
cd iptables-$V
# no pkg-config: it finds this PC's libnfnetlink, and then a tool we don't need is built with it
PKG_CONFIG=false CC=$W/zcc AR=$W/zar RANLIB=$W/zranlib ./configure --host=aarch64-linux-musl \
	--disable-nftables --enable-static --disable-shared --disable-ipv6 --without-kernel \
	--disable-libipq --disable-bpf-compiler --disable-nfsynproxy --disable-connlabel LDFLAGS="-static -s" >/dev/null
make -j"$(nproc)" >/dev/null
cp iptables/xtables-legacy-multi "$OUT/iptables"
echo "built $OUT/iptables (run on the clock with XTABLES_LOCKFILE=/tmp/xtables.lock)"
