# Changelog

What changed in each clockd version, newest first.

Each version gets a `## X.Y.Z (YYYY-MM-DD)` heading. Its first paragraph (or first list item)
is the line the clock's System > Update page shows for that version: one plain sentence,
at most 140 characters. Anything below it is detail for readers of this file.
`release.sh` refuses to build a package without an entry for its version. Not every version
is released: the changes of a development version come with the next release.

## 1.9.40 (2027-01-01)

The Smart Clock with Alexa no longer drops off the network a day or so after a restart.

- Its stock software gives the first network address an end, the router's lease time (often 24 hours). Renewing the lease
  did not lift it, so the address went and the clock opened its setup hotspot.
- Should a clock ever be on Wi-Fi without an address, it now asks for one again within a minute.

## 1.9.39 (2027-01-01)

The Status page's gauge shows the real CPU use on every model; the load it showed was twice as high on some clocks.

- The load average counts waiting drivers as if they were work. It is still there, as the small text.

## 1.9.38 (2027-01-01)

SSH accepts RSA keys: the web page took them, but every login with one was refused.

- RSA keys need at least 2048 bits. Ed25519 and ECDSA keys work as before.
- An update that brings a new SSH server starts it at once; the old one used to run on until the clock was restarted.
  Who is logged in over SSH stays logged in.

Reported by a user.

## 1.9.32 (2027-01-01)

The Smart Clock with Alexa can show indoor temperature and humidity from Home Assistant, with its house symbol lit.

- Display > Weather > Small digits: outdoors as before, alternating with indoors, or always indoors.
- Alternating shows outdoors for 20 seconds, then indoors for 10; during the night schedule it stays outdoors.
- The sensors are picked from a list when the Home Assistant API is set up, or typed in.

## 1.9.31 (2027-01-01)

The clock's health on System > Device says how much is normal: each number has its scale, and a "?" explains it.

- Wear is a share of what the flash chip is rated for, spare blocks are "of 40", storage is "of 171 MB".
- "Heavily worn" now means 80 % of the rated life, here and in the installers; it was 17 %.

## 1.9.30 (2027-01-01)

System > Device shows the clock's health: its flash memory, free storage and Wi-Fi chip, and an update that was undone.

- Until now only the installer checked the flash memory, before an install.
- When something is wrong, the Status page shows it too, and the terminal UI.
- Home Assistant gets a "Problem" sensor for it, so an automation can send you a message.

## 1.9.29 (2027-01-01)

The installer for the Smart Clock with Alexa can save your Wi-Fi and download the latest release, as the other one can.

- New there: `--wifi`, `--latest`, `--hotspot-password`, `--no-hotspot-password` and `--allow-downgrade`.
- It checks the clock's flash memory and Wi-Fi chip first, and stops on failing flash.
- Without the helper programs on the PC it offers the latest release instead of a build that lacks them.
- `--latest` works for that clock from the first release that has a package for it.

From a user's request.

## 1.9.28 (2027-01-01)

In the Clay red light theme, the dots of everything that works are green: in red they looked like errors.

## 1.9.27 (2027-01-01)

On a phone, the web page's tab bar fits in one row again and no longer covers the end of a page.

## 1.9.26 (2027-01-01)

The Clay red and Misty blue colour themes have light versions too.

## 1.9.25 (2027-01-01)

Two new colour themes, Clay red and Misty blue, that go with the red and blue Smart Clock with Alexa.

- They are dark themes, under Appearance with the others, on every model.

## 1.9.24 (2027-01-01)

The picture of the Smart Clock with Alexa has softer lower corners: the case tapers below the display, as the real one does.

## 1.9.23 (2027-01-01)

The picture of the Smart Clock with Alexa has a woven cloth, deeper black glass with a lit edge, and a shadow under it.

## 1.9.22 (2026-12-31)

Smart Clock with Alexa: a clock installed from source without the helper programs gets on Wi-Fi.

- The installer says what such an install lacks (setup hotspot, SSH, echo canceller) and how to get it.
- A weather entity set on the web page shows up in Home Assistant's dropdown at once, on every model. The dropdown
  lists all weather entities only when the Home Assistant API is set up on the web page.

Reported by a user.

## 1.9.21 (2026-12-31)

The clock hears you better over its own music: the echo canceller's timing no longer slips.

## 1.9.20 (2026-12-31)

The installer for the Smart Clock with Alexa can enlarge a /data volume that a rooting tool made too small.

It asks first: this erases everything on /data, and a copy goes to the PC before. Reported by a user.

## 1.9.19 (2026-12-31)

Smart Clock with Alexa: loud music from the clock no longer sets off the stop word by itself.

## 1.9.18 (2026-12-31)

SSH logins work on the Smart Clock with Alexa; it refused every key.

## 1.9.17 (2026-12-31)

The installer for the Smart Clock with Alexa keeps clockd's folder closed to the clock's other programs.

## 1.9.16 (2026-12-31)

Web page: stepping a number with its arrows saves once at the end, not at every step.

## 1.9.15 (2026-12-30)

Music Assistant's volume stays as you set it when clockd or the clock restarts; it used to jump to 100 %.

- Web page: a change made while the clock restarts no longer stops every later change on that page from being saved.

## 1.9.14 (2026-12-30)

The Bluetooth proxy starts again by itself after Home Assistant was away.

- It used to stay off until clockd restarted, and saving its setting then hung.

## 1.9.13 (2026-12-30)

The Bluetooth proxy works on the Smart Clock with Alexa too (Home Assistant > Bluetooth proxy, off by default).

## 1.9.12 (2026-12-30)

The Smart Clock with Alexa no longer sends Home Assistant to its USB cable's address after a restart.

## 1.9.11 (2026-12-30)

The Smart Clock with Alexa shows the humidity beside the temperature.

- It comes from the weather entity you chose, on the second pair of small digits (100 % shows as 99).
- Bluetooth and two more leftovers of the stock software are stopped there, as clockd doesn't use them.

## 1.9.10 (2026-12-30)

The login and setup pages of the Smart Clock with Alexa show its action button with a circle, as on the clock.

## 1.9.9 (2026-12-30)

The Smart Clock with Alexa has its own startup animation, a setup hotspot, and its own packages and installer.

- The glitch animation at the start spells "IrIS" there.
- Its status LEDs are one bar, so the classic four-colour sets are gone on that clock: they become white.
- Setup hotspot: hold both volume buttons for 5 seconds, as on the Essential.
- A clock takes only packages made for its own model (`clockd-<version>-cd4n342y.tar.gz` for this one), and
  goes back to the previous version when an update doesn't start.
- `install-clock-alexa.sh` installs clockd over adb on a rooted clock, or removes its start at boot.

## 1.9.8 (2026-12-30)

The picture of the Smart Clock with Alexa has calmer cloth, a thinner frame and a screen that leans back.

## 1.9.7 (2026-12-30)

The web page of the Smart Clock with Alexa shows that clock, with its cloth, its light bar and its mute symbol.

- The cloth can be red or blue: Display > Clock face > Colour of the clock.
- Its status LEDs are drawn as the one bar they are.

## 1.9.6 (2026-12-30)

A clock that is also connected over a USB cable no longer sends Home Assistant to the cable's address.

## 1.9.5 (2026-12-30)

First run on the Smart Clock with Alexa: its display, buttons, mute switch and light sensor work.

- Rain and thunder show on their own symbols there, and the red mute symbol is as bright as the display.
- That clock has no night light, so the setting and the Home Assistant entity are gone there.

## 1.9.4 (2026-12-30)

First code for the Lenovo Smart Clock with Alexa (CD-4N342Y); there is no package for that model yet.

- clockd recognises that clock and has code for its face, its five status LEDs, buttons, mute switch,
  speaker and microphones. None of it has been tried on the clock yet.
- The Wi-Fi watchdog no longer restarts a clock when it can't tell how long the clock has been running.

## 1.9.3 (2026-12-26)

Every program in the package can now be rebuilt from the public source and compared with it, byte for byte.

- How: "Checking a release package" in DETAILS.md. A release can no longer be made with a helper
  program that differs from its source.
- 1.9.0 had one: its microphone helper (apmd) was built before the last changes to its source.
  They only added switches for tests, so the sound is the same.

## 1.9.2 (2026-12-26)

Music played in sync with other speakers is timed by what the speaker still has to play, so a busy moment no longer shifts it.

- Synchronised playback from Music Assistant (Sendspin): clockd asks the sound driver how much
  is still waiting to be heard before it places the next piece. It used to assume a full
  buffer, which could drop a little of the music after a late moment.
- Licences: one licence text was missing from the package; it is included now.

## 1.9.0 (2026-12-23)

Fewer false wakes, sound events for Home Assistant, timers on the face, and a Wi-Fi crash fix. If you have several clocks, update them all.

Why all of them: the clocks compare a wake word in a new way, and one on an older version is
left out when they choose the nearest.

### Voice

- **Fewer false wakes** (a user request): Hey Mycroft and Hey Jarvis now use the stricter
  values of Home Assistant's Voice PE. If a clock misses you more than before, pick the next
  sensitivity step. Custom thresholds (Audio > More wake words) sets the score each word
  needs, and the clips in Recent attempts can be downloaded.
- **Ignore quiet sounds** (off by default): no answer to a wake word quieter than the level you
  set, for a quiet room at night. Built on rensw90's pull request #9 and the measurements in
  issue #7.
- **Beep when no speech follows** can be switched off, also from Home Assistant. From issue #8
  by solaremi, whose patch was mostly written by Claude, by Anthropic.
- **The nearest clock answers** more reliably: noise filtering and low hum no longer mislead
  the choice.
- **Voice comes back by itself** after a network cut, and answers play even when Home Assistant
  gives an address the clock can't reach.

### Home Assistant

- **Sound events** (off by default): the clock recognises snoring, running water, an appliance's
  beeps, a dog, a baby, breaking glass, a smoke alarm, a knock and the doorbell, for your
  automations. The recognition runs on the clock, and only the kind of sound leaves it. It
  misses some, and it is not a safety device.
- **Room sound level** (off by default): a sensor for how loud the room is.

### Clock face

- **Timers** set by voice count down on the small digits and on the web page.
- **Digit change** (off by default): eight ways for the digits to change, from a flip-clock slide
  to an odometer roll.

### Web page and phone

- **Names:** give each clock your own name for the device list. Identify makes a clock blink.
- **Add to home screen** on a phone gives an icon with the clock's name.

### Fixed

- **Wi-Fi:** using the clock's page on a phone nearby could crash the clock's Wi-Fi chip, and
  the clock restarted minutes later. The direct phone link behind it (TDLS) is now off (issue #6).
- When text-to-speech fails, the clock no longer keeps listening for a reply.
- The terminal UI shows the right times when the PC is in another time zone.

### Also

- What was said and answered is no longer in the log, only its length. A switch brings the
  words back while you look into a problem.
- The installer first checks the clock's flash memory and Wi-Fi chip (from user reports).
- From the next update on, a package waits in memory, so updates need less free space, and Home
  Assistant shows the whole release note.
- Fewer writes to the clock's flash; the next alarm counts down on its card; a favourite station
  is removed with its ×; `clockd -status` prints the clock's status in an ssh shell.

## 1.8.0 (2026-12-02)

Alarm profiles with spoken wake-up messages, your own alarm sounds, a terminal UI, HTTPS fixes and license notices built in.

- **Alarm profiles** (a user request): named sets of sound, fade in, spoken message and
  loudness; a default one for every alarm, chosen in the web page or Home Assistant.
- **Spoken wake-up message** over the alarm, the alarm sound quieter under it, for all
  alarms or per alarm; Home Assistant speaks your words once and the clock keeps them
  (from a user request).
- **Your own alarm sounds:** upload an MP3, FLAC or WAV on the Alarms tab (from a user
  request). Your sounds has two lists, Music and Wake-up messages.
- **Unanswered alarms ring again,** twice by default (0 to 3). Stop ends it for good, also
  when pressed just as the ring ends by itself. **All alarms off** (web page and a Home
  Assistant switch) silences every alarm without changing the list.
- **USB alarm songs** are copied to the clock (the first 5 minutes, up to 30 MB in all), so
  they still play when the drive is missing or slow; a USB song can be previewed.
- More alarm details: after setting an alarm with the buttons the face shows how long
  until it rings ("in 7h 30m"); a ringing alarm or timer turns down while Home Assistant
  makes an announcement; a tidier Alarms tab that warns when a radio alarm can't reach
  the stick.
- **Terminal UI:** `clocktui` from a PC, or `clockd-tui` in an ssh shell on the clock (no
  login needed as root). Nearly everything the web page does, in panels, with the clock
  face, braille graphs, light and dark themes, and the face as a picture in terminals
  with Kitty graphics.
- **Home Assistant wake words:** models in Home Assistant's custom_wake_words folder are
  downloaded and offered automatically (Home Assistant 2025.11 or later), checked against
  the size and checksum it sends.
- **HTTPS:** with a pinned (self-signed) certificate, TTS answers, announcements and media
  play too, not only the API calls; the clock trusts Mozilla's current list of
  certificate authorities as well as the firmware's 2021 one; a refused certificate is
  logged with its fingerprint, so you can pin it.
- **When Home Assistant drops off the network** the wake word keeps working, a stalled
  connection is closed within seconds, and a failed answer beeps instead of staying
  silent.
- **Time:** kept over a restart; after a power cut the clock starts from roughly the time
  it went off, blinks and holds alarms until the time is right again. System › Time sets
  it by hand.
- **FM radio:** a stick that comes up half set is reset and tuned again by itself; network
  stream listeners can be stopped from the FM radio card; station names no longer
  flicker on stations that scroll text.
- **Robustness:** fewer flash writes (settings saved only when they change, settings Home
  Assistant keeps changing at most every 10 minutes); lower memory use for looping alarm
  sounds; one connection to Home Assistant instead of one per call; a clock whose Wi-Fi
  chip doesn't start says so instead of restarting Wi-Fi every 5 seconds.
- **Licenses:** every license notice is built into clockd (Licenses in the web UI footer,
  `clockd -licenses` in a shell), and each release has a notices file and an archive with
  the source of the GPL helpers (BusyBox, iptables) and the other helpers. Earlier
  releases, 1.0.0 included, lacked both; they get the same files added.

## 1.7.0 (2026-11-28)

A new Player with a USB music library and FM radio, songs and radio for alarms, and clockd is now GPL-3.0-or-later.

- **Licence:** clockd is now licensed under the GNU GPL v3 or later (1.0.0 was Apache-2.0).
  The FM radio's stick setup follows librtlsdr (GPL-2.0-or-later) and is credited to it.
- **Player (Audio tab):** one place for music from the USB drive and the FM radio. It plays
  on the Clock speaker, on This device (your browser plays it itself, with cover art and
  lock-screen controls), or both (two separate players, not in sync). A clock volume
  slider sits right there.
- **USB music library:** albums with covers, artists, songs and a filter, built from the
  tags; folders stay as a view. A song plays with the rest of its album after it.
- **FM radio (experimental):** from an RTL-SDR stick (RTL2832U with an R820T or R820T2
  tuner) in the USB socket; no internet or Home Assistant needed. Station search, stereo,
  station names (RDS), favourites, region and reception settings. Without a stick, the
  Player says what you need.
- **Radio on your network:** a secret FLAC stream link for Home Assistant, Music Assistant
  or a browser. Home Assistant gets an FM radio list of your favourites and can play
  `fm:91.2`.
- **Alarms:** wake up to an FM station or a song from the USB drive (the timer sound rings
  if the stick, drive or song is missing); fade in over 1-3 minutes; skip a repeating
  alarm's next ring; press a button again right after snoozing for a longer snooze;
  cancel a snooze.
- **Do not disturb:** silences the chime, wake sound, announcements and startup sound by
  schedule or switch; alarms still ring.
- **LED notifications** from Home Assistant: a colour on the status LEDs for a while,
  pulsing, blinking or steady.
- **Nearest clock answers:** with several clocks in earshot, the one that heard you best
  answers; the others stay quiet (Voice › Nearest clock, UDP 6054 on the local network).
- **Removed:** the `tools/rtlprobe` test program is no longer part of the source.

## 1.0.0 (2026-11-20)

The first public release: the Lenovo Smart Clock Essential as a local Home Assistant voice satellite and alarm clock.

clockd replaces the clock's Cast software with one local program. Nothing from the stock
system is deleted, and going back is a 12 s button hold.

- **Voice:** wake words on the clock, Assist over the ESPHome API, timers, announcements,
  a stop word; echo cancellation and the two-microphone null run on the clock.
- **Alarm clock:** alarms kept on the clock and set from its buttons, the web UI or Home
  Assistant (also by voice, with the blueprint in docs/blueprints); snooze, hourly chime,
  sleep sounds.
- **Clock face:** time, weekday and weather from Home Assistant, auto brightness, little
  eyes while it listens, a startup animation.
- **Night schedule:** fades the face and the night light, follows the room light if you
  like.
- **Music:** a Music Assistant (Sendspin) speaker, a Bluetooth proxy for Home Assistant,
  and a player for music on a USB stick.
- **Web UI:** setup, settings, logs and updates in the browser, with sixteen themes.
- **Local:** no Google or Lenovo services and no internet needed. The only online feature,
  the update check, is off until you turn it on.
- **Updates:** signed packages, installed from the web UI or, if you opt in, from Home
  Assistant's firmware entity.

Getting started: unlock the clock with luna-unlock over a USB-A to USB-A cable, then run
the installer (README, Quick start). Tested on the retail and the engineering firmware.

## 0.115.1 (2026-11-20)

The clock shows "usb" when you plug in a USB stick in drive mode, and "err" if it can't read the stick.

## 0.114.8 (2026-11-20)

New: a user boot script, a crash rescue mode, smoother night fades and friendlier defaults for new installs.

- Your own script at /data/local/clockd/user/boot.sh runs once at boot; updates leave the
  user folder alone.
- If clockd keeps crashing, the clock shows Err and the 12 s hold back to the stock
  software still works.
- Night mode: the clock face fades at the night's start and end as slowly as the night
  light (default fade 2 minutes), and the night light returns to its daytime level when
  night mode ends instead of switching off.
- The night light follows speech more clearly, also at full brightness.
- The back-to-stock hold counts down on the face and ends with the six radio time pips.
- On a locked clock (no adb) the USB socket starts on the USB drive, and the panel no
  longer offers adb.
- New installs start with the startup animation on, white status LEDs, the night light
  following the voice, a blinking colon and automatic display brightness.
- Home Assistant: a blueprint to set, list, delete and switch the clocks' alarms by voice
  (docs/blueprints), and FAQ tips for timers and alarms with a language model.

## 0.112.1 (2026-11-19)

Fixed: a first setup no longer logs the browser out when the clock gets the real time from Home Assistant.

## 0.112.0 (2026-11-19)

New: updates can be installed from Home Assistant (opt-in), and the web UI is smoother on phones.

- Home Assistant: with "Check for updates online" on, "Offer updates in Home Assistant"
  (System > Update, off by default) shows a newer release on the clock's Firmware entity,
  and Install there runs the same download and checks as the web UI.
- The web UI is smoother on phones: live values update in place instead of being redrawn,
  and glow is off by default on touch screens.
- First setup: the weather step explains how to set it without the Home Assistant API, and
  the setup page counts down to the hotspot closing.

## 0.111.0 (2026-11-18)

New: an optional startup animation, and night mode's dimmed face can follow the room light.

- Startup animation: the original luna teaser plays once when the clock starts (Display >
  Clock face, off by default). It stays dark when night mode has the display switched off.
- Night mode's dimmed face can follow the room light; the slider then sets the most it gets
  (Night schedule > Clock face).
- Night mode's dimmed brightness now applies as set, also when it is brighter than the
  normal display brightness.
- Brightness 1 is now the dimmest lit face instead of off. Every brightness level is one
  step brighter than before; 16 is unchanged.
- The chime preview plays the current hour.
- Night mode no longer flashes the time when the clock starts.

## 0.109.1 (2026-11-17)

The update package now really includes Hey Mycroft, Hey Home Assistant and Okay Computer (0.109.0's lacked them).

## 0.109.0 (2026-11-17)

New built-in wake words from ESPHome: Hey Mycroft, Hey Home Assistant and Okay Computer; Hey Luna is no longer included.

All included wake words now come from ESPHome's micro-wake-word-models (Hey Home Assistant
and Okay Computer are its lightly trained "experiments"). Hey Luna and about 900 other
community words can still be added under Voice › More wake words; a clock that already has
Hey Luna keeps it.

## 0.108.1 (2026-11-17)

The vendor script wifi_display.sh no longer runs: it only served the stock clock app's Wi-Fi icon.

It ran `wpa_cli` every 2 seconds to keep a file for the stock clock app, which clockd
replaces. start.sh now stops it at boot (`touch /data/local/clockd/use-wifi_display` keeps
it); the script itself stays on the clock.

## 0.108.0 (2026-11-17)

Optional online update check: System › Update can ask GitHub for new versions (off until you switch it on).

Once a day (and on "Check now") the clock asks GitHub's API for the latest release; when a
newer one exists, "Download" fetches the package, which is then checked like an uploaded one
(signature, every file) and shown with what would change. Installing is always your click.
Off by default: with it off the clock never contacts the internet.

## 0.107.6 (2026-11-17)

Home Assistant no longer picks up the setup hotspot's address for the clock after a first install.

While the clock had joined the home network but the setup hotspot was still up, it announced
both addresses; Home Assistant could keep the hotspot's (192.168.255.249) and then never
reach the clock. The hotspot's address is now announced only while it is the clock's only one.

## 0.107.5 (2026-11-17)

The setup hotspot comes up about 30 s sooner after a first install, so the first try to join it works.

Without a saved network clockd no longer waits a fixed 20 s before opening the hotspot, and
start.sh no longer waits for DHCP before starting clockd. The installer's next steps say to
join once the face scrolls "setup": a computer may still list the hotspot from before the
restart.

## 0.107.4 (2026-11-17)

The installer downloads the latest release itself: `satellite/install-clock.sh --latest`.

Run without options on a PC that hasn't built the helpers, it recommends the latest
release and asks before downloading; `--build` builds from source without asking. The
package and its `SHA256SUMS` land in `satellite/build/downloads/` and get the same checks
as with `--release`.

## 0.107.3 (2026-11-17)

The installer can do a first install from a release package: no Go or build tools needed.

`satellite/install-clock.sh --release clockd-<version>-arm64.tar.gz` now also installs on a
clock without clockd, with every helper from the package (setup hotspot firewall, ssh,
WebRTC microphone). The PC checks each file against the package's manifest, the signature
when Go is installed, and `SHA256SUMS` when it sits next to the package. Without
`--release`, the installer says how to get adb and Go when they're missing.

## 0.107.2 (2026-11-17)

A teaser for the clock face: the time glitches apart and "luna" forms (Display › Clock face).

The segments start to flicker, symbols blink on and off and the noise grows until the time is
gone. The face goes dark for a moment, a lone segment sparking now and then, then the segments
settle slowly into "luna", which holds for a few seconds before the clock returns. About
12 s; visual only, no sound.

## 0.106.8 (2026-11-17)

First public release.

- Voice satellite over the ESPHome native API: on-device wake words (microWakeWord), a
  "Stop" word, timers and announcements from Home Assistant's Assist.
- Microphone: the raw mics through WebRTC audio processing and a learned two-mic echo null.
- Music Assistant speaker (Sendspin), MP3 and FLAC playback, a USB drive player.
- Clock face, status LEDs, night light and buttons driven directly; night schedule.
- Alarms kept on the clock, set from the web UI, the buttons or Home Assistant.
- Web UI for every setting, login by button, a first-time setup hotspot.
- Signed release packages, installed from System > Update with automatic rollback.
