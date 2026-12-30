#!/bin/sh
# udhcpc runs its script directly, and bin/dhcp.sh names /sbin/busybox, which
# the Smart Clock with Alexa doesn't have: this runs it with our own busybox.
F=${CLOCKD_DIR:-/data/local/clockd}
export DHCP_SELF="$F/udhcpc.sh"
exec "$F/bin/busybox" sh "$F/bin/dhcp.sh" "$@"
