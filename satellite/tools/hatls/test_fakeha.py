"""Tests for fakeha.py: the server in a thread on 127.0.0.1 with a random
port, reached with http.client over TLS; make_cert's variants checked with
openssl; the command line as a subprocess. Offline. Run from the tools/hatls
directory:

    cd satellite/tools/hatls && python3 -m unittest test_fakeha.py -v
"""

import hashlib
import http.client
import importlib.util
import io
import json
import os
import re
import shutil
import ssl
import struct
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import wave

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)
# fakeha.py by its path: as `python3 -m unittest hatls.test_fakeha` from tools/
# the directory itself is a namespace package called "hatls" and would shadow it
spec = importlib.util.spec_from_file_location("fakeha", os.path.join(HERE, "fakeha.py"))
assert spec is not None and spec.loader is not None
fakeha = importlib.util.module_from_spec(spec)
sys.modules["fakeha"] = fakeha
spec.loader.exec_module(fakeha)

TOKEN = "test-token"
WAV = (1, 16000, 2, 16000)  # channels, rate, bytes per sample, frames: 1 s


def unverified():
    ctx = ssl.create_default_context()
    ctx.check_hostname = False
    ctx.verify_mode = ssl.CERT_NONE
    return ctx


def verified(cafile):
    return ssl.create_default_context(cafile=cafile)


def request(port, path, token: str | None = TOKEN, method="GET", body=None, ctx=None):
    """One request; (status, Content-Type, body). token None sends no Bearer."""
    c = http.client.HTTPSConnection("127.0.0.1", port, context=ctx or unverified(), timeout=10)
    headers = {}
    if token:
        headers["Authorization"] = "Bearer " + token
    data = None
    if body is not None:
        data = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    try:
        c.request(method, path, body=data, headers=headers)
        r = c.getresponse()
        return r.status, r.getheader("Content-Type"), r.read()
    finally:
        c.close()


def wav_of(raw):
    """(channels, rate, width, frames), the peak amplitude of a WAV body."""
    w = wave.open(io.BytesIO(raw))
    params = (w.getnchannels(), w.getframerate(), w.getsampwidth(), w.getnframes())
    peak = max(abs(v[0]) for v in struct.iter_unpack("<h", w.readframes(w.getnframes())))
    return params, peak


def serve(cert, key, **kw):
    """A FakeHA on a random port in a daemon thread; its port."""
    srv = fakeha.FakeHA(("127.0.0.1", 0), cert, key, url_host="127.0.0.1", **kw)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    srv.port = srv.server_address[1]
    return srv


def stop(srv):
    srv.shutdown()
    srv.server_close()


class ServerCase(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.dir = tempfile.mkdtemp(prefix="fakeha-test-")
        cls.cert, cls.key = fakeha.make_cert(cls.dir, "fakeha.local", "127.0.0.1")
        cls.lines = []
        cls.srv = serve(cls.cert, cls.key, log=cls.lines.append)
        cls.port = cls.srv.port

    @classmethod
    def tearDownClass(cls):
        stop(cls.srv)
        shutil.rmtree(cls.dir, ignore_errors=True)

    def test_api_needs_token(self):
        self.assertEqual(request(self.port, "/api/", token=None)[0], 401)
        self.assertEqual(request(self.port, "/api/", token="wrong")[0], 401)
        status, ctype, raw = request(self.port, "/api/")
        self.assertEqual((status, ctype), (200, "application/json"))
        self.assertEqual(json.loads(raw), {"message": "API running."})
        self.assertEqual(json.loads(request(self.port, "/api/", token=None)[2]), {"message": "Unauthorized"})
        for p in ("/api/config", "/api/states", "/api/tts_proxy/test.flac"):
            self.assertEqual(request(self.port, p, token=None)[0], 401, p)
        self.assertEqual(request(self.port, "/api/tts_get_url", token=None, method="POST", body={})[0], 401)

    def test_log_lines(self):
        n = len(self.lines)
        request(self.port, "/api/config?x=1", token=None)
        request(self.port, "/api/config", token="wrong")
        request(self.port, "/api/config")
        request(self.port, "/api/tts_get_url", method="POST", body={"message": "x"})
        self.assertEqual(self.lines[n:], [
            "GET /api/config?x=1 127.0.0.1 no-token",
            "GET /api/config 127.0.0.1 token-wrong",
            "GET /api/config 127.0.0.1 token-ok",
            "POST /api/tts_get_url 127.0.0.1 token-ok"])

    def test_config(self):
        status, ctype, raw = request(self.port, "/api/config")
        self.assertEqual((status, ctype), (200, "application/json"))
        self.assertEqual(json.loads(raw), {"version": "2026.11.3", "location_name": "Fake",
                                           "time_zone": "Europe/Helsinki"})

    def test_states(self):
        status, _, raw = request(self.port, "/api/states")
        states = json.loads(raw)
        self.assertEqual(status, 200)
        home = next(s for s in states if s["entity_id"] == "weather.home")
        for s in states:  # what haapi reads: entity_id, state, attributes.friendly_name
            self.assertEqual(set(s), {"entity_id", "state", "attributes", "last_changed", "last_updated"})
            self.assertTrue(s["attributes"]["friendly_name"])
        self.assertIn("weather.cabin", [s["entity_id"] for s in states])  # a second one for the picker
        status, _, raw = request(self.port, "/api/states/weather.home")
        self.assertEqual((status, json.loads(raw)), (200, home))
        self.assertEqual(request(self.port, "/api/states/weather.nope")[0], 404)

    def test_tts_get_url_serves_audio(self):
        status, ctype, raw = request(self.port, "/api/tts_get_url", method="POST",
                                     body={"engine_id": "tts.piper", "message": "hello"})
        self.assertEqual((status, ctype), (200, "application/json"))
        r = json.loads(raw)
        self.assertEqual(r, {"url": f"https://127.0.0.1:{self.port}/api/tts_proxy/test.flac",
                             "path": "/api/tts_proxy/test.flac"})
        self.assertTrue(r["path"].startswith("/api/"))  # haapi accepts only a path on itself
        status, ctype, raw = request(self.port, r["path"])
        self.assertEqual((status, ctype), (200, "audio/wav"))
        params, peak = wav_of(raw)
        self.assertEqual(params, WAV)
        self.assertLessEqual(peak, 3277)  # amplitude 0.1 of 32767
        self.assertGreater(peak, 3000)  # ... a tone, not silence

    def test_tts_mp3_and_other_clip_names(self):
        status, _, raw = request(self.port, "/api/tts_get_url", method="POST",
                                 body={"engine_id": "tts.piper", "message": "hello",
                                       "options": {"preferred_format": "mp3"}})  # Speech.MP3
        self.assertEqual(json.loads(raw)["path"], "/api/tts_proxy/test.mp3")
        for p in ("/api/tts_proxy/test.mp3", "/api/tts_proxy/5b8a_flac"):  # Home Assistant: "<md5>_flac"
            status, ctype, raw = request(self.port, p)
            self.assertEqual((status, ctype, wav_of(raw)[0]), (200, "audio/wav", WAV), p)
        self.assertEqual(request(self.port, "/api/tts_proxy/")[0], 404)

    def test_media(self):
        for p in ("/media/x.flac", "/media/x.mp3", "/media/x.wav"):
            status, ctype, raw = request(self.port, p, token=None)  # no token needed
            self.assertEqual((status, ctype, wav_of(raw)[0]), (200, "audio/wav", WAV), p)
        for p in ("/media/x.ogg", "/media/", "/media/a/b.wav"):
            self.assertEqual(request(self.port, p)[0], 404, p)

    def test_unknown_paths(self):
        for p, m in (("/api/nothing", "GET"), ("/api/", "POST"), ("/", "GET"), ("/api/states", "POST")):
            status, ctype, raw = request(self.port, p, method=m, body={} if m == "POST" else None)
            self.assertEqual((status, ctype), (404, "application/json"), (m, p))
            self.assertIn(m, json.loads(raw)["message"])

    def test_fingerprint_is_the_served_certificate(self):
        served = ssl.get_server_certificate(("127.0.0.1", self.port))  # the PEM the client saw
        der = ssl.PEM_cert_to_DER_cert(served)
        self.assertEqual(fakeha.fingerprint(self.cert), hashlib.sha256(der).hexdigest())
        self.assertRegex(fakeha.fingerprint(self.cert), r"^[0-9a-f]{64}$")

    def test_certificate_verifies_by_san_ip(self):
        status, _, raw = request(self.port, "/api/", ctx=verified(self.cert))  # hostname 127.0.0.1 checked
        self.assertEqual((status, json.loads(raw)), (200, {"message": "API running."}))


class CertCase(unittest.TestCase):
    """make_cert: SAN and validity, the other-name and the expired variants."""

    @classmethod
    def setUpClass(cls):
        cls.dir = tempfile.mkdtemp(prefix="fakeha-test-")

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.dir, ignore_errors=True)

    def x509(self, cert, *opts):
        r = subprocess.run(["openssl", "x509", "-in", cert, "-noout", *opts],
                           capture_output=True, text=True, check=True)
        return r.stdout

    def refusal(self, port, cafile):
        """A client verifying for 127.0.0.1 against cafile: the SSL error's message."""
        with self.assertRaises(ssl.SSLCertVerificationError) as cm:
            request(port, "/api/", ctx=verified(cafile))
        return cm.exception.verify_message

    def test_san_and_cn(self):
        cert, key = fakeha.make_cert(self.dir, "fakeha.local", "192.0.2.10")
        self.assertIn("CN=fakeha.local", self.x509(cert, "-subject"))
        self.assertIn("DNS:fakeha.local, IP Address:192.0.2.10", self.x509(cert, "-ext", "subjectAltName"))
        with open(key) as f:
            self.assertIn("PRIVATE KEY-----", f.read())  # -nodes: no "ENCRYPTED" in the header
        end = self.x509(cert, "-enddate").split("=", 1)[1].strip()
        self.assertGreater(ssl.cert_time_to_seconds(end) - time.time(), 29 * 86400)  # 30 days
        cert2, _ = fakeha.make_cert(self.dir, "fakeha.local", None)
        self.assertIn("DNS:fakeha.local\n", self.x509(cert2, "-ext", "subjectAltName"))  # no IP when not given

    def test_bad_arguments(self):
        for name, ip in (("bad name", None), ("", None), ("fakeha.local", "not-an-ip"), ("-fakeha.local", None)):
            with self.assertRaises(ValueError, msg=(name, ip)):
                fakeha.make_cert(self.dir, name, ip)

    def test_other_name_is_refused(self):
        cert, key = fakeha.make_cert(self.dir, "other-fakeha.local", None)  # what --wrong-name makes
        san = self.x509(cert, "-ext", "subjectAltName")
        self.assertIn("DNS:other-fakeha.local", san)
        self.assertNotIn("IP Address", san)
        srv = serve(cert, key)
        self.addCleanup(stop, srv)
        self.assertIn("mismatch", self.refusal(srv.port, cert))
        self.assertEqual(request(srv.port, "/api/")[0], 200)  # pinned: no verification, fine

    @unittest.skipUnless(fakeha.openssl_has_dates(), "openssl req has no -not_before/-not_after")
    def test_expired_is_refused(self):
        cert, key = fakeha.make_cert(self.dir, "fakeha.local", "127.0.0.1", expired=True)
        end = self.x509(cert, "-enddate").split("=", 1)[1].strip()
        self.assertLess(ssl.cert_time_to_seconds(end), time.time())
        self.assertIn("DNS:fakeha.local, IP Address:127.0.0.1", self.x509(cert, "-ext", "subjectAltName"))
        srv = serve(cert, key)
        self.addCleanup(stop, srv)
        self.assertIn("expired", self.refusal(srv.port, cert))
        self.assertEqual(request(srv.port, "/api/")[0], 200)


class CommandLineCase(unittest.TestCase):
    """main(): what it prints, a port it picks itself, the temp dir it removes."""

    def test_prints_url_fingerprint_and_cleans_up(self):
        with tempfile.TemporaryDirectory(prefix="fakeha-test-") as d:
            tmp = os.path.join(d, "tmp")
            os.mkdir(tmp)
            env = dict(os.environ, TMPDIR=tmp)
            p = subprocess.Popen([sys.executable, os.path.join(HERE, "fakeha.py"), "--host", "127.0.0.1",
                                  "--port", "0", "--ip", "127.0.0.1", "--token", "secret-one"],
                                 stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, env=env)
            assert p.stdout is not None
            self.addCleanup(p.stdout.close)
            self.addCleanup(p.wait)
            self.addCleanup(p.terminate)
            lines = []
            while not lines or not lines[-1].startswith("fakeha: token"):
                line = p.stdout.readline()
                self.assertTrue(line, "fakeha exited early:\n" + "".join(lines))
                lines.append(line.rstrip("\n"))
            self.assertRegex(lines[0], r"^fakeha: URL https://127\.0\.0\.1:\d+ +for the clock")
            m = re.search(r"https://127\.0\.0\.1:(\d+)", lines[0])
            assert m is not None
            port = int(m.group(1))
            self.assertRegex(lines[1], r"^fakeha: certificate sha256 [0-9a-f]{64} ")
            fp = lines[1].split()[3]
            self.assertEqual(request(port, "/api/", token="secret-one")[0], 200)
            self.assertEqual(request(port, "/api/", token=TOKEN)[0], 401)
            # the fingerprint it printed is the one the client sees
            der = ssl.PEM_cert_to_DER_cert(ssl.get_server_certificate(("127.0.0.1", port)))
            self.assertEqual(fp, hashlib.sha256(der).hexdigest())
            self.assertNotIn("secret-one", "\n".join(lines))
            made = [n for n in os.listdir(tmp) if n.startswith("fakeha-")]
            self.assertEqual(len(made), 1, "the certificate's temp dir")
            p.terminate()  # a kill cleans up like Ctrl-C
            p.wait(timeout=10)
            self.assertEqual(os.listdir(tmp), [])

    def test_options_pair(self):
        for args in (["--cert", "x.pem"], ["--key", "x.pem"]):
            r = subprocess.run([sys.executable, os.path.join(HERE, "fakeha.py"), *args],
                               capture_output=True, text=True)
            self.assertEqual(r.returncode, 2)
            self.assertIn("--cert and --key go together", r.stderr)


if __name__ == "__main__":
    unittest.main()
