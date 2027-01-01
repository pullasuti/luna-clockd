#!/usr/bin/env python3
"""A mock clockd for browser checks of the web UI.

Serves index.html and answers the API the way a Lenovo clock, the Smart Clock
with Alexa ("alexa") or the Echo Dot 2 ("halo") would, so the page can be checked without a device. Nothing here is
clockd's code: the status keys
are copied from webui.go (Status; the Dot's from cmd/clockd parts.go too: no USB
socket, no night light, no proximity, no thermal zone, "without" naming them),
config.json is config.Defaults() (a test in internal/config keeps it current), and
the ring's frames are a rough imitation of ring.go's shapes (enough to see the
picture move).

    uimock.py [PORT [clock|alexa|dot [PATH/TO/index.html [LOGFILE]]]]

Without arguments: the clock, with this checkout's page, on http://localhost:8791/,
no log. The page is read from the file for every request: edit it, then reload.

The log gets one line per API call the page makes that is not a plain GET of
the status or the login poll (config saves with their leds, actions), so a
check can read what the page posted. The page needs no login: every answer
is 200, unless UIMOCK_LOGIN is "welcome" or "login" (the login page for a new
device / a known one: /api/auth/me is refused). The pages are served as
clockd serves them (web.Device): the device's words in place of the [[...]]
placeholders, for the kind given. ``/setup.html`` is the setup page; its API
answers a waiting button (UIMOCK_SETUP=confirmed skips that).

The Dot's front page hero: UIMOCK_STATE picks the state the
status and the ring show at start, and ``GET /__mock?state=<name>`` changes it
while the page runs (both logged): ready (chips and an exchange as the mockup
had them), bare (nothing extra), timer (a running timer), listening, thinking,
speaking, playing, paused, muted, muted-hw (the button on top), lost (no Home
Assistant), setup (the hotspot), rescue, ringing (a timer), alarm (an alarm),
volume (the volume cue, steady, at the mock's volume). The remote's actions
are answered as the Dot would: volume_up / volume_down step the volume, mute
toggles the mute switch, action_button starts or stops a turn or stops what
plays, stop_playing stops it. Every volume change (volume_up, volume_down, the
slider's volume) shows the volume cue on the ring for 1.5 s, as clockd does;
led_preview 12 previews it.
"""
import json
import math
import os
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlparse, parse_qs

HERE = os.path.dirname(os.path.abspath(__file__))
_args = dict(enumerate(sys.argv[1:]))
PORT, KIND, LOG = int(_args.get(0, 8791)), _args.get(1, "clock"), _args.get(3)
# the Smart Clock with Alexa answers as the clock does, except its name, its face (the LED bar, the
# mute symbol) and what it lacks. UIMOCK_FACE=all shows every light.
ALEXA = KIND == "alexa"
if ALEXA:
    KIND = "clock"
HTML = _args.get(2, os.path.join(HERE, "..", "..", "internal", "web", "ui", "index.html"))
PAGE_PATH = HTML


# the device's words for the [[...]] placeholders: cmd/clockd names.go (deviceProduct)
WORDS = {
    "clock": dict(board="luna", product="Lenovo Smart Clock", model="Lenovo Smart Clock Essential", vendor="Lenovo or Google",
                  noun="clock", Noun="Clock", speaker="Clock speaker", hotspot="LenovoClock"),
    "dot": dict(board="halo", product="Echo Dot", model="Echo Dot 2", vendor="Amazon",
                noun="speaker", Noun="Speaker", speaker="Speaker", hotspot="EchoDot"),
}[KIND]
if ALEXA:
    WORDS.update(board="iris", model="Lenovo Smart Clock (Alexa)", vendor="Lenovo or Amazon")
LOGIN = os.environ.get("UIMOCK_LOGIN", "")  # "", "welcome" or "login"
# the state the status and the ring show (the Dot's front page hero): at start from UIMOCK_STATE, then
# GET /__mock?state=<name>. The ring's state per page state (None: idle).
STATES = {
    "ready": None, "bare": None, "timer": None, "ringing": "ringing", "alarm": "ringing",
    "listening": "listening", "thinking": "thinking", "speaking": "speaking", "playing": None, "paused": None,
    "muted": "muted", "muted-hw": "muted", "lost": "lost", "setup": "setup", "rescue": "error", "volume": "volume",
}
# the page states the ring shows over the volume cue (ring.go's order: what asks for a look stays)
OVER_VOLUME = {"ringing", "error", "setup", "lost", "muted"}
VOLUME_FOR = 1.5  # the volume cue's window after the last change (ringVolumeFor)


def page(name="index.html"):
    """A page as clockd serves it (web.Device.page): the device's words in place of the placeholders."""
    b = open(os.path.join(os.path.dirname(PAGE_PATH), name), "rb").read().decode("utf-8")
    for k, v in WORDS.items():
        b = b.replace("[[" + k + "]]", v)
    return b.encode("utf-8")
CONFIG = json.load(open(os.path.join(HERE, "config.json")))
LOCK = threading.Lock()
STATE = {"config": CONFIG, "preview": None, "until": 0.0, "frames": 26, "calls": [], "volume": 0.5, "mic_muted": False,
         "playing": {}, "state": os.environ.get("UIMOCK_STATE", "ready"), "volume_until": 0.0}


def log(line):
    with LOCK:
        STATE["calls"].append(line)
        if LOG:
            with open(LOG, "a") as f:
                f.write(line + "\n")


# ---- the ring's frames: an imitation of ring.go (0-255 per channel, after the shares) ----
def pulse(t):
    w = 0.5 - 0.5 * math.cos(2 * math.pi * t / 2)
    return 0.03 + 0.97 * w * w


def hash01(i):
    x = (i * 2654435761) & 0xFFFFFFFF
    x = ((x ^ (x >> 15)) * 2246822519) & 0xFFFFFFFF
    x = x ^ (x >> 13)
    return x / 4294967295


def noise(x):
    i = math.floor(x)
    f = x - i
    f = f * f * (3 - 2 * f)
    a, b = hash01(i), hash01(i + 1)
    return a + (b - a) * f


def voice(t):
    v = 0.65 * noise(t * 5.3) + 0.35 * noise(t * 11.7 + 17)
    v = max(0, min(1, (v - 0.2) / 0.6))
    return v * 0.15 if noise(t * 0.9 + 3) < 0.3 else v


def ring_gauge(x, c, share=0.5, top=0, minimum=0.2):
    """The volume cue (ringGauge): an arc of x times twelve segments from the top clockwise, the front
    segment at a fractional level; at 0 the first segment stays at the minimum (one dim segment)."""
    front = max(0, min(x, 1)) * 12
    out = []
    for i in range(12):
        level = min(max(front - ((i - top) % 12), 0), 1)
        out.append([int(math.floor(v * share * level + 0.5)) for v in c])  # rounded, as the ring's bytes
    out[top] = [int(math.floor(v * share * max(min(max(front, 0), 1), minimum) + 0.5)) for v in c]
    return out


def ring_frame(now):
    """The twelve segments for the state the ring shows (preview or idle), in the settings'
    colours (leds.* of the saved config; the default colour where a key is missing), a rough
    imitation of ring.go's shapes and shares (enough to see the picture move and change colour).
    A preview shows a state even if hidden_states switches it off (as clockd does: it was asked for)."""
    previewing = now < STATE["until"]
    page = STATE["state"] if STATE["state"] in STATES else "ready"
    under = STATES.get(page)
    # the volume cue: after a volume change for VOLUME_FOR, or the "volume" page state (steady, at the
    # mock's volume); what asks for a look stays over it (OVER_VOLUME), a preview over everything
    volume_level = None
    if not previewing:
        if page == "volume":
            volume_level = STATE["volume"]
        elif now < STATE["volume_until"] and under not in OVER_VOLUME:
            volume_level = STATE["volume"]
    if volume_level is not None:
        st = "volume"
    elif previewing:
        st = STATE["preview"]
    else:
        st = under
    t0 = STATE["until"] - 3 if previewing else 0  # a preview's phase starts with the preview; a state's with the clock
    leds = STATE["config"].get("leds", {})
    style = leds.get("speak_style", "steps")
    out = [[0, 0, 0]] * 12
    t = now % 2  # seconds in the breathing's 2 s period (the shapes' time, as clockd's)

    def rgb(key, default="#000000"):
        # a config colour as clockd's ring shows it: "#rrggbb", classic (the first of the four: blue),
        # classic_dim (20 % of it), "" (off); a value that is none of these is dark
        v = leds.get(key, default) if leds.get(key, default) != "" else default
        if v in ("classic", "classic_dim"):
            return [0, 0, 51 if v == "classic_dim" else 255]
        try:
            n = int(str(v).lstrip("#"), 16)
            return [n >> 16 & 255, n >> 8 & 255, n & 255]
        except ValueError:
            return [0, 0, 0]

    def one(c, level):
        return [[int(v * level) for v in c]] * 12

    if st == "listening":
        out = one(rgb("listening", "#ffffff"), 0.35 * pulse(t))
    elif st == "thinking":
        head = t / 2 * 12
        c = rgb("thinking", "#ffffff")
        out = []
        for i in range(12):
            d = (head - i) % 12
            v = 0.06 + 0.94 * ((1 - d / 3.5) ** 2 if d < 3.5 else 0)
            out.append([int(x * 0.5 * v) for x in c])
    elif st == "speaking":
        # the voice imitation, through a floor-to-top mapping as ringVoice does
        lvl = max(0, min((0.06 + 0.94 * voice(t) - 0.06) / (0.65 - 0.06), 1))
        c = rgb("responding", "#333333")
        if style == "mirror":
            out = []
            reach = lvl * 3.5
            for i in range(12):
                d = i % 6
                lit = min(max(2 * reach, 0), 1) if d == 0 else min(max(reach - (d - 0.5), 0), 1)
                out.append([int(x * 5.0 * (0.15 + 0.85 * lit)) for x in c])
        elif style == "arcs":
            m, o = voice(t), voice(t - 0.09)
            lv = [0.06 + 0.6 * o, 0.06 + 0.94 * m, 0.06 + 0.94 * m, 0.06 + 0.6 * o]
            out = [[int(x * 5.0 * lv[i // 3]) for x in c] for i in range(12)]
        else:
            out = [[int(x * 5.0 * (0.3 + 0.7 * lvl)) for x in c] for i in range(12)]
    elif st == "muted":
        out = one(rgb("muted", ""), 1.0) if leds.get("muted") else [[46, 0, 0]] * 12
    elif st == "ringing":
        out = one(rgb("ringing", "#ffffff"), 0.6) if int(now / 0.5) % 2 == 0 else out
    elif st == "error":
        # two soft pulses in the second, repeated while the preview lasts (the imitation's phase from the preview's start)
        e = (now - t0) % 1
        v = max(0, math.sin(math.pi * e / 0.35)) if e < 0.35 else max(0, math.sin(math.pi * (e - 0.55) / 0.35)) if 0.55 <= e < 0.9 else 0
        out = one(rgb("error", "#ff0000"), 0.4 * v)
    elif st == "lost":
        # one swell, 1.2 s, from the preview's start
        e = (now - t0) % 5  # a preview starts with one; the state: a swell every 5 s (ringLostPulse)
        out = one(rgb("lost", "#ffffff"), 0.3 * math.sin(math.pi * e / 1.2)) if 0 <= e < 1.2 else out
    elif st == "setup":
        out = one(rgb("setup", "#0000ff"), 0.35 * pulse(t))
    elif st == "volume":
        # the gauge at the speaker's volume (a preview shows 60 %), in leds.volume, at ringVolume
        out = ring_gauge(0.6 if previewing else (volume_level if volume_level is not None else STATE["volume"]), rgb("volume", "#ffffff"))
    return st, out


# ---- the status: webui.go's keys ----
# UIMOCK_HEALTH=warn or bad: a clock whose own check (health.go) found something
HEALTH = {"state": "ok", "items": [], "flash": {"bad": 0, "spare": 40, "spares": 40, "wear": 234, "life": 60000, "failed_reads": 0}, "free_mb": 135, "total_mb": 171}
if KIND == "dot":
    del HEALTH["flash"]
if os.environ.get("UIMOCK_HEALTH"):
    HEALTH["state"], HEALTH["free_mb"] = os.environ["UIMOCK_HEALTH"], 9
    HEALTH["items"] = [{"state": "warn", "text": "The storage is nearly full: 9 MB free. An update may not fit; remove sounds or wake words you don't use."},
                       {"state": "warn", "text": "The last update failed and was undone.", "page": "system/update"}]
    if KIND != "dot":
        HEALTH["flash"].update(bad=3, spare=37, wear=9300)
    if HEALTH["state"] == "bad":
        HEALTH["items"].insert(0, {"state": "bad", "text": "The flash memory (data) lost data: 2 failed reads."})
def status():
    now = time.time()
    st, segs = ring_frame(now)
    dot = KIND == "dot"
    page = STATE["state"] if STATE["state"] in STATES else "ready"
    turn = {"listening": "listening", "thinking": "responding", "speaking": "responding"}.get(page)
    muted = page in ("muted", "muted-hw") or STATE["mic_muted"]
    # UIMOCK_BEFORE=1: the Dot's readings before 2026-12-05 (dot/halo "readings"): the Wi-Fi
    # level as the driver left it in /proc/net/wireless (+207 for -49 dBm), cpu_cores = the
    # online cores and the gauge = load/cores (6.9/2 = 345 %), the light as the driver's
    # clipped lux (94 % lit, 0 % in dim light)
    before = dot and os.environ.get("UIMOCK_BEFORE")
    s = {
        "version": "1.8.0", "local_time": time.strftime("%Y-%m-%d %H:%M:%S EET"), "timezone": "Europe/Helsinki",
        "timezone_known": True, "time_source": "homeassistant", "last_sync": True, "last_sync_source": "homeassistant",
        "last_sync_age": 12.0, "time_set": True, "time_approx": False,
        "ha_connected": page not in ("lost", "rescue"), "state": turn or "idle",
        "mic_muted": muted, "mic_muted_switch": page == "muted-hw", "mic_muted_soft": muted and page != "muted-hw",
        "stop_word_ok": True,
        "wake_words": ["Okay Nabu"], "wake_ids": STATE["config"]["wake_words"], "last_wake": None, "alarm_ringing": page in ("ringing", "alarm"),
        "volume": STATE["volume"], "clockd_uptime": 3600.0, "ip": ["10.0.0.216"] if dot else ["10.0.0.7"],
        "esphome_name": "halo-5e6f" if dot else "lenovo-clock-5e6f",
        "esphome_friendly": "Echo Dot 5E6F" if dot else "Lenovo Smart Clock 5E6F", "esphome_addr": "0.0.0.0:6053",
        "ha_client": "Home Assistant 2026.12.0", "sendspin_playing": False, "sendspin_enabled": False, "sendspin_server": False,
        "media_playing": bool(os.environ.get("UIMOCK_NP") or STATE["playing"]), "media_title": "", "weather_age": -1.0,
        # UIMOCK_NP=1: Home Assistant is playing something (the Player's "other source" row); the playing /
        # paused states of the hero, and action_button's start of it
        "now_playing": STATE["playing"] or ({"source": "url", "title": "Test answer", "detail": "", "paused": False, "on_clock": True} if os.environ.get("UIMOCK_NP") else {}),
        # the readings of 2026-12-05 (Dot #1, serial console): /proc/net/wireless 207 = -49 dBm, load 6.90
        # with the cores idle (cpu_busy is the measured use: cmd/clockd cpu.go), ch0 185 (a lit room)
        "cpu_cores": 2 if before else 4, "load": "6.90 6.94 6.94" if dot else "0.52 0.48 0.45",
        "wifi_dbm": (207 if before else -49) if dot else -55,
        "uptime": 86400.0, "mem_total_mb": 480, "mem_available_mb": 210, "clockd_rss_mb": 46,
        "mic_alive": True,
        "ambient_light": (94 if before else 80) if dot else 40, "ambient_raw": (213.0 if before else 185.0) if dot else 4.2,
        "display_brightness": 10 if KIND == "clock" else 0,
        "display_off": False, "face": "ok" if KIND == "clock" else "none", "lights": 4 if KIND == "clock" else 0,
        "board": WORDS["board"], "night_active": False, "dnd": False,
        "setup": {"available": True, "active": True, "reason": "no saved network", "hotspot": WORDS["hotspot"] + "-5E6F", "secured": True} if page == "setup" else None,
        "mic_source": "webrtc", "mic_source_error": "", "aec_filtering": True,
        "health": HEALTH,
    }
    if ALEXA:
        s["without"] = ["usb", "nightlight"]
    if dot:
        # what clockd reports on the Dot (webui.go Status, cmd/clockd parts.go): no USB socket,
        # no radio stick, no night light, no thermal zone we know of: the keys are absent
        s["ring"] = {"present": True, "state": st or "idle", "frames": STATE["frames"], "segments": segs,
                     "speaking": STATE["config"]["leds"].get("speak_style", "steps")}
        s["without"] = ["usb", "proximity", "soc_temp"]
        # where the sound goes (webui.go Status: the jack while something is plugged in);
        # UIMOCK_JACK=0 for the built-in speaker
        s["audio_output"] = "speaker" if os.environ.get("UIMOCK_JACK") == "0" else "jack"
        # the front page hero (cmd/clockd hero.go): the turn, what rings, the timers, the next alarm, the exchange
        s["speaking"], s["turn_phrase"], s["turn_text"] = page == "speaking", ("Okay Nabu" if turn else ""), ("Turned off the light." if page == "speaking" else "")
        s["rescue"] = page == "rescue"
        if page in ("ringing", "alarm"):
            s["ringing"] = "alarm" if page == "alarm" else "timer"
        elif page == "timer":
            s["timers"] = [{"id": "t1", "name": "Pasta", "total": 480, "left": 462}]
        if page != "bare":
            s["next_alarm"] = {"local": time.strftime("%Y-%m-%d ", time.localtime(now + 86400)) + "06:45", "label": ""}
            s["exchange"] = {"heard": "turn off the kitchen lights", "answer": "Turned off the light.", "age": 240.0, "duration": 1.2}
        if not before:
            s["cpu_busy"] = 12.3
    else:
        s.update({
            "soc_temp": 48.5, "night_light": 0, "usb_title": "", "usb_name": "", "usb_paused": False, "usb_track": 0,
            "usb_total": 0, "usb_elapsed": 0.0, "usb_duration": 0.0, "usb_shuffle": False, "usb_repeat": "off", "usb_drive": "",
            "radio_stick": False, "cpu_busy": 12.3,
        })
        if ALEXA:
            s["load"] = "2.37 2.38 2.46"
    return s


# ---- the other answers: the shapes of internal/web's handlers, with made-up values. An address
# that is neither here nor in do_GET is answered {} and logged; give it its shape when the page needs one.
ALARMS = [{"id": "a1", "time": "06:45", "on": True, "label": "Work", "days": [1, 2, 3, 4, 5]},
          {"id": "a2", "time": "09:00", "on": False, "days": [0, 6]}]


def day(ahead=0):
    return time.strftime("%Y-%m-%d", time.localtime(time.time() + ahead * 86400))


def stamp(t, form="%Y-%m-%dT%H:%M:%S"):
    """A time stamp as Go writes it (RFC 3339)."""
    zone = time.strftime("%z", time.localtime(t))
    return time.strftime(form, time.localtime(t)) + zone[:-2] + ":" + zone[-2:]


def alarms():
    on = sorted((a for a in ALARMS if a["on"]), key=lambda a: a["time"])  # the days are left out: the first one tomorrow
    first = {"at": stamp(time.time() + 86400, "%Y-%m-%dT" + on[0]["time"] + ":00"), "id": on[0]["id"], "label": on[0].get("label", "")} if on else {}
    return {"alarms": ALARMS, "all_off": False, "max": 10, "next": first,
            "ringing": False, "snoozed_until": "", "snooze_minutes": 10, "time_known": True, "today": day(),
            "radio_stick": False, "usb_mode": "adb", "music_copy": {}, "music_copy_bytes": {"used": 0, "max": 36700160}}


def answer(path):
    def at(ago):
        return stamp(time.time() - ago)

    def wake(ago, kind, score):
        return {"at": at(ago), "kind": kind, "word": "Okay Nabu", "stop": False, "score": score, "threshold": 0.85, "level_db": -31.0}

    net = {"id": 0, "ssid": "Home", "current": True}
    return {
        "/api/sleep": {"sound": "", "last_sound": "rain", "timer_left": 0, "timer_total": 0, "last_timer": 30, "timer_choices": [15, 30, 45, 60, 90, 120],
                       "sounds": [{"id": "rain", "name": "Rain"}, {"id": "rain_tin", "name": "Rain on a tin roof"}, {"id": "brown", "name": "Brown noise"}]},
        "/api/wifi": {"status": {"state": "COMPLETED", "ssid": "Home", "bssid": "02:00:00:00:00:01", "id": 0, "freq": 5180, "ip": "192.0.2.10", "signal": -55,
                                 "job": {"state": "", "ssid": "", "message": "", "at": ""}}, "saved": [net, {"id": 1, "ssid": "Attic", "current": False}]},
        "/api/wifi/scan": {"networks": [dict(net, saved=True, signal=-55, freq=5180, security="WPA2"), {"ssid": "Neighbour", "current": False, "saved": False, "signal": -78, "freq": 2437, "security": "WPA2"}]},
        "/api/auth/sessions": {"sessions": [{"id": "s1", "label": "Firefox on Linux", "ip": "192.0.2.20", "method": "button", "current": True, "created": at(864000), "last_seen": at(5)},
                                            {"id": "s2", "label": "Chrome on Android", "ip": "192.0.2.21", "method": "button", "current": False, "created": at(500000), "last_seen": at(90000)}]},
        "/api/auth/pending": {"pending": None},
        "/api/procs": {"cores": 4, "cpu_busy": 12.3, "interval_s": 2.0, "mem_total_mb": 480, "mem_avail_mb": 210, "procs": [
            {"pid": 412, "name": "clockd", "desc": "this program", "cmd": "./clockd", "cpu": 9.1, "mem_mb": 46, "threads": 14, "up_s": 3600},
            {"pid": 433, "name": "apmd", "desc": "microphone processing", "cmd": "aec/apmd", "cpu": 2.4, "mem_mb": 6, "threads": 1, "up_s": 3590},
            {"pid": 61, "name": "kworker/0:1", "desc": "", "cmd": "", "kernel": True, "cpu": 0.1, "mem_mb": 0, "threads": 1, "up_s": 86400}]},
        "/api/logs": {"lines": ["time=%s level=%s" % (at(ago), rest) for ago, rest in (
            (90000, 'INFO msg="clockd running" version=1.8.0 name=lenovo-clock-5e6f'), (3600, 'INFO msg="Home Assistant connected" client="Home Assistant 2026.12.0"'),
            (1200, 'WARN msg="an example of a warning" err="something was slow"'), (240, 'INFO msg="wake word detected" word="Okay Nabu" score=0.97'))]},
        "/api/mic": {"rms_db": -48.0, "peak_db": -36.0, "gain_db": 0, "clipped": 0, "fresh": True, "muted": False},
        "/api/wake/history": {"events": [wake(240, "detected", 0.97), wake(4000, "near_miss", 0.71)], "sensitivity": "slight", "custom": False, "effective": {"Okay Nabu": 0.85},
                              "thresholds": {"Okay Nabu": {"slight": 0.85, "moderate": 0.69, "very": 0.55}}, "stop_threshold": 0.5},
        "/api/dlna": {"running": False, "port": 0, "drive": False},
        "/api/ha": {"configured": False, "token_set": False},
        "/api/ha/discover": {"found": []},
        "/api/radio": {"found": False, "stick": "", "error": "", "band": [87500000, 108000000], "stations": [], "favs": [], "last": 0, "playing": 0, "name": "", "stream": "",
                       "searching": False, "progress": 0, "stereo": False, "speaker": False, "listeners": 0},
        "/api/sounds": {"sounds": [], "bytes": {"used": 0, "max": 36700160}},
        "/api/sounds/tts/engines": {"engines": []},
    }.get(path)


class H(BaseHTTPRequestHandler):
    def log_message(self, *a):  # quiet
        pass

    def send(self, code, body, ctype="application/json"):
        b = body if isinstance(body, bytes) else json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(b)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(b)

    def do_GET(self):
        u = urlparse(self.path)
        p, q = u.path, parse_qs(u.query)
        if p in ("/", "/index.html"):
            return self.send(200, page(), "text/html; charset=utf-8")
        if p == "/api/status":
            return self.send(200, status())
        if p == "/__mock":
            st = (q.get("state") or [""])[0]
            if st not in STATES:
                return self.send(404, {"error": "unknown state " + st})
            with LOCK:
                STATE["state"] = st
                STATE["playing"] = {"source": "music_assistant", "title": "Yle Radio Suomi", "detail": "", "paused": st == "paused", "on_clock": True} if st in ("playing", "paused") else {}
            log(f"MOCK state {st}")
            return self.send(200, {"state": st})
        if p == "/api/ssh":  # the Dot's image has techo5's dropbear; the mock clock has none installed
            return self.send(200, {"available": KIND == "dot", "enabled": True, "running": False, "keys": [], "max": 20})
        if p == "/api/usb":
            log(f"GET {self.path}")  # the Dot's page must not ask (a check reads this)
            return self.send(200, {"none": True, "mode": "", "mounted": False} if KIND == "dot" else
                           {"mode": "adb", "device": "", "mounted": False, "switching": False, "adb": True})
        if p == "/api/config":
            with LOCK:
                return self.send(200, {"config": STATE["config"], "wake_words": []})
        if p == "/api/face" and ALEXA:
            on = os.environ.get("UIMOCK_FACE") == "all"
            return self.send(200, {
                "live": True, "moving": False, "brightness": 16, "ms": 0, "leds": [[0, 0, 0]] * 4, "night_light": 0,
                "a": [0x7f] * 6 if on else [0x06, 0x6f, 0x5b, 0x4f, 0x6f, 0x3f], "b": [0x7f] * 6 if on else [0x5b, 0, 0x4c, 0x11, 0x02, 0x08],
                "bar": [[255, 0, 0]] * 5 if on else [[0, 0, 0]] * 5, "mute_symbol": on})
        if p == "/api/face":
            if KIND == "clock":
                return self.send(200, {"live": True, "moving": False, "brightness": 10, "digits": "1234", "leds": [0, 0, 0, 0]})
            return self.send(200, {"live": False, "ring": ring_frame(time.time())[1]})
        if p == "/api/wake/models":
            return self.send(200, {"models": [{"id": "okay_nabu", "phrase": "Okay Nabu", "active": True, "languages": ["en"], "cutoff": 0.85, "threshold": 0.85,
                                               "default_threshold": 0.85, "source": "builtin", "author": "ESPHome", "size": 60000, "ha": False}],
                                   "active": ["okay_nabu"], "max_active": 2})
        if p == "/api/alarms":
            with LOCK:
                return self.send(200, alarms())
        if p == "/api/clocks":
            return self.send(200, {"clocks": []})
        if p == "/api/auth/methods":
            return self.send(200, {"password": False, "first": LOGIN == "welcome"})
        if p == "/api/auth/me":
            return self.send(401, {"error": "no session"}) if LOGIN else self.send(200, {})
        if p == "/setup.html":
            return self.send(200, page("setup.html"), "text/html; charset=utf-8")
        if p == "/api/setup":
            return self.send(200, {"available": True, "active": True, "hotspot": WORDS["hotspot"] + "-5E6F", "secured": True,
                                   "name": "halo-5e6f" if KIND == "dot" else "lenovo-clock-5e6f",
                                   "friendly": "Echo Dot 5E6F" if KIND == "dot" else "Lenovo Smart Clock 5E6F",
                                   "confirm": "confirmed" if os.environ.get("UIMOCK_SETUP") == "confirmed" else "waiting",
                                   "wifi": {}})
        if p == "/api/update":  # System > Update; on the Dot its base part (UIMOCK_BASE: pending, trial, failed)
            u = {"version": "1.8.4", "go": "go1.27.3", "keys": ["f4y9d8sy"], "last": "1.8.0 1.8.4 2026-12-08T19:04:58 update"}
            if KIND == "dot":
                mode = os.environ.get("UIMOCK_BASE", "")
                rel = "halo-base 0.1.1 (techo5-dot v1.0.89 57443e5)" if mode == "trial" else "halo-base 0.1.0 (techo5-dot v1.0.89 57443e5)"
                b = {"release": rel, "version": rel.split()[1], "store": True, "slot": "a" if mode == "trial" else "b",
                     "state": "trial 1" if mode == "trial" else "good",
                     "other": {"slot": "b", "state": "good", "release": "halo-base 0.1.0 (techo5-dot v1.0.89 57443e5)"} if mode == "trial"
                     else {"slot": "a", "state": "bad" if mode == "failed" else "good", "release": "techo5-dot v1.0.89 (57443e5)"}}
                if mode in ("trial", "failed"):
                    b["last"] = {"to": "0.1.1", "from": "halo-base 0.1.0 (techo5-dot v1.0.89 57443e5)", "slot": "a",
                                 "over": "techo5-dot v1.0.89 (57443e5)", "at": "2026-12-08T20:10:00+02:00", "outcome": mode}
                if mode == "pending":
                    b["pending"] = {"version": "0.1.1", "title": "halo base 0.1.1", "release": "halo-base 0.1.1 (techo5-dot v1.0.89 57443e5)",
                                    "notes": "The halo base image for the Echo Dot 2 (clockd on techo5-dot's Linux). The hostname comes from DHCP.",
                                    "downgrade": False, "same": False}
                u["base"] = b
            return self.send(200, u)
        if answer(p) is not None:
            return self.send(200, answer(p))
        if p.startswith("/api/"):
            if not p.startswith("/api/auth/"):  # the login poll asks every 2 s: not worth a line
                log(f"GET {self.path}")
            return self.send(200, {})
        self.send(404, b"not found", "text/plain")

    def do_POST(self):
        u = urlparse(self.path)
        p, q = u.path, parse_qs(u.query)
        n = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(n) if n else b""
        if p == "/api/config":
            body = json.loads(raw or b"{}")
            with LOCK:
                STATE["config"] = body
            log(f"POST /api/config leds=" + json.dumps(body.get("leds"), sort_keys=True))
            return self.send(200, {"config": body, "wake_words": []})
        if p == "/api/setup/confirm":
            return self.send(200, {"id": "mock", "code": "1234", "expires_in": 60})
        if p == "/api/setup/scan":
            return self.send(200, {"networks": []})
        if p in ("/api/alarms", "/api/alarms/skip"):
            body = json.loads(raw or b"[]")
            log(f"POST {p}")
            with LOCK:
                if p == "/api/alarms":
                    ALARMS[:] = [dict(a, id=a.get("id") or "a%d" % (time.time() * 1000 + i)) for i, a in enumerate(body)]
                else:
                    for a in ALARMS:
                        if a["id"] == body.get("id"):
                            a["skip"] = day(1) if body.get("skip") else ""
                return self.send(200, alarms())
        if p == "/api/wifi/scan":
            return self.send(200, answer(p))
        if p.startswith("/api/action/"):
            name = p[len("/api/action/"):]
            v = (q.get("value") or [""])[0]
            log(f"POST /api/action/{name} value={v}")
            if name == "led_preview":
                # the led_preview values: clockd's LED state constants (0-4 the clock's five, on the
                # Dot's ring also 6 error, 9 setup hotspot, 10 no Home Assistant, 12 volume)
                states = {0: "listening", 1: "thinking", 2: "speaking", 3: "muted", 4: "ringing", 6: "error", 9: "setup", 10: "lost", 12: "volume"}
                with LOCK:
                    STATE["preview"] = states.get(int(v))
                    STATE["until"] = time.time() + 3
            # the front page's remote (hero.go): as the Dot answers
            with LOCK:
                cur = STATE["state"] if STATE["state"] in STATES else "ready"
                if name in ("volume_up", "volume_down"):
                    STATE["volume"] = round(min(1, max(0, STATE["volume"] + (0.05 if name == "volume_up" else -0.05))), 2)
                    STATE["volume_until"] = time.time() + VOLUME_FOR
                elif name == "volume":  # the slider
                    STATE["volume"] = min(1, max(0, float(v or 0)))
                    STATE["volume_until"] = time.time() + VOLUME_FOR
                elif name == "mute":
                    STATE["mic_muted"] = v not in ("", "0")
                elif name == "action_button":
                    if cur in ("listening", "thinking", "speaking"):
                        STATE["state"] = "ready"
                    elif STATE["playing"]:
                        STATE["playing"] = {}
                    else:
                        STATE["state"] = "listening"
                elif name == "stop_playing":
                    STATE["playing"] = {}
            return self.send(200, {})
        log(f"POST {self.path}")
        self.send(200, {})


if __name__ == "__main__":
    if LOG:
        os.makedirs(os.path.dirname(os.path.abspath(LOG)), exist_ok=True)
    log(f"--- mock {KIND} on {PORT} serving {HTML}")
    server = ThreadingHTTPServer(("127.0.0.1", PORT), H)
    print(f"the web UI with made-up answers: http://localhost:{PORT}/ (Ctrl-C ends it)", flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass
