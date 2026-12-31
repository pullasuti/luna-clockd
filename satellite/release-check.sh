#!/bin/sh
# release-check.sh - every automatic check before a release, in one run on the
# PC (no clock, no sound in the room):
#
#	satellite/release-check.sh                 the full run
#	satellite/release-check.sh --quick         without race, arm32 and micbench
#	satellite/release-check.sh --only vet,js   these steps, in the order below
#
# One line per step as it finishes, 'PASS|FAIL|SKIP <step> (<seconds>s) <why>',
# the full output of each step in build/release-check/<step>.log, a summary
# table at the end. Exit 0 only when nothing FAILed; a missing tool or capture
# set is a SKIP with the reason, never a FAIL. A full run without a FAIL writes
# build/release-check/pass (the HEAD it ran on, whether the tree was clean);
# release.sh refuses to package without that file for its own HEAD and a clean
# tree. --quick and --only never write it.
#
# Steps:
#   gofmt    gofmt -l over the Go files; what it lists must be in
#            release-check.allow (pre-existing hits, one path per line)
#   vet      go vet ./...
#   test     go test -count=1 ./...
#   race     go test -race -count=1 on the packages that keep state (RACE_PKGS;
#            needs cgo, so CGO_ENABLED=1 is set here)
#   arm32    go test -count=1 ./... built for armv7 (the Echo Dot 2) and run
#            under qemu-arm: what only breaks on 32 bits (an int that
#            overflows: the ring's scanner panicked on the Dot, 2026-12-07).
#            About 7 min. Skipped by name (ARM32_SKIP): the tests that see
#            the emulator, not the code (a re-exec of the test binary
#            without binfmt, /proc of the qemu process, a timing that the
#            slow emulation misses; each passed on the Echo Dot 2 itself).
#            SKIP without qemu-arm.
#   js       every inline <script> of internal/web/ui/*.html through
#            node --check (the Go tests don't parse them; one typo blanks the
#            web UI). SKIP without node.
#   ids      every id the scripts look up with a literal ($('#x'), $$('#x ...'),
#            querySelector('#x'), getElementById('x')) is id="x" in that file.
#            Built at run time or optional: 'ids: <file>:<id>' lines in
#            release-check.allow (only what you checked; a real miss is fixed)
#   tui      the TUI golden and journey tests by name (-run 'Golden|Journey'),
#            so a screen change shows as its own line
#   micbench the saved rig captures through the mic chain and the models,
#            compared with the baseline (MICBENCH below)
#   licenses THIRD_PARTY_LICENSES (shipped in every package) matches what
#            tools/licenses/gen.sh writes for the current go.mod; after a
#            dependency change, run gen.sh and commit the file
#   helpers  the programs in tools/helpers.lock (the ones a release ships) were
#            built from the sources as they are now, and licenses/README.txt
#            names the same upstream files; after a change to a helper run
#            tools/build-helpers.sh --update and commit the list
#   build    clockd for arm64 (release.sh's build) and for armv7 (the Echo
#            Dot 2's package), and, if cmd/clocktui exists, clocktui for
#            arm64 and for this PC
#   shell    the on-clock shell scripts on the PC, with fakes in PATH and no
#            clock: the Smart Clock with Alexa's boot script and supervisor
#            (device/iris/tests/run-test.sh: the update trial and its
#            rollback, the way back from a broken run.sh) and its installer
#            with a fake adb (device/iris/tests/install-test.sh). Plain sh.
#
# MICBENCH: recordings replayed through the microphone chain (cmd/micbench).
# micbench -base prints per capture one row for what the clock produced live
# (the capture's own output channel: it changes when the models change) and
# one for the replay through the chain (it changes when localmic/apmd/gain
# change). A row whose output hash differs from the baseline ends in 'CHANGED:
# scores <sum> in sum', the per-clip peak scores added up, new minus base.
# Rule: a row with a negative sum FAILs (the wake word scored lower than on
# the accepted baseline; -0.00 is a move within the rounding and passes);
# anything else passes, with the changed captures in the log. The replay is
# deterministic, so a CHANGED row is a change in the code or the models since
# the baseline was saved: the baseline is the state verified on the clock, so
# after a change you accepted re-save it (in the folder with the recordings:
# build/micbench -save bench.json run_*.json). Needs that folder, $WWTEST
# (default ../test/wwtest), with run_*.json (made with tools/wwtest/run.py
# --record; ours hold voices, so they are not in the repository) and
# bench.json, the models in models/, and a PC apmd: $APMD, else what
# tools/aec/build-apmd.sh --host makes under ~/.cache/lenovo-aec (bhost/,
# bx86/) or build/aec.
#
# The pass file: 'head <commit>' and 'clean yes|no' (git status --porcelain
# empty), so a check of a tree with uncommitted changes never releases.
set -u
LC_ALL=C; export LC_ALL
S=$(cd "$(dirname "$0")" && pwd -P) # the real folder, as in release.sh
cd "$S" || exit 2
OUT=build/release-check
ALLOW=release-check.allow
UI=internal/web/ui
RACE_PKGS="./cmd/clockd ./internal/web ./internal/tui ./internal/config ./internal/alarms"
ARM32_SKIP='^(TestReplay|TestMicHelperGain|TestMicLoudCut|TestLevel|TestProcesses|TestPreviewReplace|TestAlarmRingSpeechRestarts)$'
ALL="gofmt vet test shell race arm32 js ids tui micbench licenses helpers build"

usage() {
	echo "usage: release-check.sh [--quick | --only step,step...]" >&2
	echo "steps: $(echo $ALL | tr ' ' ',')" >&2
}
# STEPS: the wanted steps in the order of ALL; FULL is set for the whole list
want=$ALL; FULL=1
case ${1:-} in
--quick) want=$(for s in $ALL; do case $s in race|arm32|micbench) ;; *) echo "$s" ;; esac; done); FULL= ;;
--only)
	want=$(echo "${2:-}" | tr ',' ' '); FULL= ;;
'') ;;
*) usage; exit 2 ;;
esac
STEPS=
for s in $want; do
	case " $ALL " in *" $s "*) STEPS="$STEPS $s" ;; *) usage; echo "unknown step: $s" >&2; exit 2 ;; esac
done
[ -n "$STEPS" ] || { usage; exit 2; }
command -v go >/dev/null 2>&1 || { echo "release-check: go is not in PATH" >&2; exit 2; }
mkdir -p "$OUT" || exit 2
[ -n "$FULL" ] && rm -f "$OUT/pass"
: >"$OUT/summary"

# the clock, in nanoseconds (a date without %N counts seconds)
now() {
	n=$(date +%s%N 2>/dev/null)
	case $n in ''|*[!0-9]*) echo "$(date +%s)000000000" ;; *) echo "$n" ;; esac
}
# a file size in MB
mb() { awk -v b="$(wc -c <"$1")" 'BEGIN { printf "%.1f MB", b / 1048576 }'; }

# one step: its output goes to $OUT/<step>.log, its exit code is the result
# (0 PASS, 2 SKIP, else FAIL) and WHY the short reason
run_step() {
	step=$1; t0=$(now); WHY=
	"step_$step" >"$OUT/$step.log" 2>&1
	rc=$?
	d=$(( ($(now) - t0) / 100000000 ))
	secs=$((d / 10)).$((d % 10))
	case $rc in
	0) r=PASS; [ -n "$WHY" ] || WHY=ok ;;
	2) r=SKIP ;;
	*) r=FAIL; [ -n "$WHY" ] || WHY="exit $rc, see $OUT/$step.log" ;;
	esac
	printf '%-4s %-8s (%ss) %s\n' "$r" "$step" "$secs" "$WHY"
	printf '%s	%s	%s	%s\n' "$step" "$r" "$secs" "$WHY" >>"$OUT/summary"
}

step_gofmt() {
	rc=0
	files=$(find . -name '*.go' -not -path './build/*')
	list=$(gofmt -l $files | sed 's|^\./||') || rc=$?
	echo "$list"
	sed -n '/^[^#]/p' "$ALLOW" | grep -v '^ids:' | sort -u >"$OUT/gofmt.allow"
	if [ -n "$list" ]; then printf '%s\n' "$list" | sort -u >"$OUT/gofmt.list"; else : >"$OUT/gofmt.list"; fi
	bad=$(comm -23 "$OUT/gofmt.list" "$OUT/gofmt.allow")
	[ -z "$bad" ] || { WHY="not gofmt-clean: $(echo $bad | tr '\n' ' ')"; return 1; }
	[ $rc = 0 ] || { WHY="gofmt exit $rc"; return 1; }
	WHY="clean ($(echo "$files" | wc -l | tr -d ' ') files, $(grep -c . "$OUT/gofmt.allow" | tr -d ' ') allowed)"
}
step_vet() {
	go vet ./... || { WHY="go vet"; return 1; }
	WHY=clean
}
step_test() {
	go test -count=1 ./... || { WHY="go test"; return 1; }
	WHY="ok ($(grep -c '^ok' "$OUT/test.log" | tr -d ' ') packages)"
}
step_shell() {
	# every *-test.sh under device/iris/tests, in name order: each ends with
	# "all ok" and exits 1 otherwise
	n=0
	for t in device/iris/tests/*-test.sh; do
		sh "$t" || { WHY="$t (see $OUT/shell.log)"; return 1; }
		n=$((n + 1))
	done
	WHY="ok ($n scripts)"
}
step_race() {
	CGO_ENABLED=1 go test -race -count=1 $RACE_PKGS || { WHY="go test -race"; return 1; }
	WHY="ok ($(echo $RACE_PKGS | wc -w | tr -d ' ') packages)"
}
step_arm32() {
	command -v qemu-arm >/dev/null 2>&1 || { WHY="qemu-arm not installed"; return 2; }
	GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go test -exec qemu-arm -count=1 -skip "$ARM32_SKIP" ./... || { WHY="go test (armv7 under qemu)"; return 1; }
	WHY="ok ($(grep -c '^ok' "$OUT/arm32.log" | tr -d ' ') packages, armv7 under qemu)"
}
step_js() {
	command -v node >/dev/null 2>&1 || { WHY="node not installed"; return 2; }
	rm -rf "$OUT/js"; mkdir -p "$OUT/js"
	for f in $UI/*.html; do
		awk -v out="$OUT/js" -v name="$(basename "$f" .html)" -f - "$f" <<'EOF' || { WHY="extract $f"; return 1; }
# every inline <script> block of an HTML file to <out>/<name>.<n>.js, after as
# many empty lines as it has above it there: the line numbers stay the same
/<script[^>]*>/ && !/<script[^>]* src=/ && !/<script[^>]* type=/ {
	line = $0; sub(/^.*<script[^>]*>/, "", line); n++; f = sprintf("%s/%s.%d.js", out, name, n)
	for (i = 1; i < NR; i++) print "" > f
	if (line ~ /<\/script>/) { sub(/<\/script>.*$/, "", line); print line > f; close(f); next }
	print line > f; inblock = 1; next
}
inblock && /<\/script>/ { line = $0; sub(/<\/script>.*$/, "", line); print line > f; close(f); inblock = 0; next }
inblock { print > f }
EOF
	done
	for j in "$OUT"/js/*.js; do
		err=$(node --check "$j" 2>&1) || {
			printf '%s\n' "$err"
			at=$(printf '%s\n' "$err" | sed -n 's/^.*\.js:\([0-9][0-9]*\)$/:\1/p' | head -n 1)
			WHY="$(basename "$j" | sed 's/\.[0-9]*\.js$/.html/')$at: $(printf '%s\n' "$err" | grep -m1 'Error' | sed 's/^.*Error: //')"
			return 1
		}
		echo "ok $j"
	done
	WHY="$(ls "$OUT"/js/*.js | wc -l | tr -d ' ') script blocks ok"
}
step_ids() {
	# the allowed ids per file: 'ids: <file>:<id>' lines
	sed -n 's/^ids:[[:space:]]*\([^[:space:]:]*\):[[:space:]]*\([^[:space:]]*\)[[:space:]]*$/\1 \2/p' "$ALLOW" >"$OUT/ids.allow"
	missing=; note=
	for f in $UI/*.html; do
		base=$(basename "$f")
		awk -f - "$f" >"$OUT/ids.$base" <<'EOF' || { WHY="extract $base"; return 1; }
# 'used <id>': every id a script looks up with a literal: $('#x'), $$('#x ...'),
# querySelector('#x'), querySelectorAll('#x ...'), getElementById('x').
# 'def <id>': every id="x" / id='x' in the file (the body and script-made
# markup alike). Dynamic lookups don't match: '#' + n, `#tab-${n}`; '#tab-' + n
# gives 'tab-' and is dropped (an id here never ends in -).
{
	s = $0
	while (match(s, /(\$\$?|querySelector(All)?|getElementById)\([[:space:]]*['"`]/)) {
		pre = substr(s, RSTART, RLENGTH); rest = substr(s, RSTART + RLENGTH)
		r = (pre ~ /getElementById/) ? "^[A-Za-z0-9_-]+" : "^#[A-Za-z0-9_-]+"
		if (match(rest, r)) { id = substr(rest, RSTART, RLENGTH); sub(/^#/, "", id); if (id !~ /-$/) print "used " id }
		s = rest
	}
	s = $0
	while (match(s, /id=["'][A-Za-z0-9_-]+["']/)) { print "def " substr(s, RSTART + 4, RLENGTH - 5); s = substr(s, RSTART + RLENGTH) }
}
EOF
		grep '^used ' "$OUT/ids.$base" | cut -d' ' -f2 | sort -u >"$OUT/ids.$base.used"
		{ grep '^def ' "$OUT/ids.$base" | cut -d' ' -f2; grep "^$base " "$OUT/ids.allow" | cut -d' ' -f2; } | sort -u >"$OUT/ids.$base.have"
		miss=$(comm -23 "$OUT/ids.$base.used" "$OUT/ids.$base.have")
		[ -z "$miss" ] || missing="$missing $base:$(echo $miss | tr '\n' ' ')"
		note="$note $base $(wc -l <"$OUT/ids.$base.used" | tr -d ' ') ids,"
	done
	[ -z "$missing" ] || { WHY="ids not in the file:$missing"; return 1; }
	WHY="$(printf '%s' "$note" | sed 's/,$//; s/^ //')"
}
step_tui() {
	go test -count=1 -v -run 'Golden|Journey' ./internal/tui || { WHY="golden/journey"; return 1; }
	WHY="$(grep -c '^--- PASS' "$OUT/tui.log" | tr -d ' ') tests"
}
step_micbench() {
	W=${WWTEST:-../test/wwtest}
	[ -d "$W" ] || { WHY="$W missing"; return 2; }
	ls "$W"/run_*.json >/dev/null 2>&1 || { WHY="no run_*.json in $W"; return 2; }
	[ -f "$W/bench.json" ] || { WHY="no baseline $W/bench.json (micbench -save bench.json run_*.json there, once)"; return 2; }
	ls models/*.tflite >/dev/null 2>&1 || { WHY="no models/*.tflite"; return 2; }
	AP=${APMD:-}
	[ -n "$AP" ] || for c in "${XDG_CACHE_HOME:-$HOME/.cache}/lenovo-aec/webrtc-audio-processing/bhost/examples/apmd" \
		"${XDG_CACHE_HOME:-$HOME/.cache}/lenovo-aec/webrtc-audio-processing/bx86/examples/apmd" \
		"build/aec/webrtc-audio-processing/bhost/examples/apmd"; do
		[ -x "$c" ] && { AP=$c; break; }
	done
	[ -n "$AP" ] || { WHY="no PC apmd: set APMD, or tools/aec/build-apmd.sh --host ~/.cache/lenovo-aec"; return 2; }
	go build -o build/micbench ./cmd/micbench || { WHY="micbench build"; return 1; }
	echo "apmd $AP"
	out=$(build/micbench -models models -helper "$AP" -base "$W/bench.json" "$W"/run_*.json 2>&1); rc=$?
	printf '%s\n' "$out"
	[ $rc = 0 ] || { WHY="micbench exit $rc"; return 1; }
	# the rule: a CHANGED row whose score sum is negative (below -0.005: the
	# printed -0.00 is a move within the rounding) is a detection got worse
	printf '%s\n' "$out" | awk '
		/^== / { cap = $2; sub(/^.*\//, "", cap) }
		/CHANGED: scores/ { changed++; if ($(NF - 2) + 0 < -0.005) { worse++; if (worse <= 3) names = names (names ? "," : "") cap "/" $1 } }
		END { print changed + 0, worse + 0, (names == "" ? "-" : names), (worse > 3 ? worse - 3 : 0) }' >"$OUT/micbench.verdict"
	read changed worse names more <"$OUT/micbench.verdict"
	if [ "$worse" != 0 ]; then
		WHY="$worse rows score below $W/bench.json: $names"
		[ "$more" = 0 ] || WHY="$WHY, $more more (log)"
		return 1
	fi
	WHY="$changed result(s) changed, none worse ($(grep -c '^== ' "$OUT/micbench.log" | tr -d ' ') captures)"
}
step_licenses() {
	sh tools/licenses/gen.sh -o "$OUT/THIRD_PARTY_LICENSES" || { WHY="gen.sh failed"; return 1; }
	cmp -s "$OUT/THIRD_PARTY_LICENSES" THIRD_PARTY_LICENSES || {
		diff -u THIRD_PARTY_LICENSES "$OUT/THIRD_PARTY_LICENSES"
		WHY="THIRD_PARTY_LICENSES is stale: run tools/licenses/gen.sh and commit it"; return 1; }
	WHY="current ($(($(grep -c '^=====' THIRD_PARTY_LICENSES) / 2)) sections)"
}
step_helpers() {
	sh tools/build-helpers.sh --check || { WHY="a helper's source changed: run tools/build-helpers.sh --update"; return 1; }
	. tools/sources.sh
	for x in $(packaged | cut -d' ' -f1) $WEBRTC_COMMIT $TENSORFLOW_COMMIT $(grep -oE '[0-9a-f]{64}' tools/soundd/fetch-model.sh); do
		grep -q "$x" licenses/README.txt || { WHY="licenses/README.txt lacks a checksum of tools/sources.sh or fetch-model.sh: $x"; return 1; }
	done
	WHY="$(grep -c '^build/' tools/helpers.lock) programs, built from the current sources"
}
step_build() {
	# clockd for the clock (release.sh's build), then for the Echo Dot 2 (armv7)
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o build/clockd-arm64 ./cmd/clockd || { WHY="clockd arm64"; return 1; }
	WHY="clockd-arm64 $(mb build/clockd-arm64)"
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o build/clockd-armv7 ./cmd/clockd || { WHY="$WHY; clockd armv7"; return 1; }
	WHY="$WHY, clockd-armv7 $(mb build/clockd-armv7)"
	[ -d cmd/clocktui ] || return 0
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o build/clocktui-arm64 ./cmd/clocktui || { WHY="$WHY; clocktui arm64"; return 1; }
	go build -trimpath -ldflags="-s -w" -o build/clocktui ./cmd/clocktui || { WHY="$WHY; clocktui PC"; return 1; }
	WHY="$WHY, clocktui-arm64 $(mb build/clocktui-arm64), clocktui $(mb build/clocktui)"
}

FAILED=0; SKIPPED=
T0=$(now)
for s in $STEPS; do
	run_step "$s"
	case $(tail -n 1 "$OUT/summary" | cut -f2) in FAIL) FAILED=1 ;; SKIP) SKIPPED="$SKIPPED $s" ;; esac
done
npass=$(cut -f2 "$OUT/summary" | grep -cx PASS); nskip=$(cut -f2 "$OUT/summary" | grep -cx SKIP); nfail=$(cut -f2 "$OUT/summary" | grep -cx FAIL)
echo "release-check${FULL:+ (full)}: $npass pass, $nskip skip, $nfail fail in $(awk -v d="$(($(now) - T0))" 'BEGIN{printf "%.1f", d/1e9}') s; logs in $OUT/"
awk -F'\t' '{ printf "  %-4s %-8s %6s s  %s\n", $2, $1, $3, $4 }' "$OUT/summary"
if [ -n "$FULL" ]; then
	[ $FAILED = 0 ] || { echo "no pass written: fix the FAIL above"; exit 1; }
	HEAD=$(git rev-parse HEAD 2>/dev/null || echo unknown)
	if [ -z "$(git status --porcelain 2>/dev/null)" ]; then CLEAN=yes; else CLEAN=no; fi
	{
		echo "# satellite/release-check.sh, full run $(date '+%Y-%m-%d %H:%M %z') on $(git rev-parse --abbrev-ref HEAD 2>/dev/null || echo '?')"
		echo "head $HEAD"
		echo "clean $CLEAN"
		echo "skipped${SKIPPED:- none}"
	} >"$OUT/pass"
	echo "pass written: $OUT/pass (head $HEAD, clean $CLEAN)"
else
	echo "not a full run: $OUT/pass not written"
fi
[ $FAILED = 0 ]
