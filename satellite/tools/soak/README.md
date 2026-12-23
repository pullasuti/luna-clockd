# soak: the pre-release soak monitor (T5)

Watches clockd test clocks for 24-48 h before a release and prints a PASS/FAIL
per clock: restarts, memory growth, flash writes, HA disconnects, errors, gaps.
Python 3 stdlib only. Tests: `python3 -m unittest` in this directory (offline).

    cd satellite
    adb connect <clock2-ip>:5555           # only for the adb part
    python3 tools/soak/soak.py --clock c2=http://<clock2-ip>,adb=<clock2-ip>:5555 \
                               --clock c3=http://<clock3-ip>,adb=<clock3-ip>:5555 \
                               --hours 24 --every 10m --out ~/.cache/soak-<version> \
                               --password-file ~/.cache/clockd-web-password   # not in the repo
    python3 tools/soak/soak.py --report ~/.cache/soak-<version>     # the same verdict again, later

- `--hours` counts from the first sample in the file; re-running with the same
  `--out` continues (Ctrl-C is fine, the samples stay). `--once` = one sample
  per clock, then the report. Exit code 0 PASS, 1 FAIL / INCONCLUSIVE, 2 no data.
- Login: `--password-file` (or `SOAK_PASSWORD`), or `--cookie jar.txt` (curl
  cookie jar, as tools/wwtest), or `--login` (prints the code; press the clock's
  button within 60 s). The session cookie is kept as `<out>/<name>.session`
  (mode 600), so later runs log in once. Keep `<out>` out of git.
- adb is read-only: one `adb -s <serial> shell` per sample, killed after
  `--adb-timeout` (20 s), nothing written, no push, no restart.

## What a sample holds (one JSON line in `<out>/<name>.jsonl`)

| field | source |
|---|---|
| `t` | PC time (unix) |
| `http`, `rtt_ms`, `error` | GET `/api/status`: `ok`, `unreachable` (no answer, refused, bad JSON), `auth` (401 and no login) |
| `version`, `uptime`, `clockd_uptime`, `local_time`, `state`, `load` | `/api/status` (`uptime` = /proc/uptime, `clockd_uptime` = seconds since clockd started) |
| `clockd_rss_mb`, `mem_total_mb`, `mem_available_mb` | `/api/status` (clockd's own VmRSS / proc meminfo) |
| `goroutines`, `heap_live_mb`, `heap_goal_mb`, `go_mem_mb`, `gc_cycles` | `/api/status` (the Go runtime: `cmd/clockd/heapstats.go`). `heap_live_mb` is what the last collection kept: **a leak grows this and `goroutines`**; RSS also grows with the GC's headroom alone (GOGC=100: the heap collects at twice its live size), so RSS without these is no proof either way. Missing from an older clockd: the report says so |
| `ha_connected`, `ha_client` | `/api/status`: `d.sat.Subscribed()`, the ESPHome native API voice subscription to Home Assistant (the HA REST API has no live state in /api/status; /api/ha only says token_set/configured) |
| `wifi_dbm`, `bt_ha`, `bt_state`, `esphome_addr`, `mic_alive`, `time_set` | `/api/status` |
| `mic_rms_db`, `mic_peak_db`, `mic_fresh`, `mic_muted` | GET `/api/mic`: what the microphones hear right now (left out on a clockd without it). A deaf array passes every other check: the Echo Dot 2 ran a day and a half on disconnected inputs through two soaks (2026-12-07) |
| `adb.pids`, `adb.rss_kb` | `grep VmRSS /proc/<pid>/status`, pid = the process whose `/proc/*/comm` is `clockd` (what pidof does; the vendor toolbox sh has no pgrep that matches `./clockd`) |
| `adb.write_bytes` | `grep ^write_bytes /proc/<pid>/io`: bytes the kernel sent (or queued for writeback) to storage for clockd; the audit's number (Engineering Notes 2026-11-29). Writes to /tmp (tmpfs) have no writeback and should not count; not verified on the clock's kernel |
| `adb.ubi` | `/sys/class/ubi/ubi8/{max_ec,total_eraseblocks,eraseblock_size,bad_peb_count,avail_eraseblocks}`: static wear facts, no byte counter exists in UBI sysfs; max_ec start -> end is reported |
| `adb.log_offset`, `log_size`, `log_capped` | `/tmp/clockd.log` byte offset the next sample continues from (1 MiB per sample at most) |
| `adb.error_lines`, `adb.warn_lines`, `adb.errors`, `adb.warns` | the log lines new since the last sample: count of `level=ERROR` / `level=WARN`, messages deduplicated by `msg=` (attributes stripped), 40 kinds per sample |
| `adb.exits`, `adb.supervisor`, `adb.rescue`, `adb.rollback` | start.sh's lines in the log delta: `clockd exited with N`, any other `start.sh:` line, rescue mode, an update rolled back |
| `adb.ha_down_logged`, `adb.ha_up_logged` | `msg="Home Assistant voice subscription" subscribed=false/true` in the delta: catches drops shorter than the interval |

A reboot or a log rotation (start.sh moves > 2 MB to `.1`) makes the file
smaller than the offset: the next sample reads the new file from the start.

## What the report judges (constants at the top of soak.py)

FAIL when:
- **the microphones heard nothing all run**: the loudest `/api/mic` peak of the
  run stayed under -50 dBFS (muted samples left out; judged from 6 h on, as a quiet
  night alone may hear nothing), or the meter was stale in most samples.
- **clockd restarted** without a version change (`clockd_uptime` went backwards).
  The exit code from the log delta tells: 0 = on purpose (button, restart.sh, a
  new time zone) and is listed but does not fail; anything else, or no adb log,
  is a crash. A version change is a **deploy**, never a crash.
- **the system rebooted** (`uptime` went backwards): power cut or kernel crash,
  and /tmp/clockd.log is gone.
- start.sh went to **rescue mode** or **rolled an update back**.
- **RSS growth** over the second half of the longest continuous run > 2 MB/day
  (idle clockd is ~18 MB; the first hours may grow: caches, a USB scan).
- **goroutines** at the end of the run more than at its start by over 20 or a
  tenth of the start: something is left running. **`heap_live_mb` growth** over
  the second half > 2 MB/day: a leak, where RSS alone may only be the GC's
  headroom. Both need a clockd that reports them (the report says so otherwise).
- **MemAvailable** under 20 MB (512 MB clock).
- **flash**: clockd's write_bytes > 2 MiB/day (`--flash-budget` to change). The
  audit measured 1.9 MB in 23 h on 1.7.0 and called that harmless; 1.7.2 moved
  the clips to /tmp and slowed the rest, so more than the old baseline is a new
  writer. Erase blocks/day (248 KB) is printed next to it.
- **Home Assistant** not connected at the end, or disconnected for 30 min or
  more (sampled); every drop is counted sampled and logged.
- more than 50 **ERROR** lines a day (a loop); the top messages are listed so
  single errors can be judged by eye.
- **gaps**: under 90 % of the time has a reachable sample one interval away
  (PC asleep, clock offline), or unreachable for 30 min or more.
Under 1 h of data: INCONCLUSIVE.

## First live run: check these

- The adb section parses on the real clock: `adb.pids` has one pid, `rss_kb`
  and `write_bytes` are numbers (`/proc/<pid>/io` needs the kernel's task io
  accounting; the audit read it on retail #3, not checked on eng #2).
- `adb.ubi` has all five keys on both firmwares (the paths are from #3; a
  missing key just stays absent).
- The log delta: the first sample reads nothing, the second shows the lines
  since; a real slog line matches `time=... level=INFO msg=...`.
- `write_bytes` only moves with /data writes: since 1.7.2 the attempt clips
  (96 KB each) go to /tmp, so a few wake attempts must not add 96 KB each.
- The first sample prints `logged in with the password`; the second run must
  not log in again (`<out>/<name>.session` reused).
- Sampling itself should stay well under the flash budget: each poll touches
  the session's last-seen at most hourly on the clock.
