package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/config"
)

// testPeripherals builds the Home Assistant entities on a bare daemon with
// its files in a temporary directory (the LEDs and the night light itself
// are not on this machine: those writes just fail and are logged).
func testPeripherals(t *testing.T) *daemon {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: slog.New(slog.NewTextHandler(io.Discard, nil)), cfg: cfg,
		statePath: filepath.Join(dir, "state.json")}
	d.initSavers()
	d.buildPeripherals()
	return d
}

// mtime is the file's modification time (zero without the file).
func mtime(path string) time.Time {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// waitWritten polls until path was written after before (the debounced save
// landed); it reports whether it did within 4 s.
func waitWritten(path string, before time.Time) bool {
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		if !mtime(path).Equal(before) {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// notYetWritten fails when path was written before the 2 s debounce ended
// (checked at 1 s; skipped if the test machine was too slow to look in time).
func notYetWritten(t *testing.T, path string, before, start time.Time) {
	t.Helper()
	time.Sleep(time.Until(start.Add(time.Second)))
	if time.Now().Before(start.Add(1900*time.Millisecond)) && !mtime(path).Equal(before) {
		t.Errorf("%s written before the 2 s debounce ended", filepath.Base(path))
	}
}

// Home Assistant stepping the LED brightness (a slider, an automation) takes
// effect at once and writes config.json once, after the stream settles (2 s,
// like the volume): not once per value.
func TestLEDBrightnessStreamWritesOnce(t *testing.T) {
	d := testPeripherals(t)
	path := d.cfg.Path
	before := mtime(path)
	start := time.Now()
	for _, v := range []float32{40, 55, 70, 85, 60} {
		d.hw.ledBright.OnCommand(v)
	}
	if got := d.cfg.Get().LEDs.Brightness; got != 60 {
		t.Fatalf("brightness %d in memory, want 60 at once", got)
	}
	if !mtime(path).Equal(before) {
		t.Errorf("config.json written during the stream")
	}
	notYetWritten(t, path, before, start)
	if !waitWritten(path, before) {
		t.Fatal("config.json not written after the stream settled")
	}
	if s2, err := config.Load(path); err != nil {
		t.Fatal(err)
	} else if s2.Get().LEDs.Brightness != 60 {
		t.Errorf("brightness on disk: %d, want 60 (the last value)", s2.Get().LEDs.Brightness)
	}
	// the same value again (or a stream ending on it): nothing new to write
	settled := mtime(path)
	d.hw.ledBright.OnCommand(20)
	d.hw.ledBright.OnCommand(60)
	time.Sleep(2300 * time.Millisecond)
	if !mtime(path).Equal(settled) {
		t.Error("config.json rewritten though the value is back to the saved one")
	}
}

// Home Assistant moving the night light's brightness (a slider, an automation)
// takes effect at once and writes state.json once, after the stream settles:
// not once per value.
func TestNightLightStreamWritesOnce(t *testing.T) {
	d := testPeripherals(t)
	path := d.statePath
	before := mtime(path) // zero: no state file yet
	start := time.Now()
	for _, b := range []float32{0.1, 0.3, 0.5, 0.8, 1} {
		d.hw.nightLight.OnCommand(esphome.LightState{On: true, Brightness: b, ColorMode: esphome.ColorModeBrightness})
	}
	if got := d.nightLevel(); got != 255 {
		t.Fatalf("night light %d in memory, want 255 at once", got)
	}
	if !mtime(path).Equal(before) {
		t.Error("state.json written during the stream")
	}
	notYetWritten(t, path, before, start)
	if !waitWritten(path, before) {
		t.Fatal("state.json not written after the stream settled")
	}
	if got := config.LoadState(path).NightLight; got != 255 {
		t.Errorf("night light on disk: %d, want 255 (the last value)", got)
	}
}

// The night schedule reads the saved level when it takes the light over (the
// day level it hands back): a hand change still waiting is written first.
// Only then: a tick that changes nothing leaves a waiting change to its
// window, or every second's tick would write it.
func TestNightLightSaveFlushedBySchedule(t *testing.T) {
	d := testPeripherals(t)
	d.night = newNightCtl(d)
	d.cfg.Update(func(c *config.Config) { c.Night.NightLight = "on" }) // the night takes the light over
	on := true
	d.night.mu.Lock()
	d.night.override, d.night.overrideBase = &on, false // night mode on, over a schedule that is off
	d.night.mu.Unlock()

	set := func(b float32) {
		d.hw.nightLight.OnCommand(esphome.LightState{On: true, Brightness: b, ColorMode: esphome.ColorModeBrightness})
	}
	set(0.5)
	if got := config.LoadState(d.statePath).NightLight; got != 0 {
		t.Errorf("written at once: %d", got)
	}
	d.night.tick()
	st := config.LoadState(d.statePath)
	if !st.NightLightHeld || st.NightLightDay != 128 {
		t.Errorf("after the schedule took over: held %v, day level %d; want the hand's 128", st.NightLightHeld, st.NightLightDay)
	}
	// night over, a new hand change, a tick that changes nothing: no write
	off := false
	d.night.mu.Lock()
	d.night.override = &off
	d.night.mu.Unlock()
	d.night.tick() // releases the light: fade back to the day level, saved
	d.night.tick() // nothing changes now
	settled := mtime(d.statePath)
	set(0.8)
	d.night.tick()
	if !mtime(d.statePath).Equal(settled) {
		t.Error("a tick that changes nothing wrote the waiting hand change")
	}
	d.flushSavers() // what a shutdown does
	if st := config.LoadState(d.statePath); st.NightLight != 204 {
		t.Errorf("night light on disk after the flush: %d, want 204", st.NightLight)
	}
}

// A clean shutdown (flushSavers, from main's deferred stop) writes what the
// three savers still hold; a second flush finds nothing.
func TestFlushSaversOnShutdown(t *testing.T) {
	d := testPeripherals(t)
	cfgPath, stPath := d.cfg.Path, d.statePath
	before := mtime(cfgPath)
	d.volSaver.Set(0.25) // setVolume needs the player; the saver is what it calls
	d.hw.ledBright.OnCommand(30)
	d.hw.nightLight.OnCommand(esphome.LightState{On: true, Brightness: 0.5, ColorMode: esphome.ColorModeBrightness})
	time.Sleep(300 * time.Millisecond) // inside the 2 s
	if !mtime(cfgPath).Equal(before) {
		t.Error("config.json written before the flush")
	}
	d.flushSavers()
	if s2, err := config.Load(cfgPath); err != nil {
		t.Fatal(err)
	} else if s2.Get().LEDs.Brightness != 30 {
		t.Errorf("brightness on disk: %d, want 30", s2.Get().LEDs.Brightness)
	}
	st := config.LoadState(stPath)
	if st.Volume == nil || *st.Volume != 0.25 {
		t.Errorf("volume on disk: %v, want 0.25", st.Volume)
	}
	if st.NightLight != 128 {
		t.Errorf("night light on disk: %d, want 128", st.NightLight)
	}
	settled := mtime(stPath)
	d.flushSavers()
	if !mtime(stPath).Equal(settled) {
		t.Error("a flush with nothing pending wrote state.json")
	}
}
