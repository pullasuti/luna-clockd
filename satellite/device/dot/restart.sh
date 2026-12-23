# restart.sh - restart clockd on the Echo Dot 2 (halo), from a shell on the
# Dot (ssh). The supervisor in the base image (/usr/local/sbin/halo-run,
# device/dot/halo-run.sh here) starts clockd again 3 s later, and restarts
# it in rescue mode if it keeps exiting.
#
# A clockd.new next to clockd is moved in place first, unchecked: that is
# the development path (a build pushed by scp), as on the clock. Users
# update through the signed package: clockd -install FILE, then this script;
# or the web UI, which restarts by itself.
#
#   scp build/clockd-armv7 <dot>:/data/halo/clockd.new
#   ssh root@<dot> sh /data/halo/restart.sh
F=/data/halo
cd "$F" || exit 1
if [ -f clockd.new ]; then
    mv -f clockd.new clockd
    chmod 755 clockd
fi
# the process is clockd (./clockd, exec'd by the supervisor), also with -rescue
pids=$(pidof clockd)
[ -n "$pids" ] && kill $pids
sleep 6
echo "clockd pid: $(pidof clockd)"
tail -n 400 /run/halo/clockd.log 2>/dev/null | grep "clockd running" | tail -n 1 | cut -c1-100
