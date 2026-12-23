#!/usr/bin/env python3
"""Offline tests for soak.py: the report on synthetic samples, the sampler against a fake
HTTP clock (a thread's http.server) and the adb part behind an injectable runner.

    cd satellite/tools/soak && python3 -m unittest
"""
import argparse
import contextlib
import http.server
import io
import json
import os
import re
import stat
import subprocess
import sys
import tempfile
import threading
import unittest
import urllib.parse

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import soak  # noqa: E402

EVERY = 600
T0 = 1_700_000_000.0
UBI = {'max_ec': 248, 'total_eraseblocks': 476, 'eraseblock_size': 253952, 'bad_peb_count': 0, 'avail_eraseblocks': 400}


def adb_ok(i, **kw):
    d = {'ok': True, 'pids': [4321], 'rss_kb': 18042, 'write_bytes': 1_000_000 + i * 1000, 'ubi': dict(UBI), 'log_size': 1000,
         'log_offset': 1000, 'log_capped': False, 'error_lines': 0, 'warn_lines': 0, 'errors': {}, 'warns': {}, 'exits': [],
         'supervisor': {}, 'ha_down_logged': 0, 'ha_up_logged': 0, 'rescue': False, 'rollback': False}
    d.update(kw)
    return d


def rec(i, t0=T0, **kw):
    """Sample i of a clean run: 10-minute interval, everything steady."""
    r = {'t': t0 + i * EVERY, 'clock': 'c2', 'http': 'ok', 'rtt_ms': 80.0, 'version': '1.7.8', 'uptime': 100_000 + i * EVERY,
         'clockd_uptime': 90_000 + i * EVERY, 'clockd_rss_mb': 18.0, 'mem_total_mb': 480, 'mem_available_mb': 300,
         'ha_connected': True, 'ha_client': 'Home Assistant 2025.11', 'wifi_dbm': -55, 'state': 'idle',
         'load': '0.50 0.50 0.50', 'adb': adb_ok(i),
         # the Go runtime's numbers (heapstats.go): steady like the rest
         'goroutines': 42, 'heap_live_mb': 11.5, 'heap_goal_mb': 23.0, 'go_mem_mb': 29.4, 'gc_cycles': 100 + 3 * i}
    r.update(kw)
    return r


def day(n=145):
    """24 h at 10-minute samples."""
    return [rec(i) for i in range(n)]


class FakeClock(http.server.BaseHTTPRequestHandler):
    """GET /api/status behind the session cookie, password login, the button login (request / poll)."""

    def _send(self, code, body=None, cookie=None):
        data = json.dumps(body or {}).encode()
        self.send_response(code)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(data)))
        if cookie:
            self.send_header('Set-Cookie', f'clockd_session={cookie}; Path=/; Max-Age=15552000; HttpOnly; SameSite=Strict')
        self.end_headers()
        self.wfile.write(data)

    def _token(self):
        m = re.search(r'clockd_session=([a-z0-9]+)', self.headers.get('Cookie', ''))
        return m.group(1) if m else ''

    def do_GET(self):
        s = self.server
        u = urllib.parse.urlparse(self.path)
        if u.path == '/api/status':
            if self._token() not in s.sessions:
                return self._send(401, {'error': 'login required'})
            s.status_hits += 1
            return self._send(200, s.status)
        if u.path == '/api/mic':
            if self._token() not in s.sessions:
                return self._send(401, {'error': 'login required'})
            if getattr(s, 'mic', None) is None:
                return self._send(404, {'error': 'not found'})
            return self._send(200, s.mic)
        if u.path == '/api/auth/poll':
            if urllib.parse.parse_qs(u.query).get('id', [''])[0] != s.pending:
                return self._send(404, {'error': 'no such login'})
            if s.approve:
                tok = 'a' * 64
                s.sessions.add(tok)
                return self._send(200, {'state': 'approved'}, cookie=tok)
            return self._send(200, {'state': 'pending', 'expires_in': s.expires_in})
        self._send(404, {'error': 'not found'})

    def do_POST(self):
        s = self.server
        n = int(self.headers.get('Content-Length', 0))
        body = json.loads(self.rfile.read(n) or b'{}')
        if self.path == '/api/auth/password/login':
            s.logins += 1
            if body.get('password') != s.password:
                return self._send(401, {'error': 'wrong password'})
            tok = 'b' * 64
            s.sessions.add(tok)
            return self._send(200, {'ok': True}, cookie=tok)
        if self.path == '/api/auth/request':
            s.pending = 'req1'  # s.approve is the test's choice
            return self._send(200, {'id': 'req1', 'code': '1234', 'expires_in': s.expires_in})
        self._send(404, {'error': 'not found'})

    def log_message(self, *args):
        pass


class FakeDevice:
    """What the read-only adb script would print, from a few device values. runner is the injectable adb."""

    def __init__(self, pid=4321, rss_kb=18042, write_bytes=0, ubi=None, log=''):
        self.pid, self.rss_kb, self.write_bytes, self.ubi, self.log = pid, rss_kb, write_bytes, ubi or dict(UBI), log
        self.calls = []

    def runner(self, serial, script, timeout):
        self.calls.append(script)
        off = int(re.search(r'OFF=(\d+)', script).group(1))
        cap = int(re.search(r'head -c (\d+)', script).group(1))
        size = len(self.log)
        if size + 1 < off:  # rotated or a new /tmp: the whole new file (the script's first check)
            off = 1
        if off < 1:  # first sample: nothing
            off = size + 1
        data = self.log[off - 1:off - 1 + cap]
        out = ['=== pid', str(self.pid), f'=== rss {self.pid}', f'VmRSS:\t{self.rss_kb} kB', f'=== io {self.pid}',
               f'write_bytes: {self.write_bytes}', '=== ubi']
        out += [f'{k}={v}' for k, v in self.ubi.items()]
        out += ['=== log', f'size={size} offset={off}', str(len(data)), '=== logdata', data, '', '=== end', '']
        return 0, '\n'.join(out), ''


class HTTPClock(unittest.TestCase):
    """A fake clock in a thread; the login and status paths against it."""

    def setUp(self):
        self.srv = http.server.HTTPServer(('127.0.0.1', 0), FakeClock)
        self.srv.status = {'version': '1.7.8', 'uptime': 1234.5, 'clockd_uptime': 1000.25, 'clockd_rss_mb': 17.623,
                           'mem_total_mb': 489, 'mem_available_mb': 301, 'ha_connected': True, 'ha_client': 'HA 2025.11',
                           'wifi_dbm': -58, 'state': 'idle', 'load': '0.91 0.99 1.00', 'local_time': '2026-12-01 10:00:00 EET',
                           'esphome_addr': '192.0.2.1:6053', 'ip': ['192.0.2.58'], 'mic_null': {'x': 1},
                           'goroutines': 44, 'heap_live_mb': 12.3, 'heap_goal_mb': 24.6, 'go_mem_mb': 31.0, 'gc_cycles': 7}
        self.srv.password = 'correct horse'
        self.srv.sessions = set()
        self.srv.pending, self.srv.approve, self.srv.expires_in = '', False, 2
        self.srv.logins, self.srv.status_hits = 0, 0
        self.port = self.srv.server_address[1]
        self.t = threading.Thread(target=self.srv.serve_forever, daemon=True)
        self.t.start()
        self.tmp = tempfile.mkdtemp()
        self.quiet = lambda *a, **k: None

    def tearDown(self):
        self.srv.shutdown()
        self.srv.server_close()
        self.t.join(5)

    def clock(self, name='c2', **kw):
        c = soak.Clock(name, f'http://127.0.0.1:{self.port}', timeout=3)
        for k, v in kw.items():
            setattr(c, k, v)
        c.session_file = os.path.join(self.tmp, name + '.session')
        return c

    def test_password_login_and_status_fields(self):
        c = self.clock(password='correct horse')
        st, rtt = c.status()
        self.assertEqual(st['version'], '1.7.8')
        self.assertGreater(rtt, 0)
        self.assertEqual(c.token, 'b' * 64)
        mode = stat.S_IMODE(os.stat(c.session_file).st_mode)
        self.assertEqual(mode, 0o600)
        with open(c.session_file) as f:
            self.assertEqual(f.read(), 'b' * 64)
        # a second run loads the saved session: no new login
        c2 = self.clock()
        c2.load_session()
        self.assertEqual(c2.status()[0]['uptime'], 1234.5)
        self.assertEqual(self.srv.logins, 1)
        self.assertEqual(self.srv.status_hits, 2)

    def test_expired_session_logs_in_again(self):
        c = self.clock(password='correct horse')
        c.status()
        self.srv.sessions.clear()  # the clock dropped the session (logout, restart with no sessions.json...)
        st, _ = c.status()
        self.assertEqual(st['ha_connected'], True)
        self.assertEqual(self.srv.logins, 2)

    def test_wrong_password_is_auth_not_unreachable(self):
        c = self.clock(password='wrong')
        state = {}
        r = soak.take_sample(c, state, None, self.quiet)
        self.assertEqual(r['http'], 'auth')
        self.assertIn('wrong password', r['error'])
        self.assertNotIn('version', r)

    def test_unreachable_clock(self):
        c = soak.Clock('c2', 'http://127.0.0.1:1', timeout=2)  # nothing listens on port 1
        c.password = 'x'  # so that it tries the HTTP before giving up
        state = {}
        r = soak.take_sample(c, state, None, self.quiet)
        self.assertEqual(r['http'], 'unreachable')
        self.assertTrue(r['error'])
        self.assertNotIn('rtt_ms', r)

    def test_no_login_method(self):
        c = self.clock()
        r = soak.take_sample(c, {}, None, self.quiet)
        self.assertEqual(r['http'], 'auth')
        self.assertIn('--login', r['error'])

    def test_button_login(self):
        messages = []
        log = messages.append
        c = self.clock(allow_button=True)
        self.srv.approve = True
        st, _ = c.status(log)
        self.assertEqual(st['uptime'], 1234.5)
        self.assertEqual(c.token, 'a' * 64)
        self.assertTrue(any('code 1234' in m for m in messages), messages)

    def test_button_login_denied_by_timeout(self):
        c = self.clock(allow_button=True)
        self.srv.approve = False
        self.srv.expires_in = 1
        with self.assertRaises(soak.LoginRequired) as cm:
            c.status(self.quiet)
        self.assertIn('expired', str(cm.exception))

    def test_take_sample_copies_status_fields(self):
        c = self.clock(password='correct horse')
        r = soak.take_sample(c, {}, None, self.quiet)
        self.assertEqual(r['http'], 'ok')
        for k in ('version', 'uptime', 'clockd_uptime', 'clockd_rss_mb', 'mem_available_mb', 'ha_connected', 'wifi_dbm', 'ha_client',
                  'goroutines', 'heap_live_mb', 'heap_goal_mb', 'go_mem_mb', 'gc_cycles'):
            self.assertEqual(r[k], self.srv.status[k], k)
        self.assertNotIn('ip', r)  # not in STATUS_FIELDS
        self.assertNotIn('mic_null', r)
        self.assertNotIn('mic_peak_db', r)  # no /api/mic on this clockd: nothing, no error
        self.srv.mic = {'rms_db': -52.5, 'peak_db': -41.0, 'fresh': True, 'muted': False, 'clipped': 0}
        r = soak.take_sample(c, {}, None, self.quiet)
        self.assertEqual((r['mic_rms_db'], r['mic_peak_db'], r['mic_fresh'], r['mic_muted']), (-52.5, -41.0, True, False))
        self.assertIn('mic -52.5/-41.0 dBFS', soak.describe_sample(r))

    def test_run_once_end_to_end_and_resume(self):
        dev = FakeDevice(log='time=2026-12-01T10:00:00.000+02:00 level=INFO msg="up"\n')
        old, soak.ADB_RUNNER = soak.ADB_RUNNER, dev.runner
        pw = os.path.join(self.tmp, 'pw')
        with open(pw, 'w') as f:
            f.write('correct horse\n')
        out = os.path.join(self.tmp, 'out')
        try:
            rc = soak.main(['--clock', f'c2=http://127.0.0.1:{self.port},adb=192.0.2.58:5555', '--once', '--out', out,
                            '--password-file', pw])
            path = os.path.join(out, 'c2.jsonl')
            recs = soak.read_jsonl(path)
            self.assertEqual(len(recs), 1)
            self.assertEqual(recs[0]['http'], 'ok')
            self.assertEqual(recs[0]['adb']['ok'], True)
            self.assertEqual(recs[0]['adb']['pids'], [4321])
            self.assertEqual(recs[0]['adb']['write_bytes'], 0)
            self.assertEqual(recs[0]['adb']['ubi']['eraseblock_size'], 253952)
            # the first sample reads no log: the next starts after what exists
            self.assertEqual(recs[0]['adb']['log_offset'], len(dev.log) + 1)
            self.assertEqual(dev.calls[0].count("'"), 0)  # the script goes inside sh -c '...'
            self.assertNotIn('push', dev.calls[0])
            self.assertIn('/sys/class/ubi/ubi8/$f', dev.calls[0])
            self.assertEqual(rc, 1)  # INCONCLUSIVE: one sample
            # resume: the state continues from the file's offset, the session from the file
            st = soak.resume_state(recs)
            self.assertEqual(st['log_offset'], len(dev.log) + 1)
            self.assertEqual(st['first_t'], recs[0]['t'])
            dev.log += ('time=2026-12-01T10:05:00.000+02:00 level=ERROR msg="tts failed" err="timeout"\n'
                        'time=2026-12-01T10:06:00.000+02:00 level=INFO msg="Home Assistant voice subscription" subscribed=false\n'
                        'Tue Dec  1 10:06:30 EET 2026 start.sh: clockd exited with 1\n')
            dev.write_bytes, dev.pid = 48_000, 4400
            soak.main(['--clock', f'c2=http://127.0.0.1:{self.port},adb=192.0.2.58:5555', '--once', '--out', out,
                       '--password-file', pw])
            recs = soak.read_jsonl(path)
            self.assertEqual(len(recs), 2)
            d = recs[1]['adb']
            self.assertEqual(d['error_lines'], 1)
            self.assertEqual(d['errors'], {'level=ERROR msg="tts failed"': 1})
            self.assertEqual(d['exits'], [1])
            self.assertEqual(d['ha_down_logged'], 1)
            self.assertEqual(d['write_bytes'], 48_000)
            self.assertEqual(d['pids'], [4400])
            self.assertEqual(self.srv.logins, 1)  # the saved session was reused
        finally:
            soak.ADB_RUNNER = old


class AdbPart(unittest.TestCase):
    def test_first_sample_reads_no_log_then_deltas(self):
        dev = FakeDevice(log='a\nb\n')
        adb = soak.Adb('192.0.2.58:5555', runner=dev.runner)
        d = adb.sample(0)
        self.assertTrue(d['ok'])
        self.assertEqual(d['log_offset'], 5)  # 'a\nb\n' is 4 bytes: the next read starts at 5
        self.assertEqual(d['error_lines'], 0)
        dev.log += 'time=2026-12-01T10:00:00.000+02:00 level=WARN msg="slow" dur=1.5\n'
        d = adb.sample(d['log_offset'])
        self.assertEqual(d['warn_lines'], 1)
        self.assertEqual(d['warns'], {'level=WARN msg="slow"': 1})
        self.assertEqual(d['log_offset'], len(dev.log) + 1)
        self.assertEqual(d['rss_kb'], 18042)
        self.assertEqual(d['ubi']['max_ec'], 248)

    def test_rotation_reads_the_new_file(self):
        dev = FakeDevice(log='x' * 5000)
        adb = soak.Adb('s', runner=dev.runner)
        off = adb.sample(0)['log_offset']
        dev.log = 'time=2026-12-01T10:00:00.000+02:00 level=ERROR msg="after the reboot"\n'  # /tmp is new
        d = adb.sample(off)
        self.assertEqual(d['error_lines'], 1)
        self.assertEqual(d['log_size'], len(dev.log))

    def test_unchanged_log_reads_nothing(self):
        # offset = size + 1 is "nothing new", not a rotation (a live run once re-read the whole log)
        dev = FakeDevice(log='time=x level=INFO msg="x"\nstart.sh: clockd exited with 0\n')
        adb = soak.Adb('s', runner=dev.runner)
        off = adb.sample(0)['log_offset']
        d = adb.sample(off)
        self.assertEqual((d['exits'], d['log_offset']), ([], off))

    def test_the_script_compares_like_the_fake(self):
        self.assertIn('if [ "$((S+1))" -lt "$OFF" ]; then OFF=1; fi', soak.ADB_SCRIPT)

    def test_cap_limits_the_delta_and_continues(self):
        dev = FakeDevice(log=''.join(f'line {i} level=ERROR msg="e{i}"\n' for i in range(100)))
        adb = soak.Adb('s', runner=dev.runner, cap=2000)
        d = adb.sample(0)  # offset = size + 1: nothing
        self.assertEqual(d['log_offset'], len(dev.log) + 1)
        dev.log += 'y' * 2000 + '\ntime=x level=ERROR msg="late"\n'  # 2034 new bytes: two reads
        start = d['log_offset']
        d = adb.sample(start)
        self.assertTrue(d['log_capped'])
        self.assertEqual(d['log_offset'], start + 2000)
        self.assertEqual(d['error_lines'], 0)
        d = adb.sample(d['log_offset'])
        self.assertFalse(d['log_capped'])
        self.assertEqual(d['error_lines'], 1)
        self.assertEqual(d['log_offset'], len(dev.log) + 1)

    def test_failures(self):
        d = soak.Adb('s', runner=lambda s, sc, t: (1, '', 'error: device offline (192.0.2.58:5555)\n')).sample(0)
        self.assertEqual((d['ok'], d['error']), (False, 'error: device offline (192.0.2.58:5555)'))

        def hang(serial, script, timeout):
            raise subprocess.TimeoutExpired('adb', timeout)
        d = soak.Adb('s', timeout=5, runner=hang).sample(0)
        self.assertFalse(d['ok'])
        self.assertIn('timed out after 5 s', d['error'])
        d = soak.Adb('s', runner=lambda s, sc, t: (_ for _ in ()).throw(FileNotFoundError(2, 'No such file', 'adb'))).sample(0)
        self.assertFalse(d['ok'])
        self.assertIn('adb', d['error'])
        # no adb binary at all: the real runner raises OSError, which sample() reports
        old = os.environ.get('PATH')
        os.environ['PATH'] = ''
        try:
            d = soak.Adb('s', runner=soak.run_adb).sample(0)
        finally:
            os.environ['PATH'] = old or ''
        self.assertFalse(d['ok'])

    def test_output_without_end_marker(self):
        d = soak.Adb('s', runner=lambda s, sc, t: (0, '=== pid\n432\n', '')).sample(0)
        self.assertFalse(d['ok'])

    def test_scan_log(self):
        text = (
            'time=2026-12-01T10:00:00.000+02:00 level=ERROR msg="tts failed" err="timeout"\n'
            'time=2026-12-01T10:00:01.000+02:00 level=ERROR msg="tts failed" err="reset"\n'
            'time=2026-12-01T10:00:02.000+02:00 level=WARN msg=radio: stick not answering\n'
            'time=2026-12-01T10:00:03.000+02:00 level=INFO msg="Home Assistant voice subscription" subscribed=false\n'
            'time=2026-12-01T10:00:04.000+02:00 level=INFO msg="Home Assistant voice subscription" subscribed=true\n'
            'Tue Dec  1 10:00:05 EET 2026 start.sh: clockd exited with 1\n'
            'Tue Dec  1 10:00:06 EET 2026 start.sh: starting clockd (run 3)\n'
            'Tue Dec  1 10:00:07 EET 2026 start.sh: clockd failed 5 times within a minute of starting: rescue mode until the next power cycle\n'
            'Tue Dec  1 10:00:08 EET 2026 start.sh: update 1.7.9 failed (clockd exited 3 times): rolling back\n'
            'some vendor noise without level\n')
        d = soak.scan_log(text)
        self.assertEqual(d['error_lines'], 2)
        self.assertEqual(d['warn_lines'], 1)
        self.assertEqual(d['errors'], {'level=ERROR msg="tts failed"': 2})  # deduplicated by message, not by attributes
        self.assertEqual(d['warns'], {'level=WARN msg=radio:': 1})  # an unquoted msg ends at the space
        self.assertEqual(d['exits'], [1])
        self.assertEqual(d['ha_down_logged'], 1)
        self.assertEqual(d['ha_up_logged'], 1)
        self.assertTrue(d['rescue'])
        self.assertTrue(d['rollback'])
        self.assertEqual(len(d['supervisor']), 4)
        self.assertEqual(soak.scan_log('')['error_lines'], 0)

    def test_many_distinct_messages_are_capped(self):
        d = soak.scan_log(''.join(f'time=x level=ERROR msg="e{i}"\n' for i in range(60)))
        self.assertEqual(d['error_lines'], 60)
        self.assertEqual(len(d['errors']), soak.MAX_MSGS_PER_SAMPLE + 1)
        self.assertEqual(d['errors']['_more_kinds'], 60 - soak.MAX_MSGS_PER_SAMPLE)


class Report(unittest.TestCase):
    def test_clean_run_passes(self):
        recs = day()
        a = soak.analyze(recs)
        self.assertEqual(a['hours'], 24)
        self.assertEqual((a['n'], a['reach'], a['offline'], a['gaps']), (145, 145, 0, []))
        self.assertAlmostEqual(a['coverage'], 1.0)
        self.assertEqual((a['restarts'], a['deploys'], a['reboots']), ([], [], []))
        self.assertEqual(a['versions'], ['1.7.8'])
        self.assertAlmostEqual(a['rss_growth_mb_day'], 0.0)
        self.assertAlmostEqual(a['flash_mb_day'], 144 * 1000 / 1048576, places=4)
        self.assertEqual(a['flash_lifetime_mb_day'], 1_144_000 / 1048576 / ((90_000 + 144 * 600) / 86400))
        self.assertEqual(a['ha_down_sampled'], 0)
        self.assertEqual(a['error_lines'], 0)
        self.assertEqual(a['segments'], 1)
        self.assertEqual(soak.verdict(a), ('PASS', []))
        text = soak.format_report('c2', a)
        self.assertIn('VERDICT       c2: PASS', text)
        self.assertIn('Go heap live 11.5 -> 11.5 MB, +0.00 MB/day over the second half; goroutines 42 -> 42 (max 42); 432 collections', text)
        self.assertIn('every 10 min', text)
        self.assertIn('restarts 0 (crashes 0, on purpose 0)', text)
        self.assertIn('budget 2', text)
        self.assertIn('-55 to -55 dBm', text)

    def test_restart_same_version(self):
        recs = day()
        for r in recs[50:]:
            r['clockd_uptime'] -= 50 * EVERY  # a new clockd process, same binary
        a = soak.analyze(recs)
        self.assertEqual(len(a['restarts']), 1)
        self.assertEqual(a['restarts'][0]['kind'], 'unknown')  # no exit code in the log deltas: cannot tell
        self.assertEqual(a['crashes'], a['restarts'])
        self.assertEqual(soak.verdict(a)[0], 'FAIL')
        self.assertIn('clockd restarted 1 time(s) without a deploy', soak.verdict(a)[1][0])
        self.assertEqual(a['segments'], 2)
        self.assertEqual(a['run_hours'], 24 - 50 / 6)  # 24 h split at sample 50
        # the supervisor's log says exit 1 around the restart: a crash
        recs[50]['adb']['exits'] = [1]
        a = soak.analyze(recs)
        self.assertEqual(a['restarts'][0]['kind'], 'crash')
        # exit 0: on purpose (button, restart.sh): not a crash, but the run is split
        recs[50]['adb']['exits'] = [0]
        a = soak.analyze(recs)
        self.assertEqual(a['restarts'][0]['kind'], 'purpose')
        self.assertEqual(a['crashes'], [])
        self.assertEqual(soak.verdict(a), ('PASS', []))
        text = soak.format_report('c2', a)
        self.assertIn('on purpose 1', text)
        self.assertIn('purpose: clockd_uptime went backwards', text)
        # without adb the exit code cannot be known: counts as a crash
        for r in recs:
            r.pop('adb')
        self.assertEqual(soak.verdict(soak.analyze(recs))[0], 'FAIL')

    def test_version_change_is_a_deploy(self):
        recs = day()
        for r in recs[50:]:
            r['version'], r['clockd_uptime'] = '1.7.9', r['clockd_uptime'] - 50 * EVERY
        a = soak.analyze(recs)
        self.assertEqual(a['restarts'], [])
        self.assertEqual(len(a['deploys']), 1)
        self.assertEqual(a['deploys'][0]['from'], '1.7.8')
        self.assertEqual(a['versions'], ['1.7.8', '1.7.9'])
        self.assertEqual(a['segments'], 2)
        self.assertEqual(soak.verdict(a), ('PASS', []))
        text = soak.format_report('c2', a)
        self.assertIn('deploy 1.7.8 -> 1.7.9', text)
        self.assertIn('not a crash', text)
        # two restarts after the deploy with the new version: crashes, not deploys
        for r in recs[100:]:
            r['clockd_uptime'] -= 50 * EVERY
        recs[100]['adb']['exits'] = [2]
        a = soak.analyze(recs)
        self.assertEqual(len(a['deploys']), 1)
        self.assertEqual([r['kind'] for r in a['restarts']], ['crash'])
        self.assertEqual(soak.verdict(a)[0], 'FAIL')

    def test_reboot(self):
        recs = day()
        for r in recs[50:]:
            r['uptime'] -= 50 * EVERY + 80  # the kernel came back after a power cut
            r['clockd_uptime'] -= 50 * EVERY
        a = soak.analyze(recs)
        self.assertEqual(len(a['reboots']), 1)
        self.assertEqual(len(a['restarts']), 1)
        state, reasons = soak.verdict(a)
        self.assertEqual(state, 'FAIL')
        self.assertTrue(any('rebooted' in r for r in reasons))

    def test_rss_growth(self):
        recs = [rec(i, clockd_rss_mb=18 + 0.2 * i * EVERY / 3600) for i in range(145)]  # +4.8 MB a day
        a = soak.analyze(recs)
        self.assertAlmostEqual(a['rss_growth_mb_day'], 4.8, places=2)
        self.assertAlmostEqual(a['rss_growth_half_mb_day'], 4.8, places=2)
        self.assertEqual((a['rss_start'], a['rss_end'], a['rss_max']), (18.0, 22.8, 22.8))
        state, reasons = soak.verdict(a)
        self.assertEqual(state, 'FAIL')
        self.assertIn('RSS grows +4.8 MB/day over the second half', reasons[0])
        # warm-up then flat: the whole-run slope is high, the second half is level: not a leak
        recs = [rec(i, clockd_rss_mb=18 + min(i, 72) * 4 / 72) for i in range(145)]
        a = soak.analyze(recs)
        self.assertGreater(a['rss_growth_mb_day'], 1.5)
        self.assertLess(abs(a['rss_growth_half_mb_day']), 0.05)
        self.assertEqual(soak.verdict(a), ('PASS', []))
        # the API's integer-free MB is used; adb's kB only when the API has none
        for r in recs:
            r.pop('clockd_rss_mb')
            r['adb']['rss_kb'] = 18432
        a = soak.analyze(recs)
        self.assertEqual(a['rss_start'], 18.0)
        self.assertEqual(soak.fit_growth([(0, 1), (86400, 3)]), (2.0, 2))
        self.assertEqual(soak.fit_growth([(0, 1)]), (None, 1))

    def test_goroutine_leak(self):
        # 40 at the start, 160 at the end: something is left running, whatever RSS does
        recs = [rec(i, goroutines=40 + i) for i in range(145)]
        a = soak.analyze(recs)
        self.assertEqual((a['goroutines_start'], a['goroutines_end'], a['goroutines_max']), (40, 184, 184))
        state, reasons = soak.verdict(a)
        self.assertEqual(state, 'FAIL')
        self.assertIn('goroutines 40 at the start of the run, 184 at the end (max 184): something is left running', reasons)
        # a few more are fine (an idle connection, a ticker's goroutine): a tenth of the start or 20
        for r in recs:
            r['goroutines'] = 45 if r['t'] > T0 + 86400 / 2 else 40
        self.assertEqual(soak.verdict(soak.analyze(recs)), ('PASS', []))
        # a clockd without the fields: no verdict from them, and the report says so
        for r in recs:
            for k in ('goroutines', 'heap_live_mb', 'heap_goal_mb', 'go_mem_mb', 'gc_cycles'):
                r.pop(k)
        a = soak.analyze(recs)
        self.assertEqual((a['goroutines_start'], a['heap_live_growth_mb_day']), (None, None))
        self.assertEqual(soak.verdict(a), ('PASS', []))
        self.assertIn("no heap/goroutine fields from this clockd", soak.format_report('c2', a))

    def test_heap_live_leak(self):
        # RSS flat (the GC keeps it in check) but the live heap climbs: a leak
        recs = [rec(i, heap_live_mb=10.0 + i * 0.05, heap_goal_mb=2 * (10.0 + i * 0.05)) for i in range(145)]
        a = soak.analyze(recs)
        self.assertAlmostEqual(a['rss_growth_half_mb_day'], 0.0)
        self.assertAlmostEqual(a['heap_live_growth_half_mb_day'], 7.2, places=2)
        state, reasons = soak.verdict(a)
        self.assertEqual(state, 'FAIL')
        self.assertIn("the Go heap's live size grows +7.2 MB/day over the second half: a leak, not GC headroom", reasons)
        self.assertIn('Go heap live 10.0 -> 17.2 MB, +7.20 MB/day over the second half; goroutines 42 -> 42', soak.format_report('c2', a))
        # RSS climbing while the live heap is flat: GC headroom (GOGC), not counted as a heap leak here
        recs = [rec(i, clockd_rss_mb=18 + i * 0.05, heap_live_mb=11.5) for i in range(145)]
        a = soak.analyze(recs)
        self.assertAlmostEqual(a['heap_live_growth_half_mb_day'], 0.0)
        self.assertFalse(any('live size' in r for r in soak.verdict(a)[1]))

    def test_flash_budget(self):
        recs = [rec(i) for i in range(145)]
        for r in recs:
            r['adb']['write_bytes'] = int(r['t'] - T0) * 35  # 3 MB a day in bytes
        a = soak.analyze(recs)
        self.assertAlmostEqual(a['flash_mb_day'], 144 * 600 * 35 / 1048576, places=6)
        self.assertAlmostEqual(a['flash_bytes'], 144 * 600 * 35)
        self.assertEqual(a['max_ec'], (248, 248))
        state, reasons = soak.verdict(a)
        self.assertEqual(state, 'FAIL')
        self.assertIn('wrote 2.88 MB/day to flash (budget 2)', reasons[0])
        self.assertEqual(soak.verdict(a, flash_budget=5), ('PASS', []))
        text = soak.format_report('c2', a)
        self.assertIn('~11.9 erase blocks of 248 KB a day', text)
        # a restart on purpose (new pid, counters from zero) is not a negative delta and not a crash
        for r in recs[100:]:
            r['adb']['pids'] = [5000]
            r['adb']['write_bytes'] = int(r['t'] - recs[100]['t']) * 35
            r['clockd_uptime'] -= 100 * EVERY
        recs[100]['adb']['exits'] = [0]
        a = soak.analyze(recs)
        self.assertAlmostEqual(a['flash_bytes'], (99 + 44) * 600 * 35)
        self.assertAlmostEqual(a['flash_mb_day'], 143 * 600 * 35 / 1048576 / (143 * 600 / 86400), places=6)
        self.assertEqual(soak.verdict(a, flash_budget=5), ('PASS', []))
        self.assertEqual(soak.verdict(a, flash_budget=1)[0], 'FAIL')

    def test_ha_disconnects(self):
        recs = day()
        for r in recs[50:53]:
            r['ha_connected'] = False
        recs[51]['adb']['ha_down_logged'] = 1
        a = soak.analyze(recs)
        self.assertEqual(a['ha_down_sampled'], 1)
        self.assertEqual(a['ha_down_logged'], 1)
        self.assertEqual(a['ha_longest_min'], 30)
        self.assertEqual(a['ha_end'], True)
        self.assertEqual(soak.verdict(a), ('PASS', []))  # 30 min is the limit, not over it
        recs[53]['ha_connected'] = False
        a = soak.analyze(recs)
        self.assertEqual(a['ha_longest_min'], 40)
        state, reasons = soak.verdict(a)
        self.assertEqual(state, 'FAIL')
        self.assertIn('disconnected for at least 40 min', reasons[0])
        # two separate drops count twice; the longest is the second
        recs[53]['ha_connected'] = True
        recs[60]['ha_connected'] = False
        a = soak.analyze(recs)
        self.assertEqual(a['ha_down_sampled'], 2)
        self.assertEqual(a['ha_disconnected_samples'], 4)
        # away at the end
        recs[-1]['ha_connected'] = False
        a = soak.analyze(recs)
        self.assertEqual(a['ha_end'], False)
        self.assertIn('not connected at the end', soak.verdict(a)[1][0])

    def test_gaps_and_offline(self):
        recs = day()
        for r in recs[51:]:
            r['t'] += 2 * EVERY  # the PC slept for 20 min: one gap
        a = soak.analyze(recs)
        self.assertEqual(len(a['gaps']), 1)
        self.assertEqual(a['every'], EVERY)
        self.assertAlmostEqual(a['coverage'], 1 - 1200 / (86400 + 1200))
        self.assertEqual(soak.verdict(a), ('PASS', []))
        text = soak.format_report('c2', a)
        self.assertIn('1 gap(s) over 15 min (longest: 30 min)', text)
        # unreachable samples: a gap each, the stretch is what fails
        for r in recs[60:65]:
            r['http'], r['error'] = 'unreachable', 'connection refused'
        a = soak.analyze(recs)
        self.assertEqual(a['offline'], 5)
        self.assertEqual(a['reach'], 140)
        self.assertEqual(a['offline_stretch_min'], 50)
        self.assertEqual(a['offline_errors'], [('connection refused', 5)])
        self.assertEqual(a['ha_down_sampled'], 0)  # the drop was during the outage, invisible: no false disconnect
        state, reasons = soak.verdict(a)
        self.assertEqual(state, 'FAIL')
        self.assertIn('unreachable for at least 50 min', reasons[0])
        # the offline clock keeps its uptime: not a restart when it comes back
        self.assertEqual(a['restarts'], [])
        # a short outage is fine
        recs2 = day()
        recs2[60]['http'] = 'unreachable'
        self.assertEqual(soak.verdict(soak.analyze(recs2)), ('PASS', []))
        # a long gap: little evidence
        recs3 = day()
        for r in recs3[51:]:
            r['t'] += 20 * 3600
        a = soak.analyze(recs3)
        self.assertLess(a['coverage'], 0.6)
        self.assertTrue(any('% of the time has a sample' in r for r in soak.verdict(a)[1]))

    def test_errors(self):
        recs = day()
        for i, r in enumerate(recs):
            r['adb']['error_lines'] = 1
            r['adb']['errors'] = {'level=ERROR msg="tts failed"': 1}
            r['adb']['warn_lines'] = 2 if i % 2 else 0
            r['adb']['warns'] = {'level=WARN msg="slow"': 2} if i % 2 else {}
        a = soak.analyze(recs)
        self.assertEqual(a['error_lines'], 145)
        self.assertEqual(a['warn_lines'], 144)
        self.assertEqual(a['errors'], {'level=ERROR msg="tts failed"': 145})
        state, reasons = soak.verdict(a)
        self.assertEqual(state, 'FAIL')
        self.assertIn('an error loop', reasons[0])
        text = soak.format_report('c2', a)
        self.assertIn('145x level=ERROR msg="tts failed"', text)
        self.assertIn('144x level=WARN msg="slow"', text)
        # a few errors pass but are listed
        for r in recs[3:]:
            r['adb']['error_lines'], r['adb']['errors'] = 0, {}
        a = soak.analyze(recs)
        self.assertEqual(soak.verdict(a), ('PASS', []))
        self.assertIn('3 ERROR, 144 WARN lines', soak.format_report('c2', a))
        # rescue mode and a rollback are failures on their own
        recs[10]['adb']['rescue'] = True
        self.assertTrue(any('rescue mode' in r for r in soak.verdict(soak.analyze(recs))[1]))
        recs[10]['adb']['rollback'] = True
        self.assertTrue(any('rolled an update back' in r for r in soak.verdict(soak.analyze(recs))[1]))

    def test_late_sound_is_no_trend(self):
        # flat at 32 MB all day, then an announcement's buffers +4 MB for the last 15 min (c2, 2026-12-08)
        recs = [rec(i, clockd_rss_mb=(36.0 if i >= 143 else 32.0), heap_live_mb=(6.7 if i >= 143 else 4.8)) for i in range(145)]
        a = soak.analyze(recs)
        self.assertLess(abs(a['rss_growth_half_mb_day']), 0.5, a['rss_growth_half_mb_day'])
        self.assertEqual(soak.verdict(a), ('PASS', []))
        # a leak lifts every hour's low: still caught
        recs = [rec(i, clockd_rss_mb=30.0 + i * 0.03, heap_live_mb=5.0 + i * 0.03) for i in range(145)]  # +4.3 MB/day
        state, reasons = soak.verdict(soak.analyze(recs))
        self.assertEqual(state, 'FAIL')
        self.assertTrue(any('RSS grows' in r for r in reasons), reasons)

    def test_microphones(self):
        # a live room: the loudest peak passes the limit at some point of the day
        recs = [rec(i, mic_rms_db=-60.0, mic_peak_db=(-35.0 if i == 70 else -58.0), mic_fresh=True, mic_muted=False) for i in range(145)]
        a = soak.analyze(recs)
        self.assertEqual((a['mic_samples'], a['mic_peak_max'], a['mic_rms_median']), (145, -35.0, -60.0))
        self.assertEqual(soak.verdict(a), ('PASS', []))
        self.assertIn('loudest peak -35.0 dBFS', soak.format_report('c2', a))
        # deaf all day (the Dot with its inputs disconnected): FAIL
        recs = [rec(i, mic_rms_db=-70.0, mic_peak_db=-64.0, mic_fresh=True, mic_muted=False) for i in range(145)]
        state, reasons = soak.verdict(soak.analyze(recs))
        self.assertEqual(state, 'FAIL')
        self.assertTrue(any('heard nothing' in r for r in reasons), reasons)
        # muted samples don't count; a short quiet run is not judged deaf
        recs = [rec(i, mic_rms_db=-90.0, mic_peak_db=-90.0, mic_fresh=True, mic_muted=True) for i in range(145)]
        self.assertEqual(soak.verdict(soak.analyze(recs)), ('PASS', []))
        recs = [rec(i, mic_rms_db=-70.0, mic_peak_db=-64.0, mic_fresh=True, mic_muted=False) for i in range(25)]  # 4 h
        self.assertEqual(soak.verdict(soak.analyze(recs)), ('PASS', []))
        # the meter stale in most samples: the capture stalled
        recs = [rec(i, mic_rms_db=-60.0, mic_peak_db=-30.0, mic_fresh=(i % 4 == 0), mic_muted=False) for i in range(145)]
        state, reasons = soak.verdict(soak.analyze(recs))
        self.assertTrue(state == 'FAIL' and any('not updating' in r for r in reasons), reasons)
        # no readings (an older clockd): said so, not judged
        a = soak.analyze(day())
        self.assertEqual(soak.verdict(a), ('PASS', []))
        self.assertIn('no /api/mic readings', soak.format_report('c2', a))

    def test_memory_floor(self):
        recs = day()
        recs[70]['mem_available_mb'] = 12
        a = soak.analyze(recs)
        self.assertEqual(a['mem_available_min'], 12)
        self.assertIn('MemAvailable fell to 12 MB', soak.verdict(a)[1][0])

    def test_inconclusive_under_an_hour(self):
        a = soak.analyze([rec(i) for i in range(6)])
        self.assertEqual(soak.verdict(a)[0], 'INCONCLUSIVE')
        text = soak.format_report('c2', a)
        self.assertIn('INCONCLUSIVE', text)
        self.assertEqual(soak.verdict(soak.analyze([rec(i) for i in range(13)]))[0], 'PASS')
        self.assertIn('no samples', soak.format_report('c2', soak.analyze([])))
        self.assertEqual(soak.report_dir(tempfile.mkdtemp(), stream=io.StringIO()), 2)

    def test_resume_state(self):
        recs = day(10)
        recs[3]['adb']['log_offset'] = 777
        for r in recs[4:]:
            r['adb'] = {'ok': False, 'error': 'offline'}
        st = soak.resume_state(recs)
        self.assertEqual(st, {'first_t': T0, 'log_offset': 777})
        self.assertEqual(soak.resume_state([]), {'first_t': None, 'log_offset': 0})

    def test_report_dir_exit_code(self):
        tmp = tempfile.mkdtemp()
        with open(os.path.join(tmp, 'c2.jsonl'), 'w') as f:
            for r in day():
                f.write(json.dumps(r) + '\n')
            f.write('not json\n')
        buf = io.StringIO()
        self.assertEqual(soak.report_dir(tmp, stream=buf), 0)
        self.assertIn('VERDICT       c2: PASS', buf.getvalue())
        with open(os.path.join(tmp, 'c3.jsonl'), 'w') as f:
            for i, r in enumerate(day()):
                r['clockd_uptime'] = 1000 + (i % 2) * 600  # backwards every other sample: restarts with no exit code
                f.write(json.dumps(r) + '\n')
        buf = io.StringIO()
        self.assertEqual(soak.report_dir(tmp, stream=buf), 1)
        self.assertEqual(soak.report_dir(tmp, only=['c2'], stream=io.StringIO()), 0)
        self.assertEqual(soak.main(['--report', tmp]), 1)
        self.assertEqual(soak.main(['--report', tmp, '--flash-budget', '10']), 1)


class Args(unittest.TestCase):
    def test_parse_clock_spec(self):
        self.assertEqual(soak.parse_clock_spec('c2=http://192.0.2.58'), ('c2', 'http://192.0.2.58', None))
        self.assertEqual(soak.parse_clock_spec('c2=http://192.0.2.58/,adb=192.0.2.58:5555'), ('c2', 'http://192.0.2.58', '192.0.2.58:5555'))
        self.assertEqual(soak.parse_clock_spec('c3=http://lenovo-clock.local,adb=USBSerial1'), ('c3', 'http://lenovo-clock.local', 'USBSerial1'))
        for bad in ('c2', 'http://x', 'c2=x', 'c 2=http://x', 'c2=http://x,foo=1', 'c2=http://x,adb'):
            with self.assertRaises(argparse.ArgumentTypeError, msg=bad):
                soak.parse_clock_spec(bad)

    def test_parse_duration(self):
        self.assertEqual(soak.parse_duration('10m'), 600)
        self.assertEqual(soak.parse_duration('90s'), 90)
        self.assertEqual(soak.parse_duration('10min'), 600)
        self.assertEqual(soak.parse_duration('1h'), 3600)
        self.assertEqual(soak.parse_duration('2d'), 172800)
        self.assertEqual(soak.parse_duration('600'), 600)
        with self.assertRaises(argparse.ArgumentTypeError):
            soak.parse_duration('soon')

    def test_read_cookie_file(self):
        with tempfile.NamedTemporaryFile('w', suffix='.jar', delete=False) as f:
            f.write('# Netscape HTTP Cookie File\n')
            f.write('127.0.0.1\tFALSE\t/\tFALSE\t1900000000\tclockd_session\t' + 'c' * 64 + '\n')
            path = f.name
        try:
            self.assertEqual(soak.read_cookie_file(path), 'c' * 64)
            with open(path, 'w') as f:
                f.write('clockd_session=' + 'd' * 64 + '\n')
            self.assertEqual(soak.read_cookie_file(path), 'd' * 64)
            with open(path, 'w') as f:
                f.write('e' * 64 + '\n')
            self.assertEqual(soak.read_cookie_file(path), 'e' * 64)
            with open(path, 'w') as f:
                f.write('nothing\n')
            with self.assertRaises(SystemExit):
                soak.read_cookie_file(path)
        finally:
            os.unlink(path)

    def test_main_needs_clock_and_out(self):
        with contextlib.redirect_stderr(io.StringIO()):
            with self.assertRaises(SystemExit):
                soak.main([])
            with self.assertRaises(SystemExit):
                soak.main(['--clock', 'c2=http://x', '--out', '/tmp/x', '--every', '1s'])


if __name__ == '__main__':
    unittest.main()
