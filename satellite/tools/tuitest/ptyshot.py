#!/usr/bin/env python3
"""Run clocktui in a pty, send keys, and print the screen as plain text.

    tools/tuitest/ptyshot.py [-a ADDR] [-s WxH] [-k KEYS] [-o FILE] [-- more clocktui args]

KEYS is a comma list sent in order; each key is followed by a short pause:
    wait:N   sleep N seconds (fractions ok)
    Enter Esc Tab Backtab Up Down Left Right Backspace Ctrl-C Ctrl-L
    anything else: those characters ("?", "q", "ab")

The script emulates the few sequences clocktui writes (cursor moves, erase
line, clear screen; attributes and modes are dropped) and prints the last
screen the way a dumb terminal shows it. q is sent at the end if clocktui
still runs. Exit status: clocktui's.

Examples:
  tools/tuitest/ptyshot.py -a http://127.0.0.1:18080 -s 80x24
  tools/tuitest/ptyshot.py -k 'wait:3,?,wait:1' -o help.txt
"""
import argparse
import fcntl
import os
import pty
import re
import select
import struct
import sys
import termios
import time

SPECIAL = {
    "Enter": b"\r", "Esc": b"\x1b", "Tab": b"\t", "Backtab": b"\x1b[Z",
    "Up": b"\x1b[A", "Down": b"\x1b[B", "Right": b"\x1b[C", "Left": b"\x1b[D",
    "Backspace": b"\x7f", "Ctrl-C": b"\x03", "Ctrl-L": b"\x0c",
}
CSI_FINAL = re.compile(rb"[\x40-\x7e]")


class Screen:
    """A text grid under the sequences clocktui emits. Attributes are kept
    far enough to show a dim segment as a faint mark, so lit and unlit
    segments tell apart in the picture (a dumb terminal drops them)."""

    def __init__(self, w, h):
        self.w, self.h = w, h
        self.cells = [[" "] * w for _ in range(h)]
        self.attrs = [[0] * w for _ in range(h)]
        self.x = self.y = 0
        self.attr = 0

    def text(self):
        rows = []
        for y in range(self.h):
            row = []
            for x in range(self.w):
                ch = self.cells[y][x]
                if self.attrs[y][x] & 2:  # dim: faint in the picture too
                    ch = {"_": "·", "|": ":"}.get(ch, ch)
                row.append(ch)
            rows.append("".join(row).rstrip())
        return "\n".join(rows) + "\n"

    def put(self, ch):
        if 0 <= self.y < self.h and 0 <= self.x < self.w:
            self.cells[self.y][self.x] = ch
            self.attrs[self.y][self.x] = self.attr
        self.x += 1  # no autowrap (?7l)

    def feed(self, data):
        """Consume complete sequences from data; return what was used."""
        i, n = 0, len(data)
        while i < n:
            b = data[i]
            if b == 0x1B:
                if i + 1 >= n:
                    break
                if data[i + 1] == ord("["):
                    m = CSI_FINAL.search(data, i + 2)
                    if not m:
                        break  # incomplete
                    self.csi(data[i + 2:m.start()].decode("ascii", "replace"), chr(data[m.start()]))
                    i = m.start() + 1
                elif data[i + 1] == ord("]"):
                    j = data.find(b"\x07", i)
                    if j < 0:
                        break
                    i = j + 1  # the window title: dropped
                else:
                    i += 2
                continue
            if b == 0x0A:
                self.y += 1
            elif b == 0x0D or b < 0x20 or b == 0x7F:
                pass
            elif b < 0x80:
                self.put(chr(b))
            else:
                ln = 4 if b >= 0xF0 else 3 if b >= 0xE0 else 2 if b >= 0xC0 else 1
                if i + ln > n:
                    break  # the rest of the character comes with the next read
                self.put(data[i:i + ln].decode("utf-8", "replace"))
                i += ln - 1
            i += 1
        return i

    def csi(self, params, final):
        nums = [int(p) if p.isdigit() else 0 for p in params.split(";")] or [0]
        p1 = nums[0] or 1
        p2 = (nums[1] if len(nums) > 1 else 0) or 1
        if final in "Hf":
            self.y, self.x = p1 - 1, p2 - 1
        elif final == "J" and p1 == 2:
            self.cells = [[" "] * self.w for _ in range(self.h)]
            self.attrs = [[0] * self.w for _ in range(self.h)]
        elif final == "K" and 0 <= self.y < self.h:
            row = self.cells[self.y]
            for x in range(max(0, self.x), self.w):
                row[x] = " "
                self.attrs[self.y][x] = 0
        elif final == "A":
            self.y = max(0, self.y - p1)
        elif final == "B":
            self.y += p1
        elif final == "C":
            self.x += p1
        elif final == "D":
            self.x = max(0, self.x - p1)
        elif final == "G":
            self.x = p1 - 1
        elif final == "m":
            self.attr = 0
            for p in params.split(";"):
                if p == "1":
                    self.attr |= 1
                elif p == "2":
                    self.attr |= 2
                elif p == "7":
                    self.attr |= 4
        # h/l (modes): dropped for the text picture


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("-a", "--addr", default="http://127.0.0.1:18080")
    ap.add_argument("-s", "--size", default="80x24")
    ap.add_argument("-k", "--keys", default="")
    ap.add_argument("-o", "--out", default="-")
    ap.add_argument("--cmd", default=None, help="the binary (default: ../../build/clocktui)")
    ap.add_argument("rest", nargs="*", help="more clocktui arguments")
    a = ap.parse_args()
    w, h = (int(v) for v in a.size.lower().split("x"))
    here = os.path.dirname(os.path.abspath(__file__))
    cmd = a.cmd or os.path.join(here, "..", "..", "build", "clocktui")

    pid, fd = pty.fork()
    if pid == 0:
        os.environ["TERM"] = "xterm-256color"
        os.environ.pop("NO_COLOR", None)
        os.execv(cmd, [cmd, "-addr", a.addr] + a.rest)
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", h, w, 0, 0))
    scr = Screen(w, h)
    state = {"pending": b"", "status": None, "closed": False}

    def pump(seconds):
        end = time.time() + seconds
        while not state["closed"]:
            left = end - time.time()
            if left <= 0 and not state["pending"]:
                return
            r, _, _ = select.select([fd], [], [], max(0, min(left, 0.2)))
            if not r:
                continue
            try:
                data = os.read(fd, 65536)
            except OSError:
                data = b""
            if data:
                state["pending"] += data
                used = scr.feed(state["pending"])
                state["pending"] = state["pending"][used:]
            else:
                close()
                return

    def close():
        if not state["closed"]:
            state["closed"] = True
            try:
                os.close(fd)
            except OSError:
                pass

    def exited():
        if state["status"] is None:
            wp, st = os.waitpid(pid, os.WNOHANG)
            if wp == pid:
                state["status"] = st
                pump(0.3)  # the last frame
        return state["status"] is not None

    pump(1.5)
    for key in [k for k in a.keys.split(",") if k]:
        if key.startswith("wait:"):
            pump(float(key[5:]))
            continue
        if exited():
            break
        os.write(fd, SPECIAL.get(key) or key.encode())
        pump(0.6)
    pump(0.5)
    if not exited():
        try:
            os.write(fd, b"q")
            pump(1.0)
        except OSError:
            pass
    if not exited():
        os.kill(pid, 15)
        _, state["status"] = os.waitpid(pid, 0)
    close()
    text = scr.text()
    if a.out == "-":
        sys.stdout.write(text)
    else:
        with open(a.out, "w") as f:
            f.write(text)
    code = os.waitstatus_to_exitcode(state["status"])
    return 128 - code if code < 0 else code


if __name__ == "__main__":
    sys.exit(main())
