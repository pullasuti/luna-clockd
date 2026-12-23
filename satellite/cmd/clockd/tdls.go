package main

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"time"
)

// TDLS off: a phone on the same Wi-Fi may ask the clock for a direct link
// (TDLS, a shortcut past the router). The clock's Wi-Fi chip answers that
// itself, and its firmware crashes while it works out the link's key: the
// dongle traps, Wi-Fi is gone and the clock restarts a few minutes later
// (seen on clocks #2, #3 and #4, Engineering Notes 2026-12-22 and
// clocks/clock4/tdls-findings.md). The clock loses nothing without TDLS: its
// traffic is small and goes through the router like any other device's.
//
// It takes two switches; each alone lets it come back:
//   - the chip's own, set with the vendor's wl tool. The driver switches TDLS on
//     at every start of the chip. It keeps its own copy of the setting, which wl
//     leaves at "on", so it finds nothing to change when the clock reconnects
//     or roams.
//   - wpa_supplicant is told to ignore requests. With the chip's switch off, a
//     phone's first question (a TDLS discovery request) reaches wpa_supplicant,
//     and the driver takes its answer for a command of its own (it logs
//     WLAN_TDLS_SET_MODE_WFD_DISABLED) that ends with TDLS switched on again,
//     just when the phone goes on to ask for the link.
//
// clockd sets both at start, after every new association and once a minute (a
// restarted chip or wpa_supplicant has forgotten them), reading the chip's first
// and writing only when it is on. Nothing goes to flash. Nothing else switches
// TDLS on: read in the driver's code, the same in the retail and the engineering
// firmware, and tried on clock #2 (Engineering Notes 2026-12-23). The driver's
// config.txt has a hook for the chip's start (wl_preinit=), but it is on /system,
// which clockd leaves alone, and it would not stop a phone's question.
//
// Back to the driver's setting: touch /data/local/clockd/use-tdls
type tdlsGuard struct {
	log  *slog.Logger
	wl   func(ctx context.Context, args ...string) (string, error)
	wpa  func() error  // has wpa_supplicant ignore requests (wifi.Manager.IgnoreTDLS)
	kick chan struct{} // a new association: look again shortly

	every time.Duration // the re-check
	after time.Duration // the wait after a kick (the driver writes on CONNECT)

	off       bool // switched off at least once (the first time logs Info)
	failures  int
	wpaFailed bool // the last call of wpa failed (logged once per row of failures)
}

const wlTool = "/system/bin/wl"

func newTDLSGuard(log *slog.Logger, wpa func() error) *tdlsGuard {
	return &tdlsGuard{log: log, wl: runWL, wpa: wpa, kick: make(chan struct{}, 1),
		every: time.Minute, after: 2 * time.Second}
}

func runWL(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, wlTool, append([]string{"-i", "wlan0"}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}

// associated is wifiWatch's hook: never blocks.
func (g *tdlsGuard) associated() {
	if g == nil {
		return
	}
	select {
	case g.kick <- struct{}{}:
	default:
	}
}

func (g *tdlsGuard) run(ctx context.Context) {
	for !wifiChipPresent() { // watchWifiChip reports a missing chip
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
	for {
		g.check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-g.kick:
			g.ignore() // at once; the chip's switch when the driver is done
			select {
			case <-ctx.Done():
				return
			case <-time.After(g.after):
			}
		case <-time.After(g.every):
		}
	}
}

// ignore has wpa_supplicant leave requests for a direct link unanswered. When
// it can't be reached (not running while the setup hotspot is open) nothing
// answers a phone either, so that is one line in the log, not a warning.
func (g *tdlsGuard) ignore() {
	err := g.wpa()
	if err != nil && !g.wpaFailed {
		g.log.Info("Wi-Fi: could not have wpa_supplicant ignore direct phone links (TDLS); trying again every minute", "err", err)
	}
	g.wpaFailed = err != nil
}

// check has wpa_supplicant ignore requests for a direct link, then reads the
// chip's TDLS switch and turns it off when it is on. In this order: an answer
// from wpa_supplicant in between would switch it on again.
func (g *tdlsGuard) check(ctx context.Context) {
	g.ignore()
	v, err := g.wl(ctx, "tdls_enable")
	if err == nil && v != "0" && v != "1" {
		err = errUnexpected(v)
	}
	if err != nil {
		g.failed("read", err)
		return
	}
	if v == "0" {
		return
	}
	if _, err := g.wl(ctx, "tdls_enable", "0"); err != nil {
		g.failed("set", err)
		return
	}
	if v, err := g.wl(ctx, "tdls_enable"); err != nil || v != "0" {
		if err == nil {
			err = errUnexpected(v)
		}
		g.failed("set", err)
		return
	}
	g.failures = 0
	if !g.off {
		g.log.Info("Wi-Fi: direct phone links (TDLS) switched off: the chip's firmware crashes on them")
	} else {
		g.log.Warn("Wi-Fi: direct phone links (TDLS) were on again, switched off (why: the tdls lines in dmesg)")
	}
	g.off = true
}

// failed logs the first failure of a run and then every 60th (about an
// hour at one check a minute), not every minute.
func (g *tdlsGuard) failed(what string, err error) {
	if g.failures%60 == 0 {
		g.log.Warn("Wi-Fi: could not "+what+" the TDLS switch", "err", err, "failures", g.failures+1)
	}
	g.failures++
}

type errUnexpected string

func (e errUnexpected) Error() string { return "unexpected answer " + strings.TrimSpace(string(e)) }

// tdlsWanted: the guard runs on the clock (the vendor wl tool is there) unless
// use-tdls is set.
func tdlsWanted(stateDir string, log *slog.Logger) bool {
	if _, err := os.Stat(wlTool); err != nil {
		return false
	}
	if _, err := os.Stat(stateDir + "/use-tdls"); err == nil {
		log.Warn("Wi-Fi: use-tdls is set, direct phone links (TDLS) stay as the driver set them")
		return false
	}
	return true
}
