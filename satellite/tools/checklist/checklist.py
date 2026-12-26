#!/usr/bin/env python3
"""checklist.py - the per-release manual checklist.

Turns "what changed since the last public release" into the short list of
things a person must check by eye and ear, limited to the features the
release touched. Python 3 standard library only; it reads git and
docs/features.md and writes nothing.

    satellite/tools/checklist/checklist.py                   # since the last public release
    satellite/tools/checklist/checklist.py --since 1.7.22    # a version, commit or tag instead
    satellite/tools/checklist/checklist.py --markdown        # for an issue or a release note
    satellite/tools/checklist/checklist.py --all             # every manual item, touched or not

It prints: the touched features with their Manual check and Browser lines,
grouped by area; the features whose code changed but that have neither a unit
test nor a smoke check (coverage gaps); the files no row of the table covers
(so the table gets a row); and a fixed short "always" list first.

The release point: the newest tag vX.Y.Z. A repository without such tags: the
newest commit whose subject is "clockd vX.Y.0: ..." (the "v" is optional). The
CHANGELOG's highest "## X.Y.0 (" heading is compared with it and a mismatch is
reported. --since overrides all of this.

Exit 0 once it printed a list (gaps are information, not a failure); 2 when it
could not (no release point, a bad revision, a broken table).
"""

import argparse
import collections
import os
import re
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
FEATURES = "docs/features.md"
CHANGELOG = "CHANGELOG.md"
DESCRIPTION = "the per-release manual checklist from the commits since the last public release"

# A deployed version: "clockd vX.Y.Z: what" (every deploy gets such a commit).
VERSION_SUBJECT = re.compile(r"^clockd v?(\d+)\.(\d+)\.(\d+):")
# A public release: its tag, or without tags the commit whose patch is 0 (the
# minor moves once per release).
RELEASE_TAG = re.compile(r"^v(\d+)\.(\d+)\.(\d+)$")
RELEASE_SUBJECT = re.compile(r"^clockd v?(\d+)\.(\d+)\.(0)[:( ]")
CHANGELOG_RELEASE = re.compile(r"^## (\d+)\.(\d+)\.(0) \(\d{4}-\d{2}-\d{2}\)", re.M)
# A test file maps as the file it tests (x_test.go -> x.go, test_x.py -> x.py).
TEST_FILE = re.compile(r"_test(\.go|\.py)$")
PY_TEST_FILE = re.compile(r"/test_([^/]+\.py)$")

ALWAYS = (
    "The face shows the right time and weekday, at a sensible brightness.",
    "An alarm rings at its time and the alarm button stops it.",
    "Say the wake word across the room: the clock answers; the Stop word stops it.",
)

# Paths that are no feature's code and need no row: docs, notes, publishing.
NOT_FEATURE_PREFIX = (".github/", "docs/", "prototyping/", "publish/", "design/", "img/", "test/")
NOT_FEATURE_SUFFIX = (".md", ".txt", "LICENSE", ".gitignore")

Row = collections.namedtuple("Row", "area feature code unit smoke browser manual line")


# ---- the table -----------------------------------------------------------------------------

def split_cells(line):
    """The cells of one markdown table row: split on unescaped pipes."""
    line = line.strip()
    if line.startswith("|"):
        line = line[1:]
    if line.endswith("|") and not line.endswith("\\|"):
        line = line[:-1]
    cells, cur, i = [], [], 0
    while i < len(line):
        c = line[i]
        if c == "\\" and i + 1 < len(line) and line[i + 1] == "|":
            cur.append("|")
            i += 2
            continue
        if c == "|":
            cells.append("".join(cur).strip())
            cur = []
        else:
            cur.append(c)
        i += 1
    cells.append("".join(cur).strip())
    return cells


def dash(cell):
    cell = cell.strip()
    return "-" if cell in ("", "-", "\u2014") else cell


def parse_table(text, name=FEATURES):
    """The feature rows of docs/features.md, in file order.

    One table: a header whose first two cells are Feature and Code, a |---|
    line, then feature rows and area rows (a bold name, the rest empty).
    Raises ValueError with the line number on a malformed table.
    """
    lines = text.splitlines()
    header = None
    for n, line in enumerate(lines):
        cells = split_cells(line)
        if len(cells) >= 2 and cells[0].lower() == "feature" and cells[1].lower().startswith("code"):
            header = (n, len(cells))
            break
    if header is None:
        raise ValueError("%s: no table header 'Feature | Code | ...' found" % name)
    n0, width = header  # n0: the header line's index; lines[n0 + 1] is the separator
    if n0 + 1 >= len(lines) or not re.match(r"^\s*\|?\s*:?-{3,}", lines[n0 + 1]):
        raise ValueError("%s:%d: no |---| separator under the header" % (name, n0 + 2))
    rows, area = [], ""
    for n in range(n0 + 2, len(lines)):
        line = lines[n]
        if not line.strip():
            if rows:
                break
            continue
        if not line.lstrip().startswith("|"):
            break
        cells = split_cells(line)
        if len(cells) != width:
            raise ValueError("%s:%d: expected %d cells, got %d" % (name, n + 1, width, len(cells)))
        if all(c == "" for c in cells[1:]):
            area = cells[0].strip().strip("*").strip()
            if not area:
                raise ValueError("%s:%d: an area row needs a name" % (name, n + 1))
            continue
        if not area:
            raise ValueError("%s:%d: a feature row before any area row" % (name, n + 1))
        if not cells[0]:
            raise ValueError("%s:%d: a feature row without a name" % (name, n + 1))
        rows.append(Row(area, cells[0].strip(), cells[1], dash(cells[2]), dash(cells[3]),
                        dash(cells[4]), dash(cells[5]), n + 1))
    if not rows:
        raise ValueError("%s: no feature rows" % name)
    return rows


def split_globs(cell):
    """The path globs in a Code cell: every backtick span, or comma-separated
    when there are no backticks (a span may hold commas inside {a,b})."""
    spans = re.findall(r"`([^`]+)`", cell)
    if spans:
        return [s.strip() for s in spans if s.strip()]
    return [g.strip() for g in re.split(r",|;|<br\s*/?>", cell) if g.strip()]


def expand_braces(glob):
    """{a,b} -> alternatives (nested ones too), without duplicates."""
    m = re.search(r"\{([^{}]*)\}", glob)
    if not m:
        return [glob]
    out = []
    for alt in m.group(1).split(","):
        for g in expand_braces(glob[:m.start()] + alt + glob[m.end():]):
            if g not in out:
                out.append(g)
    return out


def glob_regex(glob):
    """One git-style glob -> a regex: ** any depth, * within a name, ? one
    character, [..] a class; a plain path is the file or the directory."""
    g = glob.strip().rstrip("/")
    parts = re.split(r"(\*\*/|\*\*|\*|\?|\[[^\]]*\])", g)
    out = []
    for p in parts:
        if p == "**/":
            out.append("(?:.*/)?")
        elif p == "**":
            out.append(".*")
        elif p == "*":
            out.append("[^/]*")
        elif p == "?":
            out.append("[^/]")
        elif p.startswith("[") and p.endswith("]"):
            out.append(p)
        else:
            out.append(re.escape(p))
    return re.compile("^(?:%s)(?:/.*)?$" % "".join(out))


def compile_rows(rows):
    """[(regex, glob, row index)] for every glob of every row."""
    out = []
    for i, row in enumerate(rows):
        for glob in split_globs(row.code):
            for g in expand_braces(glob):
                out.append((glob_regex(g), g, i))
    return out


def is_feature_path(path):
    return not path.startswith(NOT_FEATURE_PREFIX) and not path.endswith(NOT_FEATURE_SUFFIX)


def tested_file(path):
    """The file a test file tests (x_test.go -> x.go, test_x.py -> x.py), or None."""
    if TEST_FILE.search(path):
        return TEST_FILE.sub(r"\1", path)
    if PY_TEST_FILE.search(path):
        return PY_TEST_FILE.sub(r"/\1", path)
    return None


def map_files(files, rows):
    """(touched: {row index: [files]}, unmapped: [files], tests: [files],
    ignored: [files]). A test file counts for the row of the file it tests;
    one that no row names is only listed (tests need no row)."""
    globs = compile_rows(rows)
    touched, unmapped, tests, ignored = collections.defaultdict(list), [], [], []
    for path in files:
        if not is_feature_path(path):
            ignored.append(path)
            continue
        test = tested_file(path)
        hits = [i for rx, _, i in globs if rx.match(path)]
        if not hits and test:
            hits = [i for rx, _, i in globs if rx.match(test)]
        if not hits:
            (tests if test else unmapped).append(path)
        for i in sorted(set(hits)):
            touched[i].append(path)
    return touched, unmapped, tests, ignored


# ---- git -----------------------------------------------------------------------------------

def git(repo, *args):
    r = subprocess.run(["git", "-C", repo, *args], capture_output=True, text=True)
    if r.returncode != 0:
        raise RuntimeError(r.stderr.strip() or "git %s failed" % " ".join(args))
    return r.stdout


def release_commit(repo, subject_re):
    """The newest commit (by version, then by history) whose subject matches:
    (version, sha, date, subject) or None."""
    best = None
    for line in git(repo, "log", "--format=%H%x01%ai%x01%s", "--grep=clockd", "-F").splitlines():
        sha, date, subject = line.split("\x01", 2)
        m = subject_re.match(subject)
        if not m:
            continue
        ver = tuple(int(x) for x in m.groups())
        if best is None or ver > best[0]:
            best = (ver, sha, date[:10], subject)
    return best


def release_tag(repo):
    """The newest version tag: (version, sha, date, subject) or None."""
    tags = [m for m in map(RELEASE_TAG.match, git(repo, "tag", "--list", "v*").split()) if m]
    if not tags:
        return None
    m = max(tags, key=lambda m: tuple(int(x) for x in m.groups()))
    sha, date, subject = git(repo, "log", "-1", "--format=%H%x01%ai%x01%s", m.group()).strip().split("\x01", 2)
    return tuple(int(x) for x in m.groups()), sha, date[:10], subject


def resolve_since(repo, rev):
    """--since: a version ("1.7.22": its tag or its 'clockd vX.Y.Z:' commit), or any git rev."""
    m = re.match(r"^v?(\d+)\.(\d+)\.(\d+)$", rev)
    if m:
        tag = "v" + fmt_ver(m.groups())
        if git(repo, "tag", "--list", tag).strip():
            return git(repo, "rev-parse", tag + "^{commit}").strip()
        rx = re.compile(r"^clockd v?%s\.%s\.%s:" % m.groups())
        hit = release_commit(repo, rx)
        if not hit:
            raise RuntimeError("no tag %s and no commit titled 'clockd %s: ...'" % (tag, tag))
        return hit[1]
    r = subprocess.run(["git", "-C", repo, "rev-parse", "--verify", "--quiet", rev + "^{commit}"],
                       capture_output=True, text=True)
    if r.returncode != 0:
        raise RuntimeError("not a commit: %s" % rev)
    return r.stdout.strip()


def changelog_release(repo):
    """The highest '## X.Y.0 (date)' heading in CHANGELOG.md, as a version tuple."""
    try:
        with open(os.path.join(repo, CHANGELOG), encoding="utf-8") as f:
            text = f.read()
    except OSError:
        return None
    vers = [tuple(int(x) for x in m.groups()) for m in CHANGELOG_RELEASE.finditer(text)]
    return max(vers) if vers else None


def fmt_ver(ver):
    return ".".join(str(x) for x in ver)


def compact_paths(paths):
    """['a/x_test.go', 'a/y_test.go'] -> 'a/{x,y}_test.go'; one entry per
    directory and suffix, so a long test list stays on a line."""
    groups = collections.OrderedDict()
    for p in paths:
        d, f = p.rsplit("/", 1)
        stem, dot, ext = f.rpartition(".")
        groups.setdefault((d, dot + ext), []).append(stem)
    out = []
    for (d, ext), stems in groups.items():
        body = stems[0] if len(stems) == 1 else "{%s}" % ",".join(stems)
        out.append("%s/%s%s" % (d, body, ext))
    return ", ".join(out)


def collect(repo, since=None, features=FEATURES):
    """Everything the output needs, as a dict."""
    with open(os.path.join(repo, features), encoding="utf-8") as f:
        rows = parse_table(f.read(), features)
    warnings = []
    if since:
        sha = resolve_since(repo, since)
        release = (None, sha, git(repo, "log", "-1", "--format=%ai", sha).strip()[:10],
                   git(repo, "log", "-1", "--format=%s", sha).strip())
    else:
        release = release_tag(repo) or release_commit(repo, RELEASE_SUBJECT)
        if release is None:
            raise RuntimeError("no tag vX.Y.Z and no commit titled 'clockd vX.Y.0: ...' (the public release); "
                               "use --since REV")
        sha = release[1]
        in_changelog = changelog_release(repo)
        if in_changelog and in_changelog[:2] != release[0][:2]:
            warnings.append("CHANGELOG.md's newest release heading is %s, the last release is %s"
                            % (fmt_ver(in_changelog), fmt_ver(release[0])))
    files = [l for l in git(repo, "diff", "--name-only", sha).splitlines() if l]
    touched, unmapped, tests, ignored = map_files(files, rows)
    commits = git(repo, "rev-list", "--count", sha + "..HEAD").strip()
    versions = []
    for s in git(repo, "log", "--format=%s", sha + "..HEAD").splitlines():
        m = VERSION_SUBJECT.match(s)
        if m and (not versions or versions[-1] != m.groups()):
            versions.append(m.groups())
    return {
        "rows": rows, "touched": touched, "unmapped": unmapped, "tests": tests,
        "ignored": ignored, "release": release, "sha": sha, "commits": int(commits or 0),
        "versions": [fmt_ver(v) for v in versions], "warnings": warnings,
    }


# ---- output --------------------------------------------------------------------------------

def has_checks(row):
    return row.manual != "-" or row.browser != "-"


def render(res, markdown=False, everything=False):
    release, sha = res["release"], res["sha"]
    if everything:
        indexes = [i for i, row in enumerate(res["rows"]) if has_checks(row)]
    else:
        indexes = sorted(res["touched"])
    by_area = collections.OrderedDict()
    for i in indexes:
        by_area.setdefault(res["rows"][i].area, []).append(i)
    versions = res["versions"]
    vspan = ("%s to %s" % (versions[-1], versions[0]) if len(versions) > 1
             else versions[0] if versions else "none")
    if release[0]:
        head = "%d commits since %s (%s, %s), versions since: %s" % (
            res["commits"], fmt_ver(release[0]), sha[:7], release[2], vspan)
    else:
        head = "%d commits since %s (%s), versions since: %s" % (
            res["commits"], sha[:7], release[2], vspan)
    title = "Release checklist (every item)" if everything else "Release checklist"
    out = []
    if markdown:
        out = ["## " + title, "", head + ".", "", '"%s"' % release[3], "", "### Always (every release)", ""]
        out += ["- [ ] " + a for a in ALWAYS]
        bullet, sub = "- ", "  "
    else:
        out = [title + ": " + head, '"%s"' % release[3]]
        if not everything:
            out.append("%d features touched" % len(indexes))
        out += ["WARNING: " + w for w in res["warnings"]]
        out += ["", "Always (every release)"]
        out += ["  [ ] " + a for a in ALWAYS]
        bullet, sub = "  ", "      "
    item = "- " if markdown else "  - "
    for area, idx in by_area.items():
        out += ["", ("### " if markdown else "") + area]
        if markdown:
            out.append("")
        for i in idx:
            row = res["rows"][i]
            name = ("**%s**" if markdown else "%s") % row.feature
            if row.manual != "-":
                out.append("%s[ ] %s: %s" % (bullet, name, row.manual))
            if row.browser != "-":
                if row.manual == "-":
                    out.append("%s[ ] %s -- browser: %s" % (bullet, name, row.browser))
                else:
                    out.append(sub + ("- browser: " if markdown else "browser: ") + row.browser)
    gaps = [i for i in indexes if i in res["touched"] and res["rows"][i].unit == "-"
            and res["rows"][i].smoke == "-"]
    tests = compact_paths(res["tests"]) or "none"
    if markdown:
        out += ["", "### Coverage gaps (code changed, no unit test and no smoke check)", ""]
        out += ["- **%s** (%s)" % (res["rows"][i].feature, ", ".join(res["touched"][i][:3]))
                for i in gaps] or ["- none"]
        out += ["", "### Files no row covers (add a row to %s)" % FEATURES, ""]
        out += ["- `%s`" % p for p in res["unmapped"]] or ["- none"]
        out += ["", "Test files no row names (tests need no row): %s." % tests, ""]
        out.append("Not mapped on purpose (docs, notes, publishing): %d files." % len(res["ignored"]))
    else:
        out += ["", "Coverage gaps (code changed, no unit test and no smoke check)"]
        out += [item + "%s (%s)" % (res["rows"][i].feature, ", ".join(res["touched"][i][:3]))
                for i in gaps] or [item + "none"]
        out += ["", "Files no row covers (add a row to %s)" % FEATURES]
        out += [item + p for p in res["unmapped"]] or [item + "none"]
        out.append("Test files no row names (tests need no row): %s." % tests)
        out.append("Not mapped on purpose (docs, notes, publishing): %d files." % len(res["ignored"]))
    return "\n".join(out)


def main(argv=None):
    ap = argparse.ArgumentParser(prog="checklist.py", description=DESCRIPTION)
    ap.add_argument("--since", metavar="REV",
                    help="a version (1.7.22), commit or tag instead of the last public release")
    ap.add_argument("--markdown", action="store_true", help="markdown for an issue or a release note")
    ap.add_argument("--all", action="store_true", help="every manual item, touched or not")
    ap.add_argument("--repo", default=REPO, help=argparse.SUPPRESS)
    a = ap.parse_args(argv)
    try:
        res = collect(a.repo, a.since)
    except (RuntimeError, OSError, ValueError) as e:
        print("checklist: %s" % e, file=sys.stderr)
        return 2
    try:
        print(render(res, a.markdown, a.all))
        sys.stdout.flush()
    except BrokenPipeError:  # a reader such as head closed the pipe
        os.dup2(os.open(os.devnull, os.O_WRONLY), sys.stdout.fileno())
    return 0


if __name__ == "__main__":
    sys.exit(main())
