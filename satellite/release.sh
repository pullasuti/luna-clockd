#!/bin/sh
# release.sh - build, stage and sign a clockd release package (build machine):
#
#	satellite/release.sh [--no-check] -> satellite/build/clockd-<version>-arm64.tar.gz
#
# Needs a full release-check pass for this tree (satellite/release-check.sh),
# see below; --no-check packages without one (loudly).
# The version comes from cmd/clockd/main.go. Signing needs the private key
# made once with `go run ./tools/release keygen` (~/.config/clockd-release/,
# never in git); its public key must be in internal/release/keys.go.
# Install the package with: install-clock.sh -s SERIAL --release FILE
# (or on the clock: clockd -install FILE, then restart.sh).
set -e
S=$(cd "$(dirname "$0")" && pwd)
cd "$S"
V=$(sed -n 's/^const version = "\(.*\)"$/\1/p' cmd/clockd/main.go)
[ -n "$V" ] || { echo "no version in cmd/clockd/main.go"; exit 1; }
# A release needs a full release-check pass for exactly this tree:
# build/release-check/pass (satellite/release-check.sh) names this HEAD with a
# clean tree, and the tree is still clean. --no-check skips that, loudly.
if [ "${1:-}" = --no-check ]; then
	shift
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
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o build/clockd-arm64 ./cmd/clockd
sh device/stage.sh | grep -v '^  '
echo "== signing"
OUT=build/clockd-$V-arm64.tar.gz
# the notes come from CHANGELOG.md (signed in the manifest): it needs an entry for $V
go run ./tools/release pack -version "$V" -dir build/clockd-device -o "$OUT" -notes ../CHANGELOG.md
go run ./tools/release verify "$OUT" >/dev/null && echo "verified: $OUT"
