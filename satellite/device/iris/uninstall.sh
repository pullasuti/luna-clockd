# uninstall.sh - the stock software back at the next restart: removes the boot
# hook and touches nothing else (run on the clock as root; INITD=<dir> as the
# tests do). clockd's files stay in /data/local/clockd: settings, keys and
# wake word models, for a next install. Remove them by hand if you want:
#   rm -rf /data/local/clockd
# A running clockd runs on until the restart; to stop it now:
#   sh /data/local/clockd/run.sh stop
INITD=${CLOCKD_INITD:-/etc/init.d}
rm -f "$INITD/S46clockd"
sync
echo "clockd no longer starts at boot: the stock software comes back at the next restart (clockd's files are left in ${CLOCKD_DIR:-/data/local/clockd})"
