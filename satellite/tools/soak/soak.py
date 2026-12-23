#!/usr/bin/env python3
"""Soak monitor: watches clockd test clocks for a day or two before a release.

    python3 tools/soak/soak.py --clock name=http://<clock-ip>[,adb=<ip>:5555] ... \\
        --hours 24 --every 10m --out <dir> [--password-file F | --cookie F | --login]
    python3 tools/soak/soak.py --report <dir>

Every interval, per clock, one sample = one JSON line in <dir>/<name>.jsonl:
GET /api/status (version, uptime, clockd_uptime, RSS, memory, HA voice
subscription, Wi-Fi signal) and, with adb=, read-only shell commands: clockd's
RSS and write_bytes (/proc/<pid>/status, /proc/<pid>/io: the audit recipe of
Engineering Notes 2026-11-29), the UBI facts of /data (/sys/class/ubi/ubi8) and
the new lines of /tmp/clockd.log (counts of level=ERROR / level=WARN with their
messages, the supervisor's "clockd exited with N"). --report turns the files
into a PASS/FAIL per clock. Re-running with the same --out continues the files.

Login: --password-file (or SOAK_PASSWORD) uses the web UI's password, --cookie
reads a curl cookie jar (tools/wwtest style), --login waits for the button on
the clock (the code is printed, 60 s). The session is kept in <dir>/<name>.session
(mode 600; keep <dir> out of git). adb only reads: shell commands that print.
"""
import argparse
import glob
import http.cookies
import json
import os
import re
import statistics
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

# ---- thresholds: FAIL beyond, each with its reason --------------------------------
MAX_CRASHES = 0            # a release candidate must run the whole soak: every clockd exit that is not a deploy and not on purpose (exit 0: button, restart.sh, a new time zone)
MAX_REBOOTS = 0            # the system uptime going backwards is a power cut or a kernel/watchdog crash, and /tmp/clockd.log is gone with it: the run cannot be judged
RSS_GROWTH_MB_DAY = 2.0    # idle clockd holds ~18 MB (Engineering Notes 2026-11-10); +2 MB/day is +60 MB a month on 512 MB, while the fit's noise at 10-minute samples is well under 0.3 MB/day. Fitted over the second half of the longest run: the first hours may grow legitimately (caches, a library scan)
MIN_MEM_AVAILABLE_MB = 20  # under that the kernel's OOM killer is next (the clock has 512 MB)
FLASH_BUDGET_MB_DAY = 2.0  # the 2026-11-29 audit: clockd wrote 1.9 MB in 23 h on 1.7.0, "harmless, but most of it can go" (~8 erase blocks of 248 KB a day); 1.7.2 moved the clips to /tmp and slowed the other writers, so a candidate above the old baseline has a new or regressed writer. MiB of write_bytes per day
HA_MAX_DISCONNECT_MIN = 30 # the face shows "HA disconnected" after 30 s and a restarting HA is back within a minute or two; a clock still away after 30 min is the "HA unreachable" class of bug
MAX_ERRORS_PER_DAY = 50    # one ERROR every half hour, all day, is a loop; single errors are listed for eyes (an HA restart alone logs a few)
MIN_COVERAGE = 0.9         # share of the run's wall time with a reachable sample one interval away; a sleeping PC or an offline clock leaves less evidence than that
MAX_OFFLINE_MIN = 30       # clockd comes back within seconds of an exit and the web UI within a minute: unreachable for 30 minutes is a Wi-Fi drop, a hang or a reboot loop, not a restart
GAP_FACTOR = 1.5           # an interval longer than 1.5x the median is a gap
MIN_HOURS = 1.0            # less: INCONCLUSIVE, the fits need an hour
MIC_DEAF_PEAK_DB = -50.0   # /api/mic's peak, the loudest over the whole run: a live microphone in a home passes this at some point of a day (a voice, a door, a TV); the Echo Dot 2 with its converters' inputs disconnected sat near -70 dBFS for a day and a half and two soaks passed it (2026-12-07). Quiet moments of a live mic read -60 to -70, so only the run's loudest counts
MIC_MIN_HOURS = 6.0        # a shorter run (a quiet night) may never hear anything: the deafness check needs this much
UPTIME_TOLERANCE_S = 5.0   # uptime going backwards by less than this is not a restart

HTTP_TIMEOUT = 10          # seconds per request to the clock
ADB_TIMEOUT = 20           # seconds per adb call (each call is killed after this)
LOG_DELTA_CAP = 1 << 20    # bytes of /tmp/clockd.log read per sample at most (it rotates at 2 MB)
MAX_MSGS_PER_SAMPLE = 40   # distinct ERROR / WARN messages kept per sample
MAX_LISTED = 10            # restarts listed one by one before "... more"
ERASEBLOCK_FALLBACK = 248 * 1024

STATUS_FIELDS = ('version', 'local_time', 'uptime', 'clockd_uptime', 'clockd_rss_mb', 'mem_total_mb', 'mem_available_mb',
                 'ha_connected', 'ha_client', 'esphome_addr', 'bt_ha', 'bt_state', 'wifi_dbm', 'state', 'load',
                 'mic_alive', 'time_set',
                 # the Go runtime's own numbers (heapstats.go): a leak grows these, RSS alone may
                 # only be the GC's headroom (GOGC=100: the heap collects at twice its live size)
                 'goroutines', 'heap_live_mb', 'heap_goal_mb', 'go_mem_mb', 'gc_cycles')
GOROUTINE_GROWTH = 20  # more goroutines at the end than at the start of the run (minus a tenth of the start: stacks and idles vary)
UBI_FILES = ('max_ec', 'total_eraseblocks', 'eraseblock_size', 'bad_peb_count', 'avail_eraseblocks')

# Read-only: prints, never writes. No single quotes inside (it runs inside sh -c '...').
# B: our busybox (v0.81+) when installed, else the vendor's /sbin/busybox.
# Log: S is the size, OFF the byte the last sample stopped at. A smaller file than that is a
# rotation (start.sh moves > 2 MB to .1) or a reboot (new /tmp): read the whole new file.
# OFF is tail's 1-based start, so OFF = S+1 is an unchanged log, not a rotation.
# OFF 0 (first sample): nothing before the soak counts.
ADB_SCRIPT = """B=/data/local/clockd/bin/busybox
[ -x $B ] || B=/sbin/busybox
echo "=== pid"
for d in /proc/[0-9]*; do $B grep -qx clockd $d/comm 2>/dev/null && echo "${d#/proc/}"; done
P=$(for d in /proc/[0-9]*; do $B grep -qx clockd $d/comm 2>/dev/null && echo "${d#/proc/}"; done | $B sort -n | $B head -n 1)
echo "=== rss $P"
$B grep VmRSS /proc/$P/status 2>/dev/null
echo "=== io $P"
$B grep "^write_bytes" /proc/$P/io 2>/dev/null
echo "=== ubi"
for f in max_ec total_eraseblocks eraseblock_size bad_peb_count avail_eraseblocks; do echo "$f=$($B cat /sys/class/ubi/ubi8/$f 2>/dev/null)"; done
echo "=== log"
S=$($B stat -c %s /tmp/clockd.log 2>/dev/null || echo 0)
OFF=__OFF__
if [ "$((S+1))" -lt "$OFF" ]; then OFF=1; fi
if [ "$OFF" -lt 1 ]; then OFF=$((S+1)); fi
echo "size=$S offset=$OFF"
$B tail -c +$OFF /tmp/clockd.log 2>/dev/null | $B head -c __CAP__ | $B wc -c
echo "=== logdata"
$B tail -c +$OFF /tmp/clockd.log 2>/dev/null | $B head -c __CAP__
echo
echo "=== end"
"""


# ---- errors -----------------------------------------------------------------------
class ClockError(Exception):
    pass


class Unreachable(ClockError):
    pass


class LoginRequired(ClockError):
    pass


# ---- helpers ---------------------------------------------------------------------
def parse_duration(s):
    """'90s', '10m', '10min', '2h', '1d', '600' -> seconds."""
    m = re.fullmatch(r'\s*(\d+(?:\.\d+)?)\s*(min|s|m|h|d)?\s*', s)
    if not m:
        raise argparse.ArgumentTypeError(f'bad duration {s!r} (90s, 10m, 2h, 1d)')
    return float(m.group(1)) * {'min': 60, 's': 1, 'm': 60, 'h': 3600, 'd': 86400}.get(m.group(2), 1)


def parse_clock_spec(spec):
    """name=http://ip[,adb=serial] -> (name, url, serial or None)."""
    if '=' not in spec:
        raise argparse.ArgumentTypeError(f'--clock {spec!r}: name=http://<ip>[,adb=<serial>]')
    name, rest = spec.split('=', 1)
    if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]*', name):
        raise argparse.ArgumentTypeError(f'--clock {spec!r}: bad clock name {name!r} (letters, digits, -_. only)')
    parts = rest.split(',')
    url = parts[0].rstrip('/')
    if not re.match(r'https?://', url):
        raise argparse.ArgumentTypeError(f'--clock {spec!r}: the address must start with http:// or https://')
    serial = None
    for kv in parts[1:]:
        k, _, v = kv.partition('=')
        if k != 'adb' or not v:
            raise argparse.ArgumentTypeError(f'--clock {spec!r}: unknown option {kv!r} (only adb=<serial>)')
        serial = v
    return name, url, serial


def fmt_t(t):
    return time.strftime('%Y-%m-%d %H:%M', time.localtime(t))


def fmt_hm(hours):
    m = int(round(hours * 60))
    return f'{m // 60} h {m % 60:02d} min'


def fmt_every(seconds):
    return f'{seconds:.0f} s' if seconds < 120 else f'{seconds / 60:.0f} min'


def median_or(xs, default=0.0):
    return statistics.median(xs) if xs else default


def hourly_lows(points, window=3600):
    """Each hour's lowest value, at the hour's middle: the baseline under a run's events. A sound's
    buffers (a voice turn, an announcement: +2 to +5 MB for minutes) lift single samples, and one late
    in a run tilted the second half's fit (c2, 2026-12-08: +3.0 MB/day from an announcement 15 min
    before the end); a leak lifts every hour's low."""
    pts = [(t, y) for t, y in points if y is not None]
    if not pts:
        return []
    t0, out, cur = pts[0][0], [], {}
    for t, y in pts:
        k = int((t - t0) // window)
        cur[k] = min(cur.get(k, y), y)
    last_k = int((pts[-1][0] - t0) // window)
    for k in sorted(cur):
        if k == last_k and pts[-1][0] - (t0 + k * window) < window / 2 and len(cur) > 2:
            continue  # a stub of an hour at the end: too few samples for a low
        out.append((t0 + (k + 0.5) * window, cur[k]))
    return out


def fit_growth(points):
    """Least-squares growth per day of (t, value) points: (slope, n); slope None under 2 points."""
    pts = [(t, y) for t, y in points if y is not None]
    if len(pts) < 2:
        return None, len(pts)
    x0 = pts[0][0]
    xs = [(t - x0) / 86400 for t, _ in pts]
    ys = [y for _, y in pts]
    n = len(xs)
    mx, my = sum(xs) / n, sum(ys) / n
    sxx = sum((x - mx) ** 2 for x in xs)
    if sxx == 0:
        return None, n
    return sum((x - mx) * (y - my) for x, y in zip(xs, ys)) / sxx, n


def read_jsonl(path):
    out = []
    try:
        with open(path, encoding='utf-8') as f:
            for line in f:
                line = line.strip()
                if not line:
                    continue
                try:
                    r = json.loads(line)
                except ValueError:
                    continue
                if isinstance(r, dict) and 't' in r:
                    out.append(r)
    except FileNotFoundError:
        return []
    out.sort(key=lambda r: r['t'])
    return out


def adb_of(rec):
    """The adb part of a sample when it worked, else an empty dict."""
    d = rec.get('adb')
    return d if isinstance(d, dict) and d.get('ok') else {}


# ---- the clock over HTTP ------------------------------------------------------------
class Clock:
    def __init__(self, name, url, serial=None, timeout=HTTP_TIMEOUT):
        self.name, self.url, self.serial = name, url.rstrip('/'), serial
        self.timeout = timeout
        self.token = ''
        self.password = ''
        self.allow_button = False
        self.session_file = None

    def _keep(self, set_cookie):
        c = http.cookies.SimpleCookie()
        try:
            c.load(set_cookie)
        except http.cookies.CookieError:
            return
        if 'clockd_session' in c:
            self.token = c['clockd_session'].value
            self.save_session()

    def save_session(self):
        if not self.session_file:
            return
        try:
            fd = os.open(self.session_file, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
            with os.fdopen(fd, 'w') as f:
                f.write(self.token)
        except OSError as e:
            print(f'{self.name}: cannot save the session: {e}', file=sys.stderr)

    def load_session(self):
        if not self.session_file:
            return
        try:
            with open(self.session_file) as f:
                self.token = f.read().strip()
        except OSError:
            self.token = ''

    def _request(self, method, path, body=None):
        """One request; returns (json, round-trip ms). Raises Unreachable / LoginRequired."""
        data = json.dumps(body).encode() if body is not None else None
        h = {'User-Agent': 'soak.py (clockd soak monitor)'}
        if data is not None:
            h['Content-Type'] = 'application/json'
        if self.token:
            h['Cookie'] = 'clockd_session=' + self.token
        req = urllib.request.Request(self.url + path, data=data, headers=h, method=method)
        t0 = time.time()
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as r:
                raw = r.read(4 << 20)
                setc = r.headers.get_all('Set-Cookie') or []
        except urllib.error.HTTPError as e:
            try:
                msg = json.loads(e.read(4096) or b'{}').get('error', '')
            except ValueError:
                msg = ''
            text = f'HTTP {e.code}' + (f': {msg}' if msg else '')
            if e.code == 401:
                raise LoginRequired(text) from None
            raise Unreachable(text) from None
        except (urllib.error.URLError, OSError) as e:  # refused, reset, timeout, DNS
            raise Unreachable(str(getattr(e, 'reason', None) or e)) from None
        rtt = (time.time() - t0) * 1000
        for c in setc:
            self._keep(c)
        try:
            return json.loads(raw or b'{}'), rtt
        except ValueError:
            raise Unreachable('bad JSON from the clock') from None

    def login(self, log=print):
        if self.password:
            self._request('POST', '/api/auth/password/login', {'password': self.password})
            if not self.token:
                raise LoginRequired('the clock set no session cookie')
            log(f'{self.name}: logged in with the password')
        elif self.allow_button:
            self.button_login(log)
        else:
            raise LoginRequired('login required and no way to log in: --password-file, --cookie or --login')

    def button_login(self, log=print):
        """The web UI's button login: a code to press on the clock, then poll /api/auth/poll."""
        req = None
        for attempt in range(3):  # "too soon" after a finished login, retried like the TUI
            try:
                req, _ = self._request('POST', '/api/auth/request', {})
                break
            except Unreachable as e:
                if attempt < 2 and 'too soon' in str(e):
                    time.sleep(2)
                    continue
                raise
        wait = int(req.get('expires_in', 60) or 60)
        log(f'{self.name}: code {req.get("code")} is on the clock: press its action button within {wait} s')
        deadline = time.time() + wait
        while time.time() < deadline:
            r, _ = self._request('GET', '/api/auth/poll?id=' + urllib.parse.quote(req.get('id', '')))
            state = r.get('state')
            if state == 'approved':
                if not self.token:
                    raise LoginRequired('approved, but the clock set no session cookie')
                log(f'{self.name}: logged in')
                return
            if state != 'pending':
                raise LoginRequired(f'the login was {state or "not accepted"}')
            time.sleep(1)
        raise LoginRequired('the code expired before the button was pressed')

    def mic(self):
        """/api/mic (the microphone meter) as a dict; None where the clockd has none (older than 1.6)."""
        try:
            m, _ = self._request('GET', '/api/mic')
        except ClockError:
            return None
        return m if isinstance(m, dict) else None

    def status(self, log=print):
        """/api/status as (dict, rtt_ms); logs in when there is no session or it was dropped."""
        if not self.token:
            self.login(log)
        try:
            return self._request('GET', '/api/status')
        except LoginRequired:
            self.token = ''
            self.login(log)
            return self._request('GET', '/api/status')


def read_cookie_file(path):
    """A curl cookie jar (Netscape lines), a 'clockd_session=<token>' header line, or a bare token."""
    with open(path) as f:
        for line in f:
            line = line.rstrip('\n')
            f7 = line.split('\t')
            if len(f7) == 7 and f7[5] == 'clockd_session':
                return f7[6].strip()
            m = re.match(r'\s*clockd_session=([A-Za-z0-9_-]+)\s*$', line)
            if m:
                return m.group(1)
            if re.fullmatch(r'[A-Za-z0-9_-]{32,}', line.strip()):
                return line.strip()
    raise SystemExit(f'no clockd_session in {path}')


# ---- adb: read-only shell commands, behind an injectable runner -----------------------
def run_adb(serial, script, timeout):
    """The real runner: adb -s <serial> shell <one argument>, killed after timeout seconds."""
    cmd = ['adb', '-s', serial, 'shell', "/sbin/busybox sh -c '" + script + "'"]
    p = subprocess.run(cmd, capture_output=True, timeout=timeout)
    return p.returncode, p.stdout.decode('utf-8', 'replace'), p.stderr.decode('utf-8', 'replace')


ADB_RUNNER = run_adb  # tests replace this with a fake device


class Adb:
    def __init__(self, serial, timeout=ADB_TIMEOUT, runner=None, cap=LOG_DELTA_CAP):
        self.serial, self.timeout, self.cap = serial, timeout, cap
        self.runner = runner or ADB_RUNNER

    def sample(self, offset):
        """Runs the script from the log byte offset (0: nothing read, just the size). Returns the adb part of a sample."""
        script = ADB_SCRIPT.replace('__OFF__', str(int(offset or 0))).replace('__CAP__', str(self.cap))
        try:
            rc, out, err = self.runner(self.serial, script, self.timeout)
        except subprocess.TimeoutExpired:
            return {'ok': False, 'error': f'adb timed out after {self.timeout} s'}
        except OSError as e:  # no adb binary
            return {'ok': False, 'error': str(e)}
        if '=== end' not in out:
            return {'ok': False, 'error': ' '.join((err or f'adb exited {rc}').split())[:300]}
        return parse_adb(out, offset, self.cap)


def parse_adb(out, offset, cap=LOG_DELTA_CAP):
    """The script's output (=== sections) -> the adb part of a sample."""
    out = out.replace('\r\n', '\n').replace('\r', '\n')
    sections, cur = {}, None
    for line in out.split('\n'):
        if line.startswith('=== '):
            cur = line[4:].split(' ')[0]
            sections.setdefault(cur, [])
        elif cur is not None:
            sections[cur].append(line)
    r: dict = {'ok': True}
    pids = []
    for line in sections.get('pid', []):
        pids += [int(p) for p in line.split() if p.isdigit()]
    r['pids'] = sorted(set(pids))
    m = re.search(r'VmRSS:\s+(\d+)', '\n'.join(sections.get('rss', [])))
    if m:
        r['rss_kb'] = int(m.group(1))
    m = re.search(r'write_bytes:\s+(\d+)', '\n'.join(sections.get('io', [])))
    if m:
        r['write_bytes'] = int(m.group(1))
    ubi = {}
    for line in sections.get('ubi', []):
        k, _, v = line.partition('=')
        if k in UBI_FILES and v.strip():
            ubi[k] = int(v) if v.strip().isdigit() else v.strip()
    if ubi:
        r['ubi'] = ubi
    log = sections.get('log', [''])
    m = re.search(r'size=(\d+)\s+offset=(\d+)', log[0])
    size, off = (int(m.group(1)), int(m.group(2))) if m else (None, int(offset or 0))
    got = None
    for line in log[1:]:
        if line.strip().isdigit():
            got = int(line.strip())
    r['log_size'] = size
    r['log_offset'] = off + got if got is not None else (size + 1 if size is not None else off)
    r['log_capped'] = got is not None and got >= cap
    r.update(scan_log('\n'.join(sections.get('logdata', []))))
    return r


def scan_log(text):
    """New log lines: ERROR/WARN counts with deduplicated messages, the supervisor's lines, HA subscription changes."""
    errors, warns, exits, supervisor = {}, {}, [], {}
    ha_down = ha_up = 0
    rescue = rollback = False
    nerr = nwarn = 0
    for line in text.split('\n'):
        m = re.match(r'(?:time=\S+\s+)?level=(\w+)\s+msg=("[^"]*"|\S+)', line)
        if m:
            level, msg = m.group(1), m.group(2)
            if msg == '"Home Assistant voice subscription"':
                if re.search(r'\bsubscribed=false\b', line):
                    ha_down += 1
                elif re.search(r'\bsubscribed=true\b', line):
                    ha_up += 1
            if level == 'ERROR':
                nerr += 1
                _bump(errors, f'level=ERROR msg={msg}')
            elif level == 'WARN':
                nwarn += 1
                _bump(warns, f'level=WARN msg={msg}')
        m = re.search(r'start\.sh: clockd exited with (\d+)', line)
        if m:
            exits.append(int(m.group(1)))
        if 'start.sh:' in line:
            _bump(supervisor, line[line.index('start.sh:'):][:200])
        if 'start.sh: clockd failed' in line or 'rescue mode' in line:
            rescue = True
        if 'rolling back' in line:
            rollback = True
    return {'error_lines': nerr, 'warn_lines': nwarn, 'errors': _cap(errors), 'warns': _cap(warns), 'exits': exits,
            'supervisor': _cap(supervisor), 'ha_down_logged': ha_down, 'ha_up_logged': ha_up,
            'rescue': rescue, 'rollback': rollback}


def _bump(d, k):
    d[k] = d.get(k, 0) + 1


def _cap(d, limit=MAX_MSGS_PER_SAMPLE):
    if len(d) <= limit:
        return d
    items = sorted(d.items(), key=lambda kv: -kv[1])
    out = dict(items[:limit])
    out['_more_kinds'] = len(d) - limit
    return out


# ---- sampling ----------------------------------------------------------------------
def take_sample(clk, state, adb, log=print):
    """One sample of one clock; appended as one JSON line by the caller."""
    rec = {'t': round(time.time(), 3), 'clock': clk.name}
    try:
        st, rtt = clk.status(log)
        rec['http'] = 'ok'
        rec['rtt_ms'] = round(rtt, 1)
        for k in STATUS_FIELDS:
            if k in st:
                rec[k] = st[k]
        m = clk.mic()  # what the microphones hear: a deaf array passes every other check
        if m is not None:
            for k in ('rms_db', 'peak_db', 'fresh', 'muted'):
                if k in m:
                    rec['mic_' + k] = m[k]
    except LoginRequired as e:
        rec['http'], rec['error'] = 'auth', str(e)
    except ClockError as e:
        rec['http'], rec['error'] = 'unreachable', str(e)
    except Exception as e:  # a bug in the sampler must not end the soak
        rec['http'], rec['error'] = 'error', f'{type(e).__name__}: {e}'
    if adb is not None:
        d = adb.sample(state.get('log_offset', 0))
        rec['adb'] = d
        if d.get('ok'):
            state['log_offset'] = d['log_offset']
    log(describe_sample(rec))
    return rec


def describe_sample(rec):
    if rec.get('http') != 'ok':
        s = f'{fmt_t(rec["t"])} {rec["clock"]}: {rec["http"].upper()} {rec.get("error", "")}'
    else:
        up = rec.get('clockd_uptime')
        s = (f'{fmt_t(rec["t"])} {rec["clock"]}: v{rec.get("version")} up {fmt_hm(up / 3600) if up is not None else "?"}'
             f' rss {rec.get("clockd_rss_mb", "?")} MB ha={"yes" if rec.get("ha_connected") else "NO"}'
             f' wifi {rec.get("wifi_dbm", "?")} dBm')
        if 'mic_peak_db' in rec:
            s += f' mic {rec.get("mic_rms_db")}/{rec["mic_peak_db"]} dBFS' + (' muted' if rec.get('mic_muted') else '')
    d = rec.get('adb')
    if isinstance(d, dict):
        if d.get('ok'):
            s += (f' | pid {d.get("pids") or "?"} wrote {(d.get("write_bytes") or 0) / 1048576:.2f} MB'
                  f' log +{d.get("error_lines", 0)} ERROR +{d.get("warn_lines", 0)} WARN')
            if d.get('exits'):
                s += f' exits {d["exits"]}'
        else:
            s += f' | adb failed: {d.get("error")}'
    return s


def resume_state(records):
    """What a re-run continues from: the first sample's time and the log offset of the last good adb sample."""
    offset = 0
    for r in reversed(records):
        if adb_of(r):
            offset = adb_of(r).get('log_offset', 0)
            break
    return {'first_t': records[0]['t'] if records else None, 'log_offset': offset}


def append_sample(path, rec):
    with open(path, 'a', encoding='utf-8') as f:
        f.write(json.dumps(rec, ensure_ascii=False) + '\n')
        f.flush()


def run_sampler(args):
    out = args.out
    os.makedirs(out, exist_ok=True)
    clocks, adbs, states, paths = [], [], {}, {}
    for name, url, serial in args.clock:
        clk = Clock(name, url, serial, args.http_timeout)
        clk.password = read_password(args)
        clk.allow_button = args.login
        clk.session_file = os.path.join(out, name + '.session')
        clk.token = read_cookie_file(args.cookie) if args.cookie else ''
        if not clk.token:
            clk.load_session()
        clocks.append(clk)
        adbs.append(Adb(serial, args.adb_timeout) if serial else None)
        paths[name] = os.path.join(out, name + '.jsonl')
        states[name] = resume_state(read_jsonl(paths[name]))
    for clk in clocks:
        st = states[clk.name]
        have = (time.time() - st['first_t']) / 3600 if st['first_t'] else 0
        print(f'{clk.name}: {paths[clk.name]} ' + (f'{have:.1f} h so far' if st['first_t'] else 'new') +
              (f', log offset {st["log_offset"]}' if st['log_offset'] else '') +
              (f', adb {clk.serial}' if clk.serial else ', no adb (HTTP only)'))
    if args.once:
        pass
    else:
        pending = [c for c in clocks if not states[c.name]['first_t'] or time.time() - states[c.name]['first_t'] < args.hours * 3600]
        if not pending:
            print(f'already covered: every clock has {args.hours:g} h in {out} (raise --hours to extend).')
            return report_dir(out, args.flash_budget)
    interrupted = None
    try:
        t_round = time.time()
        while True:
            for clk, adb in zip(clocks, adbs):  # every clock whose window is still open
                ft = states[clk.name]['first_t']
                if ft is not None and time.time() >= ft + args.hours * 3600:
                    continue
                try:
                    rec = take_sample(clk, states[clk.name], adb)
                except KeyboardInterrupt:
                    raise
                except Exception as e:
                    print(f'{clk.name}: sample failed: {type(e).__name__}: {e}', file=sys.stderr)
                    continue
                append_sample(paths[clk.name], rec)
                if not states[clk.name]['first_t']:
                    states[clk.name]['first_t'] = rec['t']
            if args.once:
                break
            ends = [states[c.name]['first_t'] + args.hours * 3600 for c in clocks]
            if all(time.time() >= e for e in ends):
                break
            t_round += args.every
            until = min([t_round] + ends)  # never sleep past a window's end
            while (s := until - time.time()) > 0:
                time.sleep(min(s, 60))
    except KeyboardInterrupt:
        interrupted = True
        print(f'\ninterrupted: the samples stay in {out}; the same command continues them.')
    if not interrupted and not args.once:
        print(f'done: {args.hours:g} h covered.')
    return report_dir(out, args.flash_budget)


def read_password(args):
    if getattr(args, 'password_file', None):
        with open(args.password_file) as f:
            return f.read().strip()
    return os.environ.get('SOAK_PASSWORD', '').strip()


# ---- the report ---------------------------------------------------------------------
def analyze(recs, flash_budget=FLASH_BUDGET_MB_DAY):
    a: dict = {'n': len(recs)}
    if not recs:
        return a
    t0, t1 = recs[0]['t'], recs[-1]['t']
    a.update(t0=t0, t1=t1, hours=(t1 - t0) / 3600)
    reach = [r for r in recs if r.get('http') == 'ok']
    a['reach'] = len(reach)
    dts = [b['t'] - a_['t'] for a_, b in zip(recs, recs[1:])]
    every = median_or(dts)
    a['every'] = every
    gaps = [dt for dt in dts if every and dt > GAP_FACTOR * every]
    a['gaps'] = gaps
    off = [r for r in recs if r.get('http') != 'ok']
    a['offline'] = len(off)
    a['offline_errors'] = _top([r.get('error', r.get('http', '?')) for r in off], 3)
    stretches, cur = [], 0
    for r in recs:
        if r.get('http') != 'ok':
            cur += 1
        elif cur:
            stretches.append(cur)
            cur = 0
    if cur:
        stretches.append(cur)
    a['offline_stretch_min'] = max(stretches) * every / 60 if stretches and every else 0
    # evidence: wall time with a reachable sample one interval away
    lost = sum(dt - every for dt in gaps) + len(off) * every
    a['coverage'] = max(0.0, 1 - lost / (t1 - t0)) if t1 > t0 else 0.0
    a['rtt_max_ms'] = max((r.get('rtt_ms', 0) for r in reach), default=0)
    # versions, restarts, deploys, reboots
    versions = []
    for r in reach:
        v = r.get('version')
        if not versions or versions[-1] != v:
            versions.append(v)
    a['versions'] = versions
    deploys, restarts, reboots = [], [], []
    for p, c in zip(reach, reach[1:]):
        changed = c.get('version') != p.get('version')
        if changed:
            deploys.append({'t': c['t'], 'from': p.get('version'), 'to': c.get('version')})
        if c.get('clockd_uptime', 0) < p.get('clockd_uptime', 0) - UPTIME_TOLERANCE_S:
            if not changed:  # a deploy restarts clockd too: that is the deploy, not a crash
                codes = [rc for s in recs if p['t'] < s['t'] <= c['t'] for rc in adb_of(s).get('exits', [])]
                restarts.append({'t': c['t'], 'from_t': p['t'], 'exits': codes,
                                 'kind': 'crash' if any(rc != 0 for rc in codes) else ('purpose' if codes else 'unknown')})
        if c.get('uptime', 0) < p.get('uptime', 0) - UPTIME_TOLERANCE_S:
            reboots.append(c['t'])
    a.update(deploys=deploys, restarts=restarts, reboots=reboots)
    a['crashes'] = [r for r in restarts if r['kind'] != 'purpose']
    a['purposeful'] = [r for r in restarts if r['kind'] == 'purpose']
    a['exits_logged'] = sorted({rc for r in recs for rc in adb_of(r).get('exits', [])})
    a['rescue'] = any(adb_of(r).get('rescue') for r in recs)
    a['rollback'] = any(adb_of(r).get('rollback') for r in recs)
    # the longest continuous run: between restarts, deploys and reboots
    bounds = sorted([d['t'] for d in deploys] + [r['t'] for r in restarts] + reboots)
    segs, lo = [], t0
    for b in bounds:
        segs.append((lo, b))
        lo = b
    segs.append((lo, t1))
    seg = max(segs, key=lambda s: s[1] - s[0])
    a['run_hours'] = (seg[1] - seg[0]) / 3600
    a['segments'] = len(segs)
    # RSS: the API's clockd_rss_mb (clockd reading its own /proc/self/status), else adb's VmRSS
    pts = []
    for r in reach:
        if seg[0] <= r['t'] <= seg[1]:
            rss = r.get('clockd_rss_mb')
            if rss is None and 'rss_kb' in adb_of(r):
                rss = adb_of(r)['rss_kb'] / 1024
            if rss is not None:
                pts.append((r['t'], float(rss)))
    a['rss_points'] = len(pts)
    a['rss_start'] = pts[0][1] if pts else None
    a['rss_end'] = pts[-1][1] if pts else None
    a['rss_max'] = max((y for _, y in pts), default=None)
    # the fits run over each hour's low (hourly_lows): a sound's buffers late in a run are no trend
    lows = hourly_lows(pts)
    a['rss_growth_mb_day'], _ = fit_growth(lows if len(lows) >= 2 else pts)
    half = seg[0] + (seg[1] - seg[0]) / 2
    hl = [p for p in lows if p[0] >= half]
    a['rss_growth_half_mb_day'], a['rss_half_points'] = fit_growth(hl if len(hl) >= 2 else [p for p in pts if p[0] >= half])
    # the Go heap's live size and the goroutines (heapstats.go): what a leak grows. RSS grows with
    # the GC's headroom too (GOGC=100: the heap may double between collections), so RSS alone is no proof
    live = [(r['t'], r['heap_live_mb']) for r in reach if seg[0] <= r['t'] <= seg[1] and r.get('heap_live_mb') is not None]
    a['heap_live_start'], a['heap_live_end'] = (live[0][1], live[-1][1]) if live else (None, None)
    llows = hourly_lows(live)
    a['heap_live_growth_mb_day'], _ = fit_growth(llows if len(llows) >= 2 else live)
    lh = [p for p in llows if p[0] >= half]
    a['heap_live_growth_half_mb_day'], _ = fit_growth(lh if len(lh) >= 2 else [p for p in live if p[0] >= half])
    gor = [r['goroutines'] for r in reach if seg[0] <= r['t'] <= seg[1] and r.get('goroutines') is not None]
    a['goroutines_start'], a['goroutines_end'], a['goroutines_max'] = (gor[0], gor[-1], max(gor)) if gor else (None, None, None)
    gc = [r.get('gc_cycles') for r in reach if seg[0] <= r['t'] <= seg[1] and r.get('gc_cycles') is not None]
    a['gc_cycles'] = (gc[0], gc[-1]) if gc else None
    a['mem_available_min'] = min((r.get('mem_available_mb') for r in reach if r.get('mem_available_mb') is not None), default=None)
    a['mem_total_mb'] = next((r.get('mem_total_mb') for r in reach if r.get('mem_total_mb')), None)
    # flash: write_bytes deltas while the pid stays the same
    total, covered, prev = 0, 0.0, None
    for r in recs:
        d = adb_of(r)
        if 'write_bytes' not in d:
            continue
        if prev and d.get('pids') and prev[1].get('pids') == d.get('pids') and d['write_bytes'] >= prev[1]['write_bytes']:
            total += d['write_bytes'] - prev[1]['write_bytes']
            covered += r['t'] - prev[0]
        prev = (r['t'], d)
    a['flash_bytes'] = total
    a['flash_hours'] = covered / 3600
    a['flash_mb_day'] = total / 1048576 / (covered / 86400) if covered > 0 else None
    last = next(((adb_of(r), r.get('clockd_uptime')) for r in reversed(recs)
                 if 'write_bytes' in adb_of(r) and r.get('clockd_uptime')), None)
    a['flash_lifetime_mb_day'] = last[0]['write_bytes'] / 1048576 / (last[1] / 86400) if last else None
    ubis = [adb_of(r)['ubi'] for r in recs if 'ubi' in adb_of(r)]
    a['ubi'] = ubis[-1] if ubis else {}
    a['max_ec'] = (ubis[0].get('max_ec'), ubis[-1].get('max_ec')) if ubis else (None, None)
    a['eraseblock_size'] = a['ubi'].get('eraseblock_size') or ERASEBLOCK_FALLBACK
    a['adb_failures'] = sum(1 for r in recs if isinstance(r.get('adb'), dict) and not r['adb'].get('ok'))
    # HA: the sampled voice subscription, plus what the log says about it
    seq = [bool(r.get('ha_connected')) for r in reach]
    a['ha_down_sampled'] = sum(1 for p, c in zip(seq, seq[1:]) if p and not c)
    runs, cur = [], 0
    for v in seq:
        if not v:
            cur += 1
        elif cur:
            runs.append(cur)
            cur = 0
    if cur:
        runs.append(cur)
    a['ha_longest_min'] = max(runs) * every / 60 if runs and every else 0
    a['ha_end'] = seq[-1] if seq else None
    a['ha_disconnected_samples'] = seq.count(False)
    a['ha_down_logged'] = sum(adb_of(r).get('ha_down_logged', 0) for r in recs)
    a['ha_up_logged'] = sum(adb_of(r).get('ha_up_logged', 0) for r in recs)
    a['ha_clients'] = sorted({str(r['ha_client']) for r in reach if r.get('ha_client')})
    # log lines
    a['error_lines'] = sum(adb_of(r).get('error_lines', 0) for r in recs)
    a['warn_lines'] = sum(adb_of(r).get('warn_lines', 0) for r in recs)
    errors, warns, supervisor = {}, {}, {}
    for r in recs:
        d = adb_of(r)
        for k, v in d.get('errors', {}).items():
            if k != '_more_kinds':
                errors[k] = errors.get(k, 0) + v
        for k, v in d.get('warns', {}).items():
            if k != '_more_kinds':
                warns[k] = warns.get(k, 0) + v
        for k, v in d.get('supervisor', {}).items():
            supervisor[k] = supervisor.get(k, 0) + v
    a['errors'] = errors
    a['warns'] = warns
    a['supervisor'] = supervisor
    # Wi-Fi
    dbm = [r['wifi_dbm'] for r in reach if isinstance(r.get('wifi_dbm'), (int, float))]
    a['wifi_dbm_min'], a['wifi_dbm_max'] = (min(dbm), max(dbm)) if dbm else (None, None)
    # the microphones: the loudest peak over the run (muted samples left out)
    mic = [r for r in reach if isinstance(r.get('mic_peak_db'), (int, float)) and not r.get('mic_muted')]
    a['mic_samples'] = len(mic)
    a['mic_muted'] = sum(1 for r in reach if r.get('mic_muted'))
    a['mic_peak_max'] = max((r['mic_peak_db'] for r in mic), default=None)
    a['mic_rms_median'] = median_or([r['mic_rms_db'] for r in mic if isinstance(r.get('mic_rms_db'), (int, float))], None)
    a['mic_stale'] = sum(1 for r in mic if r.get('mic_fresh') is False)
    return a


def _top(counts_or_list, n):
    if isinstance(counts_or_list, dict):
        return sorted(counts_or_list.items(), key=lambda kv: -kv[1])[:n]
    c = {}
    for x in counts_or_list:
        c[x] = c.get(x, 0) + 1
    return sorted(c.items(), key=lambda kv: -kv[1])[:n]


def verdict(a, flash_budget=FLASH_BUDGET_MB_DAY):
    reasons = []
    if a['hours'] < MIN_HOURS or a['reach'] < 3:
        return 'INCONCLUSIVE', [f'{a["hours"]:.1f} h and {a["reach"]} reachable samples: the fits need {MIN_HOURS:g} h']
    if a['crashes']:
        kinds = ', '.join(f'{r["kind"]} (exit codes {r["exits"] or "none logged"}) at {fmt_t(r["t"])}' for r in a['crashes'][:MAX_LISTED])
        more = f', {len(a["crashes"]) - MAX_LISTED} more' if len(a['crashes']) > MAX_LISTED else ''
        reasons.append(f'clockd restarted {len(a["crashes"])} time(s) without a deploy: {kinds}{more}')
    if a['reboots']:
        reasons.append(f'the system rebooted {len(a["reboots"])} time(s) ({", ".join(fmt_t(t) for t in a["reboots"])}): power cut or kernel/watchdog crash')
    if a['rescue']:
        reasons.append('start.sh switched to rescue mode (clockd kept failing within a minute)')
    if a['rollback']:
        reasons.append('start.sh rolled an update back')
    growth = a['rss_growth_half_mb_day']  # the second half: the first hours may grow (caches, a scan)
    if growth is not None and growth > RSS_GROWTH_MB_DAY:
        reasons.append(f'RSS grows {growth:+.1f} MB/day over the second half of the run '
                       f'({a["rss_growth_mb_day"]:+.1f} MB/day over all of it; limit {RSS_GROWTH_MB_DAY})')
    gor0, gor1 = a.get('goroutines_start'), a.get('goroutines_end')
    if gor0 is not None and gor1 - gor0 > max(GOROUTINE_GROWTH, gor0 // 10):
        reasons.append(f'goroutines {gor0} at the start of the run, {gor1} at the end (max {a["goroutines_max"]}): something is left running')
    live = a.get('heap_live_growth_half_mb_day')
    if live is not None and live > RSS_GROWTH_MB_DAY:
        reasons.append(f"the Go heap's live size grows {live:+.1f} MB/day over the second half: a leak, not GC headroom")
    if a['mem_available_min'] is not None and a['mem_available_min'] < MIN_MEM_AVAILABLE_MB:
        reasons.append(f'MemAvailable fell to {a["mem_available_min"]:.0f} MB (limit {MIN_MEM_AVAILABLE_MB})')
    if a['flash_mb_day'] is not None and a['flash_mb_day'] > flash_budget:
        reasons.append(f'clockd wrote {a["flash_mb_day"]:.2f} MB/day to flash (budget {flash_budget:g})')
    if a['ha_end'] is False:
        reasons.append('Home Assistant is not connected at the end of the run')
    if a['ha_longest_min'] > HA_MAX_DISCONNECT_MIN:
        reasons.append(f'Home Assistant disconnected for at least {a["ha_longest_min"]:.0f} min (limit {HA_MAX_DISCONNECT_MIN})')
    if a['error_lines'] / a['hours'] * 24 > MAX_ERRORS_PER_DAY:
        reasons.append(f'{a["error_lines"]} ERROR lines = {a["error_lines"] / a["hours"] * 24:.0f} a day (limit {MAX_ERRORS_PER_DAY}): an error loop')
    if a['coverage'] < MIN_COVERAGE:
        reasons.append(f'only {a["coverage"] * 100:.0f} % of the time has a sample (gaps / unreachable)')
    if a.get('mic_samples') and a['hours'] >= MIC_MIN_HOURS and a['mic_peak_max'] < MIC_DEAF_PEAK_DB:
        reasons.append(f'the microphones heard nothing all run: loudest peak {a["mic_peak_max"]:.1f} dBFS in {a["mic_samples"]} samples '
                       f'(limit {MIC_DEAF_PEAK_DB:g}): disconnected, or the capture is silence')
    if a.get('mic_samples') and a['mic_stale'] > a['mic_samples'] // 2:
        reasons.append(f'the microphone meter was not updating in {a["mic_stale"]} of {a["mic_samples"]} samples: the capture stalled')
    if a['offline_stretch_min'] > MAX_OFFLINE_MIN:
        reasons.append(f'unreachable for at least {a["offline_stretch_min"]:.0f} min (limit {MAX_OFFLINE_MIN})')
    return ('FAIL' if reasons else 'PASS'), reasons


def format_report(name, a, flash_budget=FLASH_BUDGET_MB_DAY):
    if not a.get('n'):
        return f'== {name}: no samples\nINCONCLUSIVE: no samples'
    L = [f'== {name} ' + '=' * max(3, 76 - len(name)),
         f'covered      {a["hours"]:.1f} h, {a["n"]} samples ({a["reach"]} reachable), every {fmt_every(a["every"])}, '
         f'{fmt_t(a["t0"])} -> {fmt_t(a["t1"])} (PC time), {a["coverage"] * 100:.0f} % with a sample, max RTT {a["rtt_max_ms"]:.0f} ms']
    vs = ' -> '.join(str(v) for v in a['versions']) or '(no reachable sample)'
    L.append(f'version      {vs}')
    for d in a['deploys']:
        L.append(f'             deploy {d["from"]} -> {d["to"]} at {fmt_t(d["t"])} (counted as a deploy, not a crash)')
    L.append(f'clockd       restarts {len(a["restarts"])} (crashes {len(a["crashes"])}, on purpose {len(a["purposeful"])}), '
             f'reboots {len(a["reboots"])}, exit codes in the log {a["exits_logged"] or "none"}, '
             f'{a["segments"]} segment(s), longest continuous run {a["run_hours"]:.1f} h')
    shown = a['restarts'][:MAX_LISTED]
    for r in shown:
        L.append(f'             {r["kind"]}: clockd_uptime went backwards at {fmt_t(r["t"])} (exit codes {r["exits"] or "none logged"})')
    if len(a['restarts']) > len(shown):
        L.append(f'             ... {len(a["restarts"]) - len(shown)} more')
    if a['rss_start'] is not None:
        head = f'RSS          start {a["rss_start"]:.1f} MB, end {a["rss_end"]:.1f} MB, max {a["rss_max"]:.1f} MB; '
        whole, half = a['rss_growth_mb_day'], a['rss_growth_half_mb_day']
        L.append(head + (f'growth {whole:+.2f} MB/day over the run, {half:+.2f} MB/day over its second half '
                         f'(limit {RSS_GROWTH_MB_DAY})'
                         if whole is not None and half is not None else 'too few points for a growth fit'))
    else:
        L.append('RSS          no RSS in the samples')
    if a.get('goroutines_start') is not None:
        live = a.get('heap_live_growth_half_mb_day')
        L.append(f'             Go heap live {a["heap_live_start"]:.1f} -> {a["heap_live_end"]:.1f} MB'
                 + (f', {live:+.2f} MB/day over the second half' if live is not None else '')
                 + f'; goroutines {a["goroutines_start"]} -> {a["goroutines_end"]} (max {a["goroutines_max"]})'
                 + (f'; {a["gc_cycles"][1] - a["gc_cycles"][0]} collections' if a.get('gc_cycles') else '')
                 + '  (a leak grows these; RSS alone also grows with the GC\'s headroom)')
    else:
        L.append("             no heap/goroutine fields from this clockd: RSS alone cannot tell a leak from the GC's headroom")
    if a['mem_available_min'] is not None:
        L.append(f'             MemAvailable min {a["mem_available_min"]:.0f} MB' + (f' of {a["mem_total_mb"]:.0f}' if a['mem_total_mb'] else '')
                 + f' (limit {MIN_MEM_AVAILABLE_MB})')
    if a['flash_mb_day'] is not None:
        blocks = a['flash_mb_day'] * 1048576 / a['eraseblock_size']
        L.append(f'flash        {a["flash_bytes"] / 1048576:.2f} MB by clockd in {a["flash_hours"]:.1f} h = {a["flash_mb_day"]:.2f} MB/day '
                 f'(budget {flash_budget:g}; ~{blocks:.1f} erase blocks of {a["eraseblock_size"] // 1024} KB a day)')
        if a['flash_lifetime_mb_day'] is not None:
            L.append(f'             {a["flash_lifetime_mb_day"]:.2f} MB/day over the process\'s whole life, max_ec {a["max_ec"][0]} -> {a["max_ec"][1]}')
    else:
        L.append(f'flash        not measured (no adb samples with /proc/<pid>/io)')
    L.append(f'HA           {"connected" if a["ha_end"] else "NOT connected"} at the end; disconnects {a["ha_down_sampled"]} sampled, '
             f'{a["ha_down_logged"]} logged; longest {a["ha_longest_min"]:.0f} min (limit {HA_MAX_DISCONNECT_MIN}); '
             f'{a["ha_disconnected_samples"]} sample(s) without HA' + (f'; client {", ".join(a["ha_clients"])}' if a['ha_clients'] else ''))
    L.append(f'errors       {a["error_lines"]} ERROR, {a["warn_lines"]} WARN lines in /tmp/clockd.log (ERROR limit {MAX_ERRORS_PER_DAY} a day)')
    for k, v in _top(a['errors'], 8):
        L.append(f'             {v}x {k}')
    for k, v in _top(a['warns'], 4):
        L.append(f'             {v}x {k}')
    for k, v in _top(a['supervisor'], 4):
        L.append(f'             start.sh: {v}x {k}')
    gaps = ', '.join(f'{dt / 60:.0f} min' for dt in sorted(a['gaps'], reverse=True)[:5])
    L.append(f'gaps         {len(a["gaps"])} gap(s) over {fmt_every(GAP_FACTOR * a["every"])}' + (f' (longest: {gaps})' if gaps else '') +
             f'; unreachable samples {a["offline"]} (longest stretch {a["offline_stretch_min"]:.0f} min); adb failures {a["adb_failures"]}')
    if a['offline_errors']:
        L.append('             unreachable because: ' + '; '.join(f'{v}x {k}' for k, v in a['offline_errors']))
    if a['wifi_dbm_min'] is not None:
        L.append(f'Wi-Fi        {a["wifi_dbm_min"]} to {a["wifi_dbm_max"]} dBm')
    if a.get('mic_samples'):
        L.append(f'microphones  loudest peak {a["mic_peak_max"]:.1f} dBFS, median level {a["mic_rms_median"]:.1f} dBFS over {a["mic_samples"]} samples'
                 + (f'; {a["mic_muted"]} muted' if a['mic_muted'] else '') + (f'; meter stale in {a["mic_stale"]}' if a['mic_stale'] else ''))
    elif a.get('reach'):
        L.append('microphones  no /api/mic readings (an older clockd, or not sampled)')
    state, reasons = verdict(a, flash_budget)
    L.append(f'VERDICT       {name}: {state}' + ('' if state == 'PASS' else '\n  - ' + '\n  - '.join(reasons)))
    return '\n'.join(L)


def report_dir(out, flash_budget=FLASH_BUDGET_MB_DAY, only=None, stream=sys.stdout):
    files = sorted(glob.glob(os.path.join(out, '*.jsonl')))
    if only:
        want = set(only)
        files = [f for f in files if os.path.basename(f)[:-6] in want]
    if not files:
        print(f'no *.jsonl in {out}', file=sys.stderr)
        return 2
    worst = 0
    for f in files:
        name = os.path.basename(f)[:-6]
        recs = read_jsonl(f)
        a = analyze(recs, flash_budget)
        print(format_report(name, a, flash_budget), file=stream)
        print(file=stream)
        if not recs:
            worst = max(worst, 2)
        elif verdict(a, flash_budget)[0] != 'PASS':
            worst = max(worst, 1)
    return worst


# ---- main --------------------------------------------------------------------------
def main(argv=None):
    ap = argparse.ArgumentParser(description='Watch clockd test clocks before a release; --report judges the samples.')
    sub = ap.add_argument_group('sampling')
    sub.add_argument('--clock', action='append', type=parse_clock_spec, metavar='NAME=HTTP_URL[,adb=SERIAL]',
                     help='one per clock; adb= enables the read-only adb shell part (adb connect <ip>:5555 first)')
    sub.add_argument('--hours', type=float, default=24, help='total hours per clock counted from the first sample in the file (default 24)')
    sub.add_argument('--every', type=parse_duration, default=600, help='sample interval: 10m, 30s, 1h (default 10m)')
    sub.add_argument('--out', help='the directory for <name>.jsonl and <name>.session')
    sub.add_argument('--once', action='store_true', help='one sample per clock, then the report')
    sub.add_argument('--password-file', help='a file with the web UI password (or SOAK_PASSWORD in the environment)')
    sub.add_argument('--cookie', help='a curl cookie jar with clockd_session (tools/wwtest style)')
    sub.add_argument('--login', action='store_true', help='log in with the button on the clock when no session works (the code is printed)')
    sub.add_argument('--http-timeout', type=float, default=HTTP_TIMEOUT, help=f'seconds per HTTP request (default {HTTP_TIMEOUT})')
    sub.add_argument('--adb-timeout', type=float, default=ADB_TIMEOUT, help=f'seconds per adb call (default {ADB_TIMEOUT})')
    rep = ap.add_argument_group('report')
    rep.add_argument('--report', metavar='DIR', help='judge the <name>.jsonl files in DIR and exit 0 (PASS) / 1 (FAIL) / 2 (no data)')
    rep.add_argument('--flash-budget', type=float, default=FLASH_BUDGET_MB_DAY, help=f'MB/day of flash writes allowed (default {FLASH_BUDGET_MB_DAY})')
    args = ap.parse_args(argv)
    if args.report:
        return report_dir(args.report, args.flash_budget)
    if not args.clock or not args.out:
        ap.error('--clock NAME=URL[,adb=SERIAL] and --out DIR are needed (or --report DIR)')
    if args.every < 5:
        ap.error('--every must be at least 5 s')
    return run_sampler(args)


if __name__ == '__main__':
    sys.exit(main())
