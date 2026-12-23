package main

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The CPU: how many cores the SoC has, and how busy they are.

// cpuCount is the number of cores the SoC has: /sys/devices/system/cpu/present
// ("0-3" on the Echo Dot 2's MT8163), whatever core hotplug has online at the
// moment (Go's NumCPU counts the online ones: 2 there at times, so the
// status said 2 cores for a 4-core SoC); Go's count without the file. The
// status's cpu_cores and the process list's "hot" share (100/cores: a pegged
// core) use it.
func cpuCount() int {
	if b, err := os.ReadFile("/sys/devices/system/cpu/present"); err == nil {
		if n, ok := cpuList(string(b)); ok {
			return n
		}
	}
	return max(1, runtime.NumCPU())
}

// cpuList counts a sysfs CPU list ("0-3", "0", "0-1,3", "0-3,5-5"): comma-
// separated numbers and ranges. ok is false when it is none.
func cpuList(s string) (n int, ok bool) {
	for _, part := range strings.Split(strings.TrimSpace(s), ",") {
		lo, hi, ranged := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return 0, false
		}
		b := a
		if ranged {
			if b, err = strconv.Atoi(hi); err != nil {
				return 0, false
			}
		}
		if b < a {
			return 0, false
		}
		n += b - a + 1
	}
	return n, n > 0
}

// statFile is /proc/stat; a variable for the tests.
var statFile = "/proc/stat"

// statLine is /proc/stat's first line ("cpu  user nice system idle iowait
// irq softirq steal guest guest_nice"): the sum of all its jiffies and the
// idle ones (idle + iowait), all cores together. ok is false without the file.
func statLine() (total, idle uint64, ok bool) {
	b, err := os.ReadFile(statFile)
	if err != nil {
		return 0, 0, false
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "cpu" {
			return parseStatLine(f[1:])
		}
	}
	return 0, 0, false
}

// parseStatLine is statLine's fields.
func parseStatLine(f []string) (total, idle uint64, ok bool) {
	if len(f) < 5 {
		return 0, 0, false
	}
	for i, v := range f {
		n, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return 0, 0, false
		}
		total += n
		if i == 3 || i == 4 { // idle, iowait
			idle += n
		}
	}
	return total, idle, true
}

// cpuMeter is the CPU's busy share, measured between two readings of
// /proc/stat (all cores together): 1 - idle jiffies / all jiffies. The Echo
// Dot 2 reports it (cpu_busy in the status) because its load average counts
// the audio and Wi-Fi drivers' uninterruptible kernel threads (6.9 on Dot #1
// with the cores idle), which made the page's gauge read 345 %; the clock's
// gauge stays the load average over its cores, as before.
type cpuMeter struct {
	mu    sync.Mutex
	total uint64 // the last reading
	idle  uint64
	busy  float64 // % between the last two readings; 0 before the first pair
}

// run samples every 2 s (the page's poll) until ctx ends.
func (c *cpuMeter) run(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		c.sample()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// sample takes a reading; the first only remembers where to count from.
func (c *cpuMeter) sample() {
	total, idle, ok := statLine()
	if !ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// a share only from two readings that both grew (backwards counters: a
	// reset), never from the first
	if dT := total - c.total; c.total > 0 && total >= c.total && idle >= c.idle && dT > 0 {
		c.busy = min(100, max(0, (1-float64(idle-c.idle)/float64(dT))*100))
	}
	c.total, c.idle = total, idle
}

// use is the busy share of the last interval, to a tenth of a percent.
func (c *cpuMeter) use() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return float64(int(c.busy*10+0.5)) / 10
}

// startCPUMeter starts the CPU use meter where the status needs it: the Echo
// Dot 2, whose load average is not CPU time (cpuMeter). Nil on the clock,
// whose status has no cpu_busy and whose gauge stays the load average.
func (d *daemon) startCPUMeter(ctx context.Context) *cpuMeter {
	if !d.board.Headless() {
		return nil
	}
	c := &cpuMeter{}
	go c.run(ctx)
	return c
}
