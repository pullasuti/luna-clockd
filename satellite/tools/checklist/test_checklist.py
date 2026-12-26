#!/usr/bin/env python3
"""Offline tests for checklist.py: the table parser, the glob mapping and the
release-point logic on a temporary git repo. No clock, no network.

    cd satellite/tools/checklist && python3 -m unittest test_checklist.py -v
"""

import io
import os
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import checklist  # noqa: E402

TABLE = """# Features

Some text before the table.

| Feature | Code | Unit tests | Smoke | Browser | Manual check |
|---|---|---|---|---|---|
| **Alarms** | | | | | |
| Alarm list, ringing | `satellite/cmd/clockd/alarms.go`, `satellite/internal/alarms/` | alarms_test.go | alarms, alloff | Alarms tab | Let an alarm ring. |
| Setting with the buttons | `cmd/alarmset.go`; `cmd/x?.go` | | | | a \\| b in a cell |
| **Voice** | | | | | |
| Wake words | `cmd/{wake,peers}.go` | wake_test.go | config | Voice tab | - |
| Web UI | `internal/web/web.go` | routes_test.go | status | Tabs open | - |

Text after the table.
"""


class TableTests(unittest.TestCase):
    def test_parse_table(self):
        rows = checklist.parse_table(TABLE, "t.md")
        self.assertEqual([r.area for r in rows], ["Alarms", "Alarms", "Voice", "Voice"])
        self.assertEqual(rows[0].feature, "Alarm list, ringing")
        self.assertEqual(rows[0].code, "`satellite/cmd/clockd/alarms.go`, `satellite/internal/alarms/`")
        self.assertEqual((rows[0].unit, rows[0].smoke, rows[0].browser, rows[0].manual),
                         ("alarms_test.go", "alarms, alloff", "Alarms tab", "Let an alarm ring."))
        # empty cells become '-', an escaped pipe stays in its cell, the line number is kept
        self.assertEqual((rows[1].unit, rows[1].manual, rows[1].line), ("-", "a | b in a cell", 9))
        self.assertEqual((rows[2].manual, rows[3].manual), ("-", "-"))
        self.assertEqual((rows[2].area, rows[3].line), ("Voice", 12))

    def test_parse_table_errors(self):
        head = "| Feature | Code | Unit tests | Smoke | Browser | Manual check |\n|---|---|---|---|---|---|\n| **A** | | | | | |\n"
        with self.assertRaisesRegex(ValueError, "no table header"):
            checklist.parse_table("| a | b |\n|---|---|\n", "t.md")
        with self.assertRaisesRegex(ValueError, r"t\.md:4: expected 6 cells, got 5"):
            checklist.parse_table(head + "| x | `y` | | | a |\n", "t.md")
        with self.assertRaisesRegex(ValueError, r"t\.md:4: expected 6 cells, got 7"):
            checklist.parse_table(head + "| x | `y` | | | | | a |\n", "t.md")
        with self.assertRaisesRegex(ValueError, "no feature rows"):
            checklist.parse_table(head + "\n", "t.md")
        with self.assertRaisesRegex(ValueError, "no \\|---\\| separator"):
            checklist.parse_table("| Feature | Code | Unit tests | Smoke | Browser | Manual check |\n| a | b | c | d | e | f |\n", "t.md")
        with self.assertRaisesRegex(ValueError, "before any area row"):
            checklist.parse_table(TABLE.replace("| **Alarms** | | | | | |\n", ""), "t.md")
        with self.assertRaisesRegex(ValueError, "without a name"):
            checklist.parse_table(head + "| | `y` | - | - | - | check |\n", "t.md")

    def test_split_globs(self):
        self.assertEqual(checklist.split_globs("`a/{b,c}.go`, `d/`"), ["a/{b,c}.go", "d/"])
        self.assertEqual(checklist.split_globs("a.go, b/*.go;c/<br>d"), ["a.go", "b/*.go", "c/", "d"])

    def test_glob_regex(self):
        m = lambda g, p: bool(checklist.glob_regex(g).match(p))  # noqa: E731
        self.assertTrue(m("satellite/internal/alarms/", "satellite/internal/alarms/x_test.go"))
        self.assertTrue(m("satellite/internal/alarms", "satellite/internal/alarms/sub/y.go"))
        self.assertFalse(m("satellite/internal/alarms/", "satellite/internal/alarms2/y.go"))
        self.assertTrue(m("cmd/*.go", "cmd/a_test.go"))
        self.assertFalse(m("cmd/*.go", "cmd/sub/a.go"))
        self.assertTrue(m("cmd/**/x.go", "cmd/a/b/x.go"))
        self.assertTrue(m("cmd/**/x.go", "cmd/x.go"))
        self.assertTrue(m("cmd/x?.go", "cmd/x1.go"))
        self.assertFalse(m("cmd/x?.go", "cmd/x12.go"))
        self.assertTrue(m("cmd/[ab].go", "cmd/b.go"))
        self.assertFalse(m("cmd/[ab].go", "cmd/c.go"))
        self.assertTrue(m("cmd/a.go", "cmd/a.go"))
        self.assertFalse(m("cmd/a.go", "cmd/ab.go"))
        self.assertEqual(checklist.expand_braces("c/{a,b}.go"), ["c/a.go", "c/b.go"])
        self.assertEqual(checklist.expand_braces("c/{a,{b,c}}.go"), ["c/a.go", "c/b.go", "c/c.go"])

    def test_map_files(self):
        rows = checklist.parse_table(TABLE, "t.md")
        touched, unmapped, tests, ignored = checklist.map_files(
            ["satellite/cmd/clockd/alarms.go", "satellite/internal/alarms/radio_test.go",
             "cmd/alarmset_test.go", "cmd/peers_test.go", "internal/web/web.go",
             "cmd/other.go", "cmd/foo_test.go", "docs/x.md", "README.md", "satellite/internal/web/LICENSE.txt"],
            rows)
        self.assertEqual(sorted(touched), [0, 1, 2, 3])
        self.assertEqual(touched[0], ["satellite/cmd/clockd/alarms.go", "satellite/internal/alarms/radio_test.go"])
        self.assertEqual(touched[1], ["cmd/alarmset_test.go"])  # the test of the file a row names
        self.assertEqual(touched[2], ["cmd/peers_test.go"])     # brace expansion, then the _test rule
        self.assertEqual(unmapped, ["cmd/other.go"])
        self.assertEqual(tests, ["cmd/foo_test.go"])
        self.assertEqual(ignored, ["docs/x.md", "README.md", "satellite/internal/web/LICENSE.txt"])

    def test_compact_paths(self):
        self.assertEqual(checklist.compact_paths(["a/x_test.go", "a/y_test.go", "b/z.py", "c/w.go"]),
                         "a/{x_test,y_test}.go, b/z.py, c/w.go")
        self.assertEqual(checklist.compact_paths([]), "")


class RepoTests(unittest.TestCase):
    """A temporary git repo with the release commit pattern of this repository."""

    @classmethod
    def git(cls, *args):
        env = dict(os.environ, GIT_AUTHOR_DATE="2026-02-01T12:00:00+0000",
                   GIT_COMMITTER_DATE="2026-02-01T12:00:00+0000")
        r = subprocess.run(["git", "-C", cls.dir, "-c", "user.name=t", "-c", "user.email=t@x",
                            "-c", "commit.gpgsign=false", *args], capture_output=True, text=True, env=env)
        if r.returncode != 0:
            raise RuntimeError(r.stderr)
        return r.stdout.strip()

    @classmethod
    def write(cls, path, text):
        full = os.path.join(cls.dir, path)
        os.makedirs(os.path.dirname(full), exist_ok=True)
        with open(full, "w", encoding="utf-8") as f:
            f.write(text)

    @classmethod
    def commit(cls, subject, *paths):
        cls.git("add", "--", *paths)
        cls.git("commit", "-q", "-m", subject)
        return cls.git("rev-parse", "HEAD")

    @classmethod
    def setUpClass(cls):
        cls.dir = tempfile.mkdtemp(prefix="checklist-test-")
        cls.git("init", "-q")
        cls.write("docs/features.md", TABLE)
        cls.write("CHANGELOG.md", "# Changelog\n\n## 1.0.0 (2026-01-01)\n\nFirst.\n")
        cls.write("cmd/alarms.go", "package a\n")
        cls.v100 = cls.commit("clockd v1.0.0: the first public release", "docs/features.md", "CHANGELOG.md", "cmd/alarms.go")
        cls.write("cmd/alarmset.go", "package a\n")
        cls.v101 = cls.commit("clockd v1.0.1: a fix", "cmd/alarmset.go")
        cls.write("CHANGELOG.md", "# Changelog\n\n## 1.1.0 (2026-02-01)\n\nSecond.\n\n## 1.0.0 (2026-01-01)\n")
        cls.v110 = cls.commit("clockd 1.1.0: release (CHANGELOG 1.0.1-1.0.9 folded)", "CHANGELOG.md")
        cls.write("internal/web/web.go", "package w\n")
        cls.write("cmd/other.go", "package a\n")
        cls.v111 = cls.commit("clockd v1.1.1: something", "internal/web/web.go", "cmd/other.go")

    @classmethod
    def tearDownClass(cls):
        import shutil
        shutil.rmtree(cls.dir, ignore_errors=True)

    def test_release_point_is_the_newest_zero_patch_version(self):
        rel = checklist.release_commit(self.dir, checklist.RELEASE_SUBJECT)
        self.assertEqual(rel[1], self.v110)
        self.assertEqual(rel[0], (1, 1, 0))
        self.assertEqual((rel[2], rel[3]), ("2026-02-01", "clockd 1.1.0: release (CHANGELOG 1.0.1-1.0.9 folded)"))
        # a version with a patch number is a deploy, never the release point
        self.assertNotEqual(rel[1], self.v111)

    def test_changelog_agrees_and_warns(self):
        self.assertEqual(checklist.changelog_release(self.dir), (1, 1, 0))
        self.assertEqual(checklist.collect(self.dir)["warnings"], [])
        self.write("CHANGELOG.md", "# Changelog\n\n## 1.2.0 (2026-03-01)\n")
        try:
            w = checklist.collect(self.dir)["warnings"]
            self.assertEqual(len(w), 1)
            self.assertIn("1.2.0", w[0])
            self.assertIn("1.1.0", w[0])
        finally:
            self.git("checkout", "-q", "--", "CHANGELOG.md")

    def test_release_point_is_the_newest_tag(self):
        self.assertEqual(checklist.collect(self.dir)["sha"], self.v110)  # no tags: by the commit's title
        try:
            self.git("tag", "v1.0.0", self.v100)
            self.git("tag", "backup-2", self.v111)
            self.git("tag", "v1.0.1", self.v101)
            res = checklist.collect(self.dir)
            self.assertEqual(res["release"][:2], ((1, 0, 1), self.v101))
            self.assertEqual(len(res["warnings"]), 1)  # the CHANGELOG is at 1.1.0
            self.git("tag", "-a", "-m", "annotated", "v1.1.1", self.v111)
            self.git("tag", "v1.1.0", self.v110)
            res = checklist.collect(self.dir)
            self.assertEqual(res["release"][:2], ((1, 1, 1), self.v111))
            self.assertEqual((res["commits"], res["warnings"]), (0, []))  # a patch release has no X.Y.0 heading
            self.assertEqual(checklist.resolve_since(self.dir, "1.1.1"), self.v111)
            self.git("tag", "v3.0.0", self.v100)
            self.assertEqual(checklist.resolve_since(self.dir, "3.0.0"), self.v100)  # known by its tag only
        finally:
            for t in self.git("tag").split():
                self.git("tag", "-d", t)

    def test_collect_since_release(self):
        res = checklist.collect(self.dir)
        self.assertEqual(res["sha"], self.v110)
        self.assertEqual(res["commits"], 1)
        self.assertEqual(res["versions"], ["1.1.1"])
        self.assertEqual(sorted(res["touched"]), [3])  # Web UI: internal/web/web.go
        self.assertEqual(res["unmapped"], ["cmd/other.go"])
        self.assertEqual((res["tests"], res["ignored"]), ([], []))

    def test_since_override_by_sha_and_by_version(self):
        self.assertEqual(checklist.resolve_since(self.dir, self.v101), self.v101)
        self.assertEqual(checklist.resolve_since(self.dir, "v1.0.1"), self.v101)
        self.assertEqual(checklist.resolve_since(self.dir, "HEAD~1"), self.v110)
        with self.assertRaisesRegex(RuntimeError, "no tag v9.9.9 and no commit titled"):
            checklist.resolve_since(self.dir, "9.9.9")
        with self.assertRaisesRegex(RuntimeError, "not a commit"):
            checklist.resolve_since(self.dir, "nope")
        res = checklist.collect(self.dir, "1.0.1")
        self.assertEqual((res["sha"], res["commits"]), (self.v101, 2))
        self.assertEqual(res["versions"], ["1.1.1", "1.1.0"])
        self.assertEqual(res["release"][0], None)  # --since: no version to show
        # the since commit's own changes are not "since": web.go and other.go are
        self.assertEqual(sorted(res["touched"]), [3])
        self.assertEqual(res["unmapped"], ["cmd/other.go"])
        self.assertEqual(res["ignored"], ["CHANGELOG.md"])

    def test_uncommitted_changes_count(self):
        self.write("cmd/alarmset.go", "package a // edited\n")
        try:
            res = checklist.collect(self.dir)
            self.assertEqual(sorted(res["touched"]), [1, 3])
        finally:
            self.git("checkout", "-q", "--", "cmd/alarmset.go")

    def test_no_release_commit(self):
        d = tempfile.mkdtemp(prefix="checklist-test-")
        try:
            subprocess.run(["git", "-C", d, "init", "-q"], check=True)
            os.makedirs(os.path.join(d, "docs"))
            with open(os.path.join(d, "docs/features.md"), "w") as f:
                f.write(TABLE)
            subprocess.run(["git", "-C", d, "-c", "user.name=t", "-c", "user.email=t@x", "add", "docs/features.md"], check=True)
            subprocess.run(["git", "-C", d, "-c", "user.name=t", "-c", "user.email=t@x", "commit", "-q", "-m", "misc"], check=True)
            with self.assertRaisesRegex(RuntimeError, "use --since"):
                checklist.collect(d)
        finally:
            import shutil
            shutil.rmtree(d, ignore_errors=True)

    def run_main(self, *argv):
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            code = checklist.main(["--repo", self.dir, *argv])
        return code, out.getvalue(), err.getvalue()

    def test_main_text(self):
        code, out, err = self.run_main()
        self.assertEqual((code, err), (0, ""))
        self.assertIn("1 commits since 1.1.0 (%s, 2026-02-01), versions since: 1.1.1" % self.v110[:7], out)
        self.assertIn('"clockd 1.1.0: release', out)
        self.assertIn("Always (every release)\n  [ ] " + checklist.ALWAYS[0], out)
        self.assertIn("Voice\n  [ ] Web UI -- browser: Tabs open\n", out)
        self.assertNotIn("Let an alarm ring.", out)  # untouched
        self.assertIn("Files no row covers (add a row to docs/features.md)\n  - cmd/other.go\n", out)
        self.assertIn("Test files no row names (tests need no row): none.", out)

    def test_main_markdown_all_and_since(self):
        code, out, _ = self.run_main("--markdown")
        self.assertEqual(code, 0)
        self.assertIn("## Release checklist\n\n1 commits since 1.1.0", out)
        self.assertIn("### Always (every release)\n\n- [ ] ", out)
        self.assertIn("- [ ] **Web UI** -- browser: Tabs open", out)
        self.assertIn("- `cmd/other.go`", out)
        code, out, _ = self.run_main("--all")
        self.assertIn("Release checklist (every item)", out)
        self.assertIn("Let an alarm ring.", out)
        self.assertIn("a | b in a cell", out)
        code, out, _ = self.run_main("--since", "1.0.1")
        self.assertIn("2 commits since %s (2026-02-01), versions since: 1.1.0 to 1.1.1" % self.v101[:7], out)
        self.assertIn('"clockd v1.0.1: a fix"', out)
        self.assertNotIn("Let an alarm ring.", out)  # cmd/alarms.go changed before the since commit
        code, out, err = self.run_main("--since", "nope")
        self.assertEqual(code, 2)
        self.assertIn("not a commit: nope", err)


class RealTableTests(unittest.TestCase):
    """The repository's own docs/features.md parses, and every glob names a tracked file."""

    def test_real_table(self):
        path = os.path.join(checklist.REPO, checklist.FEATURES)
        if not os.path.exists(path):
            self.skipTest("docs/features.md not in this checkout")
        with open(path, encoding="utf-8") as f:
            rows = checklist.parse_table(f.read())
        features = [r for r in rows if r.feature]
        self.assertGreaterEqual(len(features), 40)
        self.assertLessEqual(len(features), 70)
        self.assertEqual(len(set(r.feature for r in features)), len(features), "a feature name twice")
        for r in features:
            self.assertTrue(r.code.strip() and r.code != "-", "no Code glob: " + r.feature)
            self.assertTrue(r.unit != "-" or r.smoke != "-" or r.manual != "-" or r.browser != "-",
                            "no check at all: " + r.feature)
        r = subprocess.run(["git", "-C", checklist.REPO, "ls-files", "--cached", "--others", "--exclude-standard"],
                           capture_output=True, text=True)
        if r.returncode != 0:
            self.skipTest("no git")
        files = sorted(set(r.stdout.splitlines()))
        self.assertTrue(files)
        empty = []
        for row in features:
            for glob in checklist.split_globs(row.code):
                for g in checklist.expand_braces(glob):
                    rx = checklist.glob_regex(g)
                    if not any(rx.match(f) for f in files):
                        empty.append(g)
        self.assertEqual(empty, [], "globs that name no file")
        touched, unmapped, tests, ignored = checklist.map_files(files, rows)
        self.assertEqual(unmapped, [], "files no row covers")


if __name__ == "__main__":
    unittest.main()
