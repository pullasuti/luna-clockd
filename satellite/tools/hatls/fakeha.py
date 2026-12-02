#!/usr/bin/env python3
"""fakeha.py - a fake Home Assistant over HTTPS, for a live test of clockd's
Home Assistant API connection (web UI: Home Assistant > API) from a clock on
the LAN. Python 3 standard library only; openssl makes the certificate.

It answers the REST calls clockd makes (satellite/internal/haapi):

  GET  /api/                      {"message": "API running."}    the connection test
  GET  /api/config                version, location_name, time_zone
  GET  /api/states                the entities: weather.home, weather.cabin, sun.sun
  GET  /api/states/<entity_id>    one entity (404 when unknown)
  POST /api/tts_get_url           where the spoken clip is: /api/tts_proxy/test.flac
  GET  /api/tts_proxy/<file>      a short generated tone (WAV bytes)
  GET  /media/<file>.flac|mp3|wav the same tone (no token needed)

Every /api/ call without the Bearer token, or with another one, is 401, as
Home Assistant answers. Each request prints one line: method, path, client,
and whether the token matched (token-ok, token-wrong, no-token).

    python3 tools/hatls/fakeha.py                           # fakeha.local, port 8443
    python3 tools/hatls/fakeha.py --ip 192.0.2.20 --port 8123 --token my-token
    python3 tools/hatls/fakeha.py --wrong-name              # a certificate for another name
    python3 tools/hatls/fakeha.py --expired                 # a certificate that is no longer valid
    python3 tools/hatls/fakeha.py --cert c.pem --key k.pem  # reuse a pair

At start it prints the URL to enter on the clock and the certificate's
SHA-256 fingerprint: lowercase hex of sha256 over the leaf certificate's DER,
the form clockd pins. The self-signed certificate (EC prime256v1, CN and SAN
DNS:<name>, SAN IP:<ip>) is made in a temp dir that goes away at exit.

Nothing is played here. The tone is only served, and it is quiet (amplitude
0.1) because the clock will play it: 1 s of 440 Hz, 16 kHz mono.
"""

import argparse
import hashlib
import http.server
import io
import ipaddress
import json
import math
import os
import re
import shutil
import signal
import socket
import ssl
import struct
import subprocess
import sys
import tempfile
import wave
from typing import cast

NAME = "fakeha.local"
TOKEN = "test-token"
NAME_RE = re.compile(r"^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$")
EXPIRED_FROM, EXPIRED_TO = "20200101000000Z", "20210101000000Z"  # valid in 2020 only
PROXY_RE = re.compile(r"^/api/tts_proxy/[^/]+$")  # Home Assistant names clips "<md5>_flac"
MEDIA_RE = re.compile(r"^/media/[^/]+\.(flac|mp3|wav)$")

CONFIG = {"version": "2026.11.3", "location_name": "Fake", "time_zone": "Europe/Helsinki"}
STAMP = "2026-12-02T10:00:00.000000+02:00"


def entities():
    """A few states in Home Assistant's form."""
    def e(entity_id, state, friendly_name, **attributes):
        attributes["friendly_name"] = friendly_name
        return {"entity_id": entity_id, "state": state, "attributes": attributes,
                "last_changed": STAMP, "last_updated": STAMP}
    return [e("weather.home", "sunny", "Home", temperature=21, humidity=40, temperature_unit="C"),
            e("weather.cabin", "cloudy", "Cabin", temperature=-3, humidity=80, temperature_unit="C"),
            e("sun.sun", "above_horizon", "Sun", elevation=12, azimuth=180)]


def tone():
    """1 s of 440 Hz at 16 kHz mono, amplitude 0.1, as a WAV file's bytes."""
    rate, amp = 16000, 0.1
    frames = b"".join(struct.pack("<h", int(amp * 32767 * math.sin(2 * math.pi * 440 * i / rate)))
                      for i in range(rate))
    buf = io.BytesIO()
    with wave.open(buf, "wb") as w:
        w.setnchannels(1)
        w.setsampwidth(2)
        w.setframerate(rate)
        w.writeframes(frames)
    return buf.getvalue()


def openssl_has_dates():
    """Whether openssl req knows -not_before/-not_after (for --expired)."""
    try:
        r = subprocess.run(["openssl", "req", "-help"], capture_output=True, text=True)
    except OSError:
        return False
    return "-not_before" in r.stdout + r.stderr


def make_cert(directory, name, ip, expired=False):
    """A self-signed certificate for name (CN and SAN DNS:name, plus SAN
    IP:ip when ip is set) with its key, made by openssl req into directory:
    (cert, key). expired: valid in 2020 only (needs an openssl with
    -not_before; RuntimeError otherwise)."""
    if not NAME_RE.match(name):
        raise ValueError(f"{name!r} is not a host name")
    if ip:
        ipaddress.ip_address(ip)  # ValueError when it is not an address
    cert, key = os.path.join(directory, "cert.pem"), os.path.join(directory, "key.pem")
    cmd = ["openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1",
           "-nodes", "-sha256", "-subj", f"/CN={name}", "-keyout", key, "-out", cert,
           "-addext", "subjectAltName=DNS:" + name + (f",IP:{ip}" if ip else "")]
    if expired:
        if not openssl_has_dates():
            raise RuntimeError("this openssl req has no -not_before/-not_after: cannot make an "
                               "expired certificate (OpenSSL 3.4 or newer has them)")
        cmd += ["-not_before", EXPIRED_FROM, "-not_after", EXPIRED_TO]
    else:
        cmd += ["-days", "30"]
    r = subprocess.run(cmd, capture_output=True, text=True)
    if r.returncode != 0:
        raise RuntimeError("openssl req failed: " + r.stderr.strip())
    return cert, key


def fingerprint(cert):
    """sha256 over the certificate file's DER, lowercase hex: what clockd pins."""
    with open(cert, encoding="ascii") as f:
        der = ssl.PEM_cert_to_DER_cert(f.read())
    return hashlib.sha256(der).hexdigest()


def lan_ip():
    """This computer's address on the LAN the clock will reach, or "" (the
    UDP connect sends nothing: the route picks the interface)."""
    s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    try:
        s.connect(("192.0.2.1", 9))  # TEST-NET-1: never routed, so nothing leaves
        return s.getsockname()[0]
    except OSError:
        return ""
    finally:
        s.close()


class Handler(http.server.BaseHTTPRequestHandler):
    server_version = "FakeHA/1.0"
    protocol_version = "HTTP/1.1"  # keep-alive: clockd keeps one connection

    def log_message(self, format, *args):  # the one line per request is ours
        pass

    def handle(self):
        try:
            super().handle()
        except (ConnectionError, TimeoutError, ssl.SSLError):
            self.close_connection = True  # a TLS probe that sent no request (openssl s_client)

    def do_GET(self):
        self.answer("GET")

    def do_POST(self):
        self.answer("POST")

    def answer(self, method):
        srv = cast(FakeHA, self.server)  # typeshed only knows BaseServer
        path = self.path.partition("?")[0]
        auth = self.headers.get("Authorization", "")
        token = auth[7:].strip() if auth.startswith("Bearer ") else ""
        matched = "no-token" if not token else ("token-ok" if token == srv.token else "token-wrong")
        n = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(n) if n > 0 else b""  # always drained: the connection stays usable
        srv.log(f"{method} {self.path} {self.client_address[0]} {matched}")
        if path.startswith("/api/") and token != srv.token:
            return self.json({"message": "Unauthorized"}, 401)
        if method == "GET" and path == "/api/":
            return self.json({"message": "API running."})
        if method == "GET" and path == "/api/config":
            return self.json(srv.config)
        if method == "GET" and path == "/api/states":
            return self.json(srv.entities)
        if method == "GET" and path.startswith("/api/states/"):
            for e in srv.entities:
                if e["entity_id"] == path[len("/api/states/"):]:
                    return self.json(e)
            return self.json({"message": "Entity not found."}, 404)
        if method == "POST" and path == "/api/tts_get_url":
            return self.json(srv.tts_answer(body))
        if method == "GET" and (PROXY_RE.match(path) or MEDIA_RE.match(path)):
            return self.send(srv.tone, "audio/wav")
        return self.json({"message": f"{method} {path}: not part of the fake"}, 404)

    def json(self, obj, status=200):
        self.send(json.dumps(obj).encode(), "application/json", status)

    def send(self, data, ctype, status=200):
        self.send_response(status)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


class FakeHA(http.server.ThreadingHTTPServer):
    """The server: bind (host, port), then TLS with cert/key. log gets one
    line per request (stdout by default)."""

    daemon_threads = True
    allow_reuse_address = True

    def __init__(self, address, cert, key, name=NAME, token=TOKEN, log=None, url_host=None):
        self.name, self.token = name, token
        self.log = log or (lambda line: print(line, flush=True))
        self.config = dict(CONFIG)
        self.entities = entities()
        self.tone = tone()
        self.url_host = url_host  # the host tts_get_url's URL names (default: name)
        super().__init__(address, Handler)
        ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        ctx.load_cert_chain(cert, key)
        self.socket = ctx.wrap_socket(self.socket, server_side=True)

    @property
    def url(self):
        return f"https://{self.url_host or self.name}:{self.server_address[1]}"

    def tts_answer(self, body):
        """tts_get_url's answer: a clip path on this server (test.mp3 when the
        engine was asked for MP3, as clockd's Speech.MP3 does)."""
        ext = "flac"
        try:
            if json.loads(body).get("options", {}).get("preferred_format") == "mp3":
                ext = "mp3"
        except (ValueError, AttributeError):
            pass
        return {"url": f"{self.url}/api/tts_proxy/test.{ext}", "path": f"/api/tts_proxy/test.{ext}"}


def main(argv=None):
    ap = argparse.ArgumentParser(prog="fakeha.py", description=__doc__,
                                 formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--host", default="0.0.0.0", help="to listen on (default 0.0.0.0: every interface)")
    ap.add_argument("--port", type=int, default=8443, help="to listen on (default 8443; 0 picks a free one)")
    ap.add_argument("--name", default=NAME, help=f"the certificate's name, CN and SAN DNS (default {NAME})")
    ap.add_argument("--ip", default=None, help="the LAN address for the SAN (default: this computer's)")
    ap.add_argument("--token", default=TOKEN, help=f"the Bearer token clockd must send (default {TOKEN})")
    ap.add_argument("--cert", help="an existing certificate PEM (with --key) instead of a new one")
    ap.add_argument("--key", help="the certificate's key")
    ap.add_argument("--wrong-name", action="store_true",
                    help="a certificate for another name, to see how the clock reports a name mismatch")
    ap.add_argument("--expired", action="store_true",
                    help="a certificate that is no longer valid (valid in 2020 only)")
    a = ap.parse_args(argv)
    if bool(a.cert) != bool(a.key):
        ap.error("--cert and --key go together")
    tmp = None
    try:
        if a.cert:
            cert, key = a.cert, a.key
        else:
            tmp = tempfile.mkdtemp(prefix="fakeha-")
            cert, key = make_cert(tmp, "other-" + a.name if a.wrong_name else a.name,
                                  None if a.wrong_name else a.ip, expired=a.expired)
        ip = a.ip
        note = ""
        if not ip:
            ip = lan_ip()
            if not ip:
                note = "  (no LAN address found: pass --ip)"
        srv = FakeHA((a.host, a.port), cert, key, a.name, a.token, url_host=ip or a.name)
    except (OSError, ValueError, RuntimeError) as e:
        if tmp:
            shutil.rmtree(tmp, ignore_errors=True)
        sys.exit(f"fakeha: {e}")
    print(f"fakeha: URL {srv.url}   for the clock: Home Assistant > API{note}", flush=True)
    print(f"fakeha: certificate sha256 {fingerprint(cert)}   what the clock pins", flush=True)
    if a.wrong_name:
        print("fakeha: the certificate is for another name: the clock reports it untrusted", flush=True)
    if a.expired:
        print("fakeha: the certificate is no longer valid: the clock reports it untrusted", flush=True)
    print(f"fakeha: token {a.token if a.token == TOKEN else '(custom, not shown)'}; Ctrl-C stops", flush=True)
    signal.signal(signal.SIGTERM, _interrupt)  # a kill cleans up like Ctrl-C
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass
    finally:
        srv.server_close()
        if tmp:
            shutil.rmtree(tmp, ignore_errors=True)


def _interrupt(signum, frame):
    raise KeyboardInterrupt


if __name__ == "__main__":
    main()
