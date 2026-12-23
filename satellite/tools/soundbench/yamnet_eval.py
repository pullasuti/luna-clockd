#!/usr/bin/env python3
"""Sound-events spike (TODO "Sound events"): how well YAMNet (Apache-2.0,
AudioSet's 521 classes) tells the household sounds we care about, on labelled
clips (ESC-50, test use only: CC BY-NC) and how often it raises them on real
room audio (test/fa/rec: 6 h of an evening's detector input on clock #3).

    python3 -I yamnet_eval.py MODEL clips DIR      # labelled: CLASS--file.wav
    python3 -I yamnet_eval.py MODEL room FILE...   # false alarms per hour

Needs numpy, scipy and ai-edge-litert (a venv; nothing on the clock uses this).
The model is the TFLite "yamnet/classification" (waveform in, 16 kHz, 15600
samples = 0.975 s; 521 scores out); windows hop 0.5 s.
"""
import sys, os, zipfile, wave
import numpy as np
from scipy.signal import resample_poly
from ai_edge_litert.interpreter import Interpreter

# what each ESC-50 category should raise (YAMNet display names)
WANT = {
    "snoring": ["Snoring"],
    "pouring_water": ["Pour", "Water", "Water tap, faucet", "Liquid", "Trickle, dribble", "Fill (with liquid)"],
    "water_drops": ["Drip", "Water", "Liquid"],
    "toilet_flush": ["Toilet flush", "Water", "Liquid"],
    "crying_baby": ["Baby cry, infant cry", "Crying, sobbing"],
    "dog": ["Dog", "Bark", "Bow-wow", "Animal", "Domestic animals, pets"],
    "glass_breaking": ["Glass", "Shatter", "Chink, clink"],
    "door_wood_knock": ["Knock", "Door", "Tap", "Wood"],
    "clock_alarm": ["Alarm clock", "Alarm", "Beep, bleep", "Ringtone"],
    "breathing": ["Breathing", "Snoring", "Gasp", "Pant"],
}
# the sounds an automation would act on, for the room (false alarm) count
EVENTS = ["Snoring", "Water tap, faucet", "Toilet flush", "Baby cry, infant cry", "Bark",
          "Glass", "Shatter", "Smoke detector, smoke alarm", "Knock", "Doorbell", "Alarm clock"]


def load(model):
    labels = zipfile.ZipFile(model).read("yamnet_label_list.txt").decode().split("\n")
    labels = [l for l in labels if l]
    it = Interpreter(model_path=model)
    it.allocate_tensors()
    return it, labels


def wav16k(path):
    with wave.open(path) as w:
        n, rate, ch, sw = w.getnframes(), w.getframerate(), w.getnchannels(), w.getsampwidth()
        x = np.frombuffer(w.readframes(n), dtype={2: np.int16, 4: np.int32}[sw]).astype(np.float32)
        x /= 32768.0 if sw == 2 else 2147483648.0
    if ch > 1:
        x = x.reshape(-1, ch).mean(axis=1)
    if rate != 16000:
        g = np.gcd(rate, 16000)
        x = resample_poly(x, 16000 // g, rate // g).astype(np.float32)
    return x


def scores(it, x, hop=8000, win=15600):
    inp, out = it.get_input_details()[0]["index"], it.get_output_details()[0]["index"]
    res = []
    for s in range(0, max(1, len(x) - win + 1), hop):
        seg = x[s:s + win]
        if len(seg) < win:
            seg = np.pad(seg, (0, win - len(seg)))
        it.set_tensor(inp, seg.astype(np.float32))
        it.invoke()
        res.append(it.get_tensor(out).reshape(-1).copy())
    return np.array(res)


def clips(it, labels, d):
    idx = {l: i for i, l in enumerate(labels)}
    by = {}
    for f in sorted(os.listdir(d)):
        if "--" not in f:
            continue
        cat = f.split("--")[0]
        sc = scores(it, wav16k(os.path.join(d, f))).max(axis=0)  # the clip's peak per class
        want = [idx[w] for w in WANT.get(cat, []) if w in idx]
        best = max(sc[want]) if want else 0
        top = np.argsort(sc)[::-1][:3]
        hit = any(t in want for t in top)
        by.setdefault(cat, []).append((hit, best, [labels[t] for t in top]))
    for cat, rs in by.items():
        h = sum(r[0] for r in rs)
        print(f"{cat:16s} top-3 hit {h}/{len(rs)}  wanted-class peak {np.median([r[1] for r in rs]):.2f} (median)  e.g. {rs[0][2]}")


def room(it, labels, files):
    idx = {l: i for i, l in enumerate(labels)}
    ev = [idx[e] for e in EVENTS]
    secs, hits = 0.0, {e: [0, 0] for e in EVENTS}
    for f in files:
        x = wav16k(f)
        secs += len(x) / 16000
        sc = scores(it, x)
        for e, i in zip(EVENTS, ev):
            hits[e][0] += int((sc[:, i] >= 0.3).sum())
            hits[e][1] += int((sc[:, i] >= 0.5).sum())
        print(f"  {os.path.basename(f)}: {len(x) / 16000 / 60:.0f} min", file=sys.stderr)
    h = secs / 3600
    print(f"room audio: {h:.1f} h, windows every 0.5 s; windows over 0.3 / 0.5 per hour:")
    for e in EVENTS:
        print(f"  {e:30s} {hits[e][0] / h:7.1f} / {hits[e][1] / h:7.1f}")


if __name__ == "__main__":
    it, labels = load(sys.argv[1])
    if sys.argv[2] == "clips":
        clips(it, labels, sys.argv[3])
    else:
        room(it, labels, sys.argv[3:])
