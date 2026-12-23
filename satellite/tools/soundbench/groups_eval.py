#!/usr/bin/env python3
"""Sound events: clockd's event rule on recordings, to pick the threshold and
the windows each kind of sound takes. Scores every file once (cached as
<file>.yamnet.npy beside it), then applies the rule clockd uses
(soundevents.go): a group's score in a window is its classes' highest; a group
over THRESH in at least NEED of the last 20 windows (0.5 s hop) is an event,
then that group rests 60 s.

    python3 -I groups_eval.py MODEL FILE...
    python3 -I groups_eval.py --soundd BIN [--soundd BIN] MODEL FILE...

--soundd scores with the clock's own helper instead of the PC's TFLite: the
aarch64 binary runs under qemu-aarch64 as a Cortex-A53, which gives the same
bytes as the clock (Engineering Notes 2026-12-22). Two builds are also compared
window by window. JOBS files at a time (default: the cores less 4), ~60 ms per
window and core; cached as <file>.soundd-<hash of the build and model>.npz.
"""
import sys, os, datetime, hashlib, subprocess
from concurrent.futures import ThreadPoolExecutor
import numpy as np
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import yamnet_eval as y

# keep in step with soundGroups in cmd/clockd/soundevents.go: the classes and
# the windows an event takes
GROUPS = {
    "snoring": [38],
    "water": [364, 447, 438, 443, 444, 446, 368, 365, 366],
    "dog_bark": [69, 70, 73, 72, 71],
    "baby_cry": [20],
    "smoke_or_co_alarm": [393, 394],
    "beeping_appliance": [475, 362],
    "glass_break": [437, 435],
    "knock": [353],
    "doorbell": [349, 350],
}
NEED = {"snoring": 6, "water": 4, "dog_bark": 4, "baby_cry": 4, "smoke_or_co_alarm": 4,
        "beeping_appliance": 3, "glass_break": 2, "knock": 2, "doorbell": 2}


def events(sc, thresh):
    out = []
    for g, cls in GROUPS.items():
        s = (sc[:, cls].max(axis=1) >= thresh).astype(int)
        run = np.convolve(s, np.ones(20, int))[:len(s)]
        rest = -1
        for i in np.nonzero(run >= NEED[g])[0]:
            if i > rest:
                out.append((i / 2, g))
                rest = i + 120
    return out


def soundd_scores(build, model, f):
    """A soundd build's scores for f. The model's output is int8, steps of
    1/256, so a byte per score holds them exactly."""
    h = hashlib.sha256()
    for p in (build, model):
        with open(p, "rb") as b:
            h.update(b.read())
    c = f"{f}.soundd-{h.hexdigest()[:8]}.npz"
    if not os.path.exists(c):
        x = np.clip(np.round(y.wav16k(f) * 32768), -32768, 32767).astype("<i2")
        p = subprocess.run(["qemu-aarch64", "-cpu", "cortex-a53", build, "--min", "0.002", model],
                           input=x.tobytes(), capture_output=True)
        if p.returncode:
            sys.exit(f"{build} on {f}: {p.stderr.decode()[-300:]}")
        lines = p.stdout.decode().splitlines()
        k = np.zeros((len(lines), 521), np.uint8)
        for i, l in enumerate(lines):
            for t in l.split()[1:]:
                cl, v = t.split(":")
                k[i, int(cl)] = round(float(v) * 256)
        np.savez_compressed(c, k=k)
    return np.load(c)["k"] / 256


def report(name, cache):
    hours = sum(len(s) for s in cache.values()) / 2 / 3600
    for th in (0.3, 0.4, 0.5):
        ev = []
        for f, sc in cache.items():
            try:
                t0 = datetime.datetime.strptime(os.path.basename(f)[:15], "%Y%m%d-%H%M%S")
            except ValueError:
                t0 = None
            for t, g in events(sc, th):
                ev.append(((t0 + datetime.timedelta(seconds=t)).strftime("%H:%M:%S") if t0 else f"{t:.0f}s", g))
        print(f"{name}threshold {th}: {len(ev)} events in {hours:.1f} h")
        for t, g in sorted(ev):
            print(f"  {t} {g}")


def compare(a, b):
    """Per group: the windows over 0.4 in each build and in both, and how far
    apart the group's score gets (all windows / those near the threshold)."""
    print(f"{'group':18s} {'a>=0.4':>7s} {'b>=0.4':>7s} {'both':>7s}  max diff, mean diff b-a where a is 0.2-0.6")
    for g, cls in GROUPS.items():
        x = np.concatenate([a[f][:, cls].max(axis=1) for f in a])
        z = np.concatenate([b[f][:, cls].max(axis=1) for f in a])
        near = (x >= 0.2) & (x <= 0.6)
        m = f"{(z - x)[near].mean():+.3f} (n={near.sum()})" if near.any() else "-"
        print(f"{g:18s} {(x >= .4).sum():7d} {(z >= .4).sum():7d} {((x >= .4) & (z >= .4)).sum():7d}  {np.abs(z - x).max():.3f}, {m}")


args = sys.argv[1:]
builds = []
while args[:1] == ["--soundd"]:
    builds.append(args[1])
    del args[:2]
model, files = args[0], args[1:]
if builds:
    res = []
    with ThreadPoolExecutor(int(os.environ.get("JOBS", max(1, os.cpu_count() - 4)))) as ex:
        jobs = [[ex.submit(soundd_scores, b, model, f) for f in files] for b in builds]
        for b, js in zip(builds, jobs):
            res.append({f: j.result() for f, j in zip(files, js)})
            report(os.path.basename(b) + ", ", res[-1])
    if len(res) == 2:
        compare(*res)
    sys.exit()
it, labels = y.load(model)
cache = {}
for f in files:
    c = f + ".yamnet.npy"
    if not os.path.exists(c):
        np.save(c, y.scores(it, y.wav16k(f)))
    cache[f] = np.load(c)
report("", cache)
