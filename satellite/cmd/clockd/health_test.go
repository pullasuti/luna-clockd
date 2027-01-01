package main

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
)

// healthClock is a clock with healthy flash: files as the kernel shows them.
func healthClock(t *testing.T, k board.Kind) (*daemon, string, *string, *int64) {
	dir := t.TempDir()
	ubi, mtd, mounts, klog, free, wlan := healthUBI, healthMTD, healthMounts, healthKlog, healthFree, wlan0Path
	t.Cleanup(func() {
		healthUBI, healthMTD, healthMounts, healthKlog, healthFree, wlan0Path = ubi, mtd, mounts, klog, free, wlan
	})
	healthUBI, healthMTD, healthMounts = filepath.Join(dir, "ubi"), filepath.Join(dir, "mtd"), filepath.Join(dir, "mounts")
	wlan0Path = filepath.Join(dir, "wlan0")
	log, n := "[    3.98] ubi1: good PEBs: 812, bad PEBs: 0, corrupted PEBs: 0\n", int64(135<<20)
	healthKlog, healthFree = func() string { return log }, func(string) (int64, int64, error) { return n, 171 << 20, nil }
	put(t, dir, "wlan0", "")
	put(t, dir, "mounts", "/dev/ubi0_0 / ubifs ro,relatime 0 0\n/dev/ubi1_0 /data ubifs rw,relatime 0 0\n")
	for i, p := range []string{"system_a", "data"} {
		u, m := "ubi/ubi"+string(rune('0'+i))+"/", "mtd/mtd"+string(rune('6'+i))+"/"
		put(t, dir, u+"mtd_num", string(rune('6'+i))+"\n")
		put(t, dir, u+"bad_peb_count", "0\n")
		put(t, dir, u+"reserved_for_bad", "40\n")
		put(t, dir, u+"max_ec", []string{"3", "234"}[i]+"\n")
		put(t, dir, u+"ro_mode", "0\n")
		put(t, dir, m+"name", p+"\n")
		put(t, dir, m+"ecc_failures", "0\n")
	}
	put(t, dir, "ubi/ubi1_0/name", "data\n") // a volume, not a device
	d := statusDaemon(t, k)
	d.stateDir = t.TempDir()
	d.buildPeripherals()
	d.health = newHealthWatch(d)
	return d, dir, &log, &n
}

func put(t *testing.T, dir, f, s string) {
	t.Helper()
	f = filepath.Join(dir, f)
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHealthGood(t *testing.T) {
	d, _, _, _ := healthClock(t, board.Luna)
	if d.health.status() != nil {
		t.Error("a status before the first check")
	}
	d.health.check()
	h := d.health.status()
	if h.State != "ok" || len(h.Items) != 0 || h.FreeMB != 135 || h.TotalMB != 171 || h.Flash == nil || *h.Flash != (flashInfo{Spare: 40, Spares: 40, Wear: 234, Life: 60000}) {
		t.Errorf("health %+v, flash %+v", h, h.Flash)
	}
	if d.hw.problem.Get() {
		t.Error("Home Assistant was told of a problem")
	}
	(*healthWatch)(nil).check() // a daemon without one
}

// What is wrong, one thing at a time: its state, its words, and the sensor.
func TestHealthProblems(t *testing.T) {
	for _, c := range []struct {
		name, state, text string
		set               func(d *daemon, dir string, log *string, free *int64)
	}{
		{"no spares", "bad", "(data) has no spare blocks left: 3 have failed", func(_ *daemon, dir string, _ *string, _ *int64) {
			put(t, dir, "ubi/ubi1/bad_peb_count", "3")
			put(t, dir, "ubi/ubi1/reserved_for_bad", "0")
		}},
		{"few spares", "warn", "(system) has only 9 of its 40 spare blocks left", func(_ *daemon, dir string, _ *string, _ *int64) {
			put(t, dir, "ubi/ubi0/bad_peb_count", "31")
			put(t, dir, "ubi/ubi0/reserved_for_bad", "9")
		}},
		{"failed reads", "bad", "(data) lost data: 2 failed reads", func(_ *daemon, dir string, _ *string, _ *int64) {
			put(t, dir, "mtd/mtd7/ecc_failures", "2")
		}},
		{"read-only flash", "bad", "switched to read-only", func(_ *daemon, dir string, _ *string, _ *int64) { put(t, dir, "ubi/ubi1/ro_mode", "1") }},
		{"read-only storage", "bad", "storage is read-only", func(_ *daemon, dir string, _ *string, _ *int64) {
			put(t, dir, "mounts", "/dev/ubi1_0 /data ubifs ro,relatime 0 0\n")
		}},
		{"worn", "warn", "erased 48000 times of about 60000", func(_ *daemon, dir string, _ *string, _ *int64) { put(t, dir, "ubi/ubi1/max_ec", "48000") }},
		{"an error in the log", "bad", "UBIFS error (ubi1:0 pid 1): cannot write", func(_ *daemon, _ string, log *string, _ *int64) {
			*log = "<3>[   12.1] UBIFS error (ubi1:0 pid 1): cannot write\n"
		}},
		{"a warning in the log", "warn", "flash memory warnings: ubi1 warning: x", func(_ *daemon, _ string, log *string, _ *int64) { *log = "<4>[   12.1] ubi1 warning: x\n" }},
		{"no Wi-Fi chip", "bad", "Wi-Fi chip was not found", func(d *daemon, dir string, _ *string, _ *int64) {
			os.Remove(filepath.Join(dir, "wlan0"))
			d.health.at = time.Now().Add(-wifiChipWait - time.Second)
		}},
		{"nearly full", "warn", "15 MB free", func(_ *daemon, _ string, _ *string, free *int64) { *free = 15 << 20 }},
		{"an undone update", "warn", "was undone", func(d *daemon, _ string, _ *string, _ *int64) {
			put(t, d.stateDir, "update/failed", "1.0.0 1.1.0 2027-01-01T10:00 clockd exited 3 times\n")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			d, dir, log, free := healthClock(t, board.Iris)
			var buf bytes.Buffer
			d.log = slog.New(slog.NewTextHandler(&buf, nil))
			c.set(d, dir, log, free)
			d.health.check()
			h := d.health.status()
			if h.State != c.state || len(h.Items) != 1 || !strings.Contains(h.Items[0].Text, c.text) {
				t.Errorf("health %+v, want %s %q", h, c.state, c.text)
			}
			if !d.hw.problem.Get() {
				t.Error("Home Assistant was not told")
			}
			d.health.check()
			if n := strings.Count(buf.String(), "health: "); n != 1 {
				t.Errorf("logged %d times, want once", n)
			}
		})
	}
}

// A few bad blocks are normal: the numbers show them, nothing is wrong. The pool
// shown is the one with the fewest spares left.
func TestHealthFewBadBlocks(t *testing.T) {
	d, dir, _, _ := healthClock(t, board.Luna)
	put(t, dir, "ubi/ubi1/bad_peb_count", "2")
	put(t, dir, "ubi/ubi1/reserved_for_bad", "38")
	d.health.check()
	if h := d.health.status(); h.State != "ok" || h.Flash.Bad != 2 || h.Flash.Spare != 38 || h.Flash.Spares != 40 {
		t.Errorf("health %+v, flash %+v", h, h.Flash)
	}
}

// A missing Wi-Fi chip counts only once the driver has had its time; a flash error
// stays known after it dropped out of the kernel's log; the worst state wins.
func TestHealthOverTime(t *testing.T) {
	d, dir, log, free := healthClock(t, board.Luna)
	os.Remove(filepath.Join(dir, "wlan0"))
	d.health.check()
	if h := d.health.status(); h.State != "ok" {
		t.Errorf("right after the start: %+v", h)
	}
	put(t, dir, "wlan0", "")
	*log = strings.Repeat("[ 1.0] ubi1 error: the same\n", 20)
	*free = 1 << 20
	d.health.check()
	*log = ""
	d.health.check()
	h := d.health.status()
	if h.State != "bad" || len(h.Items) != 2 || strings.Count(h.Items[0].Text, "the same") != 1 {
		t.Errorf("after the log moved on: %+v", h)
	}
}

// The Echo Dots' eMMC has no such counters: nothing about flash is said.
func TestHealthNoRawFlash(t *testing.T) {
	d, dir, log, _ := healthClock(t, board.Biscuit)
	os.RemoveAll(filepath.Join(dir, "ubi"))
	*log = "[ 1.0] something uncorrectable\n"
	d.health.check()
	if h := d.health.status(); h.State != "ok" || h.Flash != nil {
		t.Errorf("health %+v", h)
	}
}

// An update's note that is dismissed on the page is no longer a problem.
func TestHealthDismiss(t *testing.T) {
	d, _, _, _ := healthClock(t, board.Luna)
	put(t, d.stateDir, "update/failed", "1.0.0 1.1.0 2027-01-01T10:00 interrupted\n")
	d.health.check()
	if !d.hw.problem.Get() {
		t.Fatal("no problem to begin with")
	}
	if err := (&webBackend{d: d, dir: d.stateDir}).UpdateDismiss(); err != nil || d.hw.problem.Get() || d.health.status().State != "ok" {
		t.Errorf("after Dismiss: %v, %+v", err, d.health.status())
	}
}
