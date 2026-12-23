package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
	"lenovo-satellite/internal/output"
)

// syncBuf is a log buffer that a test may read while the daemon writes.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// quietLog is a logger into buf (what a test wants to read back).
func quietLog(buf *syncBuf) *slog.Logger {
	return slog.New(slog.NewTextHandler(buf, nil))
}

// shortBootTimings makes the boot-good loop run in fractions of a second.
func shortBootTimings(t *testing.T) {
	t.Helper()
	a, g, b := bootGoodAfter, bootGoodEvery, bootAliveEvery
	bootGoodAfter, bootGoodEvery, bootAliveEvery = 80*time.Millisecond, 20*time.Millisecond, 20*time.Millisecond
	dir := t.TempDir()
	gf, af := bootGoodFile, bootAliveFile
	bootGoodFile, bootAliveFile = filepath.Join(dir, "boot-good"), filepath.Join(dir, "alive")
	po := playbackOpen
	playbackOpen = func(*output.Output) bool { return true }
	t.Cleanup(func() {
		bootGoodAfter, bootGoodEvery, bootAliveEvery = a, g, b
		bootGoodFile, bootAliveFile = gf, af
		playbackOpen = po
	})
}

// TestBootHealthy: each part of the Dot's boot health on its own, then all
// of them together.
func TestBootHealthy(t *testing.T) {
	shortBootTimings(t)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer web.Close()
	webAddr := web.Listener.Addr().String() // the web UI, as -web gives it (127.0.0.1:port)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer api.Close()
	_, apiPort, _ := net.SplitHostPort(api.Listener.Addr().String())

	d := &daemon{log: quietLog(&syncBuf{}), board: board.Biscuit}
	d.sat = &esphome.VoiceSatellite{} // never subscribed: the API port has to prove itself
	d.mic = &micSource{d: d, active: "array"}

	// no web UI: not healthy, whatever else is up
	if err := d.bootHealthy("", ":"+apiPort); err == nil || !strings.Contains(err.Error(), "web UI") {
		t.Errorf("web off: %v", err)
	}
	// the web UI is there, the API port is not
	if err := d.bootHealthy(webAddr, ":"+apiPort); err != nil {
		t.Errorf("all up: %v", err)
	}
	// a port nobody listens on
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadPort := ln.Addr().String()
	ln.Close()
	if err := d.bootHealthy(webAddr, deadPort); err == nil || !strings.Contains(err.Error(), "API port") {
		t.Errorf("API down: %v", err)
	}
	// the playback stream closed
	playbackOpen = func(*output.Output) bool { return false }
	if err := d.bootHealthy(webAddr, ":"+apiPort); err == nil || !strings.Contains(err.Error(), "playback") {
		t.Errorf("playback closed: %v", err)
	}
	playbackOpen = func(*output.Output) bool { return true }
	// the microphone: not running, then an error
	d.mic = &micSource{d: d}
	if err := d.bootHealthy(webAddr, ":"+apiPort); err == nil || !strings.Contains(err.Error(), "microphone source") {
		t.Errorf("mic off: %v", err)
	}
	d.mic = &micSource{d: d, active: "array", err: "pcm open: no such device"}
	if err := d.bootHealthy(webAddr, ":"+apiPort); err == nil || !strings.Contains(err.Error(), "no such device") {
		t.Errorf("mic error: %v", err)
	}
	// the web UI answering 500 is not healthy (healthy's own rule)
	d.mic = &micSource{d: d, active: "array"}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()
	if err := d.bootHealthy(bad.Listener.Addr().String(), ":"+apiPort); err == nil {
		t.Error("a web UI in error counted as healthy")
	}
	// rescue mode's check: the web UI only
	d.mic = &micSource{d: d}
	playbackOpen = func(*output.Output) bool { return false }
	if err := d.rescueHealthy(webAddr); err != nil {
		t.Errorf("rescue: %v", err)
	}
	if err := d.rescueHealthy(""); err == nil {
		t.Error("rescue without the web UI counted as healthy")
	}
}

// TestBootGood: the mark comes once the check passes after bootGoodAfter,
// never while it fails; the heartbeat is touched meanwhile and goes on
// after the mark.
func TestBootGood(t *testing.T) {
	shortBootTimings(t)
	var buf syncBuf
	d := &daemon{log: quietLog(&buf)}

	// never healthy: no mark, the heartbeat still beats
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		d.bootGood(ctx, bootRescueMark, func() error { return errors.New("web UI: connection refused") })
		close(done)
	}()
	waitFor(t, "the heartbeat file", 2*time.Second, func() bool { return exists(bootAliveFile) })
	if hb, err := os.ReadFile(bootAliveFile); err != nil {
		t.Errorf("the heartbeat: %v", err)
	} else if age, err := uptimeAge(string(hb)); err != nil || age < 0 || age > time.Minute {
		t.Errorf("the heartbeat %q is not a recent /proc/uptime: %v, %v", hb, age, err)
	}
	first, _ := os.Stat(bootAliveFile)
	time.Sleep(60 * time.Millisecond)
	again, _ := os.Stat(bootAliveFile)
	if again.ModTime().Before(first.ModTime()) {
		t.Error("the heartbeat was not touched again")
	}
	waitFor(t, "the log line about the failing check", 2*time.Second, func() bool { return strings.Contains(buf.String(), "boot not healthy yet") })
	if exists(bootGoodFile) {
		t.Fatal("marked good while the check fails")
	}
	cancel()
	<-done

	// healthy after three tries: the mark, once, with what it was told;
	// the heartbeat goes on after it
	var calls atomic.Int32
	ctx, cancel = context.WithCancel(context.Background())
	done = make(chan struct{})
	go func() {
		d.bootGood(ctx, bootGoodMark, func() error {
			if calls.Add(1) < 3 {
				return errors.New("not yet")
			}
			return nil
		})
		close(done)
	}()
	waitFor(t, "the mark after the check passed", 2*time.Second, func() bool { return exists(bootGoodFile) })
	if b, err := os.ReadFile(bootGoodFile); err != nil || string(b) != "ok\n" {
		t.Errorf("mark %q, %v", b, err)
	}
	n := calls.Load()
	beat, _ := os.Stat(bootAliveFile)
	time.Sleep(100 * time.Millisecond)
	if calls.Load() != n {
		t.Errorf("the check ran on after the mark: %d -> %d", n, calls.Load())
	}
	if again, _ := os.Stat(bootAliveFile); !again.ModTime().After(beat.ModTime()) {
		t.Error("the heartbeat stopped after the mark")
	}
	cancel()
	<-done
	if !strings.Contains(buf.String(), "boot marked good") {
		t.Errorf("nothing logged about the mark: %s", &buf)
	}
	if exists(bootGoodFile + ".tmp") {
		t.Error("the mark's temporary file was left behind")
	}
}

// exists is os.Stat's answer (a test's shorthand).
func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// uptimeAge is how long ago the heartbeat's /proc/uptime value was now.
func uptimeAge(hb string) (time.Duration, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(hb), 64)
	if err != nil {
		return 0, err
	}
	up, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	now, err := strconv.ParseFloat(strings.Fields(string(up))[0], 64)
	if err != nil {
		return 0, err
	}
	return time.Duration((now - v) * float64(time.Second)), nil
}

// ---- the settings reset ----

// TestResetSettings: the settings go, the program, the keys and the name stay.
func TestResetSettings(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"config.json", "alarms.json", "sessions.json", "password.json", "ha_token",
		"time.stamp", "api.key", "clockd", "models/alexa.json", "aec/null.bin", "ssh/authorized_keys",
		"ssh/disabled", "update/trial", "alarm-music/abc.mp3", "bin/tool"} {
		p := filepath.Join(dir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	vol := float32(0.9)
	if err := config.UpdateState(filepath.Join(dir, "state.json"), func(s *config.State) {
		s.DeviceName, s.FriendlyName, s.Volume, s.Timezone, s.MicMuted = "halo-5e6f", "Echo Dot 5E6F", &vol, "Europe/Helsinki", true
	}); err != nil {
		t.Fatal(err)
	}
	if err := resetSettings(dir); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"config.json", "alarms.json", "sessions.json", "password.json", "ha_token", "time.stamp", "alarm-music"} {
		if exists(filepath.Join(dir, f)) {
			t.Errorf("%s is still there", f)
		}
	}
	for _, f := range []string{"api.key", "clockd", "models/alexa.json", "aec/null.bin", "ssh/authorized_keys", "ssh/disabled", "update/trial", "bin/tool"} {
		if !exists(filepath.Join(dir, f)) {
			t.Errorf("%s was removed", f)
		}
	}
	st := config.LoadState(filepath.Join(dir, "state.json"))
	if st.DeviceName != "halo-5e6f" || st.FriendlyName != "Echo Dot 5E6F" {
		t.Errorf("the names went: %q %q", st.DeviceName, st.FriendlyName)
	}
	if st.Volume != nil || st.Timezone != "" || st.MicMuted {
		t.Errorf("settings survived: %+v", st)
	}
	// nothing to reset is not an error
	if err := resetSettings(t.TempDir()); err != nil {
		t.Errorf("an empty directory: %v", err)
	}
}

// TestResetCombo: the hold needs both buttons, cancels on either release,
// and the buttons are the hold's while it runs.
func TestResetCombo(t *testing.T) {
	var buf syncBuf
	d := &daemon{log: quietLog(&buf), board: board.Biscuit, out: output.New(quietLog(&syncBuf{})), player: &esphome.MediaPlayer{}}
	play := func(v int) bool { return d.resetCombo(hw.KeyEvent{Code: hw.KeyPlay, Value: int32(v)}) }
	vol := func(v int) bool { return d.resetCombo(hw.KeyEvent{Code: hw.KeyVolumeDown, Value: int32(v)}) }

	// one button at a time is not the hold: the event goes on to the rest of onKey
	if vol(1) {
		t.Fatal("volume down alone started the hold")
	}
	vol(0)
	if play(1) {
		t.Fatal("action alone started the hold")
	}
	if d.stockHeld() != 0 {
		t.Fatal("a hold without both buttons")
	}
	// both down (the action is still down from above): volume down starts it,
	// and as the action was first there is no volume step to undo
	if !vol(1) || d.stockHeld() == 0 {
		t.Fatal("both buttons down: no hold")
	}
	// while the hold runs the two buttons do nothing else
	if !play(2) || !vol(2) || !play(1) {
		t.Error("an event of the two buttons went past the hold")
	}
	// letting go of either cancels
	if !vol(0) {
		t.Error("the release went past the hold")
	}
	if d.stockHeld() != 0 || d.volDnDown {
		t.Errorf("the hold goes on after the release (held %v, volDnDown %v)", d.stockHeld(), d.volDnDown)
	}
	if !strings.Contains(buf.String(), "hold started") || !strings.Contains(buf.String(), "let go") {
		t.Errorf("the hold was not logged: %s", &buf)
	}
	// volume up held: no hold (volume up + volume down is the setup hotspot's pair)
	d.resetAction, d.resetVolDn = false, false
	d.volUpDown = true
	if vol(1) || play(1) || d.stockHeld() != 0 {
		t.Fatal("the hold started under volume up")
	}
	vol(0)
	play(0)
	d.volUpDown = false
}

// TestResetNow: the reset forgets the web logins, stops the savers from
// writing the old settings back, and the restart is asked for.
func TestResetNow(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf syncBuf
	d := &daemon{log: quietLog(&buf), board: board.Biscuit, stateDir: dir, out: output.New(quietLog(&syncBuf{}))}
	d.initSavers()
	d.ledSaver.Set(50) // a setting waiting to be saved: the reset must drop it
	restarts := make(chan struct{}, 1)
	d.restart = func() { restarts <- struct{}{} }
	d.resetNow()
	d.flushSavers() // must write nothing: config.json stays gone
	if exists(filepath.Join(dir, "config.json")) {
		t.Error("config.json came back through the savers")
	}
	d.restartClockd()
	select {
	case <-restarts:
	case <-time.After(2 * time.Second):
		t.Error("no restart asked")
	}
	if !strings.Contains(buf.String(), "settings cleared") {
		t.Errorf("not logged: %s", &buf)
	}
}

// The page's settings reset is the Echo Dot 2's: on the clock (its own full
// reset is back to stock) it is refused and nothing is touched.
func TestResetSettingsDotOnly(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfg, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: quietLog(&syncBuf{}), board: board.Luna, stateDir: dir, out: output.New(quietLog(&syncBuf{}))}
	d.initSavers()
	d.restart = func() { t.Error("the clock restarted for a refused reset") }
	if err := (&webBackend{d: d}).ResetSettings(); err == nil {
		t.Error("the clock's page reset its settings")
	}
	if !exists(cfg) {
		t.Error("config.json is gone on the clock")
	}
}
