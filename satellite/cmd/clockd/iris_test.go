package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
	"lenovo-satellite/internal/is31"
	"lenovo-satellite/internal/is31/is31test"
	"lenovo-satellite/internal/output"
	"lenovo-satellite/internal/release"
)

// The Smart Clock with Alexa (board.Iris) is a clock to everything that is
// not hardware: the Essential's names, state directory, Home Assistant
// entities and status, its parts listed as present except the USB socket,
// which carries adb there. None of the Essential's hardware paths runs on it
// (the face's UARTs, the SN3112 LEDs, the night light's sysfs file, the
// keypad, the playback device and the amp gate, the vendor microphone
// service, the Bluetooth bring-up, release packages). The face and the
// status LEDs go through its own LED chip instead (is31; ledframe_test.go,
// the tests below), its buttons and mute switch through their
// own files (irisbuttons_test.go). These tests stand where the board keeps
// each of those paths from it; the other boards' results are as before.

const notYet = "not supported on this model yet"

// irisUSB makes the USB code see the Smart Clock with Alexa (usbNone is the
// board's answer there); restored at the end of the test.
func irisUSB(t *testing.T) {
	t.Helper()
	old := usbNone
	usbNone = func() bool { return noUSBSocket(board.Iris) }
	t.Cleanup(func() { usbNone = old })
}

// splitLines is what a log said, one entry per line (logLines for a string).
func splitLines(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// The state directory and the parts: the Essential's directory, and of its
// parts only the USB socket is missing (the port carries adb); the light
// sensor, the proximity channel and the thermal zone are the Essential's.
func TestIrisStateDirAndParts(t *testing.T) {
	if dir := defaultStateDir("/data/local/clockd", false, board.Iris); dir != "/data/local/clockd" {
		t.Errorf("state directory %q, want the clock's", dir)
	}
	if dir := defaultStateDir("/tmp/x", true, board.Iris); dir != "/tmp/x" {
		t.Errorf("-state as given: %q", dir)
	}
	for k, want := range map[board.Kind]bool{board.Luna: false, board.Kind(9): false, board.Iris: true, board.Biscuit: true, board.Donut: true, board.Unsupported: true} {
		if got := noUSBSocket(k); got != want {
			t.Errorf("%v: no USB socket = %v, want %v", k, got, want)
		}
	}
	d := statusDaemon(t, board.Iris)
	if w := d.without(); !slices.Equal(w, []string{"usb", "nightlight"}) {
		t.Errorf("without %v, want the USB socket and the night light", w)
	}
	for _, part := range []string{"proximity", "soc_temp"} {
		if !d.has(part) {
			t.Errorf("%s listed as missing", part)
		}
	}
	if d.has("usb") || d.has("nightlight") || d.hasNightLight() {
		t.Error("the USB socket or the night light listed as there")
	}
	// the Essential's and the Dots' lists are as before
	if w := statusDaemon(t, board.Luna).without(); w != nil {
		t.Errorf("the Essential: without %v", w)
	}
	if w := statusDaemon(t, board.Biscuit).without(); !slices.Equal(w, []string{"usb", "proximity", "soc_temp"}) {
		t.Errorf("the Dot: without %v", w)
	}
}

// The status tells the page what the Smart Clock with Alexa has: a clock
// (board "iris", which the page reads as it reads "luna": not "halo"), a face
// that is off, the four status lights, and the USB
// socket and the night light in "without" with none of their keys. The Home Assistant entities are
// the Essential's list.
func TestIrisStatusAndEntities(t *testing.T) {
	irisUSB(t)
	d := statusDaemon(t, board.Iris)
	d.out = output.New(quietLog(&syncBuf{}))
	b := &webBackend{d: d, tk: d.tk, usb: newUSBSock(t.TempDir(), d.log, nil)}
	s := b.Status()
	if s["board"] != "iris" || s["face"] != "off" || s["lights"] != 4 {
		t.Errorf("board %v, face %v, lights %v", s["board"], s["face"], s["lights"])
	}
	if w, ok := s["without"].([]string); !ok || !slices.Equal(w, []string{"usb", "nightlight"}) {
		t.Errorf("without %v (%T)", s["without"], s["without"])
	}
	for _, k := range []string{"usb_title", "usb_drive", "radio_stick", "out_xruns", "audio_output", "cpu_busy", "night_light"} {
		if _, has := s[k]; has {
			t.Errorf("%s in the status", k)
		}
	}
	if err := d.healthy(""); err != nil {
		t.Errorf("healthy with a face that never ran: %v", err)
	}
	// the entity list is the Essential's without the night light, in its order
	var iris, luna []string
	for _, e := range d.buildPeripherals() {
		iris = append(iris, e.Object())
	}
	for _, e := range statusDaemon(t, board.Luna).buildPeripherals() {
		luna = append(luna, e.Object())
	}
	luna = slices.DeleteFunc(luna, func(id string) bool { return id == "night_light" })
	if !slices.Equal(iris, luna) || !slices.Contains(iris, "proximity") {
		t.Errorf("the Smart Clock with Alexa's entities differ from the Essential's:\n%v\n%v", iris, luna)
	}
	// the Dot-only refusals are the Essential's
	if err := (&webBackend{d: d}).ResetSettings(); err == nil || !strings.Contains(err.Error(), "the clock has its own reset") {
		t.Errorf("settings reset: %v", err)
	}
	if err := d.lineOutTest(); err == nil || !strings.Contains(err.Error(), "the clock has none") {
		t.Errorf("line out test: %v", err)
	}
}

// The USB socket: on the Smart Clock with Alexa nothing of its code runs, as
// on a Dot: no register read through busybox at start or in the status, no
// mode switch by the API, no watcher. Its port carries adb, the one way in.
func TestIrisUSBSocket(t *testing.T) {
	dir := t.TempDir()
	mark := filepath.Join(dir, "ran")
	os.MkdirAll(filepath.Join(dir, "bin"), 0o755)
	os.WriteFile(filepath.Join(dir, "bin", "busybox"), []byte("#!/bin/sh\ntouch "+mark+"\necho 0x00002000\n"), 0o755)
	ran := func() bool { _, err := os.Stat(mark); return err == nil }

	irisUSB(t)

	u := newUSBSock(dir, slog.New(slog.NewTextHandler(io.Discard, nil)), func(bool) { t.Error("told about a drive") })
	if !u.none || ran() {
		t.Fatalf("a socket (%v), the register read ran %v", u.none, ran())
	}
	st := u.Status()
	if ran() || st["none"] != true || st["mounted"] != false {
		t.Errorf("status %v, the register read ran %v", st, ran())
	}
	_, filesErr := u.Files("/")
	_, _, audioErr := u.OpenAudio("/a.mp3")
	for name, err := range map[string]error{"SetHost": u.SetHost(true), "Files": filesErr, "OpenAudio": audioErr} {
		if !errors.Is(err, errNoUSB) {
			t.Errorf("%s: %v", name, err)
		}
	}
	u.startWatch()
	if u.stop != nil || ran() {
		t.Errorf("the watcher started (%v), busybox ran %v", u.stop != nil, ran())
	}
}

// The face: on the Smart Clock with Alexa the loop drives the LED chip the
// daemon opened (display.Matrix), with the frames the Essential's face
// draws; without the chip it returns as a clock whose display is missing,
// and the face shows as off, never as none (the page keeps its face cards,
// as on the Essential). The Essential's UARTs are never opened.
func TestIrisFace(t *testing.T) {
	var symbol []byte // the mute symbol's brightness, as written
	oldHW := irisMuteLightHW
	irisMuteLightHW = func(v byte) error { symbol = append(symbol, v); return nil }
	t.Cleanup(func() { irisMuteLightHW = oldHW })
	var buf bytes.Buffer
	f := newFace(t, &buf, board.Iris)
	if started := runFace(t, f, true); started {
		t.Fatal("the face loop started without the chip")
	}
	lines := logLines(&buf)
	if len(lines) != 1 || !strings.Contains(lines[0], "display unavailable") || !strings.Contains(lines[0], "board=iris") {
		t.Errorf("logged %q, want one line saying the display is unavailable", lines)
	}
	if st := f.state(); st != "off" {
		t.Errorf("face state %q, want off", st)
	}
	// the display off in the settings: nothing at all, chip or not
	buf.Reset()
	if started := runFace(t, f, false); started || len(logLines(&buf)) != 0 {
		t.Errorf("display off: started %v, logged %q", started, logLines(&buf))
	}
	// the setters stay harmless: a message is queued as on any board, and
	// nothing tries the hardware
	buf.Reset()
	f.showText("hi", 1)
	f.flash("usb", time.Second)
	f.testPattern(time.Second)
	f.wake(time.Second)
	if lines := logLines(&buf); len(lines) != 1 || !strings.Contains(lines[0], "display message queued") {
		t.Errorf("the setters must stay harmless: %q", lines)
	}

	// with the chip (a stand-in): the loop runs, the time reaches the chip's
	// face registers at the set brightness, the face is on, and it blanks
	// when the loop ends
	dev := is31test.New()
	buf.Reset()
	f = newFace(t, &buf, board.Iris)
	f.chip = startedChip(dev)
	f.tk = newTimeKeeper(f.log, f.cfg, filepath.Join(t.TempDir(), "state.json"))
	dev.Reset()
	if started := runFace(t, f, true); !started {
		t.Fatal("the face loop did not start with the chip")
	}
	if st := f.state(); st != "off" {
		t.Errorf("after the loop: face state %q, want off", st)
	}
	writes := dev.Writes()
	face := 0
	for _, w := range writes {
		if !is31.FaceReg(w[0]) {
			t.Errorf("%#02x written by the face: not one of the face's registers", w[0])
		}
		if w[1] != 0 {
			face++
		}
	}
	if face < 10 || len(litRegs(dev)) != 0 {
		t.Errorf("%d of %d writes lit a register; %d lit after the loop (want the face blanked)", face, len(writes), len(litRegs(dev)))
	}
	// the mute symbol got the big digits' value
	if len(symbol) == 0 || !slices.ContainsFunc(writes, func(w [2]byte) bool { return w[1] == symbol[0] && w[1] != 0 }) {
		t.Errorf("the mute symbol's brightness %v is none of the face's", symbol)
	}
	if !strings.Contains(buf.String(), "clock face running") {
		t.Errorf("logged %q, want the running line", logLines(&buf))
	}
	for _, l := range logLines(&buf) {
		if strings.Contains(l, "level=WARN") || strings.Contains(l, "level=ERROR") {
			t.Errorf("a problem logged with the chip: %s", l)
		}
	}
	// the Essential's and the Dots' faces are as before
	buf.Reset()
	if started := runFace(t, newFace(t, &buf, board.Biscuit), true); started || len(logLines(&buf)) != 1 || !strings.Contains(logLines(&buf)[0], "has no display") {
		t.Errorf("the Dot's face: started %v, logged %q", started, logLines(&buf))
	}
}

// litRegs is the set of the registers lit on the stand-in chip.
func litRegs(dev *is31test.Chip) []byte {
	var r []byte
	for reg := 0; reg < 256; reg++ {
		if dev.Value(byte(reg)) != 0 {
			r = append(r, byte(reg))
		}
	}
	return r
}

// The status LEDs: without the LED chip no loop runs and updateLEDs (which
// other code calls after every state change) writes nothing, one line; the
// Essential's SN3112 is never written. With the chip the five LEDs take the
// state's frame (LED 1 leftmost = row 4, red d, green e, blue f), the LED
// brightness applies as on the Essential, and the page sees them as the four
// 1, 2, 4 and 5.
func TestIrisLEDs(t *testing.T) {
	var buf syncBuf
	d := statusDaemon(t, board.Iris)
	d.log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { d.runLEDs(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("the LED loop started without the chip")
	}
	all := splitLines(buf.String())
	if len(all) != 1 || !strings.Contains(all[0], `msg="status LEDs: no LED chip on this device"`) || !strings.Contains(all[0], "board=iris") {
		t.Errorf("logged %q, want one line saying there is no chip", all)
	}
	var buf2 syncBuf // debug level too: the Essential's write attempt would show here
	d.log = slog.New(slog.NewTextHandler(&buf2, &slog.HandlerOptions{Level: slog.LevelDebug}))
	d.updateLEDs()
	d.flashError()
	d.previewLEDs(ledListening)
	d.notifyLEDs("red", 1, "pulse")
	d.clearLEDNotify()
	for _, l := range splitLines(buf2.String()) {
		if strings.Contains(l, `msg="status LEDs"`) || strings.Contains(l, "level=WARN") || strings.Contains(l, "level=ERROR") {
			t.Errorf("the LED setters logged %q, want no write attempt", l)
		}
	}
	if d.hw.leds.Last() != [4]hw.RGB{} {
		t.Errorf("LEDs reported %v without the chip", d.hw.leds.Last())
	}
	if d.ledRing != nil {
		t.Error("a ring on a board with status LEDs")
	}

	// with the chip (a stand-in, as Open leaves it): the loop runs
	dev := is31test.New()
	d = statusDaemon(t, board.Iris) // a daemon of its own: no preview or error flash pending
	d.log = quietLog(&syncBuf{})
	d.hw.leds5 = hw.NewChipLEDs(startedChip(dev))
	ctx2, cancel2 := context.WithCancel(context.Background())
	done2 := make(chan struct{})
	go func() { d.runLEDs(ctx2); close(done2) }()
	select {
	case <-done2:
		t.Fatal("the LED loop returned with the chip")
	case <-time.After(300 * time.Millisecond):
		cancel2()
		<-done2
	}

	// one colour on all five, at the brightness: listening, red, steady
	d.cfg.Update(func(c *config.Config) {
		c.LEDs.Animate, c.LEDs.Listening, c.LEDs.Brightness = false, "#ff0000", 50
	})
	d.mu.Lock()
	d.st = stListening
	d.mu.Unlock()
	dev.Reset()
	d.updateLEDs()
	red := hw.RGB{R: 255}.Scale(0.5)
	for i, reg := range []byte{0x4d, 0x3d, 0x2d, 0x1d, 0x0d} {
		if dev.Value(reg) != red.R {
			t.Errorf("LED %d red %#02x, want %#02x", i+1, dev.Value(reg), red.R)
		}
	}
	for _, reg := range []byte{0x4e, 0x4f, 0x3e, 0x3f, 0x2e, 0x2f, 0x1e, 0x1f, 0x0e, 0x0f} {
		if dev.Value(reg) != 0 {
			t.Errorf("%#02x lit by a red frame", reg)
		}
	}
	if w := dev.Writes(); len(w) != 5 {
		t.Errorf("%d writes for five red LEDs: %v", len(w), w)
	}
	if last := d.hw.leds.Last(); last != [4]hw.RGB{red, red, red, red} {
		t.Errorf("the page's four: %v", last)
	}
	dev.Reset()
	d.updateLEDs()
	if w := dev.Writes(); len(w) != 0 {
		t.Errorf("the same frame wrote %v", w)
	}

	// the classic palette (a setting's colour) on the five: blue, red,
	// yellow, green, blue; the page sees LEDs 1, 2, 4 and 5
	d.cfg.Update(func(c *config.Config) { c.LEDs.Brightness, c.LEDs.Listening = 100, "classic" })
	dev.Reset()
	d.updateLEDs()
	classic := [5]hw.RGB{hw.Classic(0), hw.Classic(1), hw.Classic(2), hw.Classic(3), hw.Classic(4)}
	for i, x := range classic {
		if dev.Value(ledReg(i, 0)) != x.R || dev.Value(ledReg(i, 1)) != x.G || dev.Value(ledReg(i, 2)) != x.B {
			t.Errorf("LED %d: % x, want %v", i+1, [3]byte{dev.Value(ledReg(i, 0)), dev.Value(ledReg(i, 1)), dev.Value(ledReg(i, 2))}, x)
		}
	}
	if last := d.hw.leds.Last(); last != [4]hw.RGB{classic[0], classic[1], classic[3], classic[4]} {
		t.Errorf("the page's four of the classic five: %v", last)
	}

	// an animation on the five: the thinking chase, interpolated, writes
	// registers in the LED range only, each lit
	d.cfg.Update(func(c *config.Config) {
		c.LEDs.Animate, c.LEDs.Thinking, c.LEDs.Brightness = true, "#ffffff", 100
	})
	d.mu.Lock()
	d.st = stResponding
	d.speaking = false
	d.mu.Unlock()
	dev.Reset()
	d.updateLEDs()
	w := dev.Writes()
	if len(w) == 0 || len(w) > 15 {
		t.Errorf("%d writes for the chase on five", len(w))
	}
	for _, x := range w {
		if !is31.LEDReg(x[0]) || x[1] == 0 {
			t.Errorf("the chase wrote %#02x=%#02x", x[0], x[1])
		}
	}

	// ringing: full brightness whatever the setting, blink 0.5 s on / off
	d.cfg.Update(func(c *config.Config) { c.LEDs.Brightness, c.LEDs.Ringing = 10, "#0000ff" })
	d.mu.Lock()
	d.st = stIdle
	d.alarm = &output.Voice{}
	d.mu.Unlock()
	on, off := false, false
	for i := 0; i < 12 && !(on && off); i++ {
		dev.Reset()
		d.updateLEDs()
		for _, x := range dev.Writes() { // full brightness whatever the setting (10 %): 0 or 255 only
			if !is31.LEDReg(x[0]) || x[1] != 0 && x[1] != 255 {
				t.Errorf("ringing wrote %#02x=%#02x", x[0], x[1])
			}
		}
		switch b := dev.Value(0x4f); {
		case b == 255:
			on = true
		case b == 0:
			off = true
		default:
			t.Errorf("ringing: LED 5's blue at %#02x, want 0 or 255 (the brightness setting is 10%%)", b)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !on || !off {
		t.Errorf("ringing: on %v off %v (last writes %v)", on, off, dev.Writes())
	}
	d.mu.Lock()
	d.alarm = nil
	d.mu.Unlock()
}

// ledReg is LED i's (0 = the leftmost) register of a channel: 0 red,
// 1 green, 2 blue.
func ledReg(i, channel int) byte { return is31.Reg(4-i, 0xd+channel) }

// The microphones: the Smart Clock with Alexa runs its own loop on its PDM
// pair (the clock's webrtc chain without the vendor service: runPDM), not
// the Essential's sources nor the Dots' array; nothing says "not yet", and
// the vendor service is neither asked for nor started (the stubs fail the
// test). The loop's own behaviour is in micsource_test.go.
func TestIrisMics(t *testing.T) {
	var r pathRig
	r.standIn(t)
	noVendor(t)
	var buf syncBuf
	d := statusDaemon(t, board.Iris)
	d.log = quietLog(&buf)
	ms := &micSource{d: d, aecDir: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { ms.run(ctx); close(done) }()
	got := r.untilPaths(t, 1)
	select {
	case <-done:
		t.Fatal("run returned while the daemon runs")
	default:
	}
	cancel()
	<-done
	if len(got) != 1 || got[0] != "PDM pair" {
		t.Fatalf("ran %q, want the PDM pair's loop", got)
	}
	if strings.Contains(buf.String(), notYet) {
		t.Errorf("logged %q, want nothing about microphones that are not clockd's", strings.TrimSpace(buf.String()))
	}
	if ms.vendorOn {
		t.Error("the Smart Clock with Alexa believes it started iot_audio_capture")
	}
	if act, err, filt, _, _ := ms.status(); act != "" || err != "" || filt {
		t.Errorf("a source shows as running: %q %q %v", act, err, filt)
	}
}

// noVendor stands in for the vendor service's two calls for a board that
// must never make them: one fails the test.
func noVendor(t *testing.T) {
	t.Helper()
	oi, ov := initService, vendorRunning
	initService = func(string) error {
		t.Error("the vendor service was started or stopped")
		return errors.New("no vendor service")
	}
	vendorRunning = func() bool {
		t.Error("asked whether the vendor service runs")
		return false
	}
	t.Cleanup(func() { initService, vendorRunning = oi, ov })
}

// The Bluetooth proxy stays off: the stock's Bluetooth holds the UART, so the
// setting shows as refused while it is on, the radio is never brought up, and
// the log says why once per switch-on.
func TestIrisBluetooth(t *testing.T) {
	var radios atomic.Int32
	oldBringUp := btBringUp
	btBringUp = func(s *btSession) error { radios.Add(1); return errors.New("stopped") }
	t.Cleanup(func() { btBringUp = oldBringUp })

	var buf syncBuf
	d := &daemon{log: quietLog(&buf), board: board.Iris}
	b := newBluetooth(d)
	b.setConfig(true)
	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	st := b.status()
	if session != nil || st.State != "failed" || !strings.Contains(st.Err, "stock's Bluetooth holds the radio's UART") {
		t.Errorf("session started %v, state %q %q", session != nil, st.State, st.Err)
	}
	b.setConfig(true) // a settings save: said once
	if lines := splitLines(buf.String()); len(lines) != 1 || !strings.Contains(lines[0], "bluetooth: the stock's Bluetooth") || !strings.Contains(lines[0], "stays off") {
		t.Errorf("logged %q, want one line saying the proxy stays off", lines)
	}
	if strings.Contains(buf.String(), "bringing up") || radios.Load() != 0 {
		t.Errorf("a radio was brought up:\n%s", buf.String())
	}
	b.setConfig(false)
	if st := b.status(); st.State != "off" || st.Err != "" {
		t.Errorf("off: state %q %q", st.State, st.Err)
	}
	// the Essential and the Dot 3 are as before
	for k, want := range map[board.Kind]string{board.Luna: "", board.Biscuit: "", board.Donut: "not yet on the Echo Dot 3", board.Iris: "stock's Bluetooth"} {
		if why := btUnsupported(k); (why == "") != (want == "") || !strings.Contains(why, want) {
			t.Errorf("%v: %q", k, why)
		}
	}
}

// No release package exists for the Smart Clock with Alexa (the packages
// carry the Essential's system files): an upload, an install, going back and
// the download are refused with one message, nothing is stored, and the
// online check reports the latest release without offering a package. The
// other boards install as before.
func TestIrisUpdatesRefused(t *testing.T) {
	if err := packageRefused(board.Iris); !errors.Is(err, errNoPackage) {
		t.Errorf("the Smart Clock with Alexa: %v", err)
	}
	for _, k := range []board.Kind{board.Luna, board.Biscuit, board.Donut, board.Kind(9)} {
		if err := packageRefused(k); err != nil {
			t.Errorf("%v: %v", k, err)
		}
	}
	dir := t.TempDir()
	d := statusDaemon(t, board.Iris)
	d.log = quietLog(&syncBuf{})
	b := &webBackend{d: d, dir: dir, restart: func() { t.Error("restarted") }}
	pkg := []byte("not a package")
	if _, err := b.UpdateUpload(bytes.NewReader(pkg), int64(len(pkg))); !errors.Is(err, errNoPackage) {
		t.Errorf("upload: %v", err)
	}
	if _, err := b.UpdateInstall(false); !errors.Is(err, errNoPackage) {
		t.Errorf("install: %v", err)
	}
	if _, err := b.UpdateRevert(); !errors.Is(err, errNoPackage) {
		t.Errorf("going back: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "update")); err == nil {
		t.Error("an update directory was made")
	}

	// the online check: the release is reported, no package is offered
	f := &fakeReleases{status: http.StatusOK, tag: "v999.0.0", assets: []githubAsset{
		{Name: release.PackageName("999.0.0", release.Arch()), URL: "https://example.invalid/pkg.tar.gz", Size: 9000000}}}
	o := newCheck(t, f.serve(t))
	o.packages = false
	o.cfg.Update(func(c *config.Config) { c.UpdateCheck = true })
	ctx := context.Background()
	if err := o.check(ctx); err != nil {
		t.Fatal(err)
	}
	if st := o.status(); st["latest"] != "999.0.0" || st["available"] != false || st["size"] != int64(0) {
		t.Errorf("a package offered: %v", st)
	}
	if _, ok := o.newer(); ok {
		t.Error("newer reports a release to install")
	}
	if _, _, _, err := o.download(ctx); !errors.Is(err, errNoPackage) {
		t.Errorf("download: %v", err)
	}
	b.online = o
	if _, err := b.UpdateDownload(); !errors.Is(err, errNoPackage) {
		t.Errorf("UpdateDownload: %v", err)
	}
	// a check on this machine (the Essential) is offered the package as before
	o = newCheck(t, f.serve(t))
	o.cfg.Update(func(c *config.Config) { c.UpdateCheck = true })
	if !o.packages {
		t.Error("a board with packages is offered none")
	}
	if err := o.check(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := o.newer(); !ok {
		t.Error("the Essential is offered no newer package")
	}
}

// The names: the Smart Clock with Alexa is a clock, not a Dot. Its device
// name and hotspot are the Essential's forms, its maker Lenovo with its model
// number, and the web UI's words say clock and name Lenovo's (and Amazon's)
// cloud; the page's board is "iris", which it reads as it reads "luna".
func TestIrisNames(t *testing.T) {
	mac := "02:00:00:00:" + "1a:2b" // in two halves: no full address stands in the source
	if n, f, changed := chooseNames(config.State{}, false, mac, board.Iris); n != "lenovo-clock-1a2b" || f != "Lenovo Smart Clock 1A2B" || !changed {
		t.Errorf("new: %q %q %v", n, f, changed)
	}
	if n, f, changed := chooseNames(config.State{}, true, mac, board.Iris); n != "lenovo-clock" || f != "Lenovo Smart Clock" || !changed {
		t.Errorf("set up before unique names: %q %q %v", n, f, changed)
	}
	if h := hotspotName(mac, board.Iris); h != "LenovoClock-1A2B" {
		t.Errorf("hotspot %q", h)
	}
	if m, model := deviceMaker(board.Iris); m != "Lenovo" || model != "CD-4N342Y" {
		t.Errorf("maker %q model %q", m, model)
	}
	p := productOf(board.Iris)
	if p.product != "Lenovo Smart Clock" || p.hotspot != "LenovoClock" || p.noun != "clock" || p.speaker != "Clock speaker" ||
		p.project != "lenovo.smart_clock_alexa" || p.vendor != "Lenovo or Amazon" || p.model != board.Iris.Product() {
		t.Errorf("product %+v", p)
	}
	if txt := peerTXT("lenovo-clock-1a2b", "Lenovo Smart Clock 1A2B", "", board.Iris); !slices.Contains(txt, "kind=clock") {
		t.Errorf("mDNS TXT %v", txt)
	}
	dev := webDevice(board.Iris)
	if dev.Board != "iris" || dev.Noun != "clock" || dev.Product != "Lenovo Smart Clock" || dev.Model != p.model || dev.Vendor != p.vendor ||
		dev.Speaker != "Clock speaker" || dev.Hotspot != "LenovoClock" {
		t.Errorf("web device %+v", dev)
	}
	// the page compares the board with "halo" only (data-board, lastStatus.board):
	// "iris" is read as "luna" is, a clock
	if dev.Board == "halo" || dev.Board == "luna" {
		t.Error("the page could take the Smart Clock with Alexa for another board")
	}
}
