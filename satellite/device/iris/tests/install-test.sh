#!/bin/sh
# install-clock-alexa.sh's tests on the PC with a fake adb: the clock is a
# directory, its commands run here with the clock's paths mapped into it.
# Usage: sh install-test.sh
#
# The fake clock (setup): $T/clock/{proc/device-tree/amlogic-dt-id,
# sys/class/net/wlan0/address, data/local/clockd, etc/init.d, tmp}, a fake
# adb and fake clock commands in $T/bin (cat, wc, df, touch, rm, ... map
# /data, /etc, /proc, /sys, /tmp into the fake clock; every push and shell
# command is noted in $T/calls), a fake go for the
# package's signature (its check is Go's own, tested there), and a fake
# clockd that answers -install and -version. A release package is made here
# with tar and a hand-written manifest: what the script checks itself.
# "from source" needs build/clockd-arm64 and the helpers on this PC; it is
# skipped without them.
SRC=$(cd "$(dirname "$0")/../../.." && pwd)
SCRIPT=$SRC/install-clock-alexa.sh
[ -f "$SCRIPT" ] || { echo "missing $SCRIPT" >&2; exit 2; }
fails=0
ok() {
	if eval "$2"; then echo "ok   $1"; return; fi
	echo "FAIL $1: $2"
	tail -n 12 "$T/out.log" 2>/dev/null | sed 's/^/       | /' >&2 # what the installer said
	fails=$((fails + 1))
}
has() { grep -q -- "$2" "$1" 2>/dev/null; }
T=$(mktemp -d)
LAUNCHER=
trap 'kill $LAUNCHER 2>/dev/null; [ -n "${KEEP:-}" ] || rm -rf "$T"' EXIT # KEEP=1 keeps the last fake clock for a look
mkdir -p "$T/bin"

# ---- the fake clock ----

# fake: the clock's command, named by its symlink, run here with the clock's
# paths mapped into the fake clock (an argument that starts with one; sh -c
# maps its script text, since the scripts name the clock's paths).
cat > "$T/bin/fake" <<'EOF'
#!/bin/sh
R=$FAKE_ROOT
n=${0##*/}
# only inside the clock's shell (the fake adb sets CLOCKD_FAKE); on the PC
# the installer's own commands run unchanged
[ -n "${CLOCKD_FAKE:-}" ] || exec "$(PATH=/usr/bin:/bin:/usr/sbin:/sbin command -v "$n")" "$@"
case "$n" in
sh)
	if [ "$1" = -c ]; then
		# /tmp first: the fake clock's own path may lie under /tmp (mktemp), and a
		# later expression would map the already mapped text again
		script=$(printf '%s' "$2" | sed -e "s|/tmp/|$R/tmp/|g" -e "s|/data/|$R/data/|g" -e "s|/etc/|$R/etc/|g" -e "s|/proc/|$R/proc/|g" -e "s|/sys/|$R/sys/|g" -e "s|/proc$R/sys/|/proc/sys/|g" -e "s|/rom$R/|$R/rom/|g")
		shift 2
		exec /bin/sh -c "$script" "$@"
	fi ;; # a script file: its path is mapped below, like any argument
esac
args=
for a in "$@"; do
	case "$a" in
	"$R"*) ;;
	/data/*|/etc/*|/proc/*|/sys/*|/tmp/*) a="$R$a" ;;
	esac
	args="$args '$(printf '%s' "$a" | sed "s/'/'\\\\''/g")'"
done
eval "set -- $args"
# the real command behind the fake (not this one again): the system's
real() { PATH=/usr/bin:/bin:/usr/sbin:/sbin command -v "$1"; }
case "$n" in
sh) exec /bin/sh "$@" ;;
id) exec cat "$R/../id.out" ;;
df) exec cat "$R/../df.out" ;;
ifconfig) exec cat "$R/../ifconfig.out" ;;
sync) exit 0 ;;
reboot) echo reboot >> "$R/../calls"; eval "${FAKE_REBOOT_HOOK:-true}"; exit 0 ;;
ubirename) echo "ubirename $*" >> "$R/../calls"; [ -z "${FAKE_RENAME_FAILS:-}" ] && echo "$3" > "$R/sys/class/ubi/ubi1_0/name"; exit 0 ;;
sleep) exec "$(real sleep)" 0.2 ;;
md5sum|cat|wc|touch|rm|mv|cp|mkdir|chmod|ls|grep|tar) exec "$(real "$n")" "$@" ;;
*) echo "fake: no $n" >&2; exit 127 ;;
esac
EOF
chmod 755 "$T/bin/fake"
for c in sh id df ifconfig sync reboot sleep md5sum cat wc touch rm mv cp mkdir chmod ls grep tar ubirename; do ln -s fake "$T/bin/$c"; done

# the fake adb: push copies into the fake clock (FAKE_PUSH_HOOK runs after a
# push, for a file cut short), shell runs there
cat > "$T/bin/adb" <<'EOF'
#!/bin/sh
R=$FAKE_ROOT
SERIAL=
while [ $# -gt 0 ]; do case "$1" in -s) SERIAL=$2; shift 2 ;; *) break ;; esac; done
case "$1" in
get-state) [ -e "$R/../device" ] || exit 1; echo device ;;
devices)
	echo "List of devices attached"
	[ -e "$R/../device" ] && echo "${SERIAL:-fakeclock}	device$([ "${2:-}" = -l ] && echo ' usb:1-1 product:iris')"
	echo ;;
push)
	echo "push $3" >> "$R/../calls"
	mkdir -p "$R/$(dirname "$3")" && cp -r "$2" "$R/$3" || exit 1
	eval "${FAKE_PUSH_HOOK:-true}"
	;;
pull) echo "pull $2" >> "$R/../calls"; cat "$R/$2" > "$3" && eval "${FAKE_PULL_HOOK:-true}" ;;
get-serialno) echo "${SERIAL:-fakeclock}" ;;
reboot) echo reboot >> "$R/../calls" ;;
shell) shift; echo "shell $*" >> "$R/../calls"; exec env FAKE_ROOT="$R" PATH="$R/../bin:$PATH" CLOCKD_DIR="$R/data/local/clockd" CLOCKD_INITD="$R/etc/init.d" CLOCKD_TMP="$R/tmp" CLOCKD_FAKE=1 sh -c "$*" ;;
*) echo "fake adb: $*" >&2; exit 2 ;;
esac
EOF
chmod 755 "$T/bin/adb"
# the fake go: the package's signature check (exit 1: refused); nothing else
printf '#!/bin/sh\ncase "$*" in *verify*) exit ${GO_VERIFY_RC:-0} ;; esac\necho "fake go: $*" >&2; exit 2\n' > "$T/bin/go"
chmod 755 "$T/bin/go"

# setup makes a fresh stock clock: no clockd, the board axg_s420_v03, root,
# room on /data, a writable /etc/init.d; $FAKE is its root
setup() {
	kill $LAUNCHER 2>/dev/null; LAUNCHER=
	rm -rf "$T/clock"
	FAKE=$T/clock
	mkdir -p "$FAKE/proc/device-tree" "$FAKE/sys/class/net/wlan0" "$FAKE/etc/init.d" "$FAKE/tmp" "$FAKE/data/local/clockd"
	printf 'axg_s420_v03\0' > "$FAKE/proc/device-tree/amlogic-dt-id"
	echo "fake-mac" > "$FAKE/sys/class/net/wlan0/address" # what the clock's wlan0 would say
	echo 'uid=0(root) gid=0(root) groups=0(root)' > "$T/id.out"
	printf 'Filesystem           1K-blocks      Used Available Use%% Mounted on\n/dev/ubi0_0            1048576    524288    524288  50%% /data\n' > "$T/df.out"
	printf 'wlan0    Link encap:Ethernet  HWaddr fake-mac\n          inet addr:192.0.2.10  Bcast:192.0.2.255  Mask:255.255.255.0\n' > "$T/ifconfig.out"
	: > "$T/calls"
	: > "$T/device"
}
export FAKE_ROOT=$T/clock
run() { # run [options]: the installer on the fake clock, its output in $T/out.log
	( cd "$T" && PATH="$T/bin:$PATH" sh "$SCRIPT" ${SERIAL:+-s "$SERIAL"} "$@" </dev/null ) > "$T/out.log" 2>&1
}
unchanged() { # nothing reached the clock: no push, no restart, no file of ours
	! has "$T/calls" push && ! has "$T/calls" reboot && [ ! -e "$FAKE/etc/init.d/S46clockd" ] && [ ! -e "$FAKE/tmp/clockd-iris" ] && [ ! -e "$FAKE/data/local/clockd/clockd" ]
}

# a release package made here: a manifest as clockd writes it (the files'
# sizes and SHA-256), a dummy signature (the fake go's say-so)
mkpkg() { # mkpkg OUT VERSION MODEL [SCRIPT]
	P=$T/pkg; rm -rf "$P"; mkdir -p "$P/files/models"
	echo "new clockd $2" > "$P/files/clockd"
	for s in run.sh udhcpc.sh noop.sh restart.sh; do printf '#!/bin/sh\n# %s of %s\n' "$s" "$2" > "$P/files/$s"; done
	echo '{}' > "$P/files/models/a.json"
	if [ "$4" = start.sh ]; then rm "$P/files/run.sh" "$P/files/udhcpc.sh" "$P/files/noop.sh"; printf '#!/bin/sh\n' > "$P/files/start.sh"; fi
	{
		printf '{\n  "format": 1,\n  "product": "clockd",\n  "version": "%s",\n  "model": "%s",\n  "created": "2026-12-30T00:00:00Z",\n  "files": [\n' "$2" "$3"
		(cd "$P/files" && find . -type f | sed 's|^\./||' | LC_ALL=C sort) > "$P/list"
		n=$(wc -l < "$P/list" | tr -d ' ')
		i=0
		while read -r f; do
			i=$((i + 1)); sep=,
			[ $i -lt $n ] || sep=
			printf '    {\n      "path": "%s",\n      "size": %s,\n      "sha256": "%s",\n      "mode": 493\n    }%s\n' "$f" "$(wc -c < "$P/files/$f" | tr -d ' ')" "$(sha256sum "$P/files/$f" | cut -d' ' -f1)" "$sep"
		done < "$P/list"
		printf '  ],\n  "notes": null\n}\n'
	} > "$P/manifest.json"
	echo "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=" > "$P/manifest.sig"
	tar -czf "$1" -C "$P" manifest.json manifest.sig files
}

# ---- refusals: nothing reaches the clock ----

setup; mkpkg "$T/clockd-1.10.0-cd4n342y.tar.gz" 1.10.0 CD-4N342Y
echo "uid=2000(shell) gid=2000(shell)" > "$T/id.out"; run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
ok "not root: refused, says why" 'has "$T/out.log" "not as root" && unchanged'
setup; printf 'axg_s420_v03gva\0' > "$FAKE/proc/device-tree/amlogic-dt-id"; run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
ok "the Essential: refused with its script named" 'has "$T/out.log" "install-clock.sh" && unchanged'
setup; printf 'axg_s420_v03\nextra\0' > "$FAKE/proc/device-tree/amlogic-dt-id"; run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
ok "another board id: refused" 'has "$T/out.log" "not a Lenovo Smart Clock with Alexa" && unchanged'
setup; chmod 555 "$FAKE/etc/init.d"; run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes; chmod 755 "$FAKE/etc/init.d"
ok "a read-only root: refused" 'has "$T/out.log" "not writable" && unchanged'
setup; printf 'Filesystem           1K-blocks      Used Available Use%% Mounted on\n/dev/ubi0_0            1048576    524288     10240   1%% /data\n' > "$T/df.out"; run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
ok "no room on /data: refused" 'has "$T/out.log" "Not enough room" && unchanged'
setup; GO_VERIFY_RC=1 run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
ok "a signature that does not check out: refused" 'has "$T/out.log" "signature does not check out" && unchanged'
setup; mkpkg "$T/clockd-1.10.0-essential-cd4n342y.tar.gz" 1.10.0 CD-4N341Y start.sh; cp "$T/clockd-1.10.0-essential-cd4n342y.tar.gz" "$T/clockd-1.10.0-arm64.tar.gz"; run --release "$T/clockd-1.10.0-arm64.tar.gz" --yes
ok "the Essential's package (by its name): refused" 'has "$T/out.log" "not a package for the Smart Clock with Alexa" && has "$T/out.log" "install-clock.sh" && unchanged'
setup; run --release "$T/clockd-1.10.0-essential-cd4n342y.tar.gz" --yes
ok "a package that says another model: refused" 'has "$T/out.log" "its model is CD-4N341Y" && unchanged'
setup; mkdir "$T/bad" && tar -xzf "$T/clockd-1.10.0-cd4n342y.tar.gz" -C "$T/bad" && echo "changed" >> "$T/bad/files/clockd" && tar -czf "$T/clockd-1.10.0-damaged-cd4n342y.tar.gz" -C "$T/bad" manifest.json manifest.sig files
run --release "$T/clockd-1.10.0-damaged-cd4n342y.tar.gz" --yes
ok "a damaged package: refused" 'has "$T/out.log" "damaged (clockd does not match" && unchanged'
setup; run --release "$T/clockd-1.10.0-none-cd4n342y.tar.gz" --yes
ok "no such package" 'has "$T/out.log" "no such package" && unchanged'
setup; rm "$T/device"; run --check
ok "no clock over adb" 'has "$T/out.log" "No clock found over adb" && unchanged'

# ---- a /data volume that is too small: made again by the stock's boot script ----

# a 16 MB volume in a 196 MB partition, as a rooting tool makes it. $BK is
# where the installer puts the copy of /data (the real build folder: cleaned).
# The restart does what /etc/datamount does without a volume named data.
BK=$SRC/build
ls "$BK"/clock-data-*.tar > "$T/bk.before" 2>/dev/null
copies() { ls "$BK"/clock-data-*.tar 2>/dev/null | grep -vxFf "$T/bk.before"; }
setup_small() {
	copies | while read -r f; do rm "$f"; done
	setup
	U=$FAKE/sys/class/ubi
	mkdir -p "$U/ubi1" "$U/ubi1_0" "$FAKE/proc/sys/kernel/random" "$FAKE/rom/etc/init.d" "$FAKE/data/overlay"
	echo 812 > "$U/ubi1/total_eraseblocks"; echo 253952 > "$U/ubi1/eraseblock_size"
	echo data > "$U/ubi1_0/name"; echo 67 > "$U/ubi1_0/reserved_ebs"
	echo boot-1 > "$FAKE/proc/sys/kernel/random/boot_id"
	echo '  ubimkvol /dev/ubi1 -m -N data' > "$FAKE/rom/etc/datamount"
	echo '  . /etc/datamount' > "$FAKE/rom/etc/init.d/S02overlayfs"
	echo old > "$FAKE/data/old-setting"
	printf 'Filesystem           1K-blocks      Used Available Use%% Mounted on\n/dev/ubi1_0              11878       200     11264   2%% /data\n' > "$T/df.out"
}
FAKE_REBOOT_HOOK='if [ "$(cat "$R/sys/class/ubi/ubi1_0/name")" != data ]; then
	echo boot-2 > "$R/proc/sys/kernel/random/boot_id"; echo data > "$R/sys/class/ubi/ubi1_0/name"; echo 768 > "$R/sys/class/ubi/ubi1_0/reserved_ebs"
	rm "$R/data/old-setting"
	printf "Filesystem 1K-blocks Used Available Use%% Mounted on\n/dev/ubi1_0 180000 200 174080 1%% /data\n" > "$R/../df.out"
fi'
export FAKE_REBOOT_HOOK
PK=$T/clockd-1.10.0-cd4n342y.tar.gz
same() { unchanged && ! has "$T/calls" "^ubirename" && [ "$(cat "$U/ubi1_0/name")" = data ] && [ -f "$FAKE/data/old-setting" ] && [ -z "$(copies)" ]; }
setup_small; run --release "$PK" --yes
ok "small /data, --yes alone: explained, nothing erased" 'has "$T/out.log" "has 16 MB of the 196 MB" && has "$T/out.log" "add --recreate-data" && same'
setup_small; run --release "$PK"
ok "small /data, no answer: nothing erased" 'has "$T/out.log" "Type erase" && has "$T/out.log" "Stopped. Nothing was changed" && same'
setup_small; ( cd "$T" && echo y | PATH="$T/bin:$PATH" sh "$SCRIPT" --release "$PK" ) > "$T/out.log" 2>&1
ok "small /data, a y is not enough" 'has "$T/out.log" "Stopped. Nothing was changed" && same'
setup_small; run --check --recreate-data
ok "small /data, --check only looks" 'has "$T/out.log" "nothing was changed on the clock" && same'
setup_small; SERIAL=192.0.2.10:5555 run --release "$PK" --yes --recreate-data
ok "small /data over Wi-Fi: refused" 'has "$T/out.log" "needs the USB cable" && same'
setup_small; echo other > "$FAKE/rom/etc/datamount"; run --release "$PK" --yes --recreate-data
ok "another boot script: refused" 'has "$T/out.log" "not the one this relies on" && same'
setup_small; FAKE_PULL_HOOK='echo cut > "$3"' run --release "$PK" --yes --recreate-data
ok "a copy that arrives damaged: nothing erased" 'has "$T/out.log" "did not arrive whole" && same'
setup_small; FAKE_RENAME_FAILS=1 run --release "$PK" --yes --recreate-data
ok "the rename fails: said, no restart" 'has "$T/out.log" "could not be renamed" && ! has "$T/calls" "^reboot" && [ -f "$FAKE/data/old-setting" ]'
setup_small; FAKE_REBOOT_HOOK=true CLOCKD_REBOOT_TRIES=1 run --release "$PK" --yes --recreate-data
ok "the clock stays away: said, with where the copy is" 'has "$T/out.log" "did not come back" && has "$T/out.log" "clock-data-" && [ -n "$(copies)" ] && [ ! -e "$FAKE/data/local/clockd/clockd" ]'
setup_small; mkdir "$U/ubi1_1"; echo spare > "$U/ubi1_1/name"; echo 9 > "$U/ubi1_1/reserved_ebs"
run --release "$PK" --yes --recreate-data --no-start
ok "small /data made again, then installed" 'has "$T/calls" "^ubirename .*/dev/ubi1 data data-small" && has "$T/out.log" "170 MB free now" && [ ! -e "$FAKE/data/old-setting" ] && [ -x "$FAKE/etc/init.d/S46clockd" ] && [ "$(cat "$FAKE/data/local/clockd/clockd")" = "new clockd 1.10.0" ]'
ok "one restart, for the volume; --no-start is kept" '[ "$(grep -c "^reboot" "$T/calls")" = 1 ] && has "$T/out.log" "not started (--no-start)"'
ok "the other volumes are named" 'has "$T/out.log" "other volumes in that partition: spare"'
ok "the copy has the old files and is private" 'tar -xOf "$(copies)" ./old-setting | grep -qx old && [ -n "$(find "$(copies)" -perm 600)" ]'
setup_small; ( cd "$T" && printf 'erase\ny\nn\n' | PATH="$T/bin:$PATH" sh "$SCRIPT" --release "$PK" ) > "$T/out.log" 2>&1
ok "small /data, asked: erase, then the install's own question" 'has "$T/calls" "^ubirename" && has "$T/out.log" "Install on this clock?" && [ -x "$FAKE/etc/init.d/S46clockd" ]'
setup_small; echo 740 > "$U/ubi1_0/reserved_ebs"; run --release "$PK" --yes --recreate-data
ok "a full volume of normal size: not offered" 'has "$T/out.log" "Not enough room" && has "$T/out.log" "Remove wake word models" && same'
setup_small; copies | while read -r f; do rm "$f"; done
unset FAKE_REBOOT_HOOK

# ---- --check: looks, changes nothing ----

setup; run --check
ok "check on a stock clock: ready for a first install" 'has "$T/out.log" "Ready for a first install" && has "$T/out.log" "nothing was changed" && unchanged'
ok "shows what it found" 'has "$T/out.log" "Board id:  axg_s420_v03" && has "$T/out.log" "Wi-Fi MAC: fake-mac" && has "$T/out.log" "Address:   192.0.2.10" && has "$T/out.log" "512 MB free" && has "$T/out.log" "clockd:    not installed" && has "$T/out.log" "the stock software starts at boot"'
setup; run --uninstall --yes
ok "uninstall without the hook: nothing to do" 'has "$T/out.log" "already starts at boot" && ! has "$T/calls" push'

# ---- a first install from a package ----

setup; echo '{"device_name": "kitchen"}' > "$FAKE/data/local/clockd/state.json"; echo "s3cret" > "$FAKE/data/local/clockd/api.key"; echo "mine" > "$FAKE/data/local/clockd/models_user.json"
run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
F=$FAKE/data/local/clockd
ok "the package's files are installed" '[ "$(cat "$F/clockd")" = "new clockd 1.10.0" ] && has "$F/run.sh" "run.sh of 1.10.0" && [ -f "$F/models/a.json" ]'
ok "the boot hook is in /etc/init.d, executable" '[ -x "$FAKE/etc/init.d/S46clockd" ] && cmp -s "$FAKE/etc/init.d/S46clockd" "$SRC/device/iris/S46clockd"'
ok "settings, keys and models stay" '[ "$(cat "$F/state.json")" = "{\"device_name\": \"kitchen\"}" ] && [ "$(cat "$F/api.key")" = s3cret ] && [ "$(cat "$F/models_user.json")" = mine ]'
ok "the clock restarted (--yes)" 'has "$T/calls" "^reboot" && has "$T/out.log" "The clock is restarting"'
ok "the staging folder is gone" '[ ! -e "$FAKE/tmp/clockd-iris" ]'
ok "the output shows the way" 'has "$T/out.log" "Done. What to do next" && has "$T/out.log" "http://192.0.2.10/ or http://kitchen.local/"'
ok "the installer's files never go into the clockd folder" '[ ! -e "$F/install.sh" ] && [ ! -e "$F/uninstall.sh" ] && [ ! -e "$F/S46clockd" ]'

setup; run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes --no-start
ok "--no-start: installed, not restarted" '[ -x "$FAKE/etc/init.d/S46clockd" ] && [ -f "$F/clockd" ] && ! has "$T/calls" "^reboot" && has "$T/out.log" "not started (--no-start)"'

setup; run --release "$T/clockd-1.10.0-cd4n342y.tar.gz"
ok "asked, and a wrong answer stops" 'has "$T/out.log" "Install on this clock?" && has "$T/out.log" "Stopped. Nothing was changed" && [ ! -e "$FAKE/etc/init.d/S46clockd" ]'

# a file that arrives incomplete: nothing is installed
setup; FAKE_PUSH_HOOK='[ -f "$R/$3/run.sh" ] && echo cut > "$R/$3/run.sh"; :'; export FAKE_PUSH_HOOK
run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
unset FAKE_PUSH_HOOK
ok "a file cut short on the way: nothing installed, the staging removed" 'has "$T/out.log" "arrived incomplete on the clock: run.sh(" && [ ! -e "$FAKE/etc/init.d/S46clockd" ] && [ ! -e "$FAKE/data/local/clockd/clockd" ] && [ ! -e "$FAKE/tmp/clockd-iris" ]'

# ---- a build from source (--no-build: the existing build/clockd-arm64) ----

if [ -f "$SRC/build/clockd-arm64" ] && [ -f "$SRC/build/bin/busybox" ] && [ -f "$SRC/build/aec/apmd" ]; then
	setup; run --no-build --yes
	ok "from source: clockd, the scripts, the helpers and the models" '[ -x "$F/clockd" ] && cmp -s "$F/clockd" "$SRC/build/clockd-arm64" && cmp -s "$F/run.sh" "$SRC/device/iris/run.sh" && cmp -s "$F/udhcpc.sh" "$SRC/device/iris/udhcpc.sh" && [ -x "$F/noop.sh" ] && [ -x "$F/bin/busybox" ] && [ -x "$F/bin/dhcp.sh" ] && [ -f "$F/aec/yamnet.tflite" ] && [ -f "$F/models/okay_nabu.json" ]'
	ok "from source: the hook, and no settings touched" '[ -x "$FAKE/etc/init.d/S46clockd" ] && [ ! -e "$F/state.json" ]'
else
	echo "skip from source: no build/clockd-arm64 with the helpers on this PC"
fi

# the same without the helper programs: said before the question, and no hotspot promised at the end
NH=$T/nohelpers; mkdir -p "$NH/build"
for f in install-clock-alexa.sh device models licenses THIRD_PARTY_LICENSES tools cmd go.mod; do ln -s "$SRC/$f" "$NH/$f"; done
ln -s "$SRC/../LICENSE" "$T/LICENSE"; echo built > "$NH/build/clockd-arm64"
setup; : > "$T/ifconfig.out"
( cd "$T" && PATH="$T/bin:$PATH" sh "$NH/install-clock-alexa.sh" --no-build --yes --no-start </dev/null ) > "$T/out.log" 2>&1
ok "no helpers: says what is missing" 'has "$T/out.log" "helper programs are not built" && has "$T/out.log" "no setup hotspot" && [ -x "$FAKE/data/local/clockd/clockd" ]'
ok "no helpers: the hotspot is not offered" 'has "$T/out.log" "over the USB cable" && ! has "$T/out.log" "join its setup Wi-Fi"'

# ---- an update through the installed clockd ----

# installed, running (a live process as the supervisor) and started at boot
setup_installed() {
	setup
	cp "$SRC"/device/iris/run.sh "$SRC"/device/iris/noop.sh "$SRC"/device/iris/udhcpc.sh "$SRC"/device/iris/restart.sh "$FAKE/data/local/clockd/"
	cp "$SRC/device/iris/S46clockd" "$FAKE/etc/init.d/S46clockd"; chmod 755 "$FAKE/etc/init.d/S46clockd"
	echo "clockd running version=1.9.6" > "$FAKE/tmp/clockd.log"
	sleep 60 & echo $! > "$FAKE/tmp/clockd.launcher"
	LAUNCHER=$!
	cat > "$FAKE/data/local/clockd/clockd" <<EOF
#!/bin/sh
echo "clockd \$*" >> "$T/calls"
case "\$1" in -install) echo "installed clockd 1.9.6 -> 1.10.0 (clockd, run.sh); restart clockd to switch: sh /data/local/clockd/restart.sh" ;; -version) echo 1.9.6 ;; esac
EOF
	chmod 755 "$FAKE/data/local/clockd/clockd"
}
# clockd's folder is closed to the clock's other programs after a first install
setup; run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
ok "clockd's folder is root's alone" '[ -x "$FAKE/data/local/clockd/clockd" ] && [ -n "$(find "$FAKE/data/local/clockd" -maxdepth 0 -perm 700)" ]'
# a build on a running clock: put in place, then clockd restarted; no package is involved
if [ -f "$SRC/build/clockd-arm64" ] && [ -f "$SRC/build/bin/busybox" ] && [ -f "$SRC/build/aec/apmd" ]; then
	setup_installed; run --no-build --yes
	ok "a build on a running clock: in place, clockd restarted" '! has "$T/calls" "clockd -install" && cmp -s "$FAKE/data/local/clockd/clockd" "$SRC/build/clockd-arm64" && has "$T/calls" "sh /data/local/clockd/restart.sh" && ! has "$T/calls" "^reboot"'
	kill $LAUNCHER 2>/dev/null; LAUNCHER=
fi
setup_installed; run --check
ok "check on an installed clock: ready for an update" 'has "$T/out.log" "version 1.9.6), running" && has "$T/out.log" "Ready for an update" && ! has "$T/calls" push'
run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
ok "the update goes through the installed clockd" 'has "$T/calls" "clockd -install /tmp/clockd-release.tar.gz"'
ok "clockd is restarted, not the clock" 'has "$T/calls" "sh /data/local/clockd/restart.sh" && ! has "$T/calls" "^reboot"'
ok "the package is removed from the clock" '[ ! -e "$FAKE/tmp/clockd-release.tar.gz" ] && [ ! -e "$FAKE/data/local/tmp/clockd-release.tar.gz" ]'
ok "an unchanged hook is left as it is" '! has "$T/calls" "push /etc/init.d/S46clockd.tmp"'
kill $LAUNCHER 2>/dev/null; LAUNCHER=

# the same version already: nothing changes, nothing restarts
setup_installed
cat > "$FAKE/data/local/clockd/clockd" <<EOC
#!/bin/sh
echo "clockd: already installed, nothing changed"
EOC
chmod 755 "$FAKE/data/local/clockd/clockd"
run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
ok "nothing to install: said, and nothing restarted" 'has "$T/out.log" "Already installed" && ! has "$T/calls" "restart.sh" && ! has "$T/calls" "^reboot"'
kill $LAUNCHER 2>/dev/null; LAUNCHER=

# a changed boot hook (the clock's differs from this checkout's): renewed
setup_installed; echo "# older hook" > "$FAKE/etc/init.d/S46clockd"
run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
ok "a changed hook is renewed" 'has "$T/calls" "push /etc/init.d/S46clockd.tmp" && cmp -s "$FAKE/etc/init.d/S46clockd" "$SRC/device/iris/S46clockd" && has "$T/out.log" "boot hook renewed"'
kill $LAUNCHER 2>/dev/null; LAUNCHER=

# installed but not running: the files go in place, the clock restarts (--yes)
setup_installed; kill $LAUNCHER 2>/dev/null; LAUNCHER=; sleep 0.1; rm -f "$FAKE/tmp/clockd.launcher"
run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
ok "not running: in place, and the clock restarts" '! has "$T/calls" "clockd -install" && [ "$(cat "$FAKE/data/local/clockd/clockd")" = "new clockd 1.10.0" ] && has "$T/calls" "^reboot" && has "$T/out.log" "files in place"'

# installed and running, but no hook yet (put there by hand): in place, with the hook
setup_installed; rm "$FAKE/etc/init.d/S46clockd"
run --release "$T/clockd-1.10.0-cd4n342y.tar.gz" --yes
ok "running without the hook: in place with the hook, clockd restarted" '[ -x "$FAKE/etc/init.d/S46clockd" ] && has "$T/out.log" "files in place" && has "$T/calls" "sh /data/local/clockd/restart.sh"'
kill $LAUNCHER 2>/dev/null; LAUNCHER=

# ---- --uninstall: the hook only ----

setup_installed
echo "keep" > "$FAKE/data/local/clockd/state.json"
run --uninstall --yes
ok "the hook is gone" '[ ! -e "$FAKE/etc/init.d/S46clockd" ]'
ok "nothing else is touched" '[ -f "$FAKE/data/local/clockd/clockd" ] && [ "$(cat "$FAKE/data/local/clockd/state.json")" = keep ] && [ -f "$FAKE/data/local/clockd/run.sh" ] && ! has "$T/calls" "^reboot"'
ok "says what happens next" 'has "$T/out.log" "stock software (Alexa) comes back at the next restart" && has "$T/out.log" "run.sh stop"'
kill $LAUNCHER 2>/dev/null; LAUNCHER=

[ $fails = 0 ] && echo "all ok" || echo "$fails failed"
[ $fails = 0 ]
