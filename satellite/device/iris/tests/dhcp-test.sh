#!/bin/sh
# bin/dhcp.sh's answer to a lease, on the PC with a fake busybox: its "ip"
# keeps wlan0's address and its end in a file and writes the calls down.
# Usage: sh dhcp-test.sh. One line per test; "all ok" at the end, or exit 1.
SRC=$(cd "$(dirname "$0")/../../bin" && pwd)/dhcp.sh
[ -f "$SRC" ] || { echo "missing $SRC" >&2; exit 2; }
T=$(mktemp -d)
trap 'rm -rf "$T"' EXIT
fails=0
ok() {
	if eval "$2"; then echo "ok   $1"; return; fi
	echo "FAIL $1: $2"
	fails=$((fails + 1))
}
mkdir -p "$T/f/bin" "$T/tmp"
# the script with its two places moved here (/tmp first: T may lie under it)
sed -e "s|/tmp/|$T/tmp/|g" -e "s|^F=.*|F=$T/f|" "$SRC" > "$T/dhcp.sh"
cat > "$T/f/bin/busybox" <<EOF
#!/bin/sh
A=$T/addr
c=\$1; shift
case "\$c" in
ip)
	echo "ip \$*" >> "$T/calls"
	case "\$*" in
	"-4 addr show"*) [ ! -s "\$A" ] || echo "    inet \$(cut -d' ' -f1 "\$A") brd x scope global wlan0" ;;
	"-4 addr flush"*) : > "\$A" ;;
	"addr add "*|"addr replace "*) echo "\$3 forever" > "\$A" ;;
	"route show default") echo "default via 192.0.2.1 dev wlan0 " ;;
	"route del"*) exit 1 ;;
	esac ;;
ipcalc) echo PREFIX=24 ;;
*) exec "\$c" "\$@" ;;
esac
EOF
chmod 755 "$T/f/bin/busybox"
lease() { : > "$T/calls"; ip=$2 subnet=255.255.255.0 router=192.0.2.1 dns=192.0.2.1 sh "$T/dhcp.sh" "$1"; }

echo "192.0.2.9/24 86000sec" > "$T/addr" # as the vendor dhcpcd leaves it
lease renew 192.0.2.9
ok "an address taken over with an end: it lasts from the first answer on" '[ "$(cat "$T/addr")" = "192.0.2.9/24 forever" ]'
ok "and is never gone in between" '! grep -q "addr flush" "$T/calls"'
lease bound 192.0.2.10
ok "another address: the old one goes" '[ "$(cat "$T/addr")" = "192.0.2.10/24 forever" ] && grep -q "addr flush" "$T/calls"'
: > "$T/addr"
lease renew 192.0.2.10
ok "the address was lost: it is set again" '[ "$(cat "$T/addr")" = "192.0.2.10/24 forever" ]'
ok "the answer is noted for clockd" '[ "$(cat "$T/tmp/dhcp-lease")" = "renew 192.0.2.10" ]'
[ $fails = 0 ] && { echo "all ok"; exit 0; }
echo "$fails failed"; exit 1
