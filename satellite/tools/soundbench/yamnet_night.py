#!/usr/bin/env python3
"""Sound-events spike: what YAMNet hears in a night recording (farec.py
chunks named YYYYMMDD-HHMMSS.wav). Prints the sustained events (a class over
THRESH in at least 6 of the last 20 windows, 0.5 s hop = 10 s, at most one
per class a minute) with their clock time, and the classes that top the
windows most often over the night.

    python3 -I yamnet_night.py MODEL [--thresh 0.5] FILE...
"""
import sys, os, datetime, collections
import numpy as np
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import yamnet_eval as y

args = sys.argv[1:]
thresh = 0.5
if "--thresh" in args:
    i = args.index("--thresh"); thresh = float(args[i + 1]); del args[i:i + 2]
it, labels = y.load(args[0])
quiet = {"Silence", "Inside, small room", "White noise", "Static", "Noise", "Hum", "Mains hum"}
top = collections.Counter()
events = []
hours = 0
for f in args[1:]:
    t0 = datetime.datetime.strptime(os.path.basename(f)[:15], "%Y%m%d-%H%M%S")
    x = y.wav16k(f); hours += len(x) / 16000 / 3600
    sc = y.scores(it, x)
    for row in sc:
        b = int(row.argmax())
        if row[b] >= 0.3:
            top[labels[b]] += 1
    over = sc >= thresh
    last = {}
    for c in np.nonzero(over.sum(axis=0))[0]:
        name = labels[c]
        if name in quiet or name in ("Speech",):
            continue
        s = over[:, c].astype(int)
        run = np.convolve(s, np.ones(20, int))[:len(s)]
        for i in np.nonzero(run >= 6)[0]:
            if i - last.get(c, -1e9) >= 120:
                last[c] = i
                events.append((t0 + datetime.timedelta(seconds=i / 2), name, float(sc[max(0, i - 19):i + 1, c].max())))
    print(f"  {os.path.basename(f)}", file=sys.stderr)
print(f"{hours:.1f} h; sustained events (>= {thresh} in 6 of 20 windows):")
for t, n, p in sorted(events):
    print(f"  {t:%H:%M:%S}  {n:30s} peak {p:.2f}")
print("windows topped (score >= 0.3) by class, most common:")
for n, c in top.most_common(15):
    print(f"  {n:30s} {c / 2 / 60:6.1f} min")
