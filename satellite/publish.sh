#!/bin/sh
# publish.sh - make a clockd release and put it on a server:
#
#	satellite/publish.sh [--draft] <server>     one that publish.conf (below) knows, e.g. github
#	satellite/publish.sh --build                make the files only: nothing leaves this machine
#
# Everything in a release comes from one commit of this repository:
#
# 1. this checkout is a clean master with a full release-check pass for the commit
# 2. in a temporary worktree of that commit, so that nothing else gets in, it makes
#    build/release-<version>/:
#	clockd-<version>-arm64.tar.gz                the signed package (release.sh); its helper
#	                                             programs are the ones tools/helpers.lock lists
#	clockd-<version>-cd4n342y.tar.gz             the Smart Clock with Alexa's package (release.sh
#	                                             alexa: the arm64 build with its own scripts)
#	clockd-<version>-licenses.txt                every license text, as `clockd -licenses`
#	                                             prints them
#	clockd-<version>-third-party-sources.tar.gz  the source of the helper programs
#	                                             (tools/release/third-party-sources.sh)
#	SHA256SUMS
# 3. it tags the commit v<version> and pushes master up to there, and the tag
# 4. it creates the release (its text: the version's section of CHANGELOG.md) and uploads the files
# 5. it downloads them again: the checksums and the signature must verify
#
# A release that is on the server already is never replaced: bump the version. A version can go to
# a second server later: it is made from its tag then, and must come out the same, byte for byte.
#
# Settings: ~/.config/clockd-release/publish.conf (sh syntax), per server, here one called github:
#	github_REPO=owner/name
#	github_REMOTE=origin                its name in `git remote`, when it isn't the same
#	github_API=https://<host>/api/v1    a server with Gitea's API; without this line it is GitHub
# and for all of them:
#	CHECK='command'                     runs first, with the commit's id; the release stops when it fails
# Tokens (may write to the repository): ~/.config/clockd-release/<server>.token
set -eu
S=$(cd "$(dirname "$0")" && pwd -P)
CONF=$HOME/.config/clockd-release
die() { echo "publish: $*" >&2; exit 1; }
usage() { die "usage: satellite/publish.sh [--draft] <server>, or satellite/publish.sh --build"; }
DRAFT=false T=''
[ "${1:-}" != --draft ] || { DRAFT=true; shift; }
[ $# = 1 ] || usage
case $1 in
--build) [ $DRAFT = false ] || usage ;;
''|*[!a-z0-9]*) usage ;;
*) T=$1 ;;
esac
[ ! -f "$CONF/publish.conf" ] || . "$CONF/publish.conf"
V=$(sed -n 's/^const version = "\(.*\)"$/\1/p' "$S/cmd/clockd/main.go")
PKG=clockd-$V-arm64.tar.gz
PKG_ALEXA=clockd-$V-cd4n342y.tar.gz # the Smart Clock with Alexa's: the arm64 build with its own scripts
SRC=clockd-$V-third-party-sources.tar.gz
NOTICES=clockd-$V-licenses.txt
OUT=$S/build/release-$V
FILES="$PKG $PKG_ALEXA $SRC $NOTICES SHA256SUMS" # what a release consists of
TMP=$(mktemp -d "${TMPDIR:-/tmp}/clockd-publish.XXXXXX") # nobody else can read it
HALF='' # a release on the server that isn't finished
finish() {
	git -C "$S" worktree remove --force "$TMP/wt" 2>/dev/null || :
	rm -rf "$TMP" # it holds the token
	[ -z "$HALF" ] || echo "publish: stopped halfway. Delete the release $HALF there, then run this again (the tag can stay)." >&2
}
trap finish EXIT
trap 'exit 130' INT TERM HUP

if [ -n "$T" ]; then
	eval "REPO=\${${T}_REPO:-} REMOTE=\${${T}_REMOTE:-$T} API=\${${T}_API:-}"
	[ -n "$REPO" ] || die "$CONF/publish.conf has no ${T}_REPO"
	[ -s "$CONF/$T.token" ] || die "missing $CONF/$T.token"
	if [ -n "$API" ]; then GITHUB='' AUTH=token; else GITHUB=yes AUTH=Bearer API=https://api.github.com; fi
	# the token goes to curl in a file, not on the command line
	printf 'Authorization: %s %s\n' "$AUTH" "$(cat "$CONF/$T.token")" >"$TMP/hdr"
	[ -z "$GITHUB" ] || echo 'X-GitHub-Api-Version: 2022-11-28' >>"$TMP/hdr"
fi
api() { # method path [curl args...]: the answer on stdout, fails on HTTP 400 and up
	m=$1 p=$2; shift 2
	curl -sS -f -X "$m" -H @"$TMP/hdr" -H 'Accept: application/json' "$@" "$API/repos/$REPO$p"
}
push() { # a server refuses a push now and then
	git push -q "$REMOTE" "$1" || { sleep 10; git push -q "$REMOTE" "$1"; } || { sleep 30; git push -q "$REMOTE" "$1"; }
}

if [ -n "$T" ]; then
	echo "== clockd $V -> $T ($REPO)"
	# the whole list: GitHub's releases/tags/<tag> does not find drafts
	api GET "/releases?per_page=100" >"$TMP/list" || die "cannot list the releases on $T"
	[ "$(jq --arg t "v$V" '[.[] | select(.tag_name == $t)] | length' "$TMP/list")" = 0 ] ||
		die "a release (or draft) of v$V is on $T already: bump the version, or delete it there if a run stopped halfway"
fi
cd "$S/.."
[ "$(git rev-parse --abbrev-ref HEAD)" = master ] && [ -z "$(git status --porcelain)" ] || die "not on a clean master"
# the commit: the tag's when the version is on another server already, else HEAD
TAGGED=yes
H=$(git rev-parse -q --verify "refs/tags/v$V^{commit}") || { TAGGED=''; H=$(git rev-parse HEAD); }
git show "$H:CHANGELOG.md" | grep -q "^## $V (" || die "CHANGELOG.md has no entry for $V"
PASS=satellite/build/release-check/pass
if ! { [ -f "$PASS" ] && grep -qxF "head $H" "$PASS" && grep -qxF 'clean yes' "$PASS"; }; then
	[ -z "$T" ] || die "no full release-check pass for $H: run satellite/release-check.sh first"
	echo "note: no full release-check pass for $H"
fi
if [ -n "${CHECK:-}" ]; then $CHECK "$H" || die "CHECK found something"; else echo "note: no CHECK in $CONF/publish.conf"; fi

echo "== the files, from commit $H"
git worktree add -q --detach "$TMP/wt" "$H"
W=$TMP/wt/satellite
SOURCE_DATE_EPOCH=$(git log -1 --format=%ct "$H"); export SOURCE_DATE_EPOCH
HELPERS=$(awk '$1 ~ /^build\/(bin|aec)\// { print $1 }' "$W/tools/helpers.lock")
[ -n "$HELPERS" ] || die "tools/helpers.lock lists no helpers"
mkdir -p "$W/build/bin" "$W/build/aec" "$TMP/out"
for f in $HELPERS; do # release.sh compares them with the list
	cp "$S/$f" "$W/$f" || die "missing satellite/$f: run tools/build-helpers.sh"
done
(cd "$W" && sh release.sh --no-check) >"$TMP/pack.log" 2>&1 || { cat "$TMP/pack.log" >&2; die "making $PKG failed"; }
cp "$W/build/$PKG" "$TMP/out/"
(cd "$W" && sh release.sh --no-check alexa) >"$TMP/pack-alexa.log" 2>&1 || { cat "$TMP/pack-alexa.log" >&2; die "making $PKG_ALEXA failed"; }
cp "$W/build/$PKG_ALEXA" "$TMP/out/"
tar -tzf "$TMP/out/$PKG" >"$TMP/files"
for f in clockd $(printf '%s\n' "$HELPERS" | sed 's|^build/||') $(git ls-tree --name-only "$H" satellite/models/ | sed 's|^satellite/||'); do
	grep -qxF "files/$f" "$TMP/files" || die "$PKG lacks $f"
done
# the Smart Clock with Alexa's package: the same helpers and models, its own scripts, and never
# the installer's files nor the Essential's scripts (release.sh checks the first two too)
tar -tzf "$TMP/out/$PKG_ALEXA" >"$TMP/files-alexa"
for f in clockd run.sh udhcpc.sh noop.sh restart.sh $(printf '%s\n' "$HELPERS" | sed 's|^build/||') $(git ls-tree --name-only "$H" satellite/models/ | sed 's|^satellite/||'); do
	grep -qxF "files/$f" "$TMP/files-alexa" || die "$PKG_ALEXA lacks $f"
done
for f in S46clockd install.sh uninstall.sh start.sh; do
	! grep -qxF "files/$f" "$TMP/files-alexa" || die "$PKG_ALEXA carries $f: it must not"
done
# the license texts are inside clockd (notices.go): clocks refuse a package with files they don't know
tar -xzOf "$TMP/out/$PKG" files/clockd | grep -q "GNU GENERAL PUBLIC LICENSE" || die "$PKG: clockd has no license texts in it"
(cd "$W" && go run ./cmd/clockd -licenses) >"$TMP/out/$NOTICES" || die "clockd -licenses failed"
grep -q "Mozilla Public License" "$TMP/out/$NOTICES" && grep -q "github.com/ygelfand/go-esphome-device" "$TMP/out/$NOTICES" ||
	die "$NOTICES is incomplete"
sh "$W/tools/release/third-party-sources.sh" "$V" "$TMP/out" >/dev/null || die "making $SRC failed"
(cd "$TMP/out" && sha256sum "$PKG" "$PKG_ALEXA" "$SRC" "$NOTICES") >"$TMP/out/SHA256SUMS" # not itself
(cd "$TMP/out" && sha256sum -c --quiet SHA256SUMS) || die "SHA256SUMS does not check out"
if [ -n "$TAGGED" ] && [ -f "$OUT/SHA256SUMS" ]; then
	cmp -s "$TMP/out/SHA256SUMS" "$OUT/SHA256SUMS" || die "v$V gave other files before: compare $OUT/SHA256SUMS"
	echo "the same files as before"
fi
rm -rf "$OUT"
mv "$TMP/out" "$OUT"
sed "s|^|  |" "$OUT/SHA256SUMS"
[ -n "$T" ] || { echo "made $OUT"; exit 0; }

echo "== push to $REMOTE"
[ -n "$TAGGED" ] || git tag "v$V" "$H"
# master up to the release: what came after it here is not part of it
M=$(git ls-remote "$REMOTE" refs/heads/master | cut -f1)
git merge-base --is-ancestor "$H" "${M:-none}" 2>/dev/null || push "$H:refs/heads/master" || die "pushing master failed"
push "refs/tags/v$V" || die "pushing the tag v$V failed"

echo "== the release"
{
	git show "v$V:CHANGELOG.md" | awk -v h="## $V " 'index($0, h) == 1 { on = 1; next } on && /^## / { exit } on'
	# clockd shows the notes up to the line
	printf '\n---\nInstall: the clock'"'"'s web UI, System > Update, or from a PC over adb: `satellite/install-clock.sh -s <clock> --release %s` (the Smart Clock Essential), `satellite/install-clock-alexa.sh -s <clock> --release %s` (the Smart Clock with Alexa). The package is signed and checked before it installs.\n' "$PKG" "$PKG_ALEXA"
	printf '\nMade from commit %s. DETAILS.md, "Checking a release package", says how to compare the two.\n' "$H"
} >"$TMP/body"
jq -n --arg tag "v$V" --arg name "clockd $V" --rawfile body "$TMP/body" --argjson draft "$DRAFT" \
	'{tag_name: $tag, target_commitish: "master", name: $name, body: $body, draft: $draft, prerelease: false}' >"$TMP/req"
api POST /releases -H 'Content-Type: application/json' --data-binary @"$TMP/req" >"$TMP/rel"
ID=$(jq -r .id "$TMP/rel")
[ "$ID" != null ] || die "no release id: $(cat "$TMP/rel")"
HALF=$(jq -r .html_url "$TMP/rel")
for n in $FILES; do
	if [ -n "$GITHUB" ]; then
		curl -sS -f -X POST -H @"$TMP/hdr" -H 'Content-Type: application/octet-stream' --data-binary @"$OUT/$n" \
			"https://uploads.github.com/repos/$REPO/releases/$ID/assets?name=$n" >/dev/null
	else
		api POST "/releases/$ID/assets?name=$n" -F "attachment=@$OUT/$n" >/dev/null
	fi
done

echo "== check the published files"
api GET "/releases/$ID" >"$TMP/rel"
mkdir "$TMP/dl"
for n in $FILES; do
	# GitHub: the asset's API address works for drafts and private repositories too
	[ -n "$GITHUB" ] && k=url a='Accept: application/octet-stream' || k=browser_download_url a='Accept: */*'
	u=$(jq -r --arg n "$n" --arg k "$k" '.assets[] | select(.name == $n) | .[$k]' "$TMP/rel")
	[ -n "$u" ] || die "$n is not in the release"
	curl -sS -f -L -H @"$TMP/hdr" -H "$a" -o "$TMP/dl/$n" "$u"
	cmp -s "$TMP/dl/$n" "$OUT/$n" || die "$n came back different"
done
(cd "$S" && go run ./tools/release verify "$TMP/dl/$PKG" >/dev/null) || die "the downloaded package has a bad signature"
(cd "$S" && go run ./tools/release verify "$TMP/dl/$PKG_ALEXA" >/dev/null) || die "the downloaded Smart Clock with Alexa package has a bad signature"
HALF=''
echo "published: $(jq -r .html_url "$TMP/rel")$([ "$DRAFT" = false ] || echo ' (draft)')"
