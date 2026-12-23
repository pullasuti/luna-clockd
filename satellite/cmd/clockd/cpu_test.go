package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
)

// The core count is the SoC's, read from sysfs's present list (the Echo Dot
// 2's core hotplug leaves 2 of 4 online at times; Go counts those).
func TestCPUList(t *testing.T) {
	for s, want := range map[string]int{"0-3\n": 4, "0\n": 1, " 0-1,3 ": 3, "0-3,5-5": 5, "0-0,1-1,2-2": 3,
		"": 0, "\n": 0, "abc": 0, "0-": 0, "-3": 0, "2-0": 0, "0,,1": 0, "0-3,x": 0} {
		n, ok := cpuList(s)
		if ok != (want > 0) || n != want {
			t.Errorf("cpuList(%q) = %d, %v; want %d", s, n, ok, want)
		}
	}
	if n := cpuCount(); n < 1 {
		t.Errorf("cpuCount = %d on this machine", n)
	}
}

// /proc/stat's "cpu" line: all jiffies, and the idle ones (idle + iowait).
func TestParseStatLine(t *testing.T) {
	total, idle, ok := parseStatLine(strings.Fields("12345 100 2345 987654 321 10 20 0 0 0"))
	if !ok || total != 12345+100+2345+987654+321+10+20 || idle != 987654+321 {
		t.Errorf("total %d, idle %d, ok %v", total, idle, ok)
	}
	if _, _, ok := parseStatLine(strings.Fields("1 2 3")); ok {
		t.Error("a line without the idle fields must not count")
	}
	if _, _, ok := parseStatLine(strings.Fields("1 2 3 x 5")); ok {
		t.Error("a field that is not a number must not count")
	}
	if _, _, ok := statLine(); !ok {
		t.Error("no /proc/stat on this machine")
	}
}

// The meter: the first reading is only a baseline; then the busy share is
// 1 - idle jiffies / all jiffies between two readings, kept when the
// counters go backwards (a reset), and run ends with its context.
func TestCPUMeter(t *testing.T) {
	statFile = filepath.Join(t.TempDir(), "stat")
	defer func() { statFile = "/proc/stat" }()
	write := func(user, idle int) {
		line := fmt.Sprintf("%d 0 0 %d 0 0 0 0 0 0", user, idle)
		if err := os.WriteFile(statFile, []byte("cpu  "+line+"\ncpu0 "+line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c := &cpuMeter{}
	write(1000, 3000)
	c.sample()
	if got := c.use(); got != 0 {
		t.Errorf("before two readings: %v %%, want 0 (no reading yet)", got)
	}
	write(1500, 3600) // 500 busy and 600 idle jiffies
	c.sample()
	if got := c.use(); got != 45.5 {
		t.Errorf("busy %v %%, want 45.5 (600 idle of 1100)", got)
	}
	write(1500, 4700) // all idle
	c.sample()
	if got := c.use(); got != 0 {
		t.Errorf("busy %v %%, want 0 (idle only)", got)
	}
	write(2600, 4700) // 1100 busy jiffies, no idle one
	c.sample()
	if got := c.use(); got != 100 {
		t.Errorf("busy %v %%, want 100", got)
	}
	write(10, 10) // the counters went backwards: no share from that
	c.sample()
	if got := c.use(); got != 100 {
		t.Errorf("busy %v %% after a reset, want the last value kept (100)", got)
	}
	write(110, 60)
	c.sample()
	if got := c.use(); got != 66.7 {
		t.Errorf("busy %v %%, want 66.7 (50 idle of 150 after the reset)", got)
	}
	os.Remove(statFile)
	c.sample()
	if got := c.use(); got != 66.7 {
		t.Errorf("busy %v %% without /proc/stat, want the last value kept", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { c.run(ctx); close(done) }()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("run did not end with its context")
	}
}

// The meter exists for the Echo Dot 2 only: the clock's status has no
// cpu_busy and its gauge stays the load average; the zero daemon is the
// clock's.
func TestCPUMeterPerDevice(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if d := statusDaemon(t, board.Luna); d.startCPUMeter(ctx) != nil {
		t.Error("the clock got a CPU meter")
	}
	if (&daemon{}).startCPUMeter(ctx) != nil {
		t.Error("the zero daemon got a CPU meter")
	}
	d := statusDaemon(t, board.Biscuit)
	if d.startCPUMeter(ctx) == nil {
		t.Error("the Dot got no CPU meter")
	}
}

// wlan0's level from /proc/net/wireless on both devices: the clock's driver
// prints it signed (-55), the Dot's leaves the signed byte unsigned (207 for
// -49 dBm); 0 is no reading; a value that is neither is not a dBm we know.
func TestParseWifiSignal(t *testing.T) {
	head := "Inter-| sta-|   Quality        |   Discarded packets               | Missed | WE\n" +
		" face | tus | link level noise |  nwid  crypt   frag  retry   misc | beacon | 22\n"
	dot := " wlan0: 0000    0.  207.    0.        0      0      0      0      0        0\n"
	clock := " wlan0: 0000   54.  -55.  -256        0      0      0      0      0        0\n"
	for _, c := range []struct {
		text string
		want int
		ok   bool
	}{
		{dot, -49, true}, {clock, -55, true}, {head + dot, -49, true}, {head + clock, -55, true},
		{" wlan0: 0000   54.  207.  -256        0\n", -49, true}, {" wlan0: 0000   54.  128.  -256\n", -128, true},
		{" wlan0: 0000   54.  255.  -256\n", -1, true}, {" wlan0: 0000   54.  -1.  -256\n", -1, true},
		{" wlan0: 0000   54.  127.  -256\n", 127, true}, {" wlan0: 0000   54.   60.  -256\n", 60, true},
		{" wlan0: 0000   54.    0.  -256\n", 0, false}, {" wlan0: 0000   54.    0.  -256\n wlan0: 0000 1. 207. 0.\n", 0, false},
		{" wlan0: 0000   54.  x.  -256\n", 0, false}, {" wlan0: 0000   54.  -256.  0\n", -256, true},
		{head, 0, false}, {"", 0, false}, {" wlan1: 0000   54.  -55.  -256\n", 0, false},
	} {
		if got, ok := parseWifiSignal(c.text); got != c.want || ok != c.ok {
			t.Errorf("%q: %d, %v; want %d, %v", strings.TrimSpace(strings.TrimPrefix(c.text, head)), got, ok, c.want, c.ok)
		}
	}
}
