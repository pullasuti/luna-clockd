#!/usr/bin/env python3
"""clockd smoke test: a near-silent run over the clock's web API.

Checks, one by one, what a release could break (status, every setting the
web page edits, an alarm ringing, sounds, profiles, TTS, radio, USB, Home
Assistant, Wi-Fi, the log) and puts back everything it changed, also when a
check fails halfway. Python 3 standard library only.

    python3 tools/smoke/smoke.py -a http://<clock-ip> [--password-env CLOCK_PW | --cookie-file F]
        [--only a,b,...] [--list] [--allow-sound] [--report report.json] [-v]

Without --allow-sound nothing is meant to be heard: the test alarm rings a
silent uploaded file with its spoken message off, and radio, USB and sleep
sounds are only read. With it, the alarm rings as the clock would, and a
radio station, a USB track, a sleep sound and the timer sound are played.

Exit code: 0 nothing failed (skips are fine), 1 a check failed, 2 the clock
could not be reached or the login failed. The endpoints are the ones
satellite/internal/web (web.go, auth.go, password.go, sounds.go) and
cmd/clockd/webui.go serve; the TTS render asks Home Assistant's first TTS
engine (a cloud engine there would be called).
"""

import argparse
import copy
import datetime as dt
import http.client
import http.cookiejar
import json
import os
import random
import re
import struct
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

VERSION = "1.0"
UA = "clockd-smoke/" + VERSION
COOKIE = "clockd_session"
MAX_BODY = 8 << 20
SMOKE_ID = "smoke"  # the test alarm's id (alarms.Alarm ID: at most 32 chars)

# Seconds. A call on the LAN answers well within TIMEOUT; uploads, a TTS
# render, entity lists and Wi-Fi polls go to the clock's hardware or to Home
# Assistant, so they get SLOW. POLL is the pause between two status polls
# while a check waits for something to happen.
TIMEOUT = 5.0
SLOW = 30.0
POLL = 2.0
TIMER_TICK = 2.2  # how long the sleep timer is watched counting down


class ClockError(Exception):
    """The clock answered with an error (status >= 300), or not at all (0)."""

    def __init__(self, status, message):
        super().__init__(message)
        self.status = status


class Skip(Exception):
    """The check does not apply on this clock; args[0] says why."""


class Fail(Exception):
    """The check found a problem; args[0] says what."""


class LoginFailed(Exception):
    """No session could be had."""


# ---- the clock over HTTP ----

class Clock:
    """One clock's web API, with the session cookie its login set."""

    def __init__(self, base, timeout=TIMEOUT, slow=SLOW):
        self.base = base
        self.timeout = timeout
        self.slow = slow
        self.calls = 0
        self.jar = http.cookiejar.CookieJar()
        # no proxy: the clocks are on the LAN, whatever the environment says
        self.opener = urllib.request.build_opener(urllib.request.ProxyHandler({}),
                                                 urllib.request.HTTPCookieProcessor(self.jar))

    def raw(self, method, path, body=None, ctype=None, timeout=None):
        """(status, bytes) of one call; a transport failure raises ClockError(0)."""
        data = None
        headers = {"User-Agent": UA, "Accept": "application/json"}
        if body is not None:
            data = body if isinstance(body, (bytes, bytearray)) else json.dumps(body).encode()
            headers["Content-Type"] = ctype or "application/json"
        req = urllib.request.Request(self.base + path, data=data, method=method, headers=headers)
        self.calls += 1
        try:
            with self.opener.open(req, timeout=timeout or self.timeout) as resp:
                return resp.getcode(), resp.read(MAX_BODY)
        except urllib.error.HTTPError as e:
            return e.code, e.read(MAX_BODY)
        except (urllib.error.URLError, OSError, http.client.HTTPException) as e:
            raise ClockError(0, f"{method} {path}: the clock did not answer ({e})") from None

    def call(self, method, path, body=None, ctype=None, timeout=None):
        """A JSON call: the parsed answer, or ClockError carrying the clock's text."""
        status, raw = self.raw(method, path, body, ctype, timeout)
        text = raw.decode("utf-8", "replace").strip()
        try:
            obj = json.loads(text) if text else None
        except ValueError:
            obj = None
        if status >= 300:
            msg = obj.get("error") if isinstance(obj, dict) and obj.get("error") else (text[:200] or "no explanation")
            raise ClockError(status, f"{method} {path}: HTTP {status}: {msg}")
        return obj

    def get(self, path, timeout=None):
        return self.call("GET", path, timeout=timeout)

    def post(self, path, body=None, timeout=None):
        return self.call("POST", path, body if body is not None else {}, timeout=timeout)

    def delete(self, path):
        return self.call("DELETE", path)

    def act(self, name, value=None):
        """POST /api/action/{name}[?value=v] (webBackend.Action in webui.go).
        A name may carry a sound id after a colon (sound_upload:<id>), as the
        page sends it."""
        p = "/api/action/" + urllib.parse.quote(name, safe=":")
        if value is not None:
            p += "?value=" + urllib.parse.quote(str(value), safe="")
        return self.post(p)


# ---- login (internal/web/auth.go, password.go) ----

def load_cookie_file(clock, path):
    """The session in --cookie-file, when the clock still accepts it: a cookie
    jar (Netscape format, as curl writes or this script saves) or a file
    holding only the token. False without a usable session."""
    if not os.path.exists(path):
        return False
    try:
        with open(path, encoding="utf-8") as f:
            head = f.read(8192)
    except OSError as e:
        raise LoginFailed(f"cannot read {path}: {e}") from None
    token = head.strip()
    if re.fullmatch(r"[0-9a-f]{64}", token):
        host = urllib.parse.urlparse(clock.base).hostname
        clock.jar.set_cookie(http.cookiejar.Cookie(
            0, COOKIE, token, None, False, host, False, False, "/", True, False, None, True, None, None, {}))
    else:
        try:
            jar = http.cookiejar.MozillaCookieJar(path)
            jar.load(ignore_discard=True, ignore_expires=False)
        except (OSError, http.cookiejar.LoadError) as e:
            raise LoginFailed(f"{path} is not a cookie file: {e}") from None
        for c in jar:
            clock.jar.set_cookie(c)
    try:
        clock.get("/api/auth/me")
        return True
    except ClockError as e:
        if e.status == 401:
            return False
        raise


def save_cookie_file(clock, path):
    jar = http.cookiejar.MozillaCookieJar(path)
    for c in clock.jar:
        jar.set_cookie(c)
    jar.save(ignore_discard=True, ignore_expires=True)
    os.chmod(path, 0o600)


def login(clock, password_env, say=print):
    """The web UI's password (when the clock has one), else the button: ask
    for a code, show it, and poll until the clock approved it."""
    if password_env:
        if password_env not in os.environ:
            raise LoginFailed(f"the environment variable {password_env} is not set")
        try:
            clock.post("/api/auth/password/login", {"password": os.environ[password_env]})
            return "password"
        except ClockError as e:
            if e.status != 404:  # 404: no password on this clock, so the button
                raise LoginFailed(f"password login failed: {e}") from None
            say(str(e) + "; the button then")
    req = None
    for i in range(4):  # "too soon" after a finished request: the page waits 2 s and retries
        try:
            req = clock.post("/api/auth/request")
            break
        except ClockError as e:
            if e.status == 0:
                raise LoginFailed(str(e)) from None  # not answering, as the message says
            if i < 3 and e.status == 429 and "too soon" in str(e):
                time.sleep(2)
                continue
            raise LoginFailed(f"the clock refused a login request: {e}") from None
    say(f"Approve the login on the clock: code {req['code']} (good for {req['expires_in']} s)")
    try:
        deadline = time.monotonic() + int(req.get("expires_in", 60)) + 5
        while time.monotonic() < deadline:
            r = clock.get("/api/auth/poll?id=" + urllib.parse.quote(req["id"]))
            state = r.get("state")
            if state == "approved":
                return "button"
            if state == "denied":
                raise LoginFailed("the login was denied on the clock")
            if state != "pending":
                raise LoginFailed("the code expired before the button was pressed")
            time.sleep(1)
        raise LoginFailed("the code expired before the button was pressed")
    except ClockError as e:
        if e.status == 0 or e.status >= 500:  # the clock restarting: the page keeps waiting too
            raise LoginFailed(f"the clock stopped answering during the login: {e}") from None
        raise
    finally:
        try:
            clock.post("/api/auth/cancel?id=" + urllib.parse.quote(req["id"]))  # no-op once approved
        except ClockError:
            pass


# ---- small helpers ----

def get_path(cfg, path):
    cur = cfg
    for part in path.split("."):
        if not isinstance(cur, dict) or part not in cur:
            raise KeyError(path)
        cur = cur[part]
    return cur


def set_path(cfg, path, value):
    parts = path.split(".")
    cur = cfg
    for part in parts[:-1]:
        if not isinstance(cur.get(part), dict):
            cur[part] = {}
        cur = cur[part]
    cur[parts[-1]] = value


def flatten(cfg, prefix=""):
    """The settings' leaves by dotted path (a list counts as one value, as the
    page's mergeChanged treats it; so does a map setting in MAP_FIELDS)."""
    out = {}
    for k, v in cfg.items():
        key = prefix + k
        if isinstance(v, dict) and key not in MAP_FIELDS:
            out.update(flatten(v, key + "."))
        else:
            out[key] = v
    return out


def short(v, n=80):
    s = v if isinstance(v, str) else json.dumps(v, ensure_ascii=False)
    return s if len(s) <= n else s[:n - 1] + "…"


def parse_clock_time(s):
    """local_time of /api/status ("2006-01-02 15:04:05 MST") as a naive datetime."""
    m = re.match(r"(\d{4})-(\d{2})-(\d{2}) (\d{2}):(\d{2}):(\d{2})", s or "")
    return dt.datetime(*map(int, m.groups())) if m else None


def parse_log_time(line):
    """A slog text line's time= as a naive datetime (the clock's own zone)."""
    m = re.match(r"time=(\S+)", line)
    if not m:
        return None
    try:
        return dt.datetime.fromisoformat(m.group(1)).replace(tzinfo=None)
    except ValueError:
        return None


def log_level(line):
    m = re.search(r"\blevel=(\w+)", line)
    return m.group(1) if m else ""


def silent_wav(seconds, rate=16000):
    """A silent PCM WAV: `seconds` at `rate`, mono 16-bit."""
    n = int(rate * seconds)
    return (b"RIFF" + struct.pack("<I", 36 + 2 * n) + b"WAVEfmt " +
            struct.pack("<IHHIIHH", 16, 1, 1, rate, 2 * rate, 2, 16) +
            b"data" + struct.pack("<I", 2 * n) + bytes(2 * n))


def hm(at):
    """The HH:MM of an RFC 3339 stamp, or None."""
    m = re.match(r"\d{4}-\d{2}-\d{2}T(\d{2}:\d{2})", at or "")
    return m.group(1) if m else None


# ---- the settings the web page edits (index.html: every name="..." input,
# the LED colour pickers and the wake word checkboxes) and how to pick, for
# each, a different value the server takes (webui.go ApplyConfig's checks).
# A list is the options, a tuple a (lo, hi, step) range; the strings name the
# other kinds.

BOOL = "bool"
PAGE_FIELDS = [
    # Clock face, weather, text messages
    ("display.enabled", BOOL), ("display.clock_24h", BOOL), ("display.colon_blink", BOOL), ("display.eyes", BOOL),
    ("display.startup_animation", BOOL),
    ("display.digit_anim", ["off", "slide", "glitch", "morph", "draw", "roll", "fall", "wipe", "blink"]),
    ("display.digit_anim_speed", (80, 400, 40)),
    ("display.auto_brightness", BOOL),
    ("display.brightness_min", (1, 16, 1)), ("display.brightness", (1, 16, 1)),
    ("display.ha_lost_hint", ["icon", "icon_blink", "small", "message", "off"]),
    ("display.scroll_ms", (80, 2000, 10)),
    ("weather_entity", "text"),
    # the Smart Clock with Alexa's own (the other clocks keep them and do nothing with them)
    ("display.cloth", ["red", "blue"]), ("display.indoor", ["outdoors", "alternate", "indoors"]),
    ("display.indoor_temp", "text"), ("display.indoor_humidity", "text"),
    # Status LEDs (speaking style: the Echo Dot 2's ring, the Light ring card; the clock keeps the default)
    ("leds.brightness", (0, 100, 5)), ("leds.animate", BOOL), ("leds.speak_night_light", BOOL),
    ("leds.speak_style", ["steps", "dots", "voicebox", "column"]),
    ("leds.speak_peak", (10, 100, 5)), ("leds.think_style", ["comet", "scanner"]),
    ("leds.listening", "colour"), ("leds.thinking", "colour"), ("leds.responding", "colour"),
    ("leds.muted", "colour"), ("leds.ringing", "colour"),
    # the ring's own (the Light ring card, part 2): its four colours (volume: the volume cue), and the states switched off
    ("leds.error", "ring_colour"), ("leds.lost", "ring_colour"), ("leds.setup", "ring_colour"), ("leds.volume", "ring_colour"),
    ("leds.hidden_states", "hidden_states"),
    # Night schedule
    ("night.enabled", BOOL), ("night.schedule", ["times", "sun"]),
    ("night.sunset_offset", (-180, 180, 10)), ("night.sunrise_offset", (-180, 180, 10)),
    ("night.start", "time"), ("night.end", "time"), ("night.fade_minutes", (0, 60, 1)),
    ("night.display", ["normal", "dim", "off", "off_dark"]), ("night.display_brightness", (1, 16, 1)),
    ("night.dim_follow", BOOL), ("night.proximity_wake", BOOL),
    ("night.night_light", ["none", "on", "dark"]), ("night.night_light_level", (1, 255, 1)),
    ("night.dark_level", (1, 50, 1)),
    # Alarms and timers
    ("voice.snooze_minutes", [5, 10, 15, 20]), ("voice.alarm_repeats", [0, 1, 2, 3]),
    ("voice.alarm_speech_every", [30, 60, 120, 300]),
    ("voice.alarm_profile", "profile"), ("voice.alarm_speech", "speech"),
    ("voice.alarm_sound", ["gentle", "chime", "classic", "urgent", "morning", "birds", "bells", "reveille", "rise", "cuckoo"]),
    ("voice.shush", BOOL),
    # Do not disturb
    ("dnd.schedule", ["none", "night", "times"]), ("dnd.start", "time"), ("dnd.end", "time"),
    # Hourly chime
    ("chime.sound", ["", "soft", "twonote", "knock", "count", "ships", "cuckoo", "westminster"]),
    ("chime.half", BOOL), ("chime.volume", (10, 100, 10)),
    ("chime.quiet", ["night", "times", "none"]), ("chime.quiet_start", "time"), ("chime.quiet_end", "time"),
    ("chime.not_while_playing", BOOL),
    # Startup sound
    ("voice.startup_sound", ["", "westminster", "zarathustra", "morning", "reveille", "fifth", "ode",
                             "shipsbell", "cuckoo", "haircut", "arpeggio"]),
    # DLNA, Music Assistant, FM radio
    ("dlna.server", BOOL), ("dlna.renderer", BOOL),
    ("sendspin.enabled", BOOL), ("sendspin.name", "text"), ("sendspin.delay_ms", (0, 1000, 10)),
    ("sendspin.show_now_playing", BOOL),
    ("radio.region", ["europe", "americas", "japan"]), ("radio.reception", ["normal", "weak", "strong"]),
    # Wake word, stop word, microphone
    ("voice.wake_sensitivity", ["slight", "moderate", "very"]), ("voice.wake_easier_playing", BOOL),
    ("voice.wake_sound", BOOL), ("voice.no_speech_beep", BOOL), ("voice.wake_vote", BOOL), ("voice.show_exchange", BOOL),
    ("voice.stop_word", BOOL), ("voice.stop_cutoff", (0.1, 0.9, 0.05)),
    ("voice.mic_gain_db", (-12, 24, 1)), ("voice.mic_null", BOOL),
    ("voice.log_texts", BOOL), ("voice.wake_custom", BOOL), ("voice.wake_min_level_db", (-80, -20, 1)),
    ("voice.room_level", BOOL), ("voice.sound_events", BOOL), ("display.timer_on_face", BOOL),
    ("display.timer_tick", ["minus", "blink", "bar", "off"]),
    # Bluetooth, time, updates, the clock's label
    ("bluetooth.proxy", BOOL), ("line_out.channels", ["stereo", "mono"]),  # the line out: the Echo Dot 2's; every clock stores it
    ("time_source", "time_source"), ("ntp_server", "skip"), ("ntp_interval_minutes", (1, 1440, 1)),
    ("timezone", "skip"), ("label", "text"),
    ("update_check", BOOL), ("update_ha", BOOL),
    ("ha_api.url", "skip"), ("ha_api.allow_http", "skip"), ("ha_api.tls_fingerprint", "skip"),
    # the wake words: last, since the clock rebuilds its detectors for them; the custom thresholds (a map: one value) just before
    ("voice.wake_thresholds", "thresholds"),
    ("wake_words", "wake"),
]

SKIP_REASON = {
    "ha_api.url": "the Home Assistant REST API address: a wrong one cuts the TTS and entity checks",
    "ha_api.allow_http": "part of the Home Assistant REST API connection",
    "ha_api.tls_fingerprint": "part of the Home Assistant REST API connection",
    "ntp_server": "the NTP server the clock contacts",
    "timezone": "a changed time zone restarts clockd",
}
NOT_PAGE_FIELDS = {
    "voice.alarm_profiles": "a list: the profiles check makes and deletes one",
    "voice.mic_source": "no control on the web page",
    "voice.attempt_clips": "no control on the web page",
}
TEXT_WHEN_EMPTY = {"weather_entity": "weather.smoke_test", "sendspin.name": "smoke test", "label": "smoke test"}
# map settings: one value, as the page's mergeChanged sends them (a flattened
# map would restore only the words the clock already has)
MAP_FIELDS = {"voice.wake_thresholds"}
# the custom wake thresholds (voice.wake_thresholds): wake word model id ->
# score on this grid (config.MinWakeThreshold..MaxWakeThreshold in steps)
THRESHOLD_LO, THRESHOLD_HI, THRESHOLD_STEP = 0.50, 0.995, 0.005


def other_option(opts, cur):
    return opts[(opts.index(cur) + 1) % len(opts)] if cur in opts else opts[0]


def other_number(rng, cur):
    lo, hi, step = rng
    if isinstance(cur, bool) or not isinstance(cur, (int, float)) or not lo <= cur <= hi:
        return lo
    v = cur + step if cur + step <= hi else cur - step
    return round(v, len(str(step).split(".")[1]) if "." in str(step) else 0)


def alt_value(path, kind, cur, flat, run):
    """A different valid value for the field, or (None, why not here)."""
    if kind == "skip":
        return None, SKIP_REASON[path]
    if kind == BOOL:
        return not cur, None
    if isinstance(kind, tuple):
        return other_number(kind, cur), None
    if isinstance(kind, list):
        return other_option(kind, cur), None
    if kind == "time":
        return ("08:15" if cur == "07:00" else "07:00"), None
    if kind == "colour":
        return ("classic" if isinstance(cur, str) and cur.startswith("#") else "#123456"), None
    if kind == "ring_colour":  # the Echo Dot 2's ring: "#rrggbb" only ("" is the default, refused as a choice)
        return ("#123456" if cur != "#123456" else "#654321"), None
    if kind == "hidden_states":  # the ring states switched off: thinking, or none
        return ([] if cur == ["thinking"] else ["thinking"]), None
    if kind == "text":
        return ("", None) if cur else (TEXT_WHEN_EMPTY[path], None)
    if kind == "time_source":
        # homeassistant and both are the same while no NTP server is set (timekeeper.go useNTP)
        if flat.get("ntp_server") == "" and cur in ("homeassistant", "both"):
            return ("both" if cur == "homeassistant" else "homeassistant"), None
        return None, "would change where the clock takes its time"
    if kind == "profile":
        ids = [p.get("id") for p in flat.get("voice.alarm_profiles") or [] if p.get("id")]
        if cur:
            return "", None
        return (ids[0], None) if ids else (None, "no profiles: the profiles check makes one")
    if kind == "speech":
        if cur:
            return "", None
        sounds = run.get("/api/sounds").get("sounds") or []
        msgs = [s["sound"] for s in sounds if s.get("role") == "message" or s.get("kind") == "tts"]
        return (msgs[0], None) if msgs else (None, "no message sound to pick: the default speech stays off")
    if kind == "thresholds":
        # a threshold for an installed word, one step from its own (0.90, the
        # usual built-in value, when it has none): the whole map is the value
        models = run.get("/api/wake/models").get("models") or []
        words = [m["id"] for m in models if m.get("id")]
        if not words:
            return None, "no wake word models installed"
        cur = cur if isinstance(cur, dict) else {}
        word = next((w for w in words if w not in cur), words[0])
        own = cur.get(word)
        steps = round(own / THRESHOLD_STEP) if isinstance(own, (int, float)) and not isinstance(own, bool) \
            and THRESHOLD_LO <= own <= THRESHOLD_HI else 180
        steps = steps + 1 if steps * THRESHOLD_STEP < THRESHOLD_HI else steps - 1
        return ({word: round(steps * THRESHOLD_STEP, 3)}, None)
    if kind == "wake":
        models = run.get("/api/wake/models").get("models") or []
        others = [m["id"] for m in models if m.get("id") and m["id"] not in (cur or [])]
        return ([others[0]], None) if others else (None, "only the active wake word model(s) are installed")
    raise Fail(f"unknown field kind {kind!r} for {path}")


# ---- the run ----

class Run:
    """What the checks share: the clock, the options, the start snapshot."""

    def __init__(self, clock, opts):
        self.clock = clock
        self.opts = opts
        self.start = None        # /api/status at the start
        self.t0 = time.monotonic()
        self.log_mark = None     # the log's last line at the start
        self.clock_start = None  # the clock's wall time then (for the log)
        self.notes = []          # what a check left behind or could not restore
        self.report = {"address": clock.base, "script": VERSION, "allow_sound": opts.allow_sound,
                       "started": dt.datetime.now().isoformat(timespec="seconds"), "checks": [], "left_behind": []}

    @property
    def allow_sound(self):
        return self.opts.allow_sound

    @property
    def slow(self):
        return self.clock.slow

    def get(self, path, timeout=None):
        return self.clock.get(path, timeout)

    def post(self, path, body=None, timeout=None):
        return self.clock.post(path, body, timeout)

    def act(self, name, value=None):
        return self.clock.act(name, value)

    def delete(self, path):
        return self.clock.delete(path)

    def status(self):
        return self.clock.get("/api/status")

    def clock_now(self):
        """The clock's own wall time, in its zone (status.local_time)."""
        t = parse_clock_time(self.status().get("local_time"))
        if t is None:
            raise Fail("/api/status has no local_time to read the clock's time from")
        return t

    def note(self, text):
        self.notes.append(text)
        self.report["left_behind"].append(text)

    def v(self, text):
        if self.opts.verbose:
            print("      " + text, flush=True)

    def wait_for(self, pred, deadline, every=None, what="it"):
        """Polls /api/status until pred(status) holds: that status, or a Fail
        saying `what` did not happen in time."""
        while True:
            s = self.status()
            if pred(s):
                return s
            if time.monotonic() >= deadline:
                raise Fail(f"gave up waiting for {what}")
            time.sleep(POLL if every is None else every)

    def upload_silence(self, seconds, name):
        """A silent WAV as an uploaded sound (POST /api/sounds): its id."""
        r = self.clock.call("POST", f"/api/sounds?name={urllib.parse.quote(name)}&role=music",
                            silent_wav(seconds), "audio/wav", self.slow)
        if not isinstance(r, dict) or not r.get("id"):
            raise Fail(f"the upload answered {short(r)}")
        return r["id"]

    def find_sound(self, sound_id):
        return next((s for s in self.get("/api/sounds").get("sounds") or [] if s.get("id") == sound_id), None)

    def restore_config(self, start):
        """The whole settings back to `start`: one POST when anything differs."""
        try:
            fresh = self.get("/api/config")["config"]
            if fresh != start:
                self.post("/api/config", start)
        except ClockError as e:
            self.note(f"the settings could not be put back: {e}")

    def alarm_log(self, msg, label="smoke test"):
        """The run's log lines saying `msg` about the test alarm."""
        try:
            lines = self.get("/api/logs?n=400").get("lines") or []
        except ClockError:
            return []
        return [l for l in lines if f'msg="{msg}"' in l or f"msg={msg} " in l if f'label="{label}"' in l or f"label={label} " in l]


CHECKS = []


def check(cid, title):
    def deco(fn):
        CHECKS.append((cid, title, fn))
        return fn
    return deco


@check("status", "status answers")
def check_status(run):
    s = run.start
    bad = []
    if not isinstance(s.get("version"), str) or not s["version"]:
        bad.append("no version")
    up, cup = s.get("uptime"), s.get("clockd_uptime")
    for k, v in (("uptime", up), ("clockd_uptime", cup)):
        if isinstance(v, bool) or not isinstance(v, (int, float)) or v < 0:
            bad.append(f"{k} missing")
    if isinstance(up, (int, float)) and isinstance(cup, (int, float)) and cup > up + 5:
        bad.append(f"clockd uptime {int(cup)} s is longer than the system's {int(up)} s")
    total, avail, rss = s.get("mem_total_mb"), s.get("mem_available_mb"), s.get("clockd_rss_mb")
    if not total or isinstance(avail, bool) or not isinstance(avail, (int, float)) or avail < 0 or avail > total:
        bad.append(f"memory readings off: total {total}, available {avail}")
    if isinstance(rss, bool) or not isinstance(rss, (int, float)) or rss <= 0:
        bad.append("clockd RSS missing")
    elif rss > total:
        bad.append(f"clockd RSS {rss} MB is above the system's {total} MB")
    if bad:
        raise Fail("; ".join(bad))
    note = (f"clockd {s['version']}, up {int(cup)} s, RSS {rss} MB of {total} MB ({avail} MB free), "
            f"Home Assistant {'connected' if s.get('ha_connected') else 'not connected'}, volume {round(100 * s.get('volume', 0))} %")
    if cup < 120:
        note += "; started under 2 min ago (a restart loop would show here)"
    if not s.get("time_set", True):
        note += "; the clock has no time yet"
    if s.get("alarm_ringing"):
        note += "; an alarm is ringing now"
    return note


@check("config", "every setting changed, read back, restored")
def check_config(run):
    start = run.get("/api/config")["config"]
    flat = flatten(start)
    done, failed, skipped = [], [], {}
    try:
        for path, kind in PAGE_FIELDS:
            if path not in flat:
                skipped[path] = "not in this clock's config"
                continue
            cur = flat[path]
            try:
                new, why = alt_value(path, kind, cur, flat, run)
            except ClockError as e:
                raise Fail(f"{path}: {e}") from None
            if new is None:
                skipped[path] = why
                continue
            try:
                fresh = run.get("/api/config")["config"]
                out = copy.deepcopy(fresh)
                set_path(out, path, new)
                kept = run.post("/api/config", out)["config"]
                got = get_path(kept, path)
                if got != new or isinstance(got, bool) != isinstance(new, bool):
                    raise Fail(f"set {new!r}, the clock kept {got!r}")
                again = get_path(run.get("/api/config")["config"], path)  # stored, not just echoed
                if again != new:
                    raise Fail(f"set {new!r}, a fresh read gives {again!r}")
                done.append(path)
                run.v(f"{path}: {cur!r} -> {new!r}")
            except (Fail, ClockError, KeyError) as e:
                failed.append(f"{path}: {e}")
            finally:
                try:  # the leaf back to what it was, on the freshest settings
                    fresh = run.get("/api/config")["config"]
                    if get_path(fresh, path) != cur:
                        out = copy.deepcopy(fresh)
                        set_path(out, path, cur)
                        run.post("/api/config", out)
                except (ClockError, KeyError) as e:
                    failed.append(f"{path}: not restored: {e}")
    finally:
        run.restore_config(start)
    end = flatten(run.get("/api/config")["config"])
    diff = sorted(k for k in set(end) | set(flat) if end.get(k) != flat.get(k) or (k in end) != (k in flat))
    if diff:
        failed.append("the settings differ from the start at " + ", ".join(diff))
    for p, why in NOT_PAGE_FIELDS.items():
        skipped.setdefault(p, why)
    run.report["config"] = {"changed": done, "failed": failed, "skipped": skipped}
    if failed:
        raise Fail(f"{len(failed)} of {len(done) + len(failed)} settings failed: " + "; ".join(failed))
    return f"{len(done)} settings changed, read back and restored; {len(skipped)} not changed (the report lists why)"


def next_ring(now, lead):
    """The first whole minute at least `lead` seconds after the clock's now,
    and how far away that is: an alarm rings 1-2 min after it is set."""
    t = now + dt.timedelta(seconds=lead)
    if t.second or t.microsecond:
        t = t.replace(second=0, microsecond=0) + dt.timedelta(minutes=1)
    return t.strftime("%H:%M"), (t - now).total_seconds()


@check("alarms", "an alarm rings and is stopped")
def check_alarms(run):
    a = run.get("/api/alarms")
    if a.get("ringing"):
        raise Skip("an alarm is ringing now")
    if not a.get("time_known", True):
        raise Skip("the clock has no time yet (alarms need it)")
    if a.get("snoozed_until"):
        raise Skip(f"an alarm is snoozed until {a['snoozed_until']}: stopping ours with all-off would drop the snooze")
    start = a["alarms"]
    if any(x.get("id") == SMOKE_ID for x in start):
        raise Skip(f"an alarm with the id {SMOKE_ID} exists (left by an earlier run: delete it)")
    if len(start) >= int(a.get("max", 10)):
        raise Skip("the alarm list is full")
    sound_id = None
    try:
        alarm = {"id": SMOKE_ID, "on": True, "label": "smoke test"}
        if run.allow_sound:
            how = "with the clock's own alarm settings"
        else:
            try:  # a silent file for the ring: nothing to hear, whatever the volume
                sound_id = run.upload_silence(2.0, "smoke-silence.wav")
            except ClockError as e:
                if e.status == 404:
                    raise Skip("no sound uploads on this clock: ring audibly with --allow-sound") from None
                raise
            alarm.update(sound="upload:" + sound_id, speech="off", fade=3, profile="none")
            how = "with a silent uploaded file, its message off"
        now = run.clock_now()
        ring_at, delta = next_ring(now, run.opts.alarm_lead)
        alarm["time"] = ring_at
        r = run.post("/api/alarms", start + [alarm])
        mine = [x for x in r["alarms"] if x.get("id") == SMOKE_ID]
        if len(mine) != 1 or not mine[0].get("on") or mine[0]["time"] != ring_at:
            raise Fail(f"the test alarm was not kept as set: {short(mine)}")
        if (r.get("next") or {}).get("id") == SMOKE_ID:
            at = hm(r["next"].get("at"))
            if at and at != ring_at:
                raise Fail(f"the clock says the test alarm rings at {at}, set for {ring_at}")
        else:
            run.v(f"another alarm rings first: {short(r.get('next'))}")
        if sound_id:
            used = (run.find_sound(sound_id) or {}).get("used_by")
            if used != [ring_at]:
                raise Fail(f"the sounds list does not show the test alarm using the silent file: {used!r}")
            try:
                run.delete(f"/api/sounds/{sound_id}")
                raise Fail("a sound an alarm uses could be deleted")
            except ClockError as e:
                if e.status != 409:
                    raise Fail(f"deleting a sound an alarm uses answered {e.status}, not 409: {e}") from None
        run.v(f"waiting for the ring at {ring_at}: {int(delta)} s on the clock")
        run.wait_for(lambda st: st.get("alarm_ringing"), time.monotonic() + delta + 75, what="the test alarm to ring")
        run.act("alarms_off", 1)  # the one HTTP way to stop a ring (setAlarmsOff calls stopAlarm)
        run.wait_for(lambda st: not st.get("alarm_ringing"), time.monotonic() + 15, every=1.0, what="the test alarm to stop")
        if not run.get("/api/alarms")["all_off"]:
            raise Fail("all-off was asked but /api/alarms does not show it")
        run.act("alarms_off", 0)
        if run.get("/api/alarms")["all_off"]:
            raise Fail("alarms back on did not stick")
        after = [x for x in run.get("/api/alarms")["alarms"] if x.get("id") == SMOKE_ID]
        if after and after[0].get("on"):
            raise Fail("the one-time alarm is still switched on after it rang")
        lines = run.alarm_log("alarm ringing")
        return (f"set {ring_at} ({int(delta)} s ahead), rang {how}, stopped with all-off; the log "
                f"{'has the ringing line' if lines else 'has no ringing line for it'}; the one-time alarm switched itself off")
    finally:
        try:
            cur = run.get("/api/alarms")
            if cur.get("ringing"):
                run.act("alarms_off", 1)
            if any(x.get("id") == SMOKE_ID for x in cur["alarms"]):
                run.post("/api/alarms", [x for x in cur["alarms"] if x.get("id") != SMOKE_ID])
            cur = run.get("/api/alarms")
            if bool(cur["all_off"]) != bool(a["all_off"]):
                run.act("alarms_off", 1 if a["all_off"] else 0)
            if sound_id:
                try:
                    run.delete(f"/api/sounds/{sound_id}")
                except ClockError as e:
                    run.note(f"the silent sound {sound_id} stayed: {e}")
        except ClockError as e:
            run.note(f"the test alarm or the all-off flag may still be there: {e}")


@check("alloff", "all alarms off, and back on")
def check_alloff(run):
    a = run.get("/api/alarms")
    if a.get("ringing"):
        raise Skip("an alarm is ringing now")
    if a.get("snoozed_until"):
        raise Skip(f"an alarm is snoozed until {a['snoozed_until']}: all-off would drop the snooze")
    was = bool(a["all_off"])
    try:
        run.act("alarms_off", 1)
        b = run.get("/api/alarms")
        if not b["all_off"]:
            raise Fail("all-off did not stick")
        if b.get("next"):
            raise Fail(f"a next alarm is shown while all are off: {short(b['next'])}")
        run.act("alarms_off", 0)
        c = run.get("/api/alarms")
        if c["all_off"]:
            raise Fail("alarms back on did not stick")
        if a.get("next") and not c.get("next"):
            raise Fail("the next alarm did not come back with the alarms")
        if c["alarms"] != a["alarms"]:
            raise Fail("the alarm list changed under the all-off flag")
        return f"off, then on again; the {len(c['alarms'])} alarm{'s' if len(c['alarms']) != 1 else ''} as they were"
    finally:
        if bool(run.get("/api/alarms")["all_off"]) != was:
            run.act("alarms_off", 1 if was else 0)


@check("timer", "sleep timer starts, counts, stops")
def check_timer(run):
    s = run.get("/api/sleep")
    if s.get("timer_left", 0) > 0:
        raise Skip(f"a sleep timer is running ({s['timer_left']} s left)")
    last = s.get("last_timer", 0)
    try:
        r = run.post("/api/sleep", {"timer": 15})
        left = r.get("timer_left")
        if isinstance(left, bool) or not isinstance(left, (int, float)) or not 870 <= left <= 900:
            raise Fail(f"timer_left is {left!r} after a 15 min timer")
        if r.get("timer_total") != 900:
            raise Fail(f"timer_total is {r.get('timer_total')!r}, expected 900")
        time.sleep(TIMER_TICK)
        now = run.get("/api/sleep").get("timer_left")
        if isinstance(now, bool) or not isinstance(now, (int, float)) or now >= left:
            raise Fail(f"the timer does not count down: {left} then {now}")
        r = run.post("/api/sleep", {"timer": 0})
        if r.get("timer_left") != 0:
            raise Fail(f"timer 0 did not stop it: timer_left {r.get('timer_left')!r}")
        note = "15 min started, counted down, stopped"
        if run.allow_sound:  # the timer sound as the Timers card plays it (6 s)
            run.act("alarm_preview")
            note += "; the timer sound preview played"
        return note
    finally:
        try:
            cur = run.get("/api/sleep")
            if cur.get("timer_left", 0) > 0:
                run.post("/api/sleep", {"timer": 0})
                cur = run.get("/api/sleep")
            if last and cur.get("last_timer", 0) != last:
                run.note(f"sleep timer: the clock's remembered length was {last} min and is {cur.get('last_timer', 0)} now "
                         "(the API cannot set it without starting a timer)")
        except ClockError as e:
            run.note(f"the sleep timer may still be running: {e}")


@check("sounds", "a sound uploaded, previewed, moved, deleted")
def check_sounds(run):
    try:
        before = run.get("/api/sounds").get("sounds") or []
    except ClockError as e:
        if e.status == 404:
            raise Skip("no sound uploads on this clock") from None
        raise
    ids0 = {s["id"] for s in before}
    sound_id = None
    try:
        e = run.clock.call("POST", "/api/sounds?name=smoke-silent.wav&role=music", silent_wav(0.5), "audio/wav", run.slow)
        sound_id = e.get("id") if isinstance(e, dict) else None
        if not sound_id or sound_id in ids0:
            raise Fail(f"the upload answered {short(e)}")
        if (e.get("role"), e.get("kind"), e.get("format"), e.get("name")) != ("music", "file", "flac", "smoke-silent.wav"):
            raise Fail(f"the entry is not as the page expects: {short(e)}")
        if isinstance(e.get("seconds"), bool) or not isinstance(e.get("seconds"), (int, float)) or not 0.3 <= e["seconds"] <= 0.7:
            raise Fail(f"the stored clip is {e.get('seconds')!r} s, expected about 0.5")
        if not run.find_sound(sound_id):
            raise Fail("the list does not show the new sound")
        run.act("sound_upload:" + sound_id)  # the editor's preview: 0.5 s of silence here
        r = run.post(f"/api/sounds/{sound_id}/role", {"role": "message"})
        mine = next((s for s in r.get("sounds", []) if s.get("id") == sound_id), None)
        if not mine or mine.get("role") != "message":
            raise Fail(f"the role change did not take: {short(mine)}")
        if run.find_sound(sound_id).get("role") != "message":
            raise Fail("a fresh read shows the old role")
        run.delete(f"/api/sounds/{sound_id}")
        if run.find_sound(sound_id):
            raise Fail("the sound is still listed after its delete")
        sound_id = None
        if run.get("/api/sounds").get("sounds") != before:
            raise Fail("the sounds list differs from the start")
        return f"uploaded 0.5 s of silence as music, previewed, moved to messages, deleted; {len(before)} sounds as before"
    finally:
        if sound_id and sound_id not in ids0:
            try:
                run.delete(f"/api/sounds/{sound_id}")
            except ClockError as e:
                run.note(f"the test sound {sound_id} stayed: {e}")


@check("profiles", "an alarm profile made the default, deleted")
def check_profiles(run):
    start = run.get("/api/config")["config"]
    was_default = start.get("voice", {}).get("alarm_profile", "")
    profiles = start.get("voice", {}).get("alarm_profiles") or []
    if any(p.get("name", "").lower() == "smoke test" for p in profiles):
        raise Skip("a profile called smoke test exists (left by an earlier run)")
    if len(profiles) >= 8:
        raise Skip("the profile list is full")
    new_id = None
    try:
        fresh = run.get("/api/config")["config"]
        fresh["voice"]["alarm_profiles"] = profiles + [{"name": "smoke test", "sound": "", "fade": 1, "volume": 10}]
        r = run.post("/api/config", fresh)["config"]
        mine = [p for p in r["voice"]["alarm_profiles"] if p.get("name") == "smoke test"]
        if len(mine) != 1:
            raise Fail(f"the profile was not kept: {short(r['voice']['alarm_profiles'])}")
        new_id = mine[0].get("id")
        if not isinstance(new_id, str) or not re.fullmatch(r"[0-9a-z]{6}", new_id):
            raise Fail(f"the clock gave the profile the id {new_id!r}, not 6 letters and digits")
        if mine[0].get("fade") != 1 or mine[0].get("volume") != 10:
            raise Fail(f"fade or volume not kept: {short(mine[0])}")
        fresh = run.get("/api/config")["config"]
        fresh["voice"]["alarm_profile"] = new_id
        r = run.post("/api/config", fresh)["config"]
        if r["voice"].get("alarm_profile") != new_id:
            raise Fail(f"the default profile is {r['voice'].get('alarm_profile')!r}, expected {new_id}")
        fresh = run.get("/api/config")["config"]
        fresh["voice"]["alarm_profile"] = was_default
        r = run.post("/api/config", fresh)["config"]
        if r["voice"].get("alarm_profile", "") != was_default:
            raise Fail("unsetting the default did not stick")
        fresh = run.get("/api/config")["config"]
        fresh["voice"]["alarm_profiles"] = [p for p in fresh["voice"]["alarm_profiles"] if p.get("id") != new_id]
        r = run.post("/api/config", fresh)["config"]
        if any(p.get("id") == new_id for p in r["voice"]["alarm_profiles"]):
            raise Fail("the profile is still there after its delete")
        new_id = None
        if r["voice"]["alarm_profiles"] != profiles or r["voice"].get("alarm_profile", "") != was_default:
            raise Fail("the profiles differ from the start")
        return (f"made one (id {mine[0]['id']}), made it the default, unset it, deleted it; "
                f"{len(profiles)} profiles as before (Home Assistant reconnects for a changed list)")
    finally:
        run.restore_config(start)


@check("tts", "TTS engines, and one render")
def check_tts(run):
    try:
        engines = run.get("/api/sounds/tts/engines", run.slow).get("engines") or []
    except ClockError as e:
        if e.status == 503:
            raise Skip("Home Assistant's REST API is not set up on this clock") from None
        if e.status == 502:
            raise Fail(f"Home Assistant did not answer the engine list: {e}") from None
        if e.status == 404:
            raise Skip("no sound uploads on this clock") from None
        raise
    if not engines:
        raise Skip("Home Assistant has no TTS entity")
    # a render goes to the engine's service: never a cloud one unless named
    # (the clocks talk to no unknown internet service)
    want = getattr(run.opts, "tts_engine", "")
    if want:
        engines = [e for e in engines if e.get("entity_id") == want]
        if not engines:
            raise Fail(f"no TTS entity {want} in Home Assistant")
    else:
        cloud = ("google", "cloud", "openai", "elevenlabs", "amazon", "polly", "azure", "microsoft", "nabu_casa", "edge")
        engines = [e for e in engines if not any(c in (e.get("entity_id", "") + " " + str(e.get("name", ""))).lower() for c in cloud)]
        if not engines:
            raise Skip("only cloud TTS engines: pass --tts-engine <entity_id> to render with one anyway")
    before = {s["id"] for s in run.get("/api/sounds").get("sounds") or []}
    text = f"Smoke test {random.randint(1000, 9999)}"
    clip = None
    try:
        e = run.post("/api/sounds/tts", {"text": text, "engine": engines[0]["entity_id"]}, run.slow)
        if not isinstance(e, dict) or e.get("kind") != "tts" or e.get("text") != text:
            raise Fail(f"the answer is not the rendered clip: {short(e)}")
        clip = e.get("id")
        if not clip or clip in before:
            raise Fail(f"the clip is not a new sound: {clip!r}")
        listed = run.find_sound(clip) or {}
        if listed.get("engine") != engines[0]["entity_id"] or listed.get("role") != "message":
            raise Fail(f"the stored clip is not listed as a message of that engine: {short(listed)}")
        return (f"{len(engines)} engines; rendered a short text with {engines[0]['entity_id']} "
                f"({e.get('bytes')} bytes, {e.get('seconds')} s), deleted")
    except ClockError as er:
        if er.status == 502:
            raise Fail(f"Home Assistant's side failed the render: {er}") from None
        raise
    finally:
        if clip and clip not in before:
            try:
                run.delete(f"/api/sounds/{clip}")
            except ClockError as er:
                run.note(f"the rendered clip {clip} stayed: {er}")


@check("radio", "FM radio status")
def check_radio(run):
    try:
        r = run.get("/api/radio")
    except ClockError as e:
        if e.status == 404:
            raise Skip("no radio on this clock") from None
        raise
    missing = [k for k in ("stick", "found", "playing", "band", "stations", "favs") if k not in r]
    if missing:
        raise Fail(f"/api/radio has no {', '.join(map(repr, missing))}")
    note = (f"stick {r.get('stick') or 'none'} ({'found' if r.get('found') else 'not found'}), "
            f"{len(r.get('stations') or [])} stations, {len(r.get('favs') or [])} favourites")
    if not r.get("found"):
        note += f"; the socket is in {run.get('/api/alarms').get('usb_mode')} mode"
    if r.get("playing"):
        note += f"; {r['playing'] / 1e6:.1f} MHz plays now"
    if run.allow_sound and r.get("found"):
        if r.get("playing"):
            raise Skip(f"a station plays now ({r['playing'] / 1e6:.1f} MHz): not taking the tuner")
        lo, hi = r["band"]
        hz = r.get("last") or int((lo + hi) / 2) // 100_000 * 100_000
        p = run.post("/api/radio/play", {"hz": hz}, run.slow)
        if p.get("playing") != hz:
            raise Fail(f"asked for {hz} Hz, the radio plays {p.get('playing')!r}")
        run.wait_for(lambda st: (st.get("now_playing") or {}).get("source") == "fm", time.monotonic() + 10, every=1.0,
                     what="the radio to show as playing")
        p = run.post("/api/radio/stop", {}, run.slow)
        if p.get("playing"):
            raise Fail(f"the radio still plays {p.get('playing')} after stop")
        run.wait_for(lambda st: (st.get("now_playing") or {}).get("source") != "fm", time.monotonic() + 10, every=1.0,
                     what="the radio to stop")
        note += f"; played {hz / 1e6:.1f} MHz on the speaker and stopped"
    return note


@check("usb", "USB socket and music library")
def check_usb(run):
    try:
        u = run.get("/api/usb")
    except ClockError as e:
        if e.status == 404:
            raise Skip("no USB socket on this clock") from None
        raise
    lib = run.get("/api/usb/library?brief=1")
    if u.get("mounted") and not lib.get("drive"):
        raise Fail("a drive is mounted but the library has none")
    note = (f"mode {u.get('mode')}, {'drive mounted' if u.get('mounted') else 'no drive'}, "
            f"library {lib.get('count', 0)} tracks" + (", scanning" if lib.get("scanning") else ""))
    if u.get("error"):
        note += f", error: {u['error']}"
    if run.allow_sound and u.get("mounted") and lib.get("count"):
        tracks = run.get("/api/usb/library", run.slow).get("tracks") or []
        if tracks:
            t = tracks[0]
            run.post("/api/usb/play", {"path": t["p"]}, run.slow)
            run.wait_for(lambda st: (st.get("now_playing") or {}).get("source") == "usb", time.monotonic() + 15, every=1.0,
                         what="the USB track to play")
            run.act("stop_playing")
            run.wait_for(lambda st: (st.get("now_playing") or {}).get("source") != "usb", time.monotonic() + 10, every=1.0,
                         what="USB playback to stop")
            note += f"; played {t.get('t') or t['p']} and stopped"
    return note


@check("ha", "Home Assistant connection and entities")
def check_ha(run):
    s = run.status()
    if not s.get("esphome_addr") and not s.get("ha_connected"):
        raise Skip("no Home Assistant configured on this clock")
    if not s.get("ha_connected"):
        s = run.wait_for(lambda st: st.get("ha_connected"), time.monotonic() + 20, every=1.0,
                         what="the ESPHome API connection to Home Assistant")
    note = f"ESPHome API connected as {s.get('ha_client') or '?'} to {s.get('esphome_addr')}"
    if run.get("/api/ha").get("configured"):
        try:
            n = len(run.get("/api/ha/entities?domain=weather", run.slow).get("entities") or [])
        except ClockError as e:
            raise Fail(f"the REST API is set up but its entity list failed: {e}") from None
        note += f"; REST API: {n} weather entities"
    else:
        note += "; REST API not set up (no TTS or entity pickers)"
    return note


@check("wifi", "Wi-Fi status")
def check_wifi(run):
    w = run.get("/api/wifi", run.slow)
    st = w.get("status") or {}
    s = run.status()
    if not s.get("wifi_chip", True):
        raise Fail("the Wi-Fi chip is not detected")
    if st.get("state") != "COMPLETED":
        job = (st.get("job") or {}).get("state")
        raise Fail(f"Wi-Fi state {st.get('state')!r}" + (f", last job {job}" if job in ("connecting", "failed") else ""))
    if not st.get("ssid"):
        raise Fail("connected, but with no network name")
    sig = s.get("wifi_dbm")
    if sig is not None and (isinstance(sig, bool) or not isinstance(sig, (int, float)) or not -100 <= sig <= -1):
        raise Fail(f"signal {sig!r} is not a dBm value")
    return (f"{st['ssid']}, {st.get('freq')} MHz, signal {sig if sig is not None else st.get('signal')} dBm, "
            f"{len(w.get('saved') or [])} saved networks")


def lines_after(mark, lines, since):
    """The lines written since the run began: those after the line the run
    found last, or (the ring has wrapped) those from `since` on by their time."""
    if mark and mark in lines:
        return lines[lines.index(mark) + 1:]
    out = []
    for l in lines:
        t = parse_log_time(l)
        if t is None or since is None or t >= since:
            out.append(l)
    return out


@check("logs", "no ERROR lines in the log")
def check_logs(run):
    lines = run.get("/api/logs?n=1000").get("lines")
    if not isinstance(lines, list):
        raise Fail("/api/logs has no lines list")
    new = lines_after(run.log_mark, lines, run.clock_start)
    errs = [l for l in new if log_level(l) == "ERROR"]
    warns = [l for l in new if log_level(l) == "WARN"]
    run.report["log"] = {"lines": len(new), "errors": errs, "warnings": len(warns)}
    if errs:
        raise Fail(f"{len(errs)} ERROR lines since the start: " + " | ".join(short(l, 160) for l in errs[:4]))
    return f"{len(new)} lines since the start, {len(warns)} warnings, no errors"


@check("end", "no restart, memory, all back")
def check_end(run):
    s = run.status()
    elapsed = time.monotonic() - run.t0
    up0, up1 = run.start.get("clockd_uptime"), s.get("clockd_uptime")
    bad = []
    # a restart sets clockd's uptime back to near 0: it goes backwards. (The run's
    # elapsed time starts before the login wait, so uptime can grow by less.)
    if isinstance(up0, (int, float)) and isinstance(up1, (int, float)) and up1 < up0:
        bad.append(f"clockd restarted during the run (uptime {int(up0)} s then {int(up1)} s)")
    if run.start.get("ha_connected") and not s.get("ha_connected"):
        s = run.wait_for(lambda st: st.get("ha_connected"), time.monotonic() + 20, every=1.0, what="Home Assistant to come back")
    if s.get("alarm_ringing"):
        bad.append("an alarm is still ringing")
    v0, v1 = run.start.get("volume"), s.get("volume")
    if v0 != v1 and (not isinstance(v0, (int, float)) or not isinstance(v1, (int, float)) or abs(v0 - v1) > 0.01):
        bad.append(f"the volume changed from {v0} to {v1}")
    if s.get("sendspin_enabled") != run.start.get("sendspin_enabled"):
        bad.append("the Sendspin player is not in the state it was")
    if bad:
        raise Fail("; ".join(bad))
    rss0, rss1 = run.start.get("clockd_rss_mb"), s.get("clockd_rss_mb")
    growth = rss1 - rss0 if isinstance(rss0, (int, float)) and isinstance(rss1, (int, float)) else None
    note = f"no restart (up {int(up1)} s); RSS {rss0} -> {rss1} MB" + (f" ({growth:+} MB in {int(elapsed)} s)" if growth is not None else "")
    if growth is not None and growth > 16:
        note += ": a lot for one run"
    note += f"; Home Assistant {'connected' if s.get('ha_connected') else 'not connected'}"
    if run.notes:
        note += f"; {len(run.notes)} note(s)"
    return note


# ---- main ----

def print_list():
    for cid, title, _ in CHECKS:
        print(f"  {cid:<10} {title}")
    print("\nEvery check restores what it changed. Without --allow-sound the alarm rings a silent file;")
    print("with it the alarm, a radio station, a USB track, a sleep sound and the timer sound are heard.")


def run_checks(run, selected):
    results = []
    for cid, title, fn in CHECKS:
        if cid not in selected:
            continue
        t = time.monotonic()
        status, note = "PASS", ""
        try:
            note = fn(run) or ""
        except Skip as e:
            status, note = "SKIP", str(e)
        except Fail as e:
            status, note = "FAIL", str(e)
        except ClockError as e:
            status, note = "FAIL", f"the clock did not answer a call: {e}"
        except Exception as e:  # a bug in this script must not keep the later checks from their restores
            status, note = "FAIL", f"the check itself broke: {type(e).__name__}: {e}"
        secs = time.monotonic() - t
        results.append((cid, status, secs, note))
        run.report["checks"].append({"id": cid, "title": title, "status": status, "seconds": round(secs, 1), "note": note})
        print(f"{status:<4} {cid:<10} {secs:6.1f} s  {note}", flush=True)
    return results


def main(argv=None):
    ap = argparse.ArgumentParser(prog="smoke.py", description="clockd smoke test over the web API (near-silent unless --allow-sound).")
    ap.add_argument("-a", "--address", help="the clock: http://<clock-ip>[:port]")
    ap.add_argument("--password-env", metavar="NAME", help="log in with the web UI's password, read from this environment variable")
    ap.add_argument("--cookie-file", metavar="F", help="a saved session (a cookie jar or the token alone); a new login is saved here")
    ap.add_argument("--only", metavar="a,b,...", help="only these checks (see --list)")
    ap.add_argument("--list", action="store_true", help="print the checks and exit")
    ap.add_argument("--tts-engine", default="",
                    help="the TTS entity the tts check renders with (default: the first one that is not a cloud service)")
    ap.add_argument("--allow-sound", action="store_true",
                    help="let the checks be heard: the alarm as the clock rings it, a radio station, a USB track, sleep and timer sounds")
    ap.add_argument("--report", metavar="F", help="write a JSON report here")
    ap.add_argument("--timeout", type=float, default=TIMEOUT, help="seconds per call (default %(default)s)")
    ap.add_argument("--alarm-lead", type=int, default=60, help=argparse.SUPPRESS)  # the test alarm's minimum seconds ahead
    ap.add_argument("-v", "--verbose", action="store_true", help="also print every setting's round trip")
    opts = ap.parse_args(argv)
    if opts.list:
        print_list()
        return 0
    if not opts.address:
        ap.error("-a http://<clock-ip> is needed (or --list)")
    if "://" not in opts.address:
        opts.address = "http://" + opts.address
    u = urllib.parse.urlparse(opts.address)
    if u.scheme not in ("http", "https") or not u.netloc or u.path not in ("", "/"):
        ap.error(f"{opts.address!r} is not a clock address; use http://<clock-ip>[:port]")
    selected = {c for c in (opts.only.split(",") if opts.only else []) if c}
    known = {cid for cid, _, _ in CHECKS}
    if unknown := selected - known:
        ap.error(f"no such check: {', '.join(sorted(unknown))} (see --list)")
    clock = Clock(f"{u.scheme}://{u.netloc}", opts.timeout, max(30.0, opts.timeout * 6))
    print(f"clockd smoke test {VERSION} -> {clock.base}" + (" (sound allowed)" if opts.allow_sound else " (near-silent)"), flush=True)
    run = Run(clock, opts)

    def report_to_file():
        if opts.report:
            try:
                with open(opts.report, "w", encoding="utf-8") as f:
                    json.dump(run.report, f, indent=1, ensure_ascii=False)
                    f.write("\n")
            except OSError as e:
                print(f"could not write the report {opts.report}: {e}", file=sys.stderr)

    try:
        if opts.cookie_file and load_cookie_file(clock, opts.cookie_file):
            how = "saved session"
        else:
            how = login(clock, opts.password_env)
        me = clock.get("/api/auth/me")
        if opts.cookie_file and how != "saved session":
            try:
                save_cookie_file(clock, opts.cookie_file)
            except OSError as e:
                print(f"could not save the session to {opts.cookie_file}: {e}", file=sys.stderr)
        s0 = clock.get("/api/status")
    except (ClockError, LoginFailed) as e:
        run.report["error"] = str(e)
        report_to_file()
        print(f"FAIL  login      {e}", flush=True)
        print("exit 2: the clock could not be reached or the login failed", flush=True)
        return 2
    print(f"logged in ({how}) as {me.get('label')}", flush=True)
    run.start = s0
    run.clock_start = (parse_clock_time(s0.get("local_time")) or dt.datetime.now()) - dt.timedelta(seconds=2)
    run.report["version"] = s0.get("version")
    try:
        lines = clock.get("/api/logs?n=5").get("lines") or []
        run.log_mark = lines[-1] if lines else None
    except ClockError:
        pass
    try:
        results = run_checks(run, selected or known)
    finally:
        run.report["finished"] = dt.datetime.now().isoformat(timespec="seconds")
        run.report["seconds"] = round(time.monotonic() - run.t0)
        run.report["calls"] = clock.calls
        report_to_file()
    passed = sum(1 for _, st, _, _ in results if st == "PASS")
    skipped = [(c, n) for c, st, _, n in results if st == "SKIP"]
    failed = [(c, n) for c, st, _, n in results if st == "FAIL"]
    print(f"\n{len(results)} checks in {time.monotonic() - run.t0:.0f} s: {passed} passed, {len(skipped)} skipped, {len(failed)} failed "
          f"({clock.calls} calls, clockd {s0.get('version')})")
    print(f"  {'check':<10} {'result':<6} {'seconds':>6}")
    for c, st, secs, _ in results:
        print(f"  {c:<10} {st:<6} {secs:6.1f}")
    for c, n in skipped:
        print(f"  skipped {c}: {n}")
    for c, n in failed:
        print(f"  failed  {c}: {n}")
    for n in run.notes:
        print(f"  left behind: {n}")
    if opts.report:
        print(f"report: {opts.report}")
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
