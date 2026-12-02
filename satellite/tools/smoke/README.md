# clockd smoke test (W23, release testing T2)

One near-silent run over a clock's web API that checks what a release could
break and puts everything back, also when a check fails halfway. Python 3
standard library only; no adb, no ssh.

    python3 tools/smoke/smoke.py -a http://<clock-ip> --password-env CLOCK_PW
    python3 tools/smoke/smoke.py -a http://<clock-ip> --cookie-file ~/.cache/clockd-smoke.cookies
    python3 tools/smoke/smoke.py -a http://<clock-ip>                  # prints a code: approve it on the clock
    python3 tools/smoke/smoke.py --list
    python3 tools/smoke/smoke.py -a http://<clock-ip> --only config,alarms --report smoke.json -v

Exit code 0 when nothing failed (skips are fine), 1 when a check failed, 2 when
the clock could not be reached or the login failed. Every check prints one
PASS/FAIL/SKIP line with its seconds and a reason; the end lists the skips,
the failures and anything left behind. `--report` writes the same as JSON
(every setting changed or skipped and why, the ERROR log lines).
`--cookie-file` keeps a session for the next run (a cookie jar, or the token
alone; mode 0600); never commit one.

## What runs, and what it touches

| check | endpoints | changes |
|---|---|---|
| status | GET /api/status | nothing; the start snapshot |
| config | GET/POST /api/config, GET /api/wake/models, GET /api/sounds | every field the web page edits (73 at most on a full clock): set to another valid value, read back twice, restored, then the whole settings compared with the start; 2 config.json writes each, so about 150 writes (well under 1 MB) per full run |
| alarms | GET/POST /api/alarms, GET/POST/DELETE /api/sounds, POST /api/action/alarms_off, GET /api/status, /api/logs | uploads 2 s of silence, a one-time alarm 1-2 min ahead ringing it with its message off and no profile, waits for `alarm_ringing`, stops it with all-off (the one HTTP way), deletes alarm and file |
| alloff | POST /api/action/alarms_off, GET /api/alarms | the flag off and on again (2 state.json writes) |
| timer | GET/POST /api/sleep | a 15 min sleep timer started, watched counting, stopped |
| sounds | GET/POST /api/sounds, POST /api/sounds/{id}/role, DELETE, POST /api/action/sound_upload:{id} | 0.5 s of silence uploaded as music, previewed (silent), moved to messages, deleted |
| profiles | GET/POST /api/config | a profile made, made the default, unset, deleted (Home Assistant reconnects when the list changes) |
| tts | GET /api/sounds/tts/engines, POST /api/sounds/tts, DELETE | one short render with Home Assistant's first TTS engine (it may be a cloud engine), deleted |
| radio | GET /api/radio | nothing; with --allow-sound a station played and stopped |
| usb | GET /api/usb, GET /api/usb/library | nothing; with --allow-sound the first track played and stopped |
| ha | GET /api/status, /api/ha, /api/ha/entities | nothing |
| wifi | GET /api/wifi, /api/status | nothing |
| logs | GET /api/logs | FAIL on ERROR lines since the start (printed) |
| end | GET /api/status | clockd uptime (a restart fails), RSS growth, volume and Sendspin as they were |

Not changed on purpose (the report says why per field): `ha_api.*` (the REST
connection), `timezone` (a change restarts clockd), `ntp_server`, and
`time_source` unless homeassistant/both are the same (no NTP server set).
`voice.mic_source` and `attempt_clips` have no control on the page.

Without `--allow-sound` the only sound that could be heard is the hourly chime
should the hour strike in the second `chime.sound` is flipped, and nothing
else: the alarm rings a silent file with `speech: "off"`, `profile: "none"`,
`fade: 3`. With `--allow-sound` the alarm rings as the clock would, and a
radio station, a USB track, a sleep sound and the timer sound preview play.

## Gaps in the API (as found)

- Nothing over HTTP stops or snoozes a ringing alarm: the button, the stop
  word and Home Assistant's `alarm_stop` / `alarm_snooze` buttons do. The
  smoke test stops its ring with `alarms_off` (setAlarmsOff calls stopAlarm)
  and does not test snooze or the unanswered re-ring (5 min + the snooze
  length). Snooze and re-ring need a voice/button run.
- Timers that ring come from Home Assistant by voice; over HTTP there is
  only the sleep timer, so that is what the `timer` check exercises.
- The sleep timer's remembered length (`last_timer`, "a sleep sound started
  now gets the last timer again") cannot be set without running a timer:
  when it was set, the check leaves it at 0 and prints a note.

## Before the first live run

- Run it on #2 or #3, not on the daily clock: the settings flip for a second
  each and the run writes config.json about 150 times and state.json a few
  times (under 1 MB: fine for a release test, not for a loop; the clocks'
  own budget is about 2 MB/day).
- The clock needs the time (`time_known` in /api/alarms) and no alarm ringing
  or snoozed, else `alarms` and `alloff` skip.
- A full run takes 2-3 min, most of it waiting for the test alarm. Watch the
  first run's log lines for the alarm (`alarm ringing`, `alarm stopped`,
  `alarm: music`), and confirm by ear that nothing was heard.

## Offline tests

`test_smoke.py` runs the script against a fake clockd (`http.server` in a
thread) whose clock runs 60x faster: password, button and cookie-file logins,
the full run leaving the fake as it was, a setting that does not stick
(FAIL), restores after a failing call, skips, `--only`, `--list`, the exit
codes, `--allow-sound` playing and stopping the radio.

    cd satellite/tools/smoke && python3 -m unittest test_smoke      # 24 tests, ~45 s
    python3 -m py_compile smoke.py test_smoke.py
