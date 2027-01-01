package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
)

// whichUSB runs f with the USB socket there (the clock) or absent (the Dot).
func whichUSB(t *testing.T, socket bool, f func()) {
	t.Helper()
	old := usbNone
	usbNone = func() bool { return !socket }
	defer func() { usbNone = old }()
	f()
}

// What the Dot lacks is listed for the page, in its data-needs names; the
// clock (and a daemon built without a detection) has everything.
func TestPartsPerDevice(t *testing.T) {
	for _, c := range []struct {
		kind    board.Kind
		without []string
	}{{board.Luna, nil}, {board.Biscuit, []string{"usb", "proximity", "soc_temp"}}, {board.Donut, []string{"usb", "proximity", "soc_temp"}}} {
		d := statusDaemon(t, c.kind)
		if got := d.without(); !slices.Equal(got, c.without) {
			t.Errorf("%v: without %v, want %v", c.kind, got, c.without)
		}
		for _, part := range []string{"usb", "proximity", "soc_temp"} {
			if got := d.has(part); got != (len(c.without) == 0) {
				t.Errorf("%v: has %q = %v", c.kind, part, got)
			}
		}
		if got := d.hasNightLight(); got != (len(c.without) == 0) {
			t.Errorf("%v: hasNightLight %v", c.kind, got)
		}
	}
	zero := &daemon{}
	if zero.without() != nil || !zero.has("usb") || !zero.hasNightLight() {
		t.Error("the zero daemon must be the clock's")
	}
}

// The Home Assistant entities of the parts: the clock's list is as before,
// the Dot's lacks the night light, the SoC temperature and the proximity.
func TestEntitiesPerDevice(t *testing.T) {
	clockOrder := []string{"next_alarm", "alarm_ringing", "alarm_stop", "alarm_snooze", "alarms_off", "mic_muted", "buttons",
		"night_light", "status_leds", "mute", "wake_sound", "no_speech_beep", "stop_word", "led_brightness", "web_login_request",
		"approve_web_login", "restart", "restart_clockd", "soc_temperature", "wifi_signal", "wifi_network", "proximity", "wake_word",
		"room_sound_level", "room_level", "sound", "sound_events", "problem"}
	for _, c := range []struct {
		kind board.Kind
		dot  bool
	}{{board.Luna, false}, {board.Biscuit, true}, {board.Donut, true}} {
		d := statusDaemon(t, c.kind)
		var ids []string
		for _, e := range d.buildPeripherals() {
			ids = append(ids, e.Object())
		}
		want := clockOrder
		if c.dot {
			want = slices.DeleteFunc(slices.Clone(clockOrder), func(id string) bool {
				return id == "night_light" || id == "soc_temperature" || id == "proximity" ||
					id == "sound" || id == "sound_events" // no soundd for the Dot
			})
		}
		if !slices.Equal(ids, want) {
			t.Errorf("%v: entities %v, want %v", c.kind, ids, want)
		}
		dotHas := d.hw.nightLight != nil || d.hw.socTemp != nil || d.hw.proximity != nil
		if dotHas == c.dot {
			t.Errorf("%v: night light %v, SoC temperature %v, proximity %v", c.kind, d.hw.nightLight, d.hw.socTemp, d.hw.proximity)
		}
		// the setters stay harmless on the Dot: no entity, no log line
		var buf bytes.Buffer
		d.log = slog.New(slog.NewTextHandler(&buf, nil))
		d.setNightLight(100)
		d.pulseNightLight(1)
		d.night.sunrise(10)
		lines := logLines(&buf)
		if c.dot && len(lines) != 0 {
			t.Errorf("the Dot: the night light setters logged %q", lines)
		}
		if !c.dot && (len(lines) == 0 || !strings.Contains(lines[0], `msg="night light"`)) {
			t.Errorf("the clock: the night light setters logged %q, want the write attempt", lines)
		}
	}
}

// The status says what the device has: the clock's keys as before, and on
// the Dot no USB, radio stick, night light or temperature keys at all (no
// zeros), plus the list of what it lacks.
func TestStatusParts(t *testing.T) {
	usbKeys := []string{"usb_title", "usb_name", "usb_paused", "usb_track", "usb_total", "usb_elapsed", "usb_duration",
		"usb_shuffle", "usb_repeat", "usb_drive", "radio_stick"}
	for _, c := range []struct {
		kind   board.Kind
		socket bool
	}{{board.Luna, true}, {board.Biscuit, false}, {board.Donut, false}} {
		whichUSB(t, c.socket, func() {
			d := statusDaemon(t, c.kind)
			ctx, cancel := context.WithCancel(context.Background()) // the Dot's CPU meter (cpu.go) runs until then
			defer cancel()
			d.cpu = d.startCPUMeter(ctx)
			d.buildPeripherals() // as main.go: the SoC temperature entity exists where there is a zone to read
			b := &webBackend{d: d, tk: d.tk, usb: newUSBSock(t.TempDir(), d.log, nil)}
			s := b.Status()
			if _, has := s["cpu_busy"]; has != !c.socket {
				t.Errorf("%v: cpu_busy in the status %v (the measured use: the Dot's, whose load average is not CPU time)", c.kind, has)
			}
			if cores, _ := s["cpu_cores"].(int); cores < 1 {
				t.Errorf("%v: cpu_cores %v", c.kind, s["cpu_cores"])
			}
			_, err := os.Stat("/sys/class/thermal/thermal_zone0/temp") // this PC may have none: then the clock reports no temperature either
			zone := err == nil
			for _, k := range append(slices.Clone(usbKeys), "night_light") {
				_, there := s[k]
				if there != c.socket {
					t.Errorf("%v: %s in the status %v", c.kind, k, there)
				}
			}
			_, temp := s["soc_temp"]
			if temp != (zone && c.socket) {
				t.Errorf("%v: soc_temp in the status %v (a thermal zone here: %v)", c.kind, temp, zone)
			}
			if c.socket {
				if s["usb_drive"] != "" || s["night_light"] != 0 || s["radio_stick"] != false {
					t.Errorf("%v: usb_drive %v, night_light %v, radio_stick %v", c.kind, s["usb_drive"], s["night_light"], s["radio_stick"])
				}
				if _, ok := s["without"]; ok {
					t.Errorf("%v: the clock lists %v as lacking", c.kind, s["without"])
				}
			} else if w, ok := s["without"].([]string); !ok || !slices.Equal(w, []string{"usb", "proximity", "soc_temp"}) {
				t.Errorf("%v: without %v (%T)", c.kind, s["without"], s["without"])
			}
			// the light level is reported wherever the sensor works
			d.amb.mu.Lock()
			d.amb.ok, d.amb.level, d.amb.raw = true, 0.5, 40
			d.amb.mu.Unlock()
			if s := b.Status(); s["ambient_light"] != 50.0 || s["ambient_raw"] != 40.0 {
				t.Errorf("%v: ambient %v %% (raw %v)", c.kind, s["ambient_light"], s["ambient_raw"])
			}
		})
	}
}

// The USB socket: on the Dot (none) nothing of the clock's code runs: no
// register read through busybox, no watcher, every call answers that there
// is no socket. On the clock the register read runs as before.
func TestUSBWithoutSocket(t *testing.T) {
	// a busybox that leaves a mark whenever it is run (devmem)
	dir := t.TempDir()
	mark := filepath.Join(dir, "ran")
	os.MkdirAll(filepath.Join(dir, "bin"), 0o755)
	os.WriteFile(filepath.Join(dir, "bin", "busybox"), []byte("#!/bin/sh\ntouch "+mark+"\necho 0x00002000\n"), 0o755)
	ran := func() bool { _, err := os.Stat(mark); return err == nil }

	whichUSB(t, true, func() { // the clock
		os.Remove(mark)
		u := newUSBSock(dir, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
		if u.none || !ran() {
			t.Fatalf("the clock: none %v, the register read ran %v", u.none, ran())
		}
		if st := u.Status(); st["mode"] != "adb" || st["none"] != nil {
			t.Errorf("the clock: status %v", st)
		}
	})

	whichUSB(t, false, func() { // the Dot
		os.Remove(mark)
		u := newUSBSock(dir, slog.New(slog.NewTextHandler(io.Discard, nil)), func(bool) { t.Error("told about a drive") })
		if !u.none {
			t.Fatal("the Dot: a socket")
		}
		st := u.Status()
		if ran() || st["none"] != true || st["mounted"] != false {
			t.Errorf("the Dot: the register read ran %v, status %v", ran(), st)
		}
		if u.Drive() != "" {
			t.Errorf("the Dot: drive %q", u.Drive())
		}
		_, filesErr := u.Files("/")
		_, _, audioErr := u.OpenAudio("/a.mp3")
		for name, err := range map[string]error{"SetHost": u.SetHost(true), "Files": filesErr, "OpenAudio": audioErr} {
			if !errors.Is(err, errNoUSB) {
				t.Errorf("the Dot: %s: %v", name, err)
			}
		}
		u.startWatch()
		if u.stop != nil {
			t.Error("the Dot: the watcher started")
		}
		if ran() {
			t.Error("the Dot: busybox ran")
		}
	})
}

// The SSH server's places per device: our dropbearmulti on the clock (as
// start.sh runs it), techo5's on the Dot with its keys directory, host keys
// and pid file; the switch's flag file is clockd's own on both.
func TestSSHPlaces(t *testing.T) {
	clock := &sshCtl{dir: "/data/local/clockd"}
	p := clock.places()
	want := []string{"/data/local/clockd/bin/dropbearmulti", "dropbear", "-R", "-s", "-g", "-D", "/data/local/clockd/ssh", "-P", "/tmp/dropbear.pid"}
	if !slices.Equal(p.server, want) || !slices.Equal(p.keygen, []string{"/data/local/clockd/bin/dropbearmulti", "dropbearkey", "-y", "-f", "/data/local/clockd/ssh/dropbear_ed25519_host_key"}) {
		t.Errorf("the clock: server %v, keygen %v", p.server, p.keygen)
	}
	if clock.keysPath() != "/data/local/clockd/ssh/authorized_keys" || clock.offPath() != "/data/local/clockd/ssh/disabled" || clock.binary() != want[0] || p.exe != "dropbearmulti" {
		t.Errorf("the clock: keys %q, switch %q, binary %q, exe %q", clock.keysPath(), clock.offPath(), clock.binary(), p.exe)
	}

	dot := &sshCtl{dir: "/data/halo", conn: board.Biscuit}
	p = dot.places()
	if p.server[0] != "/usr/sbin/dropbear" || !slices.Equal(p.server[1:], []string{"-R", "-s", "-g", "-p", "22", "-E", "-D", "/run/halo-ssh", "-P", "/run/dropbear.pid"}) {
		t.Errorf("the Dot: server %v", p.server)
	}
	if !slices.Equal(p.keygen, []string{"/usr/bin/dropbearkey", "-y", "-f", "/data/techo5-linux/dropbear/dropbear_ed25519_host_key"}) || p.exe != "dropbear" || p.pidFile != "/run/dropbear.pid" {
		t.Errorf("the Dot: keygen %v, exe %q, pid file %q", p.keygen, p.exe, p.pidFile)
	}
	if dot.keysPath() != "/data/misc/echolocal/ssh/authorized_keys" || dot.offPath() != "/data/halo/ssh/disabled" || dot.binary() != "/usr/sbin/dropbear" {
		t.Errorf("the Dot: keys %q, switch %q, binary %q", dot.keysPath(), dot.offPath(), dot.binary())
	}
	// a ctl without a device is the clock's
	if (&sshCtl{dir: "/x"}).places().exe != "dropbearmulti" {
		t.Error("the zero ctl must be the clock's")
	}
}

// The night schedule on the Dot: night mode itself, but none of the night
// light's work (nothing taken over or saved). The clock's schedule takes the
// light over as before.
func TestNightScheduleWithoutNightLight(t *testing.T) {
	for _, c := range []struct {
		kind      board.Kind
		lightLine string // what the clock logs and the Dot must not
		held      bool
	}{{board.Luna, `msg="night light: night takes it over"`, true}, {board.Biscuit, "night light:", false}} {
		var buf bytes.Buffer
		d := statusDaemon(t, c.kind)
		d.log = slog.New(slog.NewTextHandler(&buf, nil))
		d.initSavers()
		d.night = newNightCtl(d)
		d.cfg.Update(func(cf *config.Config) {
			cf.Night.Enabled, cf.Night.NightLight, cf.Night.NightLightLevel = true, "on", 40
		})
		buf.Reset()
		d.night.setOverride(true) // night mode now: applies at once
		if active, _ := d.night.State(); !active {
			t.Fatalf("%v: night mode %v", c.kind, active)
		}
		lines := logLines(&buf)
		light := []string{}
		for _, l := range lines {
			if strings.Contains(l, "night light") {
				light = append(light, l)
			}
		}
		if c.kind == board.Luna {
			if len(light) == 0 || !slices.ContainsFunc(lines, func(l string) bool { return strings.Contains(l, c.lightLine) }) {
				t.Errorf("the clock: logged %q, want the light taken over", lines)
			}
		} else if len(light) != 0 {
			t.Errorf("the Dot: the night light's work ran: %q", light)
		}
		if !strings.Contains(strings.Join(lines, "\n"), `msg="night mode"`) {
			t.Errorf("%v: night mode itself was not logged: %q", c.kind, lines)
		}
		if st := config.LoadState(d.statePath); st.NightLightHeld != c.held {
			t.Errorf("%v: night light held %v, want %v", c.kind, st.NightLightHeld, c.held)
		}
	}
}
