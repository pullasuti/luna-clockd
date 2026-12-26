#!/bin/sh
# release.sh - build, stage and sign a clockd release package (build machine):
#
#	satellite/release.sh [--no-check] [arm64|armv7] -> satellite/build/clockd-<version>-<arch>.tar.gz
#
# arm64 (the default) is the Lenovo clock's package: device/stage.sh collects
# clockd, the on-clock scripts, the helpers and the wake word models, as
# before. armv7 is the Echo Dot 2's (clockd "halo", GOARCH=arm GOARM=7): its
# package holds clockd, the wake word models, the Dot's restart.sh
# (device/dot) and, when built, apmd for its noise suppression
# (build/aec-armv7/apmd: tools/aec/build-apmd.sh --armv7 <workdir>, then copy
# <workdir>/webrtc-audio-processing/barmv7/examples/apmd there; without it
# the Dot runs its array without noise suppression). Its supervisor,
# halo-run, is not in it: it is part of the base image, so a package can
# never break its own rollback. Both carry the
# same manifest format and version; a device takes the package of its
# architecture (the online update by the file name, -install through the ELF
# check). The names never change: clockd-<version>-arm64.tar.gz and
# clockd-<version>-armv7.tar.gz.
#
# Needs a full release-check pass for this tree (satellite/release-check.sh),
# see below; --no-check packages without one (loudly).
# The version comes from cmd/clockd/main.go. Signing needs the private key
# made once with `go run ./tools/release keygen` (~/.config/clockd-release/,
# never in git); its public key must be in internal/release/keys.go.
# Install the package with: install-clock.sh -s SERIAL --release FILE
# (or on the clock: clockd -install FILE, then restart.sh).
set -e
S=$(cd "$(dirname "$0")" && pwd -P) # the real folder: go stamps the revision of the repo it finds by path
cd "$S"
V=$(sed -n 's/^const version = "\(.*\)"$/\1/p' cmd/clockd/main.go)
[ -n "$V" ] || { echo "no version in cmd/clockd/main.go"; exit 1; }
# A release needs a full release-check pass for exactly this tree:
# build/release-check/pass (satellite/release-check.sh) names this HEAD with a
# clean tree, and the tree is still clean. --no-check skips that, loudly.
NOCHK=
ARCH=arm64
for a in "$@"; do
	case $a in
	--no-check) NOCHK=1 ;;
	arm64|armv7) ARCH=$a ;;
	*) echo "usage: release.sh [--no-check] [arm64|armv7] (got: $a)" >&2; exit 2 ;;
	esac
done
if [ -n "$NOCHK" ]; then
	echo >&2; echo "WARNING: --no-check: packaging without a release-check pass for this tree" >&2; echo >&2
else
	H=$(git rev-parse HEAD 2>/dev/null) || { echo "not a git tree: cannot verify a release-check pass (--no-check skips it)" >&2; exit 1; }
	P=build/release-check/pass
	if [ ! -f "$P" ] || ! grep -qxF "head $H" "$P" || ! grep -qxF 'clean yes' "$P" || [ -n "$(git status --porcelain 2>/dev/null)" ]; then
		echo "no release-check pass for HEAD $H with a clean tree ($P): run satellite/release-check.sh first, or pass --no-check" >&2
		exit 1
	fi
fi
echo "== clockd $V: vet and test"
go vet ./... && go test -count=1 ./... >/dev/null
echo "== building"
if [ "$ARCH" = armv7 ]; then
	# the Echo Dot 2: a 32-bit ARM kernel (the MT8163's Cortex-A53 in ARMv7
	# mode), hard float; the package is clockd, the wake word models and apmd
	CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=7 go build -trimpath -ldflags="-s -w" -o build/clockd-armv7 ./cmd/clockd
	STAGE=build/clockd-dot
	rm -rf "$STAGE"
	mkdir -p "$STAGE/models"
	cp build/clockd-armv7 "$STAGE/clockd"
	ls models/*.json >/dev/null 2>&1 || { echo "missing models/*.json (wake word models)"; exit 1; }
	cp models/*.json models/*.tflite "$STAGE/models/"
	# the Dot's restart.sh (the dev deploy path; device/dot/restart.sh). An
	# update carries it like any other allowed file; the package never holds
	# halo-run (the base image's)
	cp device/dot/restart.sh "$STAGE/restart.sh"
	# apmd (WebRTC noise suppression behind the array's null), the 32-bit
	# ARM build; optional, as on the clock
	if [ -f build/aec-armv7/apmd ]; then
		file build/aec-armv7/apmd 2>/dev/null | grep -q '32-bit.*ARM' || { echo "build/aec-armv7/apmd is not a 32-bit ARM binary"; exit 1; }
		mkdir -p "$STAGE/aec"
		cp build/aec-armv7/apmd "$STAGE/aec/apmd"
	else
		echo "note: no build/aec-armv7/apmd (skipped: the Dot runs without noise suppression)"
	fi
else
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o build/clockd-arm64 ./cmd/clockd
	sh device/stage.sh | grep -v '^  '
	STAGE=build/clockd-device
fi
echo "== signing"
OUT=build/clockd-$V-$ARCH.tar.gz
# the notes come from CHANGELOG.md (signed in the manifest): it needs an entry for $V
go run ./tools/release pack -version "$V" -dir "$STAGE" -o "$OUT" -notes ../CHANGELOG.md
go run ./tools/release verify "$OUT" >/dev/null && echo "verified: $OUT"
