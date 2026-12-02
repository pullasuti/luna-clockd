package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // timezone rules without relying on the firmware's zoneinfo

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/proto"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/timesync"
)

// timeKeeper owns the system clock and records the zone Home Assistant sends
// (the zone itself is set at start, see zone.go).
//
// Sources (config.time_source):
//   - homeassistant: GetTimeRequest on every API connection and every 6 h
//   - ntp: SNTP from config.ntp_server only (never a built-in server)
//   - both: either, whichever answers
//   - none: leave the clock alone
//
// Whether the time is set (alarms ring only then): a real sync or a time set
// by hand. The clock has no battery RTC, so (Engineering Notes 2026-11-30):
//   - a clockd restart keeps the kernel clock; "set" is kept in timeSetPath
//     (RAM), with the last source;
//   - a soft reboot keeps aml_vrtc's count, which clockd writes at every set,
//     so a boot with a known year counts as set;
//   - a power cut starts at 2015: the clock goes to the newest of the stamp
//     file (touched hourly while set) and the state files' times, as an
//     approximate time that is not "set": the face blinks, alarms wait.
type timeKeeper struct {
	log       *slog.Logger
	cfg       *config.Store
	statePath string

	timeSetPath string // RAM: "set" across clockd restarts
	stampPath   string // flash: mtime touched hourly while set (no content writes)
	rtcDev      string

	mu       sync.Mutex
	conn     *esphome.Conn
	asked    map[*esphome.Conn]bool
	lastSync time.Time
	lastSrc  string
	set      bool      // the time is real (synced or set by hand)
	approx   bool      // restored after a power cut, not set
	stampAt  time.Time // last stamp touch (monotonic)
	rtcWarn  bool      // an RTC write failure is logged once

	restart func() // restart clockd (a new zone takes effect on restart)
}

const (
	timeSetFile = "/tmp/clockd-time-set"
	stampEvery  = time.Hour
)

func newTimeKeeper(log *slog.Logger, cfg *config.Store, statePath string) *timeKeeper {
	tk := &timeKeeper{log: log, cfg: cfg, statePath: statePath, asked: map[*esphome.Conn]bool{},
		timeSetPath: timeSetFile, stampPath: filepath.Join(filepath.Dir(statePath), "time.stamp"),
		rtcDev: timesync.RTCDevice}
	if startZone == "" {
		log.Info("timezone", "tz", "UTC", "note", "no zone from Home Assistant yet")
	} else {
		log.Info("timezone", "tz", startZone)
	}
	return tk
}

func (tk *timeKeeper) useHA() bool {
	s := tk.cfg.Get().TimeSource
	return s == config.TimeHomeAssistant || s == config.TimeBoth
}

func (tk *timeKeeper) useNTP() bool {
	c := tk.cfg.Get()
	return (c.TimeSource == config.TimeNTP || c.TimeSource == config.TimeBoth) && c.NTPServer != ""
}

// Now is the current local time (time.Local is the clock's zone, zone.go).
func (tk *timeKeeper) Now() time.Time { return time.Now() }

// boot decides at start whether the time is set (see the type) and brings an
// approximate time back after a power cut. Before anything reads the time.
func (tk *timeKeeper) boot() {
	now := time.Now()
	if b, err := os.ReadFile(tk.timeSetPath); err == nil && timeKnown(now) {
		// a clockd restart: "<unix seconds> <source>"
		at, src, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
		sec, _ := strconv.ParseInt(at, 10, 64)
		tk.mu.Lock()
		tk.set, tk.lastSrc = true, src
		if sec > 0 {
			tk.lastSync = time.Unix(sec, 0)
		}
		tk.mu.Unlock()
		return
	}
	if timeKnown(now) {
		// only clockd writes the RTC, and only with a set time
		tk.log.Info("time kept over the reboot (RTC)", "local_time", now.Format(time.DateTime))
		tk.markSet("RTC", false)
		return
	}
	at := tk.lastKnown()
	if !timeKnown(at) {
		tk.log.Warn("time not set: no saved time to start from", "local_time", now.Format(time.DateTime))
		return
	}
	if err := timesync.Set(at); err != nil {
		tk.log.Warn("time not set: restoring the saved time failed", "err", err)
		return
	}
	tk.mu.Lock()
	tk.approx = true
	tk.mu.Unlock()
	tk.log.Warn("time not set: approximate time from before the power cut until a sync or a time set by hand",
		"local_time", at.Format(time.DateTime))
}

// lastKnown is the newest of the stamp's and the state files' times: when
// the clock last knew the time (up to stampEvery plus the downtime ago).
func (tk *timeKeeper) lastKnown() time.Time {
	dir := filepath.Dir(tk.statePath)
	var t time.Time
	for _, n := range []string{tk.stampPath, tk.statePath, filepath.Join(dir, "config.json"),
		filepath.Join(dir, "alarms.json"), filepath.Join(dir, "sessions.json")} {
		if fi, err := os.Stat(n); err == nil && fi.ModTime().After(t) {
			t = fi.ModTime()
		}
	}
	return t
}

// markSet records a real time from src: "set" (RAM), the RTC, and the stamp
// when it is due. stepped: the clock was just changed (stamp again at once).
func (tk *timeKeeper) markSet(src string, stepped bool) {
	now := time.Now()
	tk.mu.Lock()
	tk.set, tk.approx = true, false
	tk.lastSync, tk.lastSrc = now, src
	stamp := stepped || tk.stampAt.IsZero() || time.Since(tk.stampAt) >= stampEvery
	if stamp {
		tk.stampAt = now
	}
	tk.mu.Unlock()
	_ = os.WriteFile(tk.timeSetPath, []byte(strconv.FormatInt(now.Unix(), 10)+" "+src+"\n"), 0o600)
	if src != "RTC" {
		if err := timesync.WriteRTC(tk.rtcDev, now); err != nil {
			tk.mu.Lock()
			warn := !tk.rtcWarn
			tk.rtcWarn = true
			tk.mu.Unlock()
			if warn {
				tk.log.Warn("RTC not written: the time will not survive a reboot", "err", err)
			}
		}
	}
	if stamp {
		tk.touchStamp(now)
	}
}

// touchStamp moves the stamp file's time to now: one inode update, no data.
func (tk *timeKeeper) touchStamp(now time.Time) {
	if err := os.Chtimes(tk.stampPath, now, now); os.IsNotExist(err) {
		if err = os.WriteFile(tk.stampPath, nil, 0o600); err == nil {
			err = os.Chtimes(tk.stampPath, now, now)
		}
		if err != nil {
			tk.log.Warn("time stamp", "err", err)
		}
	} else if err != nil {
		tk.log.Warn("time stamp", "err", err)
	}
}

// ok reports whether the time is real enough to ring alarms by. With the
// source "none" something else keeps the clock: any plausible year will do,
// except our own approximate one after a power cut.
func (tk *timeKeeper) ok(now time.Time) bool {
	if !timeKnown(now) {
		return false
	}
	none := tk.cfg.Get().TimeSource == config.TimeNone
	tk.mu.Lock()
	defer tk.mu.Unlock()
	return tk.set || none && !tk.approx
}

// approximate reports a time restored after a power cut (not set yet).
func (tk *timeKeeper) approximate() bool {
	tk.mu.Lock()
	defer tk.mu.Unlock()
	return tk.approx && !tk.set
}

// setByHand sets the clock to t (the web UI) and counts it as set; a later
// Home Assistant or NTP sync corrects it as usual.
func (tk *timeKeeper) setByHand(t time.Time) error {
	if !timeKnown(t) || t.Year() > 2100 {
		return fmt.Errorf("implausible time %s", t.Format(time.DateTime))
	}
	if err := timesync.Set(t); err != nil {
		return err
	}
	tk.log.Info("clock set", "source", "by hand", "local_time", t.Local().Format(time.DateTime))
	tk.markSet("by hand", true)
	return nil
}

// saveZone records the zone Home Assistant sent.
func (tk *timeKeeper) saveZone(name string) {
	if name == "" || name == config.LoadState(tk.statePath).Timezone {
		return
	}
	if _, err := timesync.LoadZone(name); err != nil {
		tk.log.Warn("unknown timezone", "tz", name, "err", err)
		return
	}
	if err := config.UpdateState(tk.statePath, func(st *config.State) { st.Timezone = name }); err != nil {
		tk.log.Warn("save state", "err", err)
		return
	}
	tk.checkZone()
}

// checkZone restarts clockd when the zone in use (setting, else HA's) is no
// longer the one it started with.
func (tk *timeKeeper) checkZone() {
	z := effectiveZone(tk.cfg.Get().Timezone, config.LoadState(tk.statePath).Timezone)
	if z == startZone {
		return
	}
	tk.log.Info("timezone changed: restarting clockd", "from", startZone, "to", z)
	if tk.restart != nil {
		go func() { time.Sleep(time.Second); tk.restart() }()
	}
}

func (tk *timeKeeper) apply(src string, offset time.Duration) {
	stepped, err := timesync.Step(offset, 500*time.Millisecond)
	if err != nil {
		tk.log.Warn("set clock", "source", src, "err", err)
		return
	}
	tk.markSet(src, stepped)
	if stepped {
		tk.log.Info("clock set", "source", src, "offset", offset.Round(time.Millisecond))
	} else {
		tk.log.Debug("clock in sync", "source", src, "offset", offset.Round(time.Millisecond))
	}
}

// Handle is an esphome Handler: it asks every new API connection for the time
// and applies the answer.
func (tk *timeKeeper) Handle(ctx context.Context, c *esphome.Conn, msg proto.Message) error {
	switch m := msg.(type) {
	case *api.DeviceInfoRequest, *api.ListEntitiesRequest, *api.SubscribeStatesRequest:
		tk.mu.Lock()
		first := !tk.asked[c]
		tk.asked[c] = true
		tk.conn = c
		tk.mu.Unlock()
		if first && tk.useHA() {
			go tk.request(c)
		}
	case *api.GetTimeResponse:
		tk.saveZone(m.GetTimezone())
		if tk.useHA() && m.GetEpochSeconds() > 0 {
			ha := time.Unix(int64(m.GetEpochSeconds()), 0)
			// whole-second resolution: only step when off by more than a second
			if off := time.Until(ha); off > time.Second || off < -time.Second {
				tk.apply("homeassistant", off)
			} else {
				tk.markSet("homeassistant", false)
			}
		}
	}
	return nil
}

func (tk *timeKeeper) ConnClosed(c *esphome.Conn) {
	tk.mu.Lock()
	delete(tk.asked, c)
	if tk.conn == c {
		tk.conn = nil
	}
	tk.mu.Unlock()
}

func (tk *timeKeeper) request(c *esphome.Conn) {
	time.Sleep(500 * time.Millisecond) // let the handshake finish
	if err := c.Send(&api.GetTimeRequest{}); err != nil {
		tk.log.Debug("time request", "err", err)
	}
}

// Run polls NTP (when configured) and refreshes Home Assistant time every 6 h.
func (tk *timeKeeper) Run(ctx context.Context) {
	nextNTP, nextHA := time.Now(), time.Now().Add(6*time.Hour)
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		if tk.useNTP() && !time.Now().Before(nextNTP) {
			c := tk.cfg.Get()
			off, rtt, err := timesync.QueryNTP(c.NTPServer, 3*time.Second)
			if err != nil {
				tk.log.Warn("NTP query failed", "server", c.NTPServer, "err", err)
				nextNTP = time.Now().Add(time.Minute)
			} else {
				tk.log.Debug("NTP", "server", c.NTPServer, "offset", off, "rtt", rtt)
				tk.apply("ntp "+c.NTPServer, off)
				nextNTP = time.Now().Add(time.Duration(c.NTPIntervalMinutes) * time.Minute)
			}
		}
		tk.mu.Lock()
		stamp := tk.set && time.Since(tk.stampAt) >= stampEvery
		if stamp {
			tk.stampAt = time.Now()
		}
		tk.mu.Unlock()
		if stamp {
			tk.touchStamp(time.Now())
		}
		if tk.useHA() && !time.Now().Before(nextHA) {
			tk.mu.Lock()
			c := tk.conn
			tk.mu.Unlock()
			if c != nil {
				go tk.request(c)
			}
			nextHA = time.Now().Add(6 * time.Hour)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// syncNow asks Home Assistant (and the NTP server, if configured) right away.
func (tk *timeKeeper) syncNow() {
	tk.mu.Lock()
	c := tk.conn
	tk.mu.Unlock()
	if c != nil && tk.useHA() {
		go tk.request(c)
	}
	if tk.useNTP() {
		go func() {
			srv := tk.cfg.Get().NTPServer
			off, _, err := timesync.QueryNTP(srv, 3*time.Second)
			if err != nil {
				tk.log.Warn("NTP query failed", "server", srv, "err", err)
				return
			}
			tk.apply("ntp "+srv, off)
		}()
	}
}
