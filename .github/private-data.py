#!/usr/bin/env python3
"""private-data.py - looks for private data in what a pull request adds.

    python3 .github/private-data.py [BASE]    what this branch adds to BASE (default: origin/master)
    python3 .github/private-data.py --test    the rules, tried on made-up examples

It reads the new lines, the names of new files and the commit messages, commit by commit: what a later
commit takes out again would still be public. It knows what a clock's log, settings and dumps have in
them: MAC addresses, addresses of a home network, keys, tokens, Wi-Fi passwords, e-mail addresses,
recordings, firmware. What BASE already has is not reported, and a value it finds is never printed.

In tests and examples use 02:00:00:00:00:01, 192.0.2.x and someone@example.org.

It can't read pictures: it names them, for somebody to look at. Exit 0: nothing found, 1: something
found, 2: the check could not run. Python 3 standard library only.
"""

import base64
import re
import subprocess
import sys

MAX_SIZE = 1 << 20
EMPTY_TREE = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

RULES = (
    ("MAC address", re.compile(r"(?<![0-9A-Fa-f:-])(?:[0-9A-Fa-f]{2}[:-]){5}[0-9A-Fa-f]{2}(?![0-9A-Fa-f:-])")),
    ("address in a home network", re.compile(
        r"(?<![\d.])(?:10(?:\.\d{1,3}){3}|192\.168(?:\.\d{1,3}){2}|172\.(?:1[6-9]|2\d|3[01])(?:\.\d{1,3}){2})(?!\.?\d)")),
    ("private key", re.compile(r"BEGIN [A-Z ]*PRIVATE KEY")),
    ("token", re.compile(r"eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]+|gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{40,}|"
                         r"(?i:token\W{1,4}[0-9a-f]{40}\b)")),
    ("32-byte key (the clock's encryption key looks like this)", re.compile(r"(?<![A-Za-z0-9+/=])[A-Za-z0-9+/]{43}=(?![A-Za-z0-9+/=])")),
    ("Wi-Fi password", re.compile(r"(?i)\bpsk\s*=\s*\"?[^\s\"<>%$\\{}]{8,}")),
    ("e-mail address", re.compile(r"[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}\b")),
)
# Made up, or a whole network: fine anywhere.
FINE = re.compile(r"(?i)^(?:02(?:[:-]00){4}[:-][0-9a-f]{2}|(?:00[:-]){5}00|(?:ff[:-]){5}ff|00:11:22:33:44:55|aa:bb:cc:dd:ee:ff|"
                  r"10\.0\.0\.0|172\.16\.0\.0|192\.168\.0\.0|.*@(?:.+\.)?example\.(?:org|com|net)|.*@users\.noreply\.github\.com)$")
# Whole files other people wrote: licence texts, public certificates, checksums of the Go modules.
OTHERS = re.compile(r"^satellite/(?:licenses/|THIRD_PARTY_LICENSES$|internal/certs/cacert\.pem$|go\.sum$)")
NAMES = re.compile(r"(?i)(?:^|/)(?:api\.key|ha_token|authorized_keys|wpa_supplicant\.conf|(?:state|sessions|alarms)\.json|"
                   r"(?:AGENTS|CLAUDE)[^/]*\.md|[^/]*\.(?:wav|raw|bin|img|pcap|key|token|pem|p12|env))$")


class Failed(Exception):
    """The check could not run: never to be read as "nothing found"."""


def git(*args, ok=(0,)):
    r = subprocess.run(["git", "-c", "core.quotepath=off", *args], capture_output=True)
    if r.returncode not in ok:
        raise Failed("git %s: %s" % (args[0], r.stderr.decode("utf-8", "replace").strip()[:300]))
    return r


def out(*args):
    return git(*args).stdout.decode("utf-8", "replace").strip()


def find(text):
    """(kind, value) of everything in the text that looks private."""
    return [(kind, m.group()) for kind, r in RULES for m in r.finditer(text) if not FINE.match(m.group())]


class Check:
    def __init__(self, base):
        self.base, self.found, self.look, self.lines, self.known = base, [], [], 0, {}

    def is_known(self, kind, value):
        """The value is in BASE already, so it is public. A key's first line is the same for every key."""
        if kind == "private key":
            return False
        if value not in self.known:
            self.known[value] = git("grep", "-qF", "-e", value, self.base, "--", ":/", ok=(0, 1)).returncode == 0
        return self.known[value]

    def text(self, text, where):
        for kind in dict.fromkeys(k for k, v in find(text) if not self.is_known(k, v)):
            self.found.append("%s: %s" % (where, kind))

    def commit(self, sha):
        parents = out("rev-list", "--parents", "-n", "1", sha).split()[1:]
        for n, line in enumerate(out("show", "-s", "--format=%B", sha).split("\n"), 1):
            self.text(line, "%s message, line %d" % (sha[:9], n))
        raw = git("diff-tree", "-r", "-z", "--raw", "--no-abbrev", "--no-renames", parents[0] if parents else EMPTY_TREE, sha).stdout.split(b"\0")
        for head, name in zip(raw[::2], raw[1::2]):
            _, mode, _, blob, status = head.decode().split()
            if status == "D" or not mode.startswith("100"):
                continue
            path = name.decode("utf-8", "replace")
            old = [git("cat-file", "blob", "%s:%s" % (p, path), ok=(0, 128)) for p in parents]
            old = [o.stdout for o in old if o.returncode == 0]
            self.file(sha[:9] + " " + path, path, git("cat-file", "blob", blob).stdout, old)

    def file(self, where, path, data, old):
        if not old:
            self.text(path, where + " (its name)")
            if NAMES.search(path):
                self.found.append("%s: a file that stays out of the repository" % where)
        if data in old:
            return
        if len(data) > MAX_SIZE:
            self.found.append("%s: over 1 MB" % where)
        if b"\0" in data:
            self.look.append(where)
            return
        if OTHERS.match(path):
            return
        before = {l for o in old for l in o.split(b"\n")}
        for n, line in enumerate(data.split(b"\n"), 1):
            if line not in before:
                self.lines += 1
                self.text(line.decode("utf-8", "replace"), "%s:%d" % (where, n))


def test():
    """Examples that must be found, and ones that must pass. Put together here, so that no file has them."""
    j = "".join
    bad = {
        "MAC address": [":".join(["a4", "c1", "38", "5e", "7f", "09"]), "mac=" + "-".join(["A4", "C1", "38", "5E", "7F", "09"])],
        "address in a home network": [".".join(["192", "168", "7", "20"]), "http://" + ".".join(["10", "1", "2", "3"]) + ":8123/", ".".join(["172", "31", "0", "9"])],
        "private key": [j(["-----BEGIN OPENSSH ", "PRIVATE KEY-----"])],
        "token": ["ghp_" + "a1B2" * 9, "github_pat_" + "a1B2_" * 9, "eyJhbGciOiJIUzI1NiJ9" + ".eyJpc3MiOiJ4In0.x", "token: " + "0123456789" * 4],
        "32-byte key (the clock's encryption key looks like this)": [base64.b64encode(bytes(range(32))).decode()],
        "Wi-Fi password": ["psk=" + '"hunter2hunter2"'],
        "e-mail address": ["ask me" + "@" + "mail.example.co.uk"],
    }
    fine = ["02:00:00:00:00:01", "00:00:00:00:00:00", "192.0.2.7", "172.15.0.1", "1.10.0.0.1", "10.0.0.0/8", "a:b:c:d:e:f", "sha256 " + "ab" * 32,
            "commit " + "0123456789" * 4, "psk=<password>", 'psk="%s"', "someone@example.org", "user@host", "2026-12-26 10:20:30"]
    wrong = ["not found: %s" % kind for kind, r in RULES for t in bad[kind] if [k for k, _ in find(t)] != [kind]]
    wrong += ["found in a fine text: %s" % t for t in fine if find(t)]
    wrong += ["file name: %s" % n for n in ("satellite/api.key", "x/a.wav", "CLAUDE.md", "state.json") if not NAMES.search(n)]
    wrong += ["file name: %s" % n for n in ("satellite/tools/uimock/config.json", "docs/key.md", "a.go") if NAMES.search(n)]
    print("\n".join(wrong) if wrong else "the rules work: %d examples" % (sum(map(len, bad.values())) + len(fine) + 7))
    return 1 if wrong else 0


def main(args):
    if args == ["--test"]:
        return test()
    if len(args) > 1 or args and args[0].startswith("-"):
        print(__doc__.split("\n\n")[1])
        return 2
    try:
        base = out("rev-parse", "--verify", (args[0] if args else "origin/master") + "^{commit}")
        commits = out("rev-list", "--reverse", base + "..HEAD").split()
        check = Check(base)
        for sha in commits:
            check.commit(sha)
    except (Failed, OSError) as e:
        print("the check could not run: %s" % e, file=sys.stderr)
        return 2
    print("%d commit(s), %d new line(s) read" % (len(commits), check.lines))
    for where in check.look:
        print("not text, please look at it yourself: " + where)
    if not check.found:
        print("nothing private found")
        return 0
    print("\n%d place(s) that look private:\n  %s" % (len(check.found), "\n  ".join(check.found)))
    print("""
If it is real, it is public in your branch already: change that password, key or token first. Then take
it out of the commit that added it (git commit --amend, or git rebase -i) and push with --force: one more
commit that removes it would leave it in the history. If the check is wrong, say so in the pull request.""")
    return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
