#!/usr/bin/env python3
"""Run clocktui in a pty and save the screen as a colour picture (README shots).

    tools/tuitest/tuishot.py [-a ADDR] [-s WxH] [-k KEYS] [-r OLD=NEW ...] -o FILE.webp|.png|.html

Like ptyshot.py, but the screen goes through a real terminal emulator (pyte:
`pip install --user pyte`) so colours stay, then headless Chromium draws it
(DejaVu Sans Mono on a dark background, as a terminal would) and ffmpeg makes
the WebP. KEYS: as ptyshot.py (wait:N, Enter, Tab, ...). -r replaces text on
the screen before drawing (same length, or padded/cut to it): the clock's
name suffix, addresses and network names never reach the picture. The
picture is checked against publish/deny.local's patterns when that file
exists, and nothing is written on a hit.

Needs: pyte; Chromium (CHROME=..., else chromium or google-chrome on PATH);
ffmpeg for .webp (FFMPEG=..., else on PATH).
"""
import argparse
import html
import os
import pty
import re
import fcntl
import select
import shutil
import struct
import subprocess
import sys
import tempfile
import termios
import time

import pyte

SPECIAL = {
    "Enter": b"\r", "Esc": b"\x1b", "Tab": b"\t", "Backtab": b"\x1b[Z",
    "Up": b"\x1b[A", "Down": b"\x1b[B", "Right": b"\x1b[C", "Left": b"\x1b[D",
    "Backspace": b"\x7f",
}
# xterm's 16 colours, named as pyte names them
NAMED = {
    "black": "#1c1c1c", "red": "#e06c75", "green": "#98c379", "brown": "#e5c07b",
    "blue": "#61afef", "magenta": "#c678dd", "cyan": "#56b6c2", "white": "#d0d0d0",
    "brightblack": "#5c6370", "brightred": "#ff7b86", "brightgreen": "#b5e890",
    "brightbrown": "#ffd68a", "brightblue": "#7cc5ff", "brightmagenta": "#de95f0",
    "brightcyan": "#6fd3df", "brightwhite": "#ffffff",
}
BG, FG = "#141414", "#d6d6d6"
CELL_W, CELL_H, FONT = 9.03, 17.46, 15  # DejaVu Sans Mono at 15 px: 0.602 em advance, 1.164 em
# line height (its box-drawing glyphs fill exactly that, so lines join)


def colour(c, default):
    if c in ("default", None):
        return default
    if re.fullmatch(r"[0-9a-fA-F]{6}", c):
        return "#" + c
    return NAMED.get(c, default)


def run(a, w, h):
    here = os.path.dirname(os.path.abspath(__file__))
    cmd = a.cmd or os.path.join(here, "..", "..", "build", "clocktui")
    pid, fd = pty.fork()
    if pid == 0:
        os.environ["TERM"] = "xterm-256color"
        os.environ["COLORTERM"] = "truecolor"
        os.environ.pop("NO_COLOR", None)
        os.execv(cmd, [cmd, "-addr", a.addr] + a.rest)
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", h, w, 0, 0))
    scr = pyte.Screen(w, h)
    st = pyte.ByteStream(scr)

    def pump(seconds):
        end = time.time() + seconds
        while time.time() < end:
            r, _, _ = select.select([fd], [], [], 0.2)
            if r:
                try:
                    data = os.read(fd, 65536)
                except OSError:
                    return
                if not data:
                    return
                # answer the background-colour query, as a dark terminal would
                if b"\x1b]11;?" in data:
                    os.write(fd, b"\x1b]11;rgb:1414/1414/1414\x1b\\")
                st.feed(data)

    pump(2)
    for key in [k for k in a.keys.split(",") if k]:
        if key.startswith("wait:"):
            pump(float(key[5:]))
            continue
        os.write(fd, SPECIAL.get(key) or key.encode())
        pump(0.6)
    pump(0.5)
    try:
        os.write(fd, b"q")
        pump(0.8)
    except OSError:
        pass
    try:
        os.kill(pid, 15)
    except ProcessLookupError:
        pass
    os.waitpid(pid, 0)
    return scr


def scrub(scr, w, h, pairs):
    """Replace text on the screen, cell by cell (attributes kept)."""
    for y in range(h):
        line = "".join(scr.buffer[y][x].data for x in range(w))
        for old, new in pairs:
            new = (new + " " * len(old))[:len(old)]
            i = line.find(old)
            while i >= 0:
                for k, ch in enumerate(new):
                    cell = scr.buffer[y][i + k]
                    scr.buffer[y][i + k] = cell._replace(data=ch)
                line = line[:i] + new + line[i + len(old):]
                i = line.find(old, i + len(new))


def to_html(scr, w, h):
    rows = []
    for y in range(h):
        out = []
        for x in range(w):
            c = scr.buffer[y][x]
            fg, bg = colour(c.fg, FG), colour(c.bg, BG)
            if c.reverse:
                fg, bg = bg, fg
            style = f"color:{fg};background:{bg}" + (";font-weight:bold" if c.bold else "")
            out.append(f'<i style="{style}">{html.escape(c.data or " ")}</i>')
        # every character in its own cell, as a terminal draws it (a glyph
        # from a fallback font, e.g. braille, has another advance)
        rows.append("<div>" + "".join(out) + "</div>")
    pad = 14
    return f"""<!doctype html><meta charset="utf-8"><style>
html,body{{margin:0;background:{BG}}}
#t{{padding:{pad}px;font:{FONT}px/{CELL_H}px "DejaVu Sans Mono",monospace;color:{FG};white-space:pre;
  font-variant-ligatures:none}}
#t div{{height:{CELL_H}px;display:flex}}
#t i{{font-style:normal;display:inline-block;width:{CELL_W}px;overflow:visible;text-align:center}}
</style><div id="t">{"".join(rows)}</div>""", int(w * CELL_W + 2 * pad + 1), int(h * CELL_H + 2 * pad + 1)


def chrome() -> str:
    if os.environ.get("CHROME"):
        return os.environ["CHROME"]
    for n in ("chromium", "chromium-browser", "google-chrome"):
        if shutil.which(n):
            return shutil.which(n)
    sys.exit("no Chromium found (set CHROME)")
    return ""


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("-a", "--addr", default="http://127.0.0.1:18080")
    ap.add_argument("-s", "--size", default="110x32")
    ap.add_argument("-k", "--keys", default="")
    ap.add_argument("-r", "--replace", action="append", default=[], help="OLD=NEW on the screen")
    ap.add_argument("-o", "--out", required=True)
    ap.add_argument("--cmd", default=None, help="the binary (default: ../../build/clocktui)")
    ap.add_argument("rest", nargs="*", help="more clocktui arguments")
    a = ap.parse_args()
    w, h = (int(v) for v in a.size.lower().split("x"))
    scr = run(a, w, h)
    scrub(scr, w, h, [tuple(p.split("=", 1)) for p in a.replace])
    page, pw, ph = to_html(scr, w, h)

    text = "\n".join("".join(scr.buffer[y][x].data for x in range(w)) for y in range(h))
    deny = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "..", "publish", "deny.local")
    if os.path.exists(deny):
        for pat in open(deny):
            pat = pat.strip()
            if pat and not pat.startswith("#") and re.search(pat, text, re.I):
                sys.exit(f"private value on the screen (deny.local: {pat}): nothing written; add -r")
    if re.search(r"\b10\.0\.0\.\d+", text):
        sys.exit("a 10.0.0.x address on the screen: nothing written; add -r")

    if a.out.endswith(".html"):
        open(a.out, "w").write(page)
        return 0
    with tempfile.TemporaryDirectory() as d:
        src, png = os.path.join(d, "s.html"), os.path.join(d, "s.png")
        open(src, "w").write(page)
        subprocess.run([chrome(), "--headless=new", "--no-sandbox", "--disable-gpu", "--hide-scrollbars",
                        f"--window-size={pw},{ph}", f"--screenshot={png}", "file://" + src],
                       check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        if a.out.endswith(".png"):
            shutil.copyfile(png, a.out)
        else:
            ff = os.environ.get("FFMPEG") or shutil.which("ffmpeg") or "ffmpeg"
            subprocess.run([ff, "-loglevel", "error", "-y", "-i", png, "-c:v", "libwebp", "-lossless", "0",
                            "-quality", "90", a.out], check=True)
    print(f"{a.out}: {w}x{h} cells, {pw}x{ph} px")
    return 0


if __name__ == "__main__":
    sys.exit(main())
