#!/usr/bin/env python3
"""The settings table of internal/tui/settings_schema.go, from the web UI's
form (index.html): every input and select with its card, label, help, limits
and options. Run it after the web UI's settings change and diff the output:

    python3 tools/tuitest/fields.py --go > /tmp/schema.go

The hand-written parts of the table (what shows only while another setting
is on, units, the few labels the page builds in JavaScript) stay in Go: the
generated file holds labels, limits and options only."""
import html
import re
import sys

path = sys.argv[1] if len(sys.argv) > 1 and not sys.argv[1].startswith("--") else "internal/web/ui/index.html"
src = open(path, encoding="utf-8").read()
lines = src.split("\n")
first = next(i for i, l in enumerate(lines) if '<div class="card"' in l)
last = max(i for i, l in enumerate(lines) if '<div class="card"' in l) + 40
body = "\n".join(lines[first:last])

# limits the page enforces another way: the fade's minutes sit behind an
# on/off switch there (off saves 0)
limfix = {"night.fade_minutes": {"min": "0"}}


def text(s):
    s = re.sub(r"<span class=\"q\".*?</span>", "", s, flags=re.S)  # the "?" help button
    s = re.sub(r'<span class="pill">.*?</span>', "", s, flags=re.S)  # "experimental"
    s = re.sub(r"<[^>]+>", "", s)
    return html.unescape(re.sub(r"\s+", " ", s)).strip()


tok = re.compile(r"<h2>(.*?)</h2>|<select\b([^>]*)>(.*?)</select>|<input\b([^>]*?)>", re.S)
card = ""
rows = []
for m in tok.finditer(body):
    if m.group(1):
        card = text(m.group(1))
        continue
    if m.group(2) is not None:
        ftag, fattrs, inner = "select", m.group(2), m.group(3)
    else:
        ftag, fattrs, inner = "input", m.group(4), ""
    name_m = re.search(r'name="([^"]+)"', fattrs)
    if not name_m:
        continue
    before = body[:m.start()]
    lab = None
    lo = before.rfind("<label")
    if lo >= 0 and "</label>" not in before[lo:]:  # the input sits inside the label
        lab = before[lo:] + body[m.end():body.index("</label>", m.end())]
    label = help_ = ""
    if lab is not None:
        sn = re.search(r'<span class="set-n">(.*?)</span>', lab, flags=re.S)
        sd = re.search(r'<span class="set-d">(.*?)</span>', lab, flags=re.S)
        label = text(sn.group(1)) if sn else text(re.sub(r"<(input|select)\b.*", "", lab, flags=re.S).split(">", 1)[-1])
        help_ = text(sd.group(1)) if sd else ""
    else:
        cands = re.findall(r"<label\b[^>]*>(.*?)</label>", before[-700:], flags=re.S)
        if cands:
            label = text(cands[-1])
            sd = re.search(r'<span class="set-d">(.*?)</span>', cands[-1], flags=re.S)
            help_ = text(sd.group(1)) if sd else ""
        sf = before[-300:].rfind('class="subfield"')
        if sf >= 0:  # "Over <input> minutes"
            div = before.rfind("<div", 0, before.rfind('class="subfield"'))
            words = text(before[div:])
            label = (words + " " + label).strip()
    if not help_:  # the hint line right under the field (before the next one), else its example text
        after = body[m.end():m.end() + 900]
        nxt = re.search(r"<(label|select|input|h2|details)\b|<div (?!class=\"(hint|actions)\")", after)
        seg = after[:nxt.start()] if nxt else after
        hm = re.search(r'<div class="hint"[^>]*>(.*?)</div>', seg, flags=re.S)
        ph = re.search(r'placeholder="([^"]+)"', fattrs)
        if hm and text(hm.group(1)):
            help_ = text(hm.group(1))
        elif ph:
            help_ = html.unescape(ph.group(1))
    name = name_m.group(1)
    typ = re.search(r'type="([^"]+)"', fattrs)
    typ = typ.group(1) if typ else ftag
    kind = {"checkbox": "bool", "number": "num", "range": "num"}.get(typ, "enum" if ftag == "select" else "text")
    lim = {}
    for a in ("min", "max", "step"):
        am = re.search(a + r'="([^"]+)"', fattrs)
        if am:
            lim[a] = am.group(1)
    lim.update(limfix.get(name, {}))
    opts = re.findall(r'<option value="([^"]*)"[^>]*>(.*?)</option>', inner, flags=re.S)
    rows.append((card, name, kind, lim, opts, label.rstrip(" :").strip(), help_))

# labels the page builds in JavaScript, and ones the extractor misreads
fix = {
    "night.schedule": ("Night is", ""),
    "night.display": ("Clock face at night", ""),
    "night.fade_minutes": ("Fade in/out over, minutes", "Change gradually when the night starts and ends (0: off)"),
    "dnd.schedule": ("Do not disturb", "Only by hand, while night mode is on, or between own times"),
    "chime.quiet": ("Quiet hours", "More quietly while night mode is on or between own times"),
    "chime.sound": ("Chime", ""),
    "voice.startup_sound": ("Startup sound", "A short tune when the clock starts (p in the list plays one)"),
    "voice.alarm_sound": ("Timer sound", ""),
    "voice.snooze_minutes": ("Snooze", ""),
    "voice.wake_sensitivity": ("Wake word sensitivity", ""),
    "radio.region": ("Region", ""),
    "radio.reception": ("Reception", ""),
    "time_source": ("Time source", "Where the clock gets the time; None leaves it alone"),
    "ha_api.tls_fingerprint": ("Pinned certificate (SHA-256)", "Only for an https URL with a self-signed certificate; the web page's Save & test fills it in"),
    "display.brightness_min": ("Dimmest, in a dark room", "1-16: how dim the face goes when the light sensor sees a dark room"),
    "night.dark_level": ("Room is dark below %", "Below this light level (% of the sensor's range) the room counts as dark"),
    "voice.mic_gain_db": ("Microphone gain, dB", "Louder or quieter microphone; 0 is the default. Raise it if the wake word is missed from far away"),
    "ntp_interval_minutes": ("NTP interval, minutes", "How often the clock asks the NTP server"),
    "display.ha_lost_hint": ("No Home Assistant warning", "What the face shows when Home Assistant is lost"),
    "weather_entity": ("Home Assistant weather entity", ""),
    "voice.stop_cutoff": ("Stop word threshold", ""),
    "sendspin.delay_ms": ("Extra delay to line up with other speakers, ms", "When this clock plays ahead of other speakers in a group, delay it by this much"),
    "night.sunset_offset": ("Start, minutes after sunset", ""),
    "night.sunrise_offset": ("End, minutes after sunrise", ""),
    "night.start": ("From", "Night from this time; with the sun schedule, the fallback while sunset is not known"),
    "night.end": ("To", "Until this time; with the sun schedule, the fallback for sunrise"),
    "dnd.start": ("From", "Do not disturb from this time"), "dnd.end": ("To", "Until this time (the next day if earlier)"),
    "chime.quiet_start": ("From", ""), "chime.quiet_end": ("To", ""),
    "leds.brightness": ("Brightness, %", ""),
    "chime.volume": ("Chime volume, %", ""),
    "display.scroll_ms": ("Scroll speed, ms per step", ""),
    "sendspin.name": ("Player name", ""),
}

# selects the page fills in JavaScript (the clock's own sounds, profiles): not a
# fixed list of options, so they are not in the table (TUI Plan: W5 gaps)
skip = {"voice.alarm_speech", "voice.alarm_profile"}

if "--go" in sys.argv:
    out = []
    out.append("package tui")
    out.append("\n// The settings as the web UI lists them: generated from index.html by")
    out.append("// tools/tuitest/fields.py --go, then finished by hand (the few fields the")
    out.append("// page hides behind another one live in settings.go). When the page's")
    out.append("// settings change, regenerate and diff; the order is the page's.\n")
    out.append("var settingsCards = []settingsCard{")
    cur = None
    for card, name, kind, lim, opts, label, help_ in [r for r in rows if r[1] not in skip]:
        if card != cur:
            if cur is not None:
                out.append("\t\t},")
                out.append("\t},")
            out.append("\t{")
            out.append(f'\t\tname: "{card}",')
            out.append("\t\tfields: []settingsField{")
            cur = card
        fl, fh = fix.get(name, (label, help_))
        label, help_ = fl, fh or help_  # a fix without help keeps the page's
        label = label.replace(" ?", "").replace("?", "").strip()
        o = "nil"
        if opts:
            o = "[]settingsOption{" + ", ".join('{"%s", "%s"}' % (v, text(l).replace('"', '\\"')) for v, l in opts) + "}"
        out.append('\t\t\t{"%s", "%s", "%s", "%s", "%s", "%s", %s, "%s"},' % (
            name, label, kind, lim.get("min", ""), lim.get("max", ""), lim.get("step", ""), o, help_.replace('"', '\\"')))
    out.append("\t\t},")
    out.append("\t},")
    out.append("}")
    print("\n".join(out))
else:
    for r in rows:
        print("|".join(str(x) for x in r[:3] + (" ".join(f"{k}={v}" for k, v in r[3].items()), "; ".join(f"{v}={text(l)}" for v, l in r[4]), r[5], r[6])))
    print(f"# {len(rows)} fields, {len(set(r[0] for r in rows))} cards", file=sys.stderr)
