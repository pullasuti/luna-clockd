# fakeha: a fake Home Assistant over HTTPS (W38)

A small HTTPS server that answers the Home Assistant REST calls clockd makes
(satellite/internal/haapi), for a live test of the connection from a clock on
the LAN: the web UI's Home Assistant › API page, its certificate pinning,
the weather entity picker and one alarm speech render. Python 3 standard
library only; `openssl` makes the certificate. No adb, no ssh, no clockd
build: start it on the PC and point the clock's web UI at it.

    cd satellite
    python3 tools/hatls/fakeha.py                          # fakeha.local, port 8443, token test-token
    python3 tools/hatls/fakeha.py --ip 192.0.2.20 --port 8123 --token my-token
    python3 tools/hatls/fakeha.py --wrong-name             # a certificate for another name
    python3 tools/hatls/fakeha.py --expired                # a certificate that is no longer valid
    python3 tools/hatls/fakeha.py --cert c.pem --key k.pem # reuse a pair (both options together)

It prints, before it serves:

    fakeha: URL https://192.0.2.20:8443   for the clock: Home Assistant > API
    fakeha: certificate sha256 3d01e76b...   what the clock pins
    fakeha: token test-token; Ctrl-C stops

Enter the URL and the token on the clock (web UI › Home Assistant › API).
The fingerprint is the lowercase hex of sha256 over the leaf certificate's
DER: the form clockd compares and pins (haapi: `sha256.Sum256(raw[0])`).
A self-signed certificate is not in any root store, so the clock reports it
untrusted and shows the fingerprint it saw: when that is this line, pin it
and the connection is accepted. Ctrl-C (or a kill) stops the server and
removes the temp dir the certificate was made in.

The certificate: EC prime256v1, CN and SAN `DNS:<name>`, SAN `IP:<ip>`,
valid 30 days. `--ip` defaults to this computer's LAN address (nothing is
sent to find it; pass `--ip` when it is not found or wrong). `--wrong-name`
makes it for another name instead (`other-<name>`, no IP in the SAN), to see
how the clock reports a name mismatch; `--expired` makes one that was valid
in 2020 only (needs an `openssl req` with `-not_before`; the script says so
when it can't).

## What it answers

| call | answer |
|---|---|
| GET /api/ | `{"message": "API running."}` (clockd's connection test) |
| GET /api/config | `{"version": "2026.11.3", "location_name": "Fake", "time_zone": "Europe/Helsinki"}` |
| GET /api/states | `weather.home`, `weather.cabin`, `sun.sun` in Home Assistant's form |
| GET /api/states/\<id\> | that entity; 404 `{"message": "Entity not found."}` |
| POST /api/tts_get_url | `{"url": "https://<host>:<port>/api/tts_proxy/test.flac", "path": "/api/tts_proxy/test.flac"}`; `test.mp3` when the request asks for MP3, as clockd's `Speech.MP3` does |
| GET /api/tts_proxy/\<file\> | a short tone, served as `audio/wav` whatever the file is named |
| GET /media/\<file\>.flac, .mp3, .wav | the same tone, without a token |

Every `/api/` call without the Bearer token, or with another one, is 401
`{"message": "Unauthorized"}`, as Home Assistant answers; anything else is
404. The token is `--token` (default `test-token`); a custom one is not
printed.

The tone is 1 s of 440 Hz at 16 kHz mono, generated at start and only
served, never played here. Its amplitude is 0.1 (peak 3277 of 32767) because
the clock will play it: the alarm speech cache render (`tts_get_url`, then
the clip) and anything else that fetches audio from the configured Home
Assistant.

Each request prints one line: method, path (with its query), client address,
and whether the token matched: `token-ok`, `token-wrong`, `no-token`:

    GET /api/ 192.0.2.7 no-token
    GET /api/ 192.0.2.7 token-ok
    POST /api/tts_get_url 192.0.2.7 token-ok

A `token-wrong` line means the token, not the certificate: clockd sends the
Bearer token with every call, and the fake compares it with `--token`.

## Tests

`python3 -m unittest test_fakeha.py -v` in this directory (offline, about
3 s): the server in a thread on 127.0.0.1 with a random port: 401 and 200,
the states, tts_get_url answering a URL that serves the tone, the log
lines, the printed fingerprint against sha256 of the certificate a client
sees (`ssl.get_server_certificate`), a verifying client accepted by the
SAN and refused by the other-name and the expired certificates, and the
command line as a subprocess (what it prints, a port it picks itself, its
temp dir removed on exit).
