"""Offline tests for smoke.py: a fake clockd (http.server in a thread) that
answers the endpoints the smoke test uses, with knobs for the cases the real
clock cannot be asked to show (a setting that does not stick, a call that
fails halfway, features absent). Run from the tools/smoke directory:

    python3 -m unittest test_smoke.py          (or: python3 test_smoke.py)
"""

import contextlib
import datetime as dt
import hashlib
import importlib.util
import io
import json
import os
import re
import sys
import tempfile
import threading
import time
import unittest
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
# smoke.py by its path: as `python3 -m unittest smoke.test_smoke` from tools/
# the directory itself is a namespace package called "smoke" and would shadow it
spec = importlib.util.spec_from_file_location("smoke", os.path.join(HERE, "smoke.py"))
smoke = importlib.util.module_from_spec(spec)
sys.modules["smoke"] = smoke
spec.loader.exec_module(smoke)

T0 = dt.datetime(2026, 12, 1, 12, 0, 20)  # the fake clock's time at start


def initial_config():
    return {
        "label": "", "time_source": "homeassistant", "ntp_server": "", "ntp_interval_minutes": 60, "timezone": "Europe/Helsinki",
        "wake_words": ["okay_nabu"], "weather_entity": "weather.home",
        "display": {"enabled": True, "brightness": 10, "clock_24h": True, "colon_blink": True, "scroll_ms": 250,
                    "auto_brightness": True, "brightness_min": 1, "eyes": False, "startup_animation": True,
                    "digit_anim": "off", "digit_anim_speed": 120,
                    "ha_lost_hint": "icon"},
        "voice": {"wake_sound": True, "snooze_minutes": 10, "alarm_repeats": 2, "alarm_sound": "gentle",
                  "alarm_speech": "", "alarm_speech_every": 60, "alarm_profiles": [], "alarm_profile": "",
                  "wake_sensitivity": "slight", "stop_cutoff": 0.3, "mic_gain_db": 0, "startup_sound": "arpeggio",
                  "log_texts": False, "wake_custom": False, "wake_thresholds": None},
        "leds": {"brightness": 100, "animate": True, "listening": "#ffffff", "thinking": "classic",
                 "responding": "", "muted": "classic_dim", "ringing": "#ffffff", "speak_peak": 60, "think_style": "comet"},
        "line_out": {"channels": "stereo"},
        "night": {"enabled": False, "start": "22:00", "end": "07:00", "schedule": "times", "display": "dim",
                  "display_brightness": 1, "night_light": "dark", "night_light_level": 40, "fade_minutes": 2, "dark_level": 5},
        "chime": {"sound": "", "volume": 40, "quiet": "night", "quiet_start": "22:00", "quiet_end": "08:00"},
        "dnd": {"schedule": "none", "start": "22:00", "end": "07:00"},
        "radio": {"region": "europe", "reception": "normal"},
        "ha_api": {"url": "", "allow_http": False, "tls_fingerprint": ""},
    }


class FakeClock:
    """Enough of clockd's web API for smoke.py, with the knobs the tests need."""

    def __init__(self, password="pw", sticky=(), fail_role=False, fail_profile_default=False, radio=True,
                 ha=True, ha_rest=False, tts_fail=False, approve_after=None, log_error=None, scale=60.0,
                 ttl=60):
        self.password = password
        self.sticky = set(sticky)
        self.fail_role = fail_role
        self.fail_profile_default = fail_profile_default
        self.radio_on = radio
        self.ha = ha
        self.ha_rest = ha_rest
        self.tts_fail = tts_fail
        self.approve_after = approve_after
        self.log_error = log_error
        self.scale = scale
        self.ttl = ttl  # how long a button-login code is good for
        self.t0 = time.monotonic()
        self.config = initial_config()
        self.alarms = [{"id": "a1", "time": "07:00", "days": [1, 2, 3, 4, 5], "on": True, "label": "week"}]
        self.sounds = {}
        self.sessions = set()
        self.pending = None
        self.pending_at = 0.0
        self.all_off = False
        self.ringing = False
        self.rang = []  # (alarm, sound) as it rang
        self.volume = 0.5
        self.source = ""
        self.radio_playing = 0
        self.actions = []
        self.timer_end = 0.0
        self.timer_total = 0
        self.last_timer = 0
        self.sleep_sound = ""
        self.log = [f'time=2026-12-01T12:00:00.000+02:00 level=INFO msg="clockd running" version=0.0.0-fake']
        self.errors_sent = 0
        fake = self

        class H(BaseHTTPRequestHandler):
            def log_message(self, *a):
                pass

            def do_GET(self):
                self.serve("GET")

            def do_POST(self):
                self.serve("POST")

            def do_DELETE(self):
                self.serve("DELETE")

            def serve(self, method):
                u = urllib.parse.urlparse(self.path)
                q = urllib.parse.parse_qs(u.query)
                n = int(self.headers.get("Content-Length") or 0)
                body = self.rfile.read(n) if n else b""
                status, obj, headers = fake.dispatch(method, u.path, q, body, self.headers.get("Cookie", ""))
                data = obj if isinstance(obj, bytes) else json.dumps(obj).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(data)))
                for k, v in headers.items():
                    self.send_header(k, v)
                self.end_headers()
                self.wfile.write(data)

        self.httpd = ThreadingHTTPServer(("127.0.0.1", 0), H)
        self.thread = threading.Thread(target=self.httpd.serve_forever, daemon=True)
        self.thread.start()

    def stop(self):
        self.httpd.shutdown()
        self.httpd.server_close()

    @property
    def base(self):
        return f"http://127.0.0.1:{self.httpd.server_address[1]}"

    def now(self):
        return T0 + dt.timedelta(seconds=(time.monotonic() - self.t0) * self.scale)

    # ---- the API ----

    def dispatch(self, method, path, q, body, cookie):
        fake = self
        m = re.fullmatch(r"clockd_session=([0-9a-f]{64})", cookie or "")
        token = m.group(1) if m else ""
        logged = token in self.sessions
        open_paths = {"/api/auth/methods", "/api/auth/password/login", "/api/auth/request", "/api/auth/poll",
                      "/api/auth/cancel", "/api/auth/me"}
        if path.startswith("/api/") and path not in open_paths and not logged:
            return 401, {"error": "login required"}, {}
        self.update()
        h = {}
        try:
            obj = json.loads(body) if body and body[:1] in (b"{", b"[") else {}
        except ValueError:
            obj = {}

        def stamp():
            t = self.now()
            return f"time={t.strftime('%Y-%m-%dT%H:%M:%S')}.000+02:00 "

        def log(msg, level="INFO"):
            self.log.append(f"{stamp()}level={level} msg={json.dumps(msg)}")

        # ---- login ----
        if path == "/api/auth/methods":
            return 200, {"password": self.password is not None, "https": False, "first": False}, h
        if path == "/api/auth/password/login":
            if self.password is None:
                return 404, {"error": "no password is set; log in with the button on the clock"}, h
            if (obj or {}).get("password") != self.password:
                return 401, {"error": "wrong password"}, h
            tok = hashlib.sha256(b"pw").hexdigest()
            self.sessions.add(tok)
            h["Set-Cookie"] = f"{smoke.COOKIE}={tok}; Path=/; Max-Age=15552000; HttpOnly; SameSite=Strict"
            return 200, {"ok": True}, h
        if path == "/api/auth/me":
            if not logged:
                return 401, {"error": "login required"}, h
            return 200, {"session": "abcd1234", "label": "smoke on Linux"}, h
        if path == "/api/auth/request":
            if self.pending and time.monotonic() - self.pending_at < 3:
                return 429, {"error": "too soon, try again in a few seconds"}, h
            self.pending = {"id": "f" * 32, "code": "1234", "approved": False}
            self.pending_at = time.monotonic()
            return 200, {"id": self.pending["id"], "code": "1234", "expires_in": self.ttl}, h
        if path == "/api/auth/poll":
            if not self.pending or q.get("id", [""])[0] != self.pending["id"]:
                return 200, {"state": "expired"}, h
            if time.monotonic() - self.pending_at > self.ttl:  # nobody collected it in time
                self.pending = None
                return 200, {"state": "expired"}, h
            if self.approve_after is not None and time.monotonic() - self.pending_at >= self.approve_after:
                self.pending["approved"] = True
            if not self.pending["approved"]:
                return 200, {"state": "pending", "expires_in": max(0, self.ttl - int(time.monotonic() - self.pending_at))}, h
            tok = hashlib.sha256(b"btn").hexdigest()
            self.sessions.add(tok)
            self.pending = None
            h["Set-Cookie"] = f"{smoke.COOKIE}={tok}; Path=/; Max-Age=15552000; HttpOnly; SameSite=Strict"
            return 200, {"state": "approved"}, h
        if path == "/api/auth/cancel":
            self.pending = None
            return 200, {"ok": True}, h

        # ---- status, config ----
        if path == "/api/status":
            el = time.monotonic() - self.t0
            s = {"version": "0.0.0-fake", "local_time": self.now().strftime("%Y-%m-%d %H:%M:%S EET"),
                 "timezone": "Europe/Helsinki", "time_set": True, "uptime": 100000 + el, "clockd_uptime": 5000 + el,
                 "mem_total_mb": 500, "mem_available_mb": 200, "clockd_rss_mb": 20, "ha_connected": self.ha,
                 "esphome_addr": "ha.local:6053" if self.ha else "", "ha_client": "Home Assistant 2025.11" if self.ha else "",
                 "alarm_ringing": self.ringing, "volume": self.volume, "wifi_dbm": -52, "wifi_chip": True,
                 "sendspin_enabled": True, "state": "idle", "now_playing": {"source": self.source}}
            return 200, s, h
        if path == "/api/config" and method == "GET":
            return 200, {"config": self.config, "wake_words": [{"id": "okay_nabu", "phrase": "Okay Nabu"}]}, h
        if path == "/api/config" and method == "POST":
            if not obj.get("wake_words"):
                return 400, {"error": "choose one or two wake words"}, h
            for k in self.sticky:  # the bug: accepted, not stored
                smoke.set_path(obj, k, smoke.get_path(self.config, k))
            if self.fail_profile_default and obj["voice"].get("alarm_profile"):
                return 500, {"error": "boom"}, h
            for p in obj["voice"]["alarm_profiles"]:  # the clock gives a profile without one its id
                if not p.get("id"):
                    p["id"] = hashlib.sha256(p["name"].encode()).hexdigest()[:6]
            self.config = obj
            log("web: configuration saved")
            return 200, {"config": self.config}, h
        if path == "/api/wake/models":
            return 200, {"models": [{"id": "okay_nabu", "phrase": "Okay Nabu"}, {"id": "hey_jarvis", "phrase": "Hey Jarvis"}],
                         "active": self.config["wake_words"], "max_active": 2}, h

        # ---- alarms ----
        if path == "/api/alarms" and method == "GET":
            return 200, self.alarms_obj(), h
        if path == "/api/alarms" and method == "POST":
            for a in obj:
                if not re.fullmatch(r"\d{2}:\d{2}", a["time"]):
                    return 400, {"error": f"alarm: time {a['time']!r}: want HH:MM"}, h
                if a.get("sound", "").startswith("upload:") and a["sound"][7:] not in self.sounds:
                    return 400, {"error": "alarm: no such upload"}, h
            self.alarms = obj
            log("alarms saved")
            return 200, self.alarms_obj(), h
        if path.startswith("/api/action/"):
            name = path[len("/api/action/"):]
            value = q.get("value", [None])[0]
            self.actions.append((name, value))
            if name == "alarms_off":
                on = float(value) != 0
                if on and self.ringing:
                    self.ringing = False
                    log("alarm stopped")
                self.all_off = on
                log("all alarms switched off" if on else "alarms back on")
                return 200, {"ok": True}, h
            if name == "alarm_preview":
                return 200, {"ok": True}, h
            if name == "volume":
                self.volume = float(value)
                return 200, {"ok": True}, h
            if name == "stop_playing":
                self.source = ""
                log("playback stopped")
                return 200, {"ok": True}, h
            if name.startswith("sound_upload:"):
                if name[len("sound_upload:"):] not in self.sounds:
                    return 400, {"error": "no such sound: upload:" + name[len("sound_upload:"):]}, h
                log("alarm sound preview")
                return 200, {"ok": True}, h
            return 400, {"error": f"unknown action {name!r}"}, h

        # ---- sounds ----
        if path == "/api/sounds" and method == "GET":
            return 200, self.sounds_obj(), h
        if path == "/api/sounds" and method == "POST":
            if not body.startswith(b"RIFF") or body[8:12] != b"WAVE":
                return 415, {"error": "not an MP3, FLAC or WAV file"}, h
            sid = hashlib.sha256(body).hexdigest()[:16]
            secs = (len(body) - 44) / 2 / 16000
            e = {"id": sid, "sound": "upload:" + sid, "name": q.get("name", [""])[0], "bytes": 100, "seconds": round(secs, 1),
                 "format": "flac", "created": "2026-12-01T12:00:00+02:00", "used_by": [], "used_by_profiles": [],
                 "kind": "file", "role": q.get("role", ["music"])[0]}
            self.sounds[sid] = e
            log("web: alarm sound stored")
            return 200, e, h
        if path == "/api/sounds/tts/engines":
            if not self.ha_rest:
                return 503, {"error": "the Home Assistant API is not set up"}, h
            return 200, {"engines": [{"entity_id": "tts.piper", "name": "Piper"}]}, h
        if path == "/api/sounds/tts" and method == "POST":
            if not self.ha_rest:
                return 503, {"error": "the Home Assistant API is not set up"}, h
            if self.tts_fail:
                return 502, {"error": "Home Assistant: connection refused"}, h
            sid = hashlib.sha256(obj["text"].encode()).hexdigest()[:16]
            e = {"id": sid, "sound": "upload:" + sid, "name": obj["text"], "bytes": 2000, "seconds": 1.2, "format": "flac",
                 "created": "2026-12-01T12:00:00+02:00", "used_by": [], "used_by_profiles": [], "kind": "tts",
                 "role": "message", "text": obj["text"], "engine": obj["engine"], "voice": "", "language": ""}
            self.sounds[sid] = e
            return 200, e, h
        mm = re.fullmatch(r"/api/sounds/([0-9a-f]{16})/role", path)
        if mm and method == "POST":
            if self.fail_role:
                return 500, {"error": "boom"}, h
            if mm.group(1) not in self.sounds:
                return 404, {"error": "no such sound"}, h
            if obj.get("role") not in ("music", "message"):
                return 400, {"error": "role: want music or message"}, h
            self.sounds[mm.group(1)]["role"] = obj["role"]
            return 200, self.sounds_obj(), h
        mm = re.fullmatch(r"/api/sounds/([0-9a-f]{16})", path)
        if mm and method == "DELETE":
            sid = mm.group(1)
            if sid not in self.sounds:
                return 404, {"error": "no such sound"}, h
            if any(a.get("sound") == "upload:" + sid for a in self.alarms):
                return 409, {"error": "the sound is used by an alarm"}, h
            del self.sounds[sid]
            return 200, self.sounds_obj(), h

        # ---- radio, USB, HA, Wi-Fi, sleep, logs ----
        if path == "/api/radio" and method == "GET":
            if not self.radio_on:
                return 404, {"error": "no radio on this clock"}, h
            return 200, {"stick": "RTL2838UHIDIR", "found": True, "playing": self.radio_playing, "searching": False,
                         "band": [87500000, 108000000], "stations": [{"hz": 91200000, "name": "Radio"}], "last": 91200000,
                         "favs": [], "stream": "/radio/secret-token.flac"}, h
        if path == "/api/radio/play":
            self.radio_playing = obj["hz"]
            self.source = "fm"
            log("web: radio play")
            return 200, {"stick": "RTL2838UHIDIR", "found": True, "playing": self.radio_playing, "band": [87500000, 108000000],
                         "stations": [], "last": self.radio_playing, "favs": []}, h
        if path == "/api/radio/stop":
            self.radio_playing = 0
            self.source = ""
            log("radio stopped")
            return 200, {"stick": "RTL2838UHIDIR", "found": True, "playing": 0, "band": [87500000, 108000000],
                         "stations": [], "last": 91200000, "favs": []}, h
        if path == "/api/usb":
            return 200, {"mode": "adb", "device": "", "mounted": False, "attached": [], "switching": False, "adb": True}, h
        if path == "/api/usb/library":
            return 200, {"drive": "", "scanning": False, "done": 0, "total": 0, "gen": 0, "count": 0}, h
        if path == "/api/ha":
            return 200, {"token_set": self.ha_rest, "configured": self.ha_rest}, h
        if path == "/api/ha/entities":
            if not self.ha_rest:
                return 503, {"error": "the Home Assistant API is not set up"}, h
            return 200, {"entities": [{"id": "weather.home", "name": "Home", "state": "cloudy"}]}, h
        if path == "/api/wifi":
            return 200, {"status": {"state": "COMPLETED", "ssid": "fake-net", "bssid": "00:11:22:33:44:55", "id": 0,
                                     "freq": 2412, "ip": "192.0.2.58", "signal": -52, "job": {"state": ""}},
                         "saved": [{"id": 0, "ssid": "fake-net", "current": True}]}, h
        if path == "/api/sleep" and method == "GET":
            left = max(0, int(self.timer_end - time.monotonic())) if self.timer_end else 0
            return 200, {"sound": self.sleep_sound, "sounds": [{"id": "rain", "name": "Rain"}],
                         "timer_choices": [15, 30, 45, 60, 90, 120], "timer_left": left, "timer_total": self.timer_total,
                         "last_timer": self.last_timer}, h
        if path == "/api/sleep" and method == "POST":
            if "timer" in obj:
                minutes = obj["timer"]
                self.timer_total = minutes * 60
                self.timer_end = time.monotonic() + minutes * 60 if minutes else 0
                self.last_timer = minutes
                log("web: sleep timer")
            if "sound" in obj:
                self.sleep_sound = obj["sound"]
            left = max(0, int(self.timer_end - time.monotonic())) if self.timer_end else 0
            return 200, {"sound": self.sleep_sound, "sounds": [], "timer_choices": [15], "timer_left": left,
                         "timer_total": self.timer_total, "last_timer": self.last_timer}, h
        if path == "/api/logs":
            if self.log_error and self.errors_sent == 0 and q.get("n") == ["1000"]:  # the check's read, not the start's
                self.errors_sent += 1
                self.log.append(f'{stamp()}level=ERROR msg="audio output" err="write: broken pipe"')
            n = int(q.get("n", ["300"])[0])
            return 200, {"lines": self.log[-n:]}, h
        return 404, {"error": "no " + path}, h

    def alarms_obj(self):
        now = self.now()
        nxt = {}
        if not self.all_off:
            due = sorted((a["time"], a) for a in self.alarms if a.get("on") and a["time"] > now.strftime("%H:%M"))
            if due:
                nxt = {"at": f"{now.strftime('%Y-%m-%d')}T{due[0][0]}:00+02:00", "id": due[0][1]["id"], "label": due[0][1].get("label", "")}
        return {"radio_stick": self.radio_on, "usb_mode": "adb", "today": now.strftime("%Y-%m-%d"), "alarms": self.alarms,
                "next": nxt, "snoozed_until": "", "ringing": self.ringing, "all_off": self.all_off,
                "time_known": True, "snooze_minutes": self.config["voice"]["snooze_minutes"] or 10, "max": 10}

    def sounds_obj(self):
        out = []
        for e in self.sounds.values():
            e = dict(e)
            e["used_by"] = [a["time"] for a in self.alarms if a.get("sound") == e["sound"] or a.get("speech") == e["sound"]]
            out.append(e)
        return {"sounds": out, "bytes": {"used": 100 * len(out), "max": 30000000}}

    def update(self):
        """The alarm tick: a one-time alarm whose moment came rings (and switches itself off)."""
        if self.all_off:
            return
        hm = self.now().strftime("%H:%M")
        for a in self.alarms:
            if a.get("on") and not a.get("days") and a["time"] <= hm and (a["id"], a["time"]) not in self.rang:
                self.rang.append((a["id"], a["time"]))
                self.ringing = True
                a["on"] = False
                self.log.append(f'{self.now().strftime("time=%Y-%m-%dT%H:%M:%S.000+02:00")} level=INFO msg="alarm ringing" time={a["time"]} label="smoke test"')


class SmokeCase(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.fakes = []
        self.old = smoke.POLL, smoke.TIMER_TICK, os.environ.get("CLOCK_PW")
        smoke.POLL, smoke.TIMER_TICK = 0.2, 1.1  # the real 2 s polls would make the tests crawl
        os.environ["CLOCK_PW"] = "pw"  # the fake's password unless a test says otherwise

    def tearDown(self):
        for f in self.fakes:
            f.stop()
        smoke.POLL, smoke.TIMER_TICK, pw = self.old
        if pw is None:
            os.environ.pop("CLOCK_PW", None)
        else:
            os.environ["CLOCK_PW"] = pw
        self.tmp.cleanup()

    def fake(self, **kw):
        f = FakeClock(**kw)
        self.fakes.append(f)
        return f

    def run_smoke(self, fake, *args, env=None):
        report = os.path.join(self.tmp.name, "report.json")
        out = io.StringIO()
        old_pw = os.environ.get("CLOCK_PW")
        if env:
            os.environ["CLOCK_PW"] = env
        try:
            with contextlib.redirect_stdout(out):
                code = smoke.main(["-a", fake.base, "--report", report, "--timeout", "3", *args])
        finally:
            os.environ["CLOCK_PW"] = old_pw
        text = out.getvalue()
        with open(report) as f:
            rep = json.load(f)
        return code, text, rep

    @staticmethod
    def by_id(rep):
        return {c["id"]: c for c in rep["checks"]}


class LoginTests(SmokeCase):
    def test_list_prints_the_checks(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            code = smoke.main(["--list"])
        self.assertEqual(code, 0)
        for cid in ("status", "config", "alarms", "tts", "end"):
            self.assertIn(cid, out.getvalue())
        self.assertEqual([c for c, _, _ in smoke.CHECKS], ["status", "config", "alarms", "alloff", "timer", "sounds",
                                                           "profiles", "tts", "radio", "usb", "ha", "wifi", "logs", "end"])

    def test_password_login(self):
        f = self.fake()
        code, text, rep = self.run_smoke(f, "--password-env", "CLOCK_PW")
        self.assertEqual(code, 0, text)
        self.assertIn("logged in (password) as smoke on Linux", text)
        self.assertEqual(len(f.sessions), 1)
        self.assertEqual(self.by_id(rep)["status"]["status"], "PASS")
        self.assertIn("clockd 0.0.0-fake", self.by_id(rep)["status"]["note"])

    def test_wrong_password_is_exit_2(self):
        f = self.fake()
        code, text, _ = self.run_smoke(f, "--password-env", "CLOCK_PW", env="nope")
        self.assertEqual(code, 2)
        self.assertIn("wrong password", text)
        self.assertEqual(f.sessions, set())
        self.assertEqual(f.actions, [])  # nothing ran

    def test_unreachable_clock_is_exit_2_with_a_clear_line(self):
        f = self.fake()
        f.stop()
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            code = smoke.main(["-a", f.base, "--password-env", "CLOCK_PW", "--timeout", "1"])
        self.assertEqual(code, 2)
        self.assertIn("did not answer", out.getvalue())

    def test_button_login_when_there_is_no_password(self):
        f = self.fake(password=None, approve_after=0.5)
        code, text, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", env="x")
        self.assertEqual(code, 0, text)
        self.assertIn("no password is set; log in with the button on the clock; the button then", text)
        self.assertIn("code 1234", text)
        self.assertIn("logged in (button)", text)
        self.assertEqual(f.pending, None)  # collected

    def test_button_login_denied_or_expired(self):
        f = self.fake(password=None, approve_after=None, ttl=1)
        t = time.monotonic()
        with self.assertRaises(smoke.LoginFailed):
            with contextlib.redirect_stdout(io.StringIO()):
                smoke.login(smoke.Clock(f.base, 1.0, 6.0), None)
        self.assertLess(time.monotonic() - t, 10)
        self.assertEqual(f.pending, None)  # cancelled

    def test_cookie_file_keeps_the_session_for_the_next_run(self):
        f = self.fake()
        jar = os.path.join(self.tmp.name, "cookies.txt")
        code, text, _ = self.run_smoke(f, "--password-env", "CLOCK_PW", "--cookie-file", jar)
        self.assertEqual(code, 0, text)
        self.assertTrue(os.path.exists(jar))
        self.assertEqual(oct(os.stat(jar).st_mode & 0o777), "0o600")
        f.password = "changed"  # the password is no longer the way in
        code, text, _ = self.run_smoke(f, "--cookie-file", jar)
        self.assertEqual(code, 0, text)
        self.assertIn("logged in (saved session)", text)
        # a token alone in the file works too; an expired one falls back to a login
        with open(jar) as fh:
            line = [l for l in fh if "clockd_session" in l][0]
        token = line.split("\t")[-1].strip()
        self.assertEqual(len(token), 64)
        with open(jar, "w") as fh:
            fh.write(token + "\n")
        code, text, _ = self.run_smoke(f, "--cookie-file", jar)
        self.assertEqual(code, 0, text)
        self.assertIn("logged in (saved session)", text)
        f.sessions.clear()
        code, text, _ = self.run_smoke(f, "--cookie-file", jar, "--password-env", "CLOCK_PW", env="changed")
        self.assertEqual(code, 0, text)
        self.assertIn("logged in (password)", text)


class RunTests(SmokeCase):
    def test_full_run_passes_and_leaves_the_clock_as_it_was(self):
        f = self.fake()
        cfg0 = json.loads(json.dumps(f.config))
        alarms0 = json.loads(json.dumps(f.alarms))
        code, text, rep = self.run_smoke(f, "--password-env", "CLOCK_PW")
        self.assertEqual(code, 0, text)
        got = self.by_id(rep)
        self.assertEqual([c["id"] for c in rep["checks"]], [c for c, _, _ in smoke.CHECKS])
        for cid, c in got.items():
            self.assertIn(c["status"], ("PASS", "SKIP"), f"{cid}: {c['note']}")
        self.assertEqual(got["tts"]["status"], "SKIP")  # no REST API on the fake
        self.assertIn("REST API not set up", got["ha"]["note"])
        self.assertIn("stick RTL2838UHIDIR (found)", got["radio"]["note"])
        self.assertIn("rang with a silent uploaded file", got["alarms"]["note"])
        self.assertIn("stopped with all-off", got["alarms"]["note"])
        self.assertIn("the log has the ringing line", got["alarms"]["note"])
        self.assertIn("settings changed, read back and restored", got["config"]["note"])
        self.assertEqual(rep["config"]["failed"], [])
        for p in ("ha_api.url", "timezone", "ntp_server", "voice.alarm_profiles", "voice.mic_source"):
            self.assertIn(p, rep["config"]["skipped"], p)
        self.assertNotIn("ha_api.allow_http", rep["config"]["changed"])
        self.assertIn("wake_words", rep["config"]["changed"])  # the fake has a second model
        for p in ("voice.wake_custom", "voice.wake_thresholds", "label", "voice.log_texts", "leds.speak_peak", "leds.think_style", "line_out.channels"):
            self.assertIn(p, rep["config"]["changed"], p)
        self.assertEqual(rep["left_behind"], [])
        self.assertEqual(f.config, cfg0)
        self.assertEqual(f.alarms, alarms0)
        self.assertEqual(f.sounds, {})
        self.assertFalse(f.all_off)
        self.assertFalse(f.ringing)
        self.assertEqual(f.volume, 0.5)
        self.assertEqual(f.timer_end, 0)
        self.assertEqual(len(f.rang), 1)
        self.assertIn("no errors", got["logs"]["note"])
        self.assertIn("no restart", got["end"]["note"])
        self.assertIn("14 checks in", text)
        self.assertRegex(text, r"  tts\s+SKIP\s+[\d.]+\n")  # the summary table has every check
        self.assertIn("  skipped tts: Home Assistant's REST API is not set up", text)
        self.assertIn("report:", text)

    def test_a_setting_that_does_not_stick_fails_and_is_restored(self):
        f = self.fake(sticky=["display.brightness"])
        code, text, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", "--only", "config")
        self.assertEqual(code, 1)
        got = self.by_id(rep)
        self.assertEqual(got["config"]["status"], "FAIL")
        self.assertIn("display.brightness: set 11, the clock kept 10", got["config"]["note"])
        self.assertEqual(rep["config"]["failed"], ["display.brightness: set 11, the clock kept 10"])
        self.assertEqual(f.config["display"]["brightness"], 10)
        self.assertEqual(f.config, initial_config())  # everything else back too

    def test_a_setting_left_different_at_the_end_fails_the_check(self):
        f = self.fake(sticky=["display.brightness"])
        f.config["display"]["brightness"] = 12  # the fake now answers 12 whatever comes: nothing sticks, nothing restores
        code, _, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", "--only", "config")
        self.assertEqual(code, 1)
        self.assertEqual(self.by_id(rep)["config"]["status"], "FAIL")

    def test_the_alarm_sound_is_uploaded_silent_and_used_by_the_test_alarm(self):
        f = self.fake()
        seen = []
        orig = f.dispatch

        def spy(method, path, q, body, cookie):
            if path == "/api/alarms" and method == "POST" and len(json.loads(body)) > 1:
                seen.append(json.loads(body)[-1])
            if path == "/api/sounds" and method == "POST":
                seen.append(("upload", len(body), body[:4], q.get("role")))
            return orig(method, path, q, body, cookie)

        f.dispatch = spy
        code, text, _ = self.run_smoke(f, "--password-env", "CLOCK_PW", "--only", "alarms")
        self.assertEqual(code, 0, text)
        upload, alarm = seen[0], seen[1]
        self.assertEqual(upload[1], 44 + 2 * 16000 * 2)  # 2 s of 16 kHz mono 16-bit silence
        self.assertEqual(upload[2], b"RIFF")
        silent = smoke.silent_wav(2.0)
        self.assertEqual(alarm["sound"], "upload:" + hashlib.sha256(silent).hexdigest()[:16])
        self.assertEqual((alarm["speech"], alarm["profile"], alarm["fade"], alarm["label"]), ("off", "none", 3, "smoke test"))
        self.assertEqual(alarm["id"], "smoke")
        self.assertFalse(alarm.get("days"))
        self.assertEqual(f.sounds, {})
        self.assertEqual(f.alarms, [{"id": "a1", "time": "07:00", "days": [1, 2, 3, 4, 5], "on": True, "label": "week"}])
        # the stop came through all-off, and the flag went back
        self.assertEqual([a for a in f.actions if a[0] == "alarms_off"], [("alarms_off", "1"), ("alarms_off", "0")])
        self.assertTrue(any("alarm stopped" in l for l in f.log))

    def test_restore_when_a_check_fails_halfway(self):
        f = self.fake(fail_role=True, fail_profile_default=True)
        cfg0 = json.loads(json.dumps(f.config))
        code, text, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", "--only", "sounds,profiles")
        self.assertEqual(code, 1)
        got = self.by_id(rep)
        self.assertEqual(got["sounds"]["status"], "FAIL")
        self.assertIn("500", got["sounds"]["note"])
        self.assertEqual(got["profiles"]["status"], "FAIL")
        self.assertEqual(f.sounds, {})  # the upload went with the check's finally
        self.assertEqual(f.config, cfg0)  # and the profile that did get stored was removed again
        self.assertEqual([c for c in got], ["sounds", "profiles"])

    def test_the_timer_is_stopped_when_a_check_fails_after_starting_it(self):
        f = self.fake()
        f.fail_role = False
        orig = f.dispatch
        calls = {"n": 0}

        def boom(method, path, q, body, cookie):
            if path == "/api/sleep" and method == "POST" and json.loads(body) == {"timer": 0}:
                calls["n"] += 1
                if calls["n"] == 1:
                    return 500, {"error": "boom"}, {}
            return orig(method, path, q, body, cookie)

        f.dispatch = boom
        code, _, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", "--only", "timer")
        self.assertEqual(code, 1)
        self.assertEqual(self.by_id(rep)["timer"]["status"], "FAIL")
        self.assertEqual(f.timer_end, 0)  # the finally stopped it

    def test_skips_when_a_feature_is_absent(self):
        f = self.fake(radio=False, ha=False)
        code, text, rep = self.run_smoke(f, "--password-env", "CLOCK_PW")
        self.assertEqual(code, 0, text)
        got = self.by_id(rep)
        self.assertEqual(got["radio"]["status"], "SKIP")
        self.assertEqual(got["radio"]["note"], "no radio on this clock")
        self.assertEqual(got["ha"]["status"], "SKIP")
        self.assertEqual(got["tts"]["status"], "SKIP")
        self.assertIn("Home Assistant not connected", got["status"]["note"])

    def test_skips_when_something_rings_or_a_timer_runs(self):
        f = self.fake()
        f.ringing = True
        code, _, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", "--only", "alarms,alloff")
        self.assertEqual(code, 0)
        got = self.by_id(rep)
        self.assertEqual(got["alarms"]["note"], "an alarm is ringing now")
        self.assertEqual(got["alloff"]["note"], "an alarm is ringing now")
        f.ringing = False
        f.timer_end = time.monotonic() + 600
        f.timer_total = 600
        code, _, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", "--only", "timer")
        self.assertEqual(code, 0)
        self.assertIn("a sleep timer is running", self.by_id(rep)["timer"]["note"])
        self.assertGreater(f.timer_end, time.monotonic())  # left alone

    def test_only_runs_the_named_checks(self):
        f = self.fake()
        code, text, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", "--only", "wifi,logs")
        self.assertEqual(code, 0, text)
        self.assertEqual([c["id"] for c in rep["checks"]], ["wifi", "logs"])
        self.assertIn("fake-net, 2412 MHz, signal -52 dBm, 1 saved network", self.by_id(rep)["wifi"]["note"])
        self.assertEqual(f.sounds, {})
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            with self.assertRaises(SystemExit):
                smoke.main(["-a", f.base, "--only", "wifi,nosuch"])
        self.assertIn("no such check: nosuch", err.getvalue())

    def test_a_new_error_line_fails_the_log_check(self):
        f = self.fake(log_error=True)
        code, text, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", "--only", "logs")
        self.assertEqual(code, 1)
        got = self.by_id(rep)["logs"]
        self.assertEqual(got["status"], "FAIL")
        self.assertIn("1 ERROR lines since the start", got["note"])
        self.assertIn("audio output", got["note"])
        self.assertIn('level=ERROR', rep["log"]["errors"][0])

    def test_with_allow_sound_the_radio_and_the_timer_sound_are_heard(self):
        f = self.fake()
        code, text, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", "--allow-sound", "--only", "radio,timer,alarms")
        self.assertEqual(code, 0, text)
        got = self.by_id(rep)
        self.assertIn("played 91.2 MHz on the speaker and stopped", got["radio"]["note"])
        self.assertIn("timer sound preview played", got["timer"]["note"])
        self.assertIn("with the clock's own alarm settings", got["alarms"]["note"])
        self.assertEqual(f.radio_playing, 0)
        self.assertEqual(f.source, "")
        self.assertEqual(f.sounds, {})  # no silent file was needed

    def test_tts_render_when_the_rest_api_is_set_up(self):
        f = self.fake(ha_rest=True)
        code, text, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", "--only", "tts,ha")
        self.assertEqual(code, 0, text)
        got = self.by_id(rep)
        self.assertIn("1 engines; rendered a short text with tts.piper", got["tts"]["note"])
        self.assertIn("1 weather entities", got["ha"]["note"])
        self.assertEqual(f.sounds, {})  # the clip was deleted
        f = self.fake(ha_rest=True, tts_fail=True)
        code, _, rep = self.run_smoke(f, "--password-env", "CLOCK_PW", "--only", "tts")
        self.assertEqual(code, 1)
        self.assertIn("Home Assistant's side failed the render", self.by_id(rep)["tts"]["note"])

    def test_the_report_holds_no_session_or_stream_token(self):
        f = self.fake()
        code, text, rep = self.run_smoke(f, "--password-env", "CLOCK_PW")
        self.assertEqual(code, 0)
        blob = json.dumps(rep) + text
        self.assertNotIn("secret-token", blob)
        for tok in f.sessions:
            self.assertNotIn(tok, blob)
        self.assertNotIn("pw", rep["checks"][0]["note"])


class HelperTests(unittest.TestCase):
    def test_silent_wav(self):
        w = smoke.silent_wav(0.5)
        self.assertEqual(w[:4], b"RIFF")
        self.assertEqual(w[8:12], b"WAVE")
        self.assertEqual(len(w), 44 + 16000)
        self.assertEqual(set(w[44:]), {0})
        self.assertNotEqual(smoke.silent_wav(0.5), smoke.silent_wav(2.0))

    def test_next_ring_is_one_to_two_minutes_out(self):
        now = dt.datetime(2026, 12, 1, 12, 0, 0)
        self.assertEqual(smoke.next_ring(now, 60), ("12:01", 60.0))
        self.assertEqual(smoke.next_ring(dt.datetime(2026, 12, 1, 12, 0, 0, 100000), 60), ("12:02", 119.9))
        self.assertEqual(smoke.next_ring(dt.datetime(2026, 12, 1, 23, 59, 30), 60), ("00:01", 90.0))

    def test_paths_and_values(self):
        cfg = {"a": {"b": 1}}
        smoke.set_path(cfg, "a.c.d", 5)
        smoke.set_path(cfg, "x", True)
        self.assertEqual(smoke.flatten(cfg), {"a.b": 1, "a.c.d": 5, "x": True})
        self.assertEqual(smoke.get_path(cfg, "a.c.d"), 5)
        with self.assertRaises(KeyError):
            smoke.get_path(cfg, "a.z")
        self.assertEqual(smoke.other_option([5, 10, 15], 10), 15)
        self.assertEqual(smoke.other_option([5, 10, 15], 7), 5)
        self.assertEqual(smoke.other_number((1, 16, 1), 16), 15)
        self.assertEqual(smoke.other_number((0.1, 0.9, 0.05), 0.35), 0.4)
        self.assertEqual(smoke.other_number((0.1, 0.9, 0.05), 0), 0.1)
        self.assertEqual(smoke.parse_clock_time("2026-12-01 12:34:56 EET"), dt.datetime(2026, 12, 1, 12, 34, 56))
        self.assertIsNone(smoke.parse_clock_time(""))
        self.assertEqual(smoke.log_level('time=2026-12-01T12:00:00.000+02:00 level=ERROR msg="x y"'), "ERROR")
        self.assertEqual(smoke.hm("2026-12-01T12:02:00+02:00"), "12:02")
        self.assertEqual(smoke.lines_after("a", ["a", "b", "c"], None), ["b", "c"])
        self.assertEqual(smoke.lines_after(None, ["time=2026-12-01T12:00:05+02:00 level=INFO msg=x"],
                                          dt.datetime(2026, 12, 1, 12, 0, 0)), ["time=2026-12-01T12:00:05+02:00 level=INFO msg=x"])

    def test_the_wake_thresholds_are_one_map_value_on_the_grid(self):
        class Models:  # a run that answers the wake model list
            def get(self, path):
                return {"models": [{"id": "okay_nabu"}, {"id": "hey_jarvis"}]}

        class NoModels:
            def get(self, path):
                return {}

        flat = smoke.flatten({"voice": {"wake_thresholds": {"okay_nabu": 0.9}, "wake_custom": False}})
        self.assertEqual(flat, {"voice.wake_thresholds": {"okay_nabu": 0.9}, "voice.wake_custom": False})
        self.assertEqual(smoke.flatten({"voice": {"wake_thresholds": None}}), {"voice.wake_thresholds": None})
        self.assertEqual(smoke.flatten({"voice": {"other": {"a": 1}}}), {"voice.other.a": 1})  # only the map setting stays whole
        alt = lambda cur, run=Models(): smoke.alt_value("voice.wake_thresholds", "thresholds", cur, {}, run)
        self.assertEqual(alt(None), ({"okay_nabu": 0.905}, None))  # nothing yet: the first word, a step over 0.90
        self.assertEqual(alt({}), ({"okay_nabu": 0.905}, None))
        self.assertEqual(alt({"okay_nabu": 0.9}), ({"hey_jarvis": 0.905}, None))  # a word without one comes
        self.assertEqual(alt({"okay_nabu": 0.9, "hey_jarvis": 0.7}), ({"okay_nabu": 0.905}, None))
        self.assertEqual(alt({"okay_nabu": 0.995, "hey_jarvis": 0.5}), ({"okay_nabu": 0.99}, None))  # the top of the grid steps down
        self.assertEqual(alt({"okay_nabu": 0.5, "hey_jarvis": 0.5}), ({"okay_nabu": 0.505}, None))
        self.assertEqual(alt({}, NoModels()), (None, "no wake word models installed"))
        for cur in (None, {}, {"okay_nabu": 0.9}, {"okay_nabu": 0.995}):
            v, why = alt(cur)
            for word, t in v.items():
                self.assertIn(word, ("okay_nabu", "hey_jarvis"))
                self.assertGreaterEqual(t, smoke.THRESHOLD_LO)
                self.assertLessEqual(t, smoke.THRESHOLD_HI)
                self.assertAlmostEqual(round(t / smoke.THRESHOLD_STEP), t / smoke.THRESHOLD_STEP, places=9)  # on the grid

    def test_the_page_field_table_covers_the_page(self):
        paths = [p for p, _ in smoke.PAGE_FIELDS]
        self.assertEqual(len(paths), len(set(paths)), "a field is listed twice")
        page = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "internal", "web", "ui", "index.html")
        with open(page, encoding="utf-8") as f:
            html = f.read()
        named = set(re.findall(r'name="([a-z_]+\.[a-z_0-9]+)"', html)) | {"timezone", "weather_entity", "time_source",
                                                                      "ntp_server", "ntp_interval_minutes",
                                                                      "update_check", "update_ha"}
        missing = named - set(paths)
        self.assertEqual(missing, set(), f"the page edits fields the smoke test does not know: {sorted(missing)}")
        for k in ("listening", "thinking", "responding", "muted", "ringing"):
            self.assertIn("leds." + k, paths)
        self.assertIn("wake_words", paths)
        self.assertIn("voice.wake_thresholds", paths)  # a map (the page's inputs are named per word): one value
        self.assertIn("label", paths)  # a top-level name the pattern above does not match
        for p in smoke.MAP_FIELDS:
            self.assertIn(p, paths, "a map setting the table does not change")


if __name__ == "__main__":
    unittest.main()
