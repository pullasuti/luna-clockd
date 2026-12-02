# Features: what to check by hand at a release

> Drafted by GLM; Claude reviews the rows before a release relies on them. One row per
> feature; `satellite/tools/checklist/checklist.py` maps the commits since the last public
> release to these rows by the **Code** globs and prints what needs eyes and ears. A new
> feature adds a row; a feature that moves adds its new paths.

How to read the columns:

- **Code**: path globs from the repo root, in backticks. `*` matches within one name,
  `**` any depth, `{a,b}` a choice; a directory path covers everything under it. Several
  rows may name the same file (`main.go` and `web.go` are the daemon's and the web UI's
  hubs, so they appear where their code lives). A changed file that no row names is
  listed by the script, so the table gets a row.
- **Unit tests**: the Go tests that cover it (`x_test.go` in the named package; a package
  alone means its `_test.go` files). `-` means none.
- **Smoke**: the `tools/smoke/smoke.py` check names that exercise it on a clock
  (`config` only flips the setting and reads it back; `radio`/`usb` play only with
  `--allow-sound`). `-` means none.
- **Browser**: what a person looks at in the web UI (or HA's UI). `-` when nothing.
- **Manual check**: one thing a person does on the clock itself: eyes, ears, the LEDs,
  the buttons. `-` when the machines cover it, or when it cannot be provoked on demand.

| Feature | Code | Unit tests | Smoke | Browser | Manual check |
|---|---|---|---|---|---|
| **Voice and wake words** | | | | | |
| Wake word models and detection, offers from HA | `satellite/cmd/clockd/{wakemodels,wakesens,hawakewords}.go`, `satellite/internal/wake/`, `satellite/models/` | wakemodels_test.go, wakesens_test.go, hawakewords_test.go, internal/wake | config | Voice: the wake word list (two active at most), an offer from HA appears | Say each active wake word across the room: the clock answers; the Stop word stops it. |
| Nearest clock answers | `satellite/cmd/clockd/{wakevote,peers}.go` | peers_test.go | config | Voice: Nearest clock switch | With two clocks in the room, say the wake word: one answers, the other stays quiet. |
| Microphone chain: AEC, noise suppression, two-mic null, gain, source | `satellite/cmd/clockd/{micgain,micsource,capture,echolog}.go`, `satellite/internal/localmic/`, `satellite/internal/capture/`, `satellite/tools/aec/`, `satellite/cmd/{micbench,capsvc,wwfile,wwtest}/`, `satellite/tools/wwtest/` | internal/localmic (replay, null); micbench `-base` in release-check.sh | - | Voice › Microphone: source, gain, the live meter | Play music on the clock and say the wake word: it still hears you; a capture clip has no echo of the clock. |
| Voice pipeline: Assist turn, TTS answer, announcements | `satellite/cmd/clockd/main.go`, `satellite/cmd/clockd/haconn.go`, `satellite/internal/haapi/haapi.go` | haconn_test.go, haapi_test.go, stoprace_test.go | ha | Home Assistant: connected, the server's URL | Ask something: the answer plays; an HA announcement plays over music and the music comes back. |
| Volume, mute and the buttons (hold to repeat, Shush) | `satellite/cmd/clockd/{peripherals,medialevel,shush}.go`, `satellite/internal/hw/`, `satellite/cmd/mixsvc/` | medialevel_test.go, stoprace_test.go | config | Audio › Volume and wake sound | Hold volume up: it repeats; the mute switch wins over the web UI's mute; a hand toward the clock turns music down. |
| Wake word history and attempt clips | `satellite/cmd/clockd/{wakehist,clips}.go` | wakehist_test.go | - | Voice: Wake word history (hears and near misses), the clips | Say a mumbled near miss: it shows in the history as a near miss and nothing answers. |
| Eyes on the face while listening, thinking, speaking | `satellite/cmd/clockd/eyes.go` | eyes_test.go | - | - | Watch the face during a question: the eyes animate, then the clock face returns. |
| **Alarms** | | | | | |
| Alarm list, ringing, snooze, re-ring, all alarms off | `satellite/cmd/clockd/alarms.go`, `satellite/internal/alarms/` | alarms_test.go, alarmedge_test.go, alarm_test.go, internal/alarms | alarms, alloff | Alarms tab: add, edit, skip, delete; Ring again if not answered; All alarms off | Let an alarm ring unanswered: it snoozes by itself and rings again; the alarm button stops it, any other button snoozes. |
| Setting an alarm with the buttons | `satellite/cmd/clockd/alarmset.go` | alarmset_test.go | - | - | Set an alarm with the volume and alarm buttons: the face shows "in 7h 30m" and the alarm mark. |
| Alarm sound: built-in tunes, fade in, radio or USB song | `satellite/cmd/clockd/{alarmsound,alarmcopy,alarmtranscode,wavfile}.go` | alarmsound_test.go, alarmcopy_test.go, alarmtranscode_test.go, alarmusb_test.go | alarms | An alarm's Sound picker: tunes, a USB song (preview), a station; fade in | Pick a USB song and pull the drive out before it rings: the copy plays; fade in comes up slowly. |
| Alarm profiles | `satellite/cmd/clockd/alarmprofile.go` | alarmprofile_test.go | profiles | Alarms › Alarm profiles: make one, set the default | An alarm with a profile rings with its sound and stops at the profile's loudness. |
| Spoken message over the alarm | `satellite/cmd/clockd/alarmspeech.go` | alarmspeech_test.go | - | Alarms › Spoken message: how often, for all alarms or one | An alarm with a message says it over the music, the music quieter under it. |
| **Timers and sleep** | | | | | |
| Voice timers | `satellite/cmd/clockd/main.go` | - | - | - | "Set a timer of one minute" by voice: it rings; the button or the Stop word stops it. |
| Sleep timer and sleep sounds | `satellite/cmd/clockd/sleep.go` | api_test.go (TestSleepRoutes) | timer | Audio › Sleep sounds and Sleep timer | Start a one-minute sleep timer with a sleep sound: the sound plays and fades out at the end. |
| **FM radio** | | | | | |
| Stick detection and tuning (RTL-SDR) | `satellite/cmd/clockd/radio.go`, `satellite/internal/rtlsdr/`, `satellite/internal/fmradio/`, `satellite/tools/rtlfm/`, `satellite/tools/provcheck/` | radiostick_test.go, radio_test.go, internal/fmradio | radio | Audio › FM radio: region, reception; the Player says what is missing | Plug the stick in: the Player finds stations; one plays clearly with its name (RDS). |
| Radio in the Player and the network stream | `satellite/cmd/clockd/radioha.go`, `satellite/internal/web/{flacstream,flacfile,resample}.go` | radioha_test.go, flacstream_test.go, flacfile_test.go, resample_test.go, radio_test.go (web) | radio | Player: search, the dial, favourites, stereo; Plays on; the stream link | Tune across the band on the clock speaker; open the stream link in VLC: the same station plays. |
| **USB drive player** | | | | | |
| USB socket mode (adb or drive) and mount | `satellite/cmd/clockd/usb.go` | usb_test.go | usb | System › USB: USB drive or adb | Switch to USB drive with a FAT stick in: the Player lists it; switch back and adb works. |
| Music library: tags, covers, folders, index | `satellite/cmd/clockd/{usblib,usbart}.go`, `satellite/internal/output/art.go` | usblib_test.go, usbart_test.go, art_test.go | usb | Player › USB drive: albums with covers, artists, the filter, Folders | Play an album: covers and titles show; next and previous work. |
| Queue (album, shuffle, repeat) and Plays on (clock, browser, both) | `satellite/cmd/clockd/usbqueue.go`, `satellite/internal/web/web.go` | usbqueue_test.go, radio_test.go (web, TestUSBFile) | usb | Player › Plays on: This device (seek, lock-screen controls), both | Play on both: two players run; closing the page stops the browser's one, not the clock's. |
| **Sounds, uploads, TTS** | | | | | |
| Your sounds: upload, roles, move, delete | `satellite/cmd/clockd/alarmsound.go`, `satellite/internal/web/sounds.go` | alarmsound_test.go, sounds_test.go | sounds | Alarms › Your sounds: upload, preview, move between Music and Wake-up messages | Upload an MP3 and preview it: it plays once; pick it as an alarm's sound. |
| Audio decoding and output (mp3, flac, wav, sniffing, transport) | `satellite/internal/output/` | internal/output | - | - | - |
| Wake-up message recorded by Home Assistant TTS | `satellite/cmd/clockd/alarmtts.go`, `satellite/internal/haapi/tts.go` | alarmtts_test.go, tts_test.go | tts | Your sounds › Wake-up message: words, a voice, render | Render a message: the recording says the words; on an alarm it plays over the ring. |
| Startup tune | `satellite/cmd/clockd/startup.go` | startup_test.go | - | - | Restart clockd: the startup tune plays (not under Do not disturb). |
| **Sendspin (Music Assistant)** | | | | | |
| Music Assistant speaker | `satellite/internal/sendspin/`, `satellite/cmd/clockd/dlna.go` | internal/sendspin | - | Audio › Player: the Music Assistant card with Stop | Start playback in Music Assistant: the clock plays, volume and mute from MA, "artist - title" on the face. |
| **DLNA** | | | | | |
| DLNA: the USB drive in HA's media browser and DLNA apps | `satellite/cmd/clockd/dlna.go`, `satellite/internal/dlna/` | dlna_test.go, ssdp_fuzz_test.go | - | Audio › DLNA card: on/off, share the drive | The drive shows in HA's media browser; a song picked there plays on the clock. |
| **Clock face, LEDs, night, DND, chime** | | | | | |
| Clock face: time, weekday, alarm mark, scrolled text | `satellite/cmd/clockd/face.go`, `satellite/internal/display/`, `satellite/cmd/seg/` | display_test.go, scroll_test.go | config | Display › Text messages: speed, the preview | Send a text from the web UI: it scrolls legibly; the time and weekday are right. |
| Weather icons and outdoor temperature | `satellite/cmd/clockd/weather.go` | - | - | Display › Weather: the entity | Pick a weather entity: the face shows the temperature and a condition icon. |
| Clock face pictures (the teaser) | `satellite/cmd/clockd/teaser.go`, `satellite/internal/faceimg/`, `satellite/tools/facesvg/` | teaser_test.go, internal/faceimg | - | Display › Clock face: the teaser | Play the teaser: the animation runs and the clock face returns. |
| Face brightness (light sensor, manual) | `satellite/cmd/clockd/ambient.go`, `satellite/internal/hw/ambient.go` | - | config | Display › Brightness: auto or manual | Cover the light sensor: the face dims; in the dark it is still readable. |
| Status LEDs and LED notifications | `satellite/cmd/clockd/peripherals.go` | ledanim_test.go, lednotify_test.go | - | Display › Status LEDs: colours per state, brightness | Idle, listening and speaking show their colours; an HA LED notification shows and clears. |
| Night light, night schedule, sunrise before an alarm | `satellite/cmd/clockd/{night,sun}.go` | night_test.go | config | Display › Night light and Night schedule (times or sunset/sunrise) | Switch night mode on: the face dims and the night light fades; a sunrise alarm brings the light up first. |
| Do not disturb | `satellite/cmd/clockd/dnd.go` | dnd_test.go | config | Display › Do not disturb: by hand, with night mode, own times | Turn DND on: no chime, wake sound or startup tune; an alarm still rings. |
| Hourly chime | `satellite/cmd/clockd/chime.go` | chime_test.go | config | Audio › Hourly chime: sound, hours | At the hour the chime plays; outside its hours it is silent. |
| **Home Assistant** | | | | | |
| HA connection: discovery, URL, REST token | `satellite/cmd/clockd/{hadiscover,haconn,mdns,names}.go`, `satellite/internal/haapi/haapi.go` | hadiscover_test.go, haconn_test.go, mdns_test.go, names_test.go, haapi_test.go | ha | Home Assistant: discovered URL, REST token, Test | With HA off the clock keeps time and alarms; with it on, the entities come back within a minute. |
| HA entities and actions (buttons, switches, selects, text, LEDs, alarms) | `satellite/cmd/clockd/main.go`, `satellite/cmd/clockd/radioha.go` | alarmha_test.go, radioha_test.go | ha | - | From HA: scroll a text, set an LED colour, set and list alarms; the night light, DND and all-off switches work. |
| **Wi-Fi, setup hotspot, time** | | | | | |
| Wi-Fi connection (wpa_supplicant, DHCP, chip start) | `satellite/cmd/clockd/{wifiwatch,wifichip,netwatch,wpatool,netmgr}.go`, `satellite/internal/wifi/`, `satellite/device/bin/dhcp.sh`, `satellite/device/start.sh` | wifi_test.go, ctrl_fuzz_test.go, wifiwatch_test.go, wifichip_test.go | wifi | System › Wi-Fi: scan, signal, switch | Switch to another network from the web UI: it reconnects; a wrong password falls back to the old one. |
| Setup hotspot (first setup, setup page, confirm by button) | `satellite/cmd/clockd/{setup,setupdns,names}.go`, `satellite/device/setup-ap.sh`, `satellite/tools/firewall/`, `satellite/internal/web/{setup,setupconfirm}.go`, `satellite/internal/web/ui/setup.html` | setup_test.go, setupdns_test.go | - | The setup page at the hotspot's address | From a reset clock: the hotspot shows, the setup page loads, the button approves the code on the face. |
| Time sync and time zone | `satellite/cmd/clockd/{timekeeper,zone}.go`, `satellite/internal/timesync/` | timekeeper_test.go, zone_test.go, internal/timesync | config | System › Time zone, NTP server, time source | Set another time zone: after the restart the face shows local time. |
| **Updates and rollback** | | | | | |
| Update package install (signed, rollback) | `satellite/cmd/clockd/update.go`, `satellite/internal/release/`, `satellite/internal/web/update.go`, `satellite/tools/release/`, `satellite/release.sh`, `satellite/install-clock.sh`, `satellite/device/{restart,install,stage,uninstall}.sh` | release_test.go, revert_test.go, api_test.go (TestUpdateRoute) | - | System › Update: upload a package, progress, the version | Update from the web UI: the clock comes back on the new version; a bad package is refused and the old one stays. |
| Online update check and the HA update entity | `satellite/cmd/clockd/{onlineupdate,firmware}.go` | onlineupdate_test.go, firmware_test.go | status | System › Update: the offered version and its note | HA shows the clock's version in its update entity. |
| **Login, sessions, password, SSH** | | | | | |
| Login by button code, sessions, password | `satellite/internal/web/{auth,password}.go`, `satellite/device/approve-login.sh` | auth_test.go | - | The login page; System › Sessions and password | Log in from a new browser: the code shows on the face and holding the action button approves; a wrong password is refused. |
| Local socket for clockd -tui | `satellite/internal/web/local*.go` | local_test.go | - | - | `clockd -tui` on the clock needs no login; over the network the login still does. |
| SSH (dropbear, authorized keys) | `satellite/cmd/clockd/ssh.go`, `satellite/internal/web/ssh.go` | ssh_test.go | - | System › SSH keys: add, remove | Add a key: ssh root@clock works without a password; remove it: refused. |
| **Web UI** | | | | | |
| Web UI pages, themes, clock picker | `satellite/internal/web/web.go`, `satellite/internal/web/ui/`, `satellite/internal/apidrift/` | api_test.go, routes_test.go, uafuzz_test.go, internal/apidrift; release-check.sh: js, ids | status, config | Every tab opens without errors; themes switch; the clock picker lists the other clocks | - |
| Status page (uptime, memory, goroutines, processes) | `satellite/cmd/clockd/{webui,procs,heapstats,freqstats}.go` | procs_test.go, heapstats_test.go | status, end | Status: uptime, memory, the process list | - |
| Logs page | `satellite/cmd/clockd/webui.go`, `satellite/internal/web/web.go` | routes_test.go | logs | System › Logs: live lines, colours, day breaks | - |
| Rescue mode | `satellite/cmd/clockd/rescue.go` | rescue_test.go | - | - | Only after a crash loop: the face says rescue mode and the web page offers going back. |
| Back to stock with the buttons | `satellite/cmd/clockd/stockreset.go`, `satellite/device/system/`, `satellite/device/decast.sh` | stockreset_test.go | - | - | On a test clock, hold alarm and volume down: the stock clock comes back. |
| **Terminal UI** | | | | | |
| Terminal UI (clocktui: tabs, panels, keys, mouse) | `satellite/internal/tui/`, `satellite/cmd/clocktui/`, `satellite/tools/{tuitest,uigallery}/` | internal/tui (goldens, journeys); release-check.sh: tui | - | - | `clocktui http://<clock>`: tabs, arrows, Enter, Esc, the palette; a light terminal stays readable. |
| clockd -tui (the TUI inside clockd) | `satellite/internal/tuicmd/`, `satellite/cmd/clockd/main.go` | keylag_test.go (via internal/tui) | - | - | On the clock, `clockd -tui` over ssh and over adb (stty raw): keys keep up, colours are right. |
| Terminal capabilities and graphics | `satellite/internal/{termcaps,termgfx}/` | internal/termcaps, internal/termgfx | - | - | In kitty or Ghostty, `f` shows the clock card as a picture; a basic terminal gets plain ASCII. |
| **Bluetooth proxy** | | | | | |
| Bluetooth proxy (BLE to Home Assistant) | `satellite/cmd/clockd/bluetooth.go`, `satellite/tools/btinit/`, `satellite/cmd/clockd/wifichip.go` | bluetooth_test.go | - | System › Bluetooth: on/off and its state | Switch on: HA sees a BLE device nearby; Wi-Fi still works after. |
| **Build, startup and tools** | | | | | |
| Startup and supervisor scripts | `satellite/device/start.sh`, `satellite/device/aectest.sh` | - | end | - | Reboot the clock: clockd comes back by itself with its settings. |
| Settings persistence (config.json, state.json, write pacing) | `satellite/cmd/clockd/saver.go`, `satellite/internal/config/` | config_test.go, saver_test.go | config | - | Change a setting and restart the clock: it is kept. |
| Release gates, packaging and test tools | `satellite/release-check.sh`, `satellite/release-check.allow`, `satellite/go.mod`, `satellite/go.sum`, `satellite/tools/{smoke,soak,checklist}/` | smoke.py and soak.py: `python3 -m unittest` in their directories | - | - | - |
| Device helper tools (toolbox, hwtest, partition dumps) | `satellite/tools/toolbox/`, `satellite/cmd/hwtest/`, `satellite/tools/dump-partitions.sh` | - | - | - | After `install-clock.sh`, `/data/local/clockd/bin/busybox` runs on the clock. |
