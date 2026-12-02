#!/bin/sh
# update.sh - refresh cacert.pem, Mozilla's CA root certificates as curl
# publishes them (https://curl.se/docs/caextract.html, MPL-2.0):
#
#	satellite/internal/certs/update.sh            download, verify, write
#	satellite/internal/certs/update.sh --check    the committed files only (no network)
#
# Downloads https://curl.se/ca/cacert.pem and the sha256 curl publishes for
# it (cacert.pem.sha256), checks the download against that hash, and writes
# both into this directory: cacert.pem byte for byte as downloaded, and
# cacert.pem.sha256 with the bundle's date from its header as a comment line
# above the hash, in `sha256sum -c` form. That pins the version a build was
# made from (a rebuild is reproducible), and certs_test.go fails when
# cacert.pem was changed without its pin. Nothing is written when the
# committed files already match. A failed download or a hash mismatch stops
# the run and leaves the committed files alone; never write a bundle by hand.
#
# Needs sh, curl, sha256sum, grep, sed and cut: the PC, not the clock.
set -eu
LC_ALL=C; export LC_ALL
HERE=$(cd "$(dirname "$0")" && pwd)
URL=https://curl.se/ca/cacert.pem
PEM=$HERE/cacert.pem
SUM=$HERE/cacert.pem.sha256
DATE_RE='^## Certificate data from Mozilla as of: '

die() { echo "update.sh: $*" >&2; exit 1; }
usage() { echo "usage: update.sh [--check]" >&2; exit 2; }

# the hash a pin file names (its first line that is not a comment)
hash_of() { grep -v '^#' "$1" | sed -n '1s/^\([0-9a-f]\{64\}\).*/\1/p'; }
# the date line of a bundle, without the prefix
date_of() { grep -m1 "$DATE_RE" "$1" | sed "s/$DATE_RE//"; }
count_of() { grep -c '^-----BEGIN CERTIFICATE-----' "$1"; }

# $1 bundle, $2 pin: the bundle hashes to what the pin says
check() {
	h=$(hash_of "$2") || true
	[ -n "$h" ] || die "no sha256 in $2"
	got=$(sha256sum "$1" | cut -d' ' -f1)
	[ "$got" = "$h" ] || die "$(basename "$1") hashes to $got, the pin says $h"
}

case ${1:-} in
--check)
	[ $# -eq 1 ] || usage
	[ -f "$PEM" ] && [ -f "$SUM" ] || die "cacert.pem or cacert.pem.sha256 is missing here"
	check "$PEM" "$SUM"
	d=$(date_of "$PEM")
	[ -n "$d" ] || die "cacert.pem has no '$DATE_RE' line"
	grep -qx "# Certificate data from Mozilla as of: $d" "$SUM" || die "cacert.pem.sha256 has no date line for the bundle ($d)"
	echo "cacert.pem: ok, $d, $(count_of "$PEM") certificates, sha256 $(hash_of "$SUM")"
	exit 0
	;;
'') ;;
*) usage ;;
esac
command -v curl >/dev/null 2>&1 || die "curl is not installed"

tmp=$(mktemp -d "$HERE/.update.XXXXXX") || die "mktemp"
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM

curl -fsSL -o "$tmp/cacert.pem" "$URL" || die "download $URL failed"
curl -fsSL -o "$tmp/cacert.pem.sha256" "$URL.sha256" || die "download $URL.sha256 failed"
check "$tmp/cacert.pem" "$tmp/cacert.pem.sha256"
d=$(date_of "$tmp/cacert.pem")
[ -n "$d" ] || die "the downloaded bundle has no '$DATE_RE' line"
h=$(hash_of "$tmp/cacert.pem.sha256")
# the pin: the bundle's date line, then the hash as published
{
	echo "# Certificate data from Mozilla as of: $d"
	echo "# $URL, checked against $URL.sha256 by update.sh"
	printf '%s  cacert.pem\n' "$h"
} >"$tmp/pin"
n=$(count_of "$tmp/cacert.pem")

if cmp -s "$PEM" "$tmp/cacert.pem" && cmp -s "$SUM" "$tmp/pin"; then
	echo "cacert.pem: unchanged ($d, $n certificates, sha256 $h)"
	exit 0
fi
chmod 644 "$tmp/cacert.pem" "$tmp/pin"
mv -f "$tmp/cacert.pem" "$PEM"
mv -f "$tmp/pin" "$SUM"
echo "cacert.pem: updated ($d, $n certificates, sha256 $h)"
