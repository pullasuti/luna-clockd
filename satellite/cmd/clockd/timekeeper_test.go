package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"lenovo-satellite/internal/config"
)

func testTimeKeeper(t *testing.T) *timeKeeper {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	tk := newTimeKeeper(slog.New(slog.DiscardHandler), cfg, filepath.Join(dir, "state.json"))
	tk.timeSetPath = filepath.Join(dir, "time-set") // not the real /tmp file
	tk.rtcDev = filepath.Join(dir, "no-rtc")        // a test never sets the RTC
	return tk
}

// A clockd restart finds "set" in RAM and keeps the last source.
func TestTimeBootAfterRestart(t *testing.T) {
	tk := testTimeKeeper(t)
	at := time.Now().Add(-time.Hour).Unix()
	if err := os.WriteFile(tk.timeSetPath, []byte(strconv.FormatInt(at, 10)+" homeassistant\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tk.boot()
	if !tk.ok(time.Now()) || tk.approximate() {
		t.Fatal("time not set after a clockd restart")
	}
	if tk.lastSrc != "homeassistant" || tk.lastSync.Unix() != at {
		t.Errorf("last sync %v from %q, want %v from homeassistant", tk.lastSync, tk.lastSrc, at)
	}
}

// A boot with a known year: the RTC kept the time over a soft reboot.
func TestTimeBootAfterReboot(t *testing.T) {
	tk := testTimeKeeper(t)
	if tk.ok(time.Now()) {
		t.Fatal("set before boot")
	}
	tk.boot()
	if !tk.ok(time.Now()) || tk.lastSrc != "RTC" {
		t.Fatalf("after a reboot: ok %v, source %q", tk.ok(time.Now()), tk.lastSrc)
	}
	if _, err := os.Stat(tk.timeSetPath); err != nil {
		t.Error("set not kept in RAM:", err)
	}
	if _, err := os.Stat(tk.stampPath); err != nil {
		t.Error("no stamp:", err)
	}
	if tk.rtcWarn {
		t.Error("the RTC was written with its own time")
	}
}

// The newest of the stamp and the state files is when the clock last knew
// the time.
func TestTimeLastKnown(t *testing.T) {
	tk := testTimeKeeper(t)
	dir := filepath.Dir(tk.statePath)
	old, newer := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC), time.Date(2026, 11, 29, 21, 0, 0, 0, time.UTC)
	for n, at := range map[string]time.Time{"alarms.json": old, "time.stamp": newer, "state.json": old.Add(time.Hour)} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	os.Chtimes(filepath.Join(dir, "config.json"), old, old)
	if got := tk.lastKnown(); !got.Equal(newer) {
		t.Errorf("last known %v, want %v", got, newer)
	}
}

// With the source "none" something else keeps the clock: a plausible year
// is enough. Otherwise only a set time counts.
func TestTimeOK(t *testing.T) {
	tk := testTimeKeeper(t)
	now := time.Now()
	if tk.ok(now) {
		t.Error("ok without a set time")
	}
	tk.cfg.Update(func(c *config.Config) { c.TimeSource = config.TimeNone })
	if !tk.ok(now) {
		t.Error("source none: not ok in a known year")
	}
	if tk.ok(time.Date(2015, 1, 1, 0, 0, 8, 0, time.UTC)) {
		t.Error("source none: ok at the RTC's power-cut time")
	}
	tk.approx = true
	if tk.ok(now) {
		t.Error("source none: ok with the approximate time after a power cut")
	}
	if err := tk.setByHand(time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)); err == nil {
		t.Error("an implausible time set by hand was accepted")
	}
}
