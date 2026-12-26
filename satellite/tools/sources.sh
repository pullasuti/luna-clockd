# sources.sh - where the sources of the helper programs come from. The build scripts and
# release/third-party-sources.sh read this one list, so the source archive beside a release
# always has the files the programs in it were built from.
#
# get NAME DIR: the file NAME into DIR, from $SOURCES_DIR (default ~/.cache/clockd-sources) or, once,
# from its address; its checksum is compared every time.
# packaged: the lines of the list whose programs are in the package (strace and tcpdump are optional tools).
#
# busybox and dropbear: the checksums their sites publish. The others were recorded at the first download.
SOURCES='
34f9ea6ff8636f2c9241153b9114eefa9e65674a45318ae1ef95bb5f31c53bb2 busybox-1.38.0.tar.bz2 https://busybox.net/downloads
e098034a843699200c8c977a991fff73159735bf795d5f72ef672c41a6b1ae81 dropbear-2026.94.tar.bz2 https://matt.ucc.asn.au/dropbear/releases
5cc255c189356e317d070755ce9371eb63a1b783c34498fb8c30264f3cc59c9c iptables-1.8.10.tar.xz https://www.netfilter.org/projects/iptables/files
f50e5ac311a81382da7fa75b97310e4b9006474f9560ac46f54a9967f07d4ae3 abseil-cpp-20240722.0.tar.gz https://github.com/abseil/abseil-cpp/releases/download/20240722.0
e076c851eec0972486ec842164fdc54547f9d17abd3d1449de8b120f5d299143 strace-6.19.tar.xz https://github.com/strace/strace/releases/download/v6.19
68fa62cffb974f4275641ce14c2e2d75739251f30e00e6a0900903b247d76a03 libpcap-1.10.7.tar.xz https://www.tcpdump.org/release
39675dfa06fb0e99be8da5d4a1784acbaab58ae0870231d956ff7870cb99eec1 tcpdump-4.99.7.tar.xz https://www.tcpdump.org/release
'
# cloned with git, so the commit is the checksum
WEBRTC_GIT=https://gitlab.freedesktop.org/pulseaudio/webrtc-audio-processing.git
WEBRTC_COMMIT=d0569cfa50c1858ee279d77b3fc8870be6902441
TENSORFLOW_GIT=https://github.com/tensorflow/tensorflow.git
TENSORFLOW_TAG=v2.20.0
TENSORFLOW_COMMIT=72fbba3d20f4616d7312b5e2b7f79daf6e82f2fa

packaged() { printf '%s\n' "$SOURCES" | awk 'NF && $2 !~ /^(strace|libpcap|tcpdump)-/'; }
get() {
	set -- "$1" "$2" $(printf '%s\n' "$SOURCES" | awk -v n="$1" '$2 == n { print $1, $3 "/" $2 }')
	[ $# = 4 ] || { echo "$1 is not in tools/sources.sh" >&2; return 1; }
	src=${SOURCES_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/clockd-sources}
	mkdir -p "$src" "$2"
	[ -f "$src/$1" ] || { curl -fsSL -o "$src/$1.part" "$4" && mv "$src/$1.part" "$src/$1"; } || return 1
	echo "$3  $src/$1" | sha256sum -c --quiet - >&2 || { echo "checksum mismatch: $src/$1 (from $4); delete it to get it again" >&2; return 1; }
	cp "$src/$1" "$2/$1"
}
