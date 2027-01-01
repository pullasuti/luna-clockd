package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"lenovo-satellite/internal/release"
)

// The device's own health, for System > Device, the terminal UI and the
// "Problem" sensor in Home Assistant: the flash memory by the installers'
// rules (install-lib.sh: flash_verdict), the Wi-Fi chip, the free storage and
// an update that was undone. Everything here only reads; nothing is written,
// to the flash or elsewhere.

const (
	healthEvery   = 10 * time.Minute // the kernel's log is a ring: often enough that errors are seen before they drop out
	healthFreeMB  = 16               // less free storage than this: an update may not fit
	healthWear    = 10000            // erases of the most-used block (the installers' limit)
	healthSpares  = 10               // spare blocks left, once there are bad ones
	healthLogKeep = 3                // kernel log lines shown
)

// Where the kernel tells it; variables for the tests.
var (
	healthUBI    = "/sys/class/ubi"
	healthMTD    = "/sys/class/mtd"
	healthMounts = "/proc/mounts"
	healthKlog   = readKlog
	healthFree   = release.FreeBytes
)

// healthItem is one thing that is wrong. State is "bad" (act on it) or "warn".
type healthItem struct {
	State string `json:"state"`
	Text  string `json:"text"`
	Page  string `json:"page,omitempty"` // the web page that helps, as its address has it ("system/update")
}

// flashInfo are the counters of the raw flash chip; nil on a device without one
// (the Echo Dots' eMMC looks after itself).
type flashInfo struct {
	Bad    int `json:"bad"`
	Spare  int `json:"spare"` // of the partition with the fewest
	Wear   int `json:"wear"`  // the most erases of any block
	Failed int `json:"failed_reads"`
}

// health is what the status carries. State: "ok", "warn" or "bad", the worst of
// the items.
type health struct {
	State  string       `json:"state"`
	Items  []healthItem `json:"items"`
	Flash  *flashInfo   `json:"flash,omitempty"`
	FreeMB int          `json:"free_mb"` // storage for clockd's files and updates; -1: not known
}

type healthWatch struct {
	d   *daemon
	at  time.Time // clockd's start
	mu  sync.Mutex
	cur health
	// flash errors seen in the kernel's log since clockd started, which may have
	// dropped out of it since
	logBad, logWarn []string
}

func readKlog() string {
	const readAll, size = 3, 10 // SYSLOG_ACTION_READ_ALL, _SIZE_BUFFER
	n, err := syscall.Klogctl(size, nil)
	if err != nil || n <= 0 {
		return ""
	}
	b := make([]byte, n)
	if n, err = syscall.Klogctl(readAll, b); err != nil {
		return ""
	}
	return string(b[:n])
}

// The kernel's messages about failing flash, from drivers/mtd/ubi, fs/ubifs and
// the vendor's NAND driver; the same words as in install-lib.sh.
var (
	flashLogRe  = regexp.MustCompile(`corrupted PEBs: [1-9]|ubi[0-9]+ (error|warning):|UBIFS (error|warning)|read-only mode|in the reserve|reserve was used|no reserved/available|read ecc.*fail|uncorrect`)
	flashWarnRe = regexp.MustCompile(`warning|in the reserve|uncorrect`)
	flashBadRe  = regexp.MustCompile(`read-only mode|reserve was used`)
	klogHeadRe  = regexp.MustCompile(`^(<[0-9]+>)?\[[^\]]*\] *`)
)

// flashLog sorts the kernel log's lines about the flash into errors and warnings.
func flashLog(log string) (bad, warn []string) {
	for l := range strings.Lines(log) {
		if !flashLogRe.MatchString(l) {
			continue
		}
		l = klogHeadRe.ReplaceAllString(strings.TrimSpace(l), "")
		if flashWarnRe.MatchString(l) && !flashBadRe.MatchString(l) {
			warn = append(warn, l)
		} else {
			bad = append(bad, l)
		}
	}
	return bad, warn
}

// keepNew adds the lines not seen yet, up to healthLogKeep.
func keepNew(have, lines []string) []string {
next:
	for _, l := range lines {
		if len(have) >= healthLogKeep {
			break
		}
		for _, h := range have {
			if h == l {
				continue next
			}
		}
		have = append(have, l)
	}
	return have
}

func sysInt(path string) (int, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	return n, err == nil
}

// partName is a UBI device's partition, without the slot (system_a: system).
func partName(ubi string) string {
	n, _ := sysInt(filepath.Join(ubi, "mtd_num"))
	b, _ := os.ReadFile(filepath.Join(healthMTD, "mtd"+strconv.Itoa(n), "name"))
	s := strings.TrimSpace(string(b))
	return strings.TrimSuffix(strings.TrimSuffix(s, "_a"), "_b")
}

// flashHealth reads the counters; nil without raw flash.
func flashHealth() (*flashInfo, []healthItem) {
	var items []healthItem
	bad := func(f string, a ...any) { items = append(items, healthItem{State: "bad", Text: fmt.Sprintf(f, a...)}) }
	devs, _ := filepath.Glob(filepath.Join(healthUBI, "ubi*"))
	var fi *flashInfo
	for _, dev := range devs {
		n, ok := sysInt(filepath.Join(dev, "bad_peb_count")) // the volumes (ubi1_0) have none
		if !ok {
			continue
		}
		spare, _ := sysInt(filepath.Join(dev, "reserved_for_bad"))
		wear, _ := sysInt(filepath.Join(dev, "max_ec"))
		if fi == nil {
			fi = &flashInfo{Spare: spare}
		}
		fi.Bad += n
		fi.Spare, fi.Wear = min(fi.Spare, spare), max(fi.Wear, wear)
		part := partName(dev)
		if ro, _ := sysInt(filepath.Join(dev, "ro_mode")); ro == 1 {
			bad("The flash memory (%s) has switched to read-only after a failed write.", part)
		}
		switch {
		case n > 0 && spare == 0:
			bad("The flash memory (%s) has %d bad blocks and no spare ones left.", part, n)
		case n > 0 && spare < healthSpares:
			items = append(items, healthItem{State: "warn", Text: fmt.Sprintf("The flash memory (%s) has %d bad blocks and only %d spare ones left.", part, n, spare)})
		}
	}
	if fi == nil {
		return nil, nil
	}
	parts, _ := filepath.Glob(filepath.Join(healthMTD, "mtd*", "ecc_failures"))
	for _, p := range parts {
		if n, _ := sysInt(p); n > 0 {
			fi.Failed += n
			name, _ := os.ReadFile(filepath.Join(filepath.Dir(p), "name"))
			bad("The flash memory (%s) lost data: %d failed reads.", strings.TrimSpace(string(name)), n)
		}
	}
	if fi.Wear >= healthWear {
		items = append(items, healthItem{State: "warn", Text: fmt.Sprintf("The flash memory is heavily worn: some blocks were erased %d times.", fi.Wear)})
	}
	return fi, items
}

// dataReadOnly: /data is mounted read-only, so nothing can be saved any more.
func dataReadOnly() bool {
	b, _ := os.ReadFile(healthMounts)
	for l := range strings.Lines(string(b)) {
		if f := strings.Fields(l); len(f) >= 4 && f[1] == "/data" {
			for _, o := range strings.Split(f[3], ",") {
				if o == "ro" {
					return true
				}
			}
		}
	}
	return false
}

func newHealthWatch(d *daemon) *healthWatch { return &healthWatch{d: d, at: time.Now()} }

// check reads everything again and tells Home Assistant.
func (h *healthWatch) check() {
	if h == nil {
		return
	}
	c := health{State: "ok", Items: []healthItem{}, FreeMB: -1}
	add := func(state, page, text string) {
		c.Items = append(c.Items, healthItem{State: state, Text: text, Page: page})
	}
	if dataReadOnly() {
		add("bad", "", "The storage is read-only: settings and alarms can't be saved any more.")
	}
	fi, items := flashHealth()
	c.Flash = fi
	c.Items = append(c.Items, items...)
	h.mu.Lock()
	if fi != nil {
		bad, warn := flashLog(healthKlog())
		h.logBad, h.logWarn = keepNew(h.logBad, bad), keepNew(h.logWarn, warn)
	}
	logBad, logWarn := h.logBad, h.logWarn
	h.mu.Unlock()
	if len(logBad) > 0 {
		add("bad", "system/logs", "The system log has flash memory errors: "+strings.Join(logBad, "; "))
	}
	if len(logWarn) > 0 {
		add("warn", "system/logs", "The system log has flash memory warnings: "+strings.Join(logWarn, "; "))
	}
	if !wifiChipPresent() && time.Since(h.at) > wifiChipWait { // it may take that long after a start
		add("bad", "", "The Wi-Fi chip was not found: a hardware fault.")
	}
	if n, err := healthFree(h.d.stateDir); err == nil {
		c.FreeMB = int(n >> 20)
		if c.FreeMB < healthFreeMB {
			add("warn", "", fmt.Sprintf("The storage is nearly full: %d MB free. An update may not fit; remove sounds or wake words you don't use.", c.FreeMB))
		}
	}
	if st := release.ReadStatus(h.d.stateDir); st.Failed != "" {
		add("warn", "system/update", "The last update failed and was undone.")
	}
	for _, i := range c.Items {
		if i.State == "bad" || c.State == "ok" {
			c.State = i.State
		}
	}
	h.mu.Lock()
	was := h.cur
	h.cur = c
	h.mu.Unlock()
	if p := h.d.hw.problem; p != nil && (p.Get() != (c.State != "ok") || was.State == "") {
		p.Set(c.State != "ok")
	}
	seen := map[string]bool{}
	for _, i := range was.Items {
		seen[i.Text] = true
	}
	for _, i := range c.Items {
		if !seen[i.Text] {
			h.d.log.Warn("health: " + i.Text)
		}
	}
}

// status is the last check's result; nil before the first.
func (h *healthWatch) status() *health {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cur.State == "" {
		return nil
	}
	c := h.cur
	return &c
}

func (h *healthWatch) run(ctx context.Context) {
	h.check()
	first := time.After(wifiChipWait + 10*time.Second) // a missing Wi-Fi chip counts from then on
	t := time.NewTicker(healthEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first:
		case <-t.C:
		}
		h.check()
	}
}
