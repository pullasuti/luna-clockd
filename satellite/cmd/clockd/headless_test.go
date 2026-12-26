package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
)

// newFace is a face on device kind, logging into buf.
func newFace(t *testing.T, buf *bytes.Buffer, kind board.Kind) *face {
	t.Helper()
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	return &face{log: slog.New(slog.NewTextHandler(buf, nil)), cfg: cfg, kind: kind}
}

// runFace runs the face loop with display.enabled set until it returns by
// itself (a face that is off, missing or none on the device does) or, should
// it start, until ctx ends; started reports the latter.
func runFace(t *testing.T, f *face, enabled bool) (started bool) {
	t.Helper()
	f.cfg.Update(func(c *config.Config) { c.Display.Enabled = enabled })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { f.run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		started = true
		cancel()
		<-done
	}
	return started
}

// logLines is what the face logged (one entry per line).
func logLines(buf *bytes.Buffer) []string {
	s := strings.TrimSpace(buf.String())
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// The Echo Dot 2 has no display: the face loop returns at once, says so once,
// and never opens the clock's UARTs (the warning a clock without its display
// chip gives must not appear). The settings are not consulted: display.enabled
// is a clock's setting.
func TestFaceHeadless(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		var buf bytes.Buffer
		f := newFace(t, &buf, board.Biscuit)
		if started := runFace(t, f, enabled); started {
			t.Fatalf("display.enabled=%v: the headless face loop started", enabled)
		}
		lines := logLines(&buf)
		if len(lines) != 1 || !strings.Contains(lines[0], `msg="clock face: none on this device (the Echo Dot 2 has no display)"`) || !strings.Contains(lines[0], "board=halo") {
			t.Errorf("display.enabled=%v: logged %q, want one line saying the device has no display", enabled, lines)
		}
		if f.state() != "none" || !f.lastTick().IsZero() {
			t.Errorf("display.enabled=%v: state %q, tick %v", enabled, f.state(), f.lastTick())
		}
		// the setters stay harmless: nothing is drawn, the state does not move
		f.flash("100", time.Second)
		f.showText("hello", 1)
		f.setCode("1234")
		f.setRinging(true)
		f.testPattern(time.Second)
		if _, _, ok := f.snapshot(); ok || f.state() != "none" {
			t.Errorf("after the setters: live %v, state %q", ok, f.state())
		}
		if lines := logLines(&buf); len(lines) != 2 || !strings.Contains(lines[1], "display message queued") { // the action's own line, as on the clock
			t.Errorf("after showText: logged %q", lines)
		}
	}
}

// The clock is as it was: the loop is off in the settings without a word, and
// a display that cannot be opened gets the same warning as before.
func TestFaceOnTheClock(t *testing.T) {
	var buf bytes.Buffer
	f := newFace(t, &buf, board.Luna)
	if started := runFace(t, f, false); started || buf.Len() != 0 {
		t.Errorf("display off: started %v, logged %q", started, buf.String())
	}
	if f.state() != "off" {
		t.Errorf("display off: state %q", f.state())
	}
	// a face nobody told the device of is the clock's too
	if zero := (&face{}); zero.kind != board.Luna || zero.state() != "off" {
		t.Error("a face without a kind must be the clock's, off")
	}
	if _, err := os.Stat("/dev/ttyS2"); err == nil {
		t.Skip("this machine has a /dev/ttyS2: the display would be opened for real")
	}
	buf.Reset()
	if started := runFace(t, f, true); started {
		t.Fatal("the loop started without a display")
	}
	if lines := logLines(&buf); len(lines) != 1 || !strings.Contains(lines[0], "display unavailable (is lenovo_alarm still running?)") {
		t.Errorf("no display on the clock: logged %q", lines)
	}
	if f.state() != "off" || !f.lastTick().IsZero() {
		t.Errorf("no display: state %q, tick %v", f.state(), f.lastTick())
	}
}

// The status tells the page what this device has: the face's state, the
// number of status lights clockd drives, and the device's nickname. The keys
// the page already had (display brightness, off) are unchanged.
func TestStatusFaceAndLights(t *testing.T) {
	for _, c := range []struct {
		kind       board.Kind
		wantFace   string
		wantLights int
		wantBoard  string
	}{{board.Luna, "off", 4, "luna"}, {board.Biscuit, "none", 0, "halo"}} {
		d := statusDaemon(t, c.kind)
		if got := d.lights(); got != c.wantLights {
			t.Errorf("%v: lights %d, want %d", c.kind, got, c.wantLights)
		}
		s := (&webBackend{d: d, tk: d.tk, usb: &usbSock{}}).Status()
		if s["face"] != c.wantFace || s["lights"] != c.wantLights || s["board"] != c.wantBoard {
			t.Errorf("%v: face %v, lights %v, board %v", c.kind, s["face"], s["lights"], s["board"])
		}
		if s["display_brightness"] != 0 || s["display_off"] != false {
			t.Errorf("%v: display %v/%v", c.kind, s["display_brightness"], s["display_off"])
		}
	}
	// a daemon built without a detection (the tests) is the clock
	if (&daemon{}).lights() != 4 {
		t.Error("the zero daemon must have the clock's lights")
	}
}

// The Echo Dot 2 has no status LEDs: its ring has its own loop (ring.go; with
// a ring, TestRingLoop runs it). Without one (a PC, a Dot whose ring did not
// open) that loop returns at once with one line, and updateLEDs, which other
// code calls straight after a state change, logs and writes nothing. The
// clock keeps its loop: on a PC the writes fail at debug level, as on a
// clock without the LED chip.
func TestLEDsHeadless(t *testing.T) {
	for _, c := range []struct {
		kind    board.Kind
		started bool
	}{{board.Luna, true}, {board.Biscuit, false}} {
		var buf bytes.Buffer
		d := statusDaemon(t, c.kind)
		d.log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		if c.kind == board.Biscuit {
			d.ledRing = &ringDisplay{log: d.log, kick: make(chan struct{}, 1), state: -1} // no ring opened
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { d.runLEDs(ctx); close(done) }()
		started := false
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
			started = true
			cancel()
			<-done
		}
		cancel()
		if started != c.started {
			t.Errorf("%v: loop started %v", c.kind, started)
		}
		if c.kind == board.Biscuit {
			if lines := logLines(&buf); len(lines) != 1 || !strings.Contains(lines[0], "light loop: no ring on this device") || !strings.Contains(lines[0], "board=halo") {
				t.Errorf("the Dot's loop logged %q, want one line saying the device has no ring", lines)
			}
			buf.Reset()
			d.updateLEDs()
			if lines := logLines(&buf); len(lines) != 0 {
				t.Errorf("the Dot: updateLEDs logged %q", lines)
			}
			// and without a display at all (the tests' daemons): nothing happens
			d.ledRing = nil
			d.updateLEDs()
			if lines := logLines(&buf); len(lines) != 0 {
				t.Errorf("the Dot without a ring display: updateLEDs logged %q", lines)
			}
		} else {
			buf.Reset()
			d.updateLEDs()
			lines := logLines(&buf)
			if len(lines) == 0 || !strings.Contains(lines[0], `msg="status LEDs"`) {
				t.Errorf("the clock: updateLEDs logged %q, want the write attempt", lines)
			}
		}
	}
}

// statusDaemon is a daemon with enough of the clock for Status().
func statusDaemon(t *testing.T, k board.Kind) *daemon {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &daemon{log: log, cfg: cfg, statePath: filepath.Join(dir, "state.json"),
		face: &face{kind: k}, board: k, sat: &esphome.VoiceSatellite{}, player: &esphome.MediaPlayer{}, wx: &weather{log: log, cfg: cfg}}
	d.amb = &ambient{d: d}
	d.freqs = newFreqStats()
	d.tk = newTimeKeeper(log, cfg, d.statePath)
	d.night = newNightCtl(d)
	d.night.sun = &sunInfo{log: log}
	d.dnd = newDNDCtl(d)
	return d
}

// The update trial's health check does not depend on a face this device does
// not have: a face that never ran passes, a face that stalled fails as before,
// and no face at all passes.
func TestHealthyFace(t *testing.T) {
	for _, k := range []board.Kind{board.Luna, board.Biscuit, board.Donut} {
		f := newFace(t, &bytes.Buffer{}, k)
		d := &daemon{log: f.log, cfg: f.cfg, face: f, board: k}
		if started := runFace(t, f, true); started {
			t.Fatalf("%v: the face loop started", k)
		}
		if err := d.healthy(""); err != nil {
			t.Errorf("%v: healthy after a face that never ran: %v", k, err)
		}
	}
	d := &daemon{face: &face{}}
	d.face.tick.Store(time.Now().Add(-11 * time.Second).UnixNano())
	if err := d.healthy(""); err == nil || err.Error() != "clock face stalled for 11s" {
		t.Errorf("a stalled face: %v", err)
	}
	if err := (&daemon{}).healthy(""); err != nil {
		t.Errorf("no face: %v", err)
	}
}
