# checklist: the per-release manual checklist (release testing T4)

Turns "what changed since the last public release" into the short list of
things a person must check by eye and ear, limited to the features the release
touched. Python 3 stdlib only: it reads git and `docs/features.md` and writes
nothing. Tests: `python3 -m unittest` in this directory (offline; one test
builds a small temporary git repo).

    satellite/tools/checklist/checklist.py                   # since the last public release
    satellite/tools/checklist/checklist.py --since 1.7.22    # a version, commit or tag instead
    satellite/tools/checklist/checklist.py --markdown        # for an issue or a release note
    satellite/tools/checklist/checklist.py --all             # every manual item, touched or not

## The release point

The newest commit whose subject is `clockd vX.Y.0: ...`: a public release
bumps the minor version (between public releases only the patch number
moves), so its patch is 0. Deploy commits (`clockd v1.7.22: ...`) never
qualify. The "v" is optional (`clockd 1.7.0: release (...)`) and the highest
version wins, so the commit is found by message, not by a tag (the private repo
has none). The CHANGELOG's highest `## X.Y.0 (` heading is compared with it and
a mismatch prints a WARNING line. `--since REV` overrides it: a version
(`1.7.22`: its `clockd vX.Y.Z:` commit), or any commit or tag.

## What it does with the files

`git diff --name-only <release commit>`: the working tree against the release
commit, so uncommitted edits count and untracked files don't. Each file goes
to every feature row of `docs/features.md` whose Code glob matches (`*` within
a name, `**` any depth, `{a,b}`, a directory path covers what is under it). A
test file (`x_test.go`, `test_x.py`) counts for the row that names the file it
tests, or the rows covering its directory. Files under `docs/`, `publish/`, `design/`, `img/`, `test/` and `*.md`, `*.txt`, `LICENSE` need no
row.

## The output

1. The header: commit count, the release commit and its subject, the versions
   deployed since (from the `clockd vX.Y.Z:` commit subjects).
2. **Always (every release)**: a fixed three lines in the script (`ALWAYS`):
   the face looks right, an alarm sounds, the wake word works.
3. The touched features, grouped by area, in table order: the Manual check
   line, and under it the Browser line (what to look at in the web UI or HA's
   UI); a row with only a Browser line shows it as the item itself.
4. **Coverage gaps**: touched rows whose Unit tests and Smoke are both `-`:
   nothing automatic stands behind them, so the manual line is all there is.
5. **Files no row covers**: add a row to `docs/features.md` (or the glob of an
   existing one). Test files no row names are listed apart; they need no row.

Exit 0 once it printed a list (gaps are information, not a failure); 2 when it
could not: no release commit, a bad `--since`, a malformed table.

## Keeping it honest

- A new feature adds a row to `docs/features.md` before it ships; the script
  then lists its manual line whenever its code changes.
- `main.go` and `web.go` are hubs: they appear in every row whose logic lives
  there, so a change to them touches several features. That is on purpose.
- When a check becomes automatic (a smoke.py check, a TUI golden), put its
  name in the Smoke or Unit tests column and set Manual to `-` if nothing is
  left for a person.
