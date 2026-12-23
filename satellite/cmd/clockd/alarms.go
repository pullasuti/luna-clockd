package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/output"
	"lenovo-satellite/internal/rtlsdr"
	"lenovo-satellite/internal/web"
)

// The clock's own alarms (internal/alarms has the list and the times). They
// work without Home Assistant once the clock knows the time: the clock has no
// battery clock (aml_vrtc starts at 2015 after a power cut), so nothing rings
// before the first time sync.
//
// While an alarm rings, the alarm button (or "stop") stops it and any other
// button snoozes it (Voice.SnoozeMinutes). Timers from Home Assistant ring the
// same way but have no snooze. An alarm nobody answers (its ring ends at the
// 5-minute limit) rings again after the snooze length, at most
// Voice.AlarmRepeats times (unanswered).
//
// "All alarms off" (the Home Assistant switch; the web backend has it for the
// web UI) silences every alarm without touching the list: nothing rings, no
// sunrise light, no next alarm (setAllOff; kept in state.json).
//
// Sunrise: an alarm with Sunrise set brings the night light up over the
// sunriseLead before it rings, when the room is dark. The light stays on after
// the alarm until a short alarm press (or sunriseKeep).

const (
	alarmLate   = 2 * time.Minute  // an alarm found later than this (clock off, time jump) is skipped
	alarmRamp   = 30 * time.Second // volume ramp at the start
	timeKnownY  = 2025
	sunriseLead = 10 * time.Minute
	sunriseKeep = 30 * time.Minute // the sunrise light turns itself off this long after the alarm
)

// alarmGroup is the mixer group of a ringing alarm or timer, its own so an
// announcement can turn it down (duckGain) without touching chimes and beeps
// in "alert".
const alarmGroup = "alarm"

// snoozeFor is the snooze length setting.
func (d *daemon) snoozeFor() time.Duration {
	m := d.cfg.Get().Voice.SnoozeMinutes
	if m <= 0 {
		m = 10
	}
	return time.Duration(m) * time.Minute
}

// alarmRepeats is how many times an unanswered alarm rings again.
func (d *daemon) alarmRepeats() int {
	return max(0, min(d.cfg.Get().Voice.AlarmRepeats, config.MaxAlarmRepeats))
}

type alarmCtl struct {
	d    *daemon
	path string

	mu       sync.Mutex
	list     alarms.List
	armed    time.Time // alarm times up to here have been handled
	snoozeAt time.Time
	snoozeOf alarms.Alarm
	// the snooze length can be stepped by pressing again right after
	// snoozing (stepSnooze): when it started, how long, the last press
	snoozeFrom, snoozeTouch time.Time
	snoozeLen               time.Duration
	// rerings: re-rings already scheduled for the alarm in the snooze slot
	// since its chain began (its first ring, or the last snooze by hand);
	// a stop ends the chain (unanswered)
	rerings  int
	allOff   bool         // every alarm silenced (vacation): the list stays as it is
	lastNext string       // last next-alarm value published
	sunFor   time.Time    // the alarm time a sunrise light is up for (zero = none)
	copies   *alarmCopies // the alarm music copies on the clock (alarmcopy.go; nil in tests)
}

func newAlarmCtl(d *daemon, path string) *alarmCtl {
	c := &alarmCtl{d: d, path: path}
	l, err := alarms.Load(path)
	if err != nil {
		d.log.Error("alarms file unreadable: starting without alarms (kept as .corrupt)", "err", err)
		_ = os.Rename(path, path+".corrupt")
		l = alarms.List{}
	}
	c.list = l
	if c.allOff = config.LoadState(d.statePath).AlarmsOff; c.allOff {
		d.log.Info("all alarms are switched off")
	}
	// the music copies (background): ones no alarm uses go, missing ones start
	// once a drive is mounted (usbMusicOpen; main's library loop calls ensure)
	c.copies = newAlarmCopies(filepath.Join(filepath.Dir(path), alarmCopyDir), d.log, d.usbMusicOpen)
	c.copies.profileList = func() []config.AlarmProfile { return d.cfg.Get().Voice.AlarmProfiles } // their usb: sounds and uploads count
	c.copies.sync(l)
	return c
}

func timeKnown(t time.Time) bool { return t.Year() >= timeKnownY }

// timeOK: the time is set (synced or by hand), so alarms may ring by it; an
// approximate time after a power cut is not (timeKeeper).
func (d *daemon) timeOK(now time.Time) bool {
	if d.tk == nil {
		return timeKnown(now)
	}
	return d.tk.ok(now)
}

func alarmSoundNames() map[string]bool {
	m := map[string]bool{}
	for k := range alarmSounds {
		m[k] = true
	}
	return m
}

// List is a copy of the alarms.
func (c *alarmCtl) List() alarms.List {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append(alarms.List{}, c.list...)
}

// Set replaces the alarms (web UI, Home Assistant). A profile an alarm
// names must exist, like an uploaded sound.
func (c *alarmCtl) Set(l alarms.List) error {
	l, err := l.Clean(alarmSoundNames())
	if err != nil {
		return err
	}
	v := c.d.cfg.Get().Voice
	for i, a := range l {
		if a.Profile != "" && a.Profile != alarms.ProfileNone {
			if _, ok := v.Profile(a.Profile); !ok {
				return fmt.Errorf("alarm %d: profile %q: no such profile", i+1, a.Profile)
			}
		}
		for _, u := range []struct{ what, s string }{{"sound", a.Sound}, {"speech", a.Speech}} {
			if id, ok := alarms.UploadIDOf(u.s); ok && !c.copies.hasUpload(id) {
				return fmt.Errorf("alarm %d: %s %q: no such upload (deleted?)", i+1, u.what, u.s)
			}
		}
	}
	if err := alarms.Save(c.path, l); err != nil {
		return err
	}
	c.mu.Lock()
	c.list = l
	if !c.snoozeAt.IsZero() && !c.has(c.snoozeOf.ID) {
		c.snoozeAt = time.Time{} // its alarm was deleted
	}
	c.mu.Unlock()
	c.d.log.Info("alarms saved", "count", len(l))
	c.copies.sync(l) // the music copies follow the list (background)
	c.publish(time.Now())
	return nil
}

func (c *alarmCtl) has(id string) bool {
	for _, a := range c.list {
		if a.ID == id {
			return true
		}
	}
	return false
}

// Next is the next ring (a snooze counts), for the face, web UI and HA; none
// while all alarms are off.
func (c *alarmCtl) Next(now time.Time) (time.Time, alarms.Alarm, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.allOff {
		return time.Time{}, alarms.Alarm{}, false
	}
	at, a, ok := c.list.Next(now)
	if !c.snoozeAt.IsZero() && (!ok || c.snoozeAt.Before(at)) {
		return c.snoozeAt, c.snoozeOf, true
	}
	return at, a, ok
}

func (c *alarmCtl) snoozed() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snoozeAt
}

func (c *alarmCtl) run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	c.publish(time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			c.tick(now)
		}
	}
}

// tick rings what is due since the last tick: with what its profile, the
// clock's defaults and its own settings add up to now (resolveAlarmAudio).
func (c *alarmCtl) tick(now time.Time) {
	c.sunrise(now)
	if due := c.due(now); due != nil {
		a := resolveAlarmAudio(*due, c.d.cfg.Get().Voice)
		if a.gone {
			c.d.log.Warn("alarm: its profile is gone, ringing without one", "alarm", due.Time, "label", due.Label, "profile", due.Profile)
		}
		attrs := []any{"time", due.Time, "label", due.Label}
		if a.profile != "" {
			attrs = append(attrs, "profile", a.profile)
		}
		c.d.log.Info("alarm ringing", attrs...)
		c.d.ring(a.sound, due.ID, a.fade, a.volume)
	}
	c.publish(now)
}

// due is the alarm (or snooze) to ring now, if any; it moves the handled
// mark on and turns off one-time alarms that have had their moment. With all
// alarms off nothing rings (a waiting snooze goes), but a one-time alarm
// whose moment passed is off like a missed one (it does not ring when the
// alarms come back on).
func (c *alarmCtl) due(now time.Time) *alarms.Alarm {
	if !c.d.timeOK(now) {
		return nil
	}
	c.mu.Lock()
	if !timeKnown(c.armed) {
		c.armed = now
	}
	var due *alarms.Alarm
	changed := false
	for i, a := range c.list {
		n := a.Next(c.armed)
		if n.IsZero() || now.Before(n) {
			continue
		}
		switch {
		case c.allOff:
			c.d.log.Info("alarm passed with all alarms off", "alarm", a.Time, "label", a.Label)
		case now.Sub(n) < alarmLate && due == nil:
			a := a
			due = &a
		default:
			c.d.log.Warn("alarm skipped: the clock was off or its time jumped", "alarm", a.Time, "due", n.Format(time.DateTime))
		}
		if !a.Repeats() {
			c.list[i].On = false // a one-time alarm has had its moment
			changed = true
		}
	}
	if !c.snoozeAt.IsZero() && !now.Before(c.snoozeAt) {
		if due == nil && !c.allOff && now.Sub(c.snoozeAt) < alarmLate {
			a := c.snoozeOf
			due = &a
		}
		c.snoozeAt = time.Time{}
	}
	if now.After(c.armed) {
		c.armed = now // never back: an hour repeated by DST does not ring twice
	}
	l := c.list
	c.mu.Unlock()
	if changed {
		if err := alarms.Save(c.path, l); err != nil {
			c.d.log.Error("alarms not saved", "err", err)
		}
	}
	return due
}

// snooze: the ringing alarm rings again in snoozeFor. By hand, so the re-ring
// chain starts over: should the snoozed ring go unanswered too, it rings
// again like a first ring.
func (c *alarmCtl) snooze(now time.Time, a alarms.Alarm) {
	n := c.d.snoozeFor()
	c.mu.Lock()
	c.snoozeAt, c.snoozeOf = now.Add(n), a
	c.snoozeFrom, c.snoozeTouch, c.snoozeLen = now, now, n
	c.rerings = 0
	c.mu.Unlock()
	c.d.log.Info("alarm snoozed", "until", now.Add(n).Format("15:04"))
	c.publish(now)
}

// unanswered: an alarm's ring ended by itself (the 5-minute limit) with nobody
// stopping or snoozing it. It rings again after the snooze length while the
// chain has re-rings left (Voice.AlarmRepeats, counted from the alarm's first
// ring or its last snooze by hand); then it has had its say. The re-ring
// waits in the snooze slot: the next alarm until then, gone with a stop.
func (c *alarmCtl) unanswered(now time.Time, id string) {
	if id == "" {
		return // a timer rings once
	}
	a, ok := c.byID(id)
	if !ok {
		return // its alarm was deleted meanwhile
	}
	n := c.d.snoozeFor()
	most := c.d.alarmRepeats()
	c.mu.Lock()
	if c.allOff {
		c.mu.Unlock()
		c.d.log.Info("alarm not answered: all alarms are off", "alarm", a.Time, "label", a.Label)
		return
	}
	if c.rerings >= most {
		c.rerings = 0
		c.mu.Unlock()
		c.d.log.Info("alarm not answered: no ring left", "alarm", a.Time, "label", a.Label)
		return
	}
	c.rerings++
	c.snoozeAt, c.snoozeOf = now.Add(n), a
	c.snoozeFrom, c.snoozeTouch, c.snoozeLen = now, time.Time{}, n // no stepSnooze: nobody is at the clock
	r := c.rerings
	c.mu.Unlock()
	c.d.log.Info("alarm not answered: rings again", "alarm", a.Time, "label", a.Label,
		"again", r, "of", most, "at", now.Add(n).Format("15:04"))
	c.publish(now)
}

// snoozeStepWindow: a press this soon after snoozing (or the last step)
// steps the snooze length instead of doing what the button does.
const snoozeStepWindow = 3 * time.Second

// stepSnooze: the next snooze length (5 more minutes, after 20 back to 5),
// counted from when it was snoozed. Only within snoozeStepWindow of the last
// press; reports the new length.
func (c *alarmCtl) stepSnooze(now time.Time) (time.Duration, bool) {
	c.mu.Lock()
	if c.snoozeAt.IsZero() || now.Sub(c.snoozeTouch) > snoozeStepWindow {
		c.mu.Unlock()
		return 0, false
	}
	n := c.snoozeLen.Round(5*time.Minute) + 5*time.Minute
	if n > 20*time.Minute {
		n = 5 * time.Minute
	}
	c.snoozeLen, c.snoozeTouch = n, now
	c.snoozeAt = c.snoozeFrom.Add(n)
	at := c.snoozeAt
	c.mu.Unlock()
	c.d.log.Info("snooze length stepped", "minutes", int(n.Minutes()), "until", at.Format("15:04"))
	c.publish(now)
	return n, true
}

// skip: skip (or no longer skip) the next ring of an alarm.
func (c *alarmCtl) skip(now time.Time, id string, on bool) error {
	l := c.List()
	for i := range l {
		if l[i].ID == id {
			l[i] = l[i].SkipNext(now, on)
			c.d.log.Info("alarm skip", "time", l[i].Time, "skip", l[i].Skip)
			return c.Set(l)
		}
	}
	return fmt.Errorf("no alarm %q", id)
}

func (c *alarmCtl) clearSnooze() {
	c.mu.Lock()
	c.snoozeAt = time.Time{}
	c.rerings = 0 // a stop ends the re-ring chain
	c.mu.Unlock()
	c.publish(time.Now())
}

// allOffOn: every alarm is silenced (vacation).
func (c *alarmCtl) allOffOn() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.allOff
}

// setAllOff silences every alarm or lets them ring again: nothing rings and
// no sunrise light comes on while it is on, and the next alarm is none; the
// list and each alarm's own switch stay as they are. On, a waiting snooze or
// re-ring goes. Kept in state.json (written only when the flag changes).
func (c *alarmCtl) setAllOff(on bool) error {
	c.setAllOffMem(on)
	return config.UpdateState(c.d.statePath, func(s *config.State) { s.AlarmsOff = on })
}

// setAllOffMem is setAllOff without the state write: the daemon's saver
// writes the flag (Home Assistant may send the switch as a stream).
func (c *alarmCtl) setAllOffMem(on bool) {
	c.mu.Lock()
	was := c.allOff
	c.allOff = on
	if on {
		c.snoozeAt, c.rerings = time.Time{}, 0
	}
	c.mu.Unlock()
	if was != on {
		if on {
			c.d.log.Info("all alarms switched off")
		} else {
			c.d.log.Info("alarms back on")
		}
	}
	c.publish(time.Now())
}

// publish updates the face icon and Home Assistant when the next alarm changes.
func (c *alarmCtl) publish(now time.Time) {
	at, _, ok := c.Next(now)
	v := ""
	if ok && c.d.timeOK(now) {
		v = at.Format(time.RFC3339)
	}
	c.mu.Lock()
	same := v == c.lastNext
	c.lastNext = v
	anyOn := !c.allOff && (c.list.AnyOn() || !c.snoozeAt.IsZero())
	c.mu.Unlock()
	if c.d.face != nil {
		c.d.face.setAlarmSet(anyOn)
	}
	if !same && c.d.hw.nextAlarm != nil {
		c.d.hw.nextAlarm.Set(v)
	}
}

// byID finds an alarm (for snoozing the one that rings).
func (c *alarmCtl) byID(id string) (alarms.Alarm, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, a := range c.list {
		if a.ID == id {
			return a, true
		}
	}
	if c.snoozeOf.ID == id {
		return c.snoozeOf, true
	}
	return alarms.Alarm{}, false
}

// sunrise starts the night light ramp before an alarm with Sunrise set (room
// dark), and ends it sunriseKeep after the alarm or when its alarm is gone
// (or all alarms are off).
func (c *alarmCtl) sunrise(now time.Time) {
	n := c.d.night
	if n == nil || !c.d.timeOK(now) {
		return
	}
	c.mu.Lock()
	var next time.Time
	if !c.allOff {
		for _, a := range c.list {
			if !a.Sunrise {
				continue
			}
			if t := a.Next(now); !t.IsZero() && (next.IsZero() || t.Before(next)) {
				next = t
			}
		}
	}
	sun := c.sunFor
	c.mu.Unlock()
	if !sun.IsZero() {
		if !n.sunriseOn() { // the night light was changed by hand: that wins
			c.mu.Lock()
			c.sunFor = time.Time{}
			c.mu.Unlock()
			return
		}
		gone := now.Before(sun) && !next.Equal(sun) // its alarm was turned off or changed
		if gone || now.Sub(sun) > sunriseKeep {
			c.endSunrise(gone)
		}
		return
	}
	if next.IsZero() || next.Sub(now) > sunriseLead {
		return
	}
	if _, dark := n.State(); !dark {
		return
	}
	c.mu.Lock()
	c.sunFor = next
	c.mu.Unlock()
	c.d.log.Info("sunrise light", "alarm", next.Format("15:04"))
	n.sunrise(next.Sub(now))
}

// endSunrise turns the sunrise light off (back to what the night schedule
// wants). Reports whether one was on.
func (c *alarmCtl) endSunrise(quick bool) bool {
	c.mu.Lock()
	on := !c.sunFor.IsZero()
	c.sunFor = time.Time{}
	c.mu.Unlock()
	if on && c.d.night != nil {
		c.d.log.Info("sunrise light off")
		dur := 3 * time.Second
		if quick {
			dur = time.Second
		}
		c.d.night.endSunrise(dur)
	}
	return on
}

// sunriseLit: a sunrise light is up and its alarm has rung (a short alarm
// press then dismisses the light).
func (c *alarmCtl) sunriseLit(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.sunFor.IsZero() && !now.Before(c.sunFor)
}

// ---- ringing (timers and alarms) ----

// ring starts the alarm sound (5 minutes at most). alarmID is "" for a timer.
// An FM sound ("fm:91.2") plays the radio; without a working radio the alarm
// rings with the timer sound. fade: minutes an alarm fades in (0 = the quick
// ramp). vol: the percent of the clock's volume the ring ramps up to (a
// profile's; 0 or 100 = all of it). Whatever sound ends up ringing, it rings
// with that fade and volume (the fallbacks pass them on).
func (d *daemon) ring(sound, alarmID string, fade, vol int) {
	if hz, radio := alarms.RadioHz(sound); radio {
		if d.ringRadio(hz, alarmID, fade, vol) {
			return
		}
		sound = ""
	}
	if path, usb := strings.CutPrefix(sound, "usb:"); usb {
		if d.ringUSB(path, alarmID, fade, vol) {
			return
		}
		sound = ""
	}
	if id, up := alarms.UploadIDOf(sound); up {
		if d.ringUpload(id, alarmID, fade, vol) {
			return
		}
		sound = ""
	}
	if sound == "" {
		sound = d.cfg.Get().Voice.AlarmSound
	}
	d.mu.Lock()
	if d.alarm != nil {
		d.mu.Unlock()
		return // already ringing
	}
	pcm := alarmTone(sound)
	d.log.Info("alarm: built-in sound", "sound", sound)
	var src output.Source = output.NewSamples(pcm, alarmRepeats(pcm))
	var ramp *rampSource
	if alarmID != "" {
		ramp = newRamp(src, fade, vol)
		src = ramp
	}
	stage := newGainStage(src)
	d.alarm = d.out.Play(stage, 1, alarmGroup)
	d.alarmStage = stage
	d.alarmID = alarmID
	v := d.alarm
	d.mu.Unlock()
	d.face.setRinging(true)
	d.face.wake(5 * time.Minute)
	d.publishRinging(true)
	go func() {
		<-v.Done()
		d.mu.Lock()
		current := d.alarm == v // not stopped or snoozed: ended by itself (the 5 minutes are over)
		if current {
			d.alarm, d.alarmStage, d.alarmID = nil, nil, ""
		}
		d.mu.Unlock()
		d.face.setRinging(false)
		d.publishRinging(false)
		d.updateLEDs()
		if current {
			d.ringEnded(time.Now(), alarmID)
		}
	}()
	d.updateLEDs()
	d.startSpeech(v, stage, ramp, alarmID)
}

// ringEnded: an alarm's ring ended by itself (the 5-minute limit) with nobody
// stopping or snoozing it: it may ring again (alarmCtl.unanswered). A timer
// (alarmID "") never does.
func (d *daemon) ringEnded(now time.Time, alarmID string) {
	d.mu.Lock()
	d.alarmEnded = now
	stopped := !d.lastStop.IsZero() && now.Sub(d.lastStop).Abs() < endGrace
	d.mu.Unlock()
	if stopped { // a stop came in while the ring was ending by itself
		d.log.Info("alarm stopped as it ended: no ringing again")
		return
	}
	if alarmID != "" && d.alarms != nil {
		d.alarms.unanswered(now, alarmID)
	}
}

// ringRadio rings with an FM station: the radio as an alarm voice (volume
// ramp, buttons, stop word and the 5-minute limit as for any alarm sound).
// False when the radio can't (no stick, a search runs); a stick that fails
// while ringing hands over to the timer sound. The station takes the tuner
// from whatever played; network listeners hear the alarm station.
func (d *daemon) ringRadio(hz int, alarmID string, fade, vol int) bool {
	node, _, err := rtlsdr.Find()
	if err != nil {
		d.log.Warn("alarm: no radio stick, ringing the timer sound", "mhz", float64(hz)/1e6)
		return false
	}
	d.mu.Lock()
	ringing := d.alarm != nil
	d.mu.Unlock()
	if ringing {
		return true
	}
	r := &d.radio
	r.mu.Lock()
	if r.searching {
		r.mu.Unlock()
		d.log.Warn("alarm: a station search runs, ringing the timer sound")
		return false
	}
	speaker := r.speaker
	r.haltLocked()
	q := make(chan struct{})
	r.quit, r.want, r.speaker = q, hz, true
	r.mu.Unlock()
	if speaker {
		d.stopMedia() // the radio played as media: the alarm takes the tuner
	}
	buf := output.NewBuffer(5)
	ramp := newRamp(buf, fade, vol)
	stage := newGainStage(ramp)
	d.mu.Lock()
	d.alarm = d.out.Play(stage, 1, alarmGroup)
	d.alarmStage = stage
	d.alarmID = alarmID
	v := d.alarm
	d.mu.Unlock()
	d.log.Info("alarm: radio", "mhz", float64(hz)/1e6)
	runErr := make(chan error, 1)
	go func() { runErr <- d.radioRun(node, hz, buf, q) }()
	limit := time.AfterFunc(alarmMs*time.Millisecond, func() { d.out.Stop(v) })
	d.face.setRinging(true)
	d.face.wake(5 * time.Minute)
	d.publishRinging(true)
	go func() {
		<-v.Done()
		limit.Stop()
		buf.Abort() // the run lets go of the stick (or plays on for listeners)
		d.mu.Lock()
		current := d.alarm == v // not stopped or snoozed: ended by itself
		if current {
			d.alarm, d.alarmStage, d.alarmID = nil, nil, ""
		}
		d.mu.Unlock()
		var err error
		select {
		case err = <-runErr:
		case <-time.After(2 * time.Second):
		}
		if current && err != nil {
			d.log.Warn("alarm: the radio failed, ringing the timer sound", "err", err)
			d.ring("", alarmID, fade, vol)
			return
		}
		d.face.setRinging(false)
		d.publishRinging(false)
		d.updateLEDs()
		if current {
			d.ringEnded(time.Now(), alarmID)
		}
	}()
	d.updateLEDs()
	d.startSpeech(v, stage, ramp, alarmID)
	return true
}

// ringUSB rings with an alarm's music file: the original on the USB drive,
// else the copy on the clock (alarmcopy.go). False without either: the
// timer sound rings, so a missing drive never costs the alarm.
func (d *daemon) ringUSB(path, alarmID string, fade, vol int) bool {
	if d.ringDrive(path, alarmID, fade, vol) {
		return true
	}
	return d.ringCopy(path, alarmID, fade, vol)
}

// usbAlarmWait: how long a music file may take to give its first audio (a
// drive spinning up) before the next sound rings instead.
const usbAlarmWait = 2 * time.Second

// ringFile rings with a music file from `from` ("USB drive", "copy on the
// clock"), repeated until the alarm stops (the 5-minute limit as for any
// alarm sound); open gives a fresh reader for every pass; the ring ramps up
// with fade and vol like the built-in tune. False when the file isn't there
// or gives no audio within wait: the caller rings the next sound. next runs
// when the file fails while ringing.
func (d *daemon) ringFile(from, path string, open func() (*os.File, error), wait time.Duration, alarmID string, fade, vol int, next func()) bool {
	d.mu.Lock()
	ringing := d.alarm != nil
	d.mu.Unlock()
	if ringing {
		return true
	}
	f, err := open()
	if err != nil {
		d.log.Warn("alarm: music file not available", "from", from, "file", path, "err", err)
		return false
	}
	src := newLoopSource(f, open)
	if !src.started(wait) {
		src.stop()
		d.log.Warn("alarm: no audio from the music file in time", "from", from, "file", path, "err", src.failure())
		return false
	}
	d.mu.Lock()
	if d.alarm != nil {
		d.mu.Unlock()
		src.stop()
		return true
	}
	ramp := newRamp(src, fade, vol)
	stage := newGainStage(ramp)
	d.alarm = d.out.Play(stage, 1, alarmGroup)
	d.alarmStage = stage
	d.alarmID = alarmID
	v := d.alarm
	d.mu.Unlock()
	d.log.Info("alarm: music", "from", from, "file", path)
	limit := time.AfterFunc(alarmMs*time.Millisecond, func() { d.out.Stop(v) })
	d.face.setRinging(true)
	d.face.wake(5 * time.Minute)
	d.publishRinging(true)
	go func() {
		<-v.Done()
		limit.Stop()
		src.stop()
		d.mu.Lock()
		current := d.alarm == v // not stopped or snoozed: ended by itself
		if current {
			d.alarm, d.alarmStage, d.alarmID = nil, nil, ""
		}
		d.mu.Unlock()
		if err := src.failure(); current && err != nil {
			d.log.Warn("alarm: the music file failed while ringing", "from", from, "file", path, "err", err)
			next()
			return
		}
		d.face.setRinging(false)
		d.publishRinging(false)
		d.updateLEDs()
		if current {
			d.ringEnded(time.Now(), alarmID)
		}
	}()
	d.updateLEDs()
	d.startSpeech(v, stage, ramp, alarmID)
	return true
}

// loopSource plays a file over and over: a producer decodes each pass into
// its own Buffer (the next one fills while the current one plays, so the
// repeat has no gap); Read moves on to the next buffer when one ends, and a
// buffer that ended is dropped: bufs holds only those stop() may still have
// to Abort, at most three (the one playing, the one queued and the one being
// made). It used to keep every pass: a short sound looping for the five
// minutes of an alarm held hundreds of 1.9 MB buffers.
type loopSource struct {
	next  chan *output.Buffer
	quit  chan struct{}
	first chan struct{} // closed at the first audio or the first failure
	cur   *output.Buffer

	mu    sync.Mutex
	bufs  []*output.Buffer // the live passes (see the type comment)
	err   error
	done  bool // the producer gave up (err says why)
	audio bool // the first pass gave audio
	once  sync.Once
}

func newLoopSource(f *os.File, open func() (*os.File, error)) *loopSource {
	l := &loopSource{next: make(chan *output.Buffer, 1), quit: make(chan struct{}), first: make(chan struct{})}
	go l.produce(f, open)
	return l
}

func (l *loopSource) produce(f *os.File, open func() (*os.File, error)) {
	firstOnce := sync.OnceFunc(func() { close(l.first) })
	defer firstOnce()
	fail := func(err error) {
		l.mu.Lock()
		l.err, l.done = err, true
		l.mu.Unlock()
	}
	for pass := 0; ; pass++ {
		if pass > 0 {
			var err error
			if f, err = open(); err != nil {
				fail(err)
				return
			}
		}
		b := output.NewBuffer(5)
		l.mu.Lock()
		l.bufs = append(l.bufs, b)
		l.mu.Unlock()
		select {
		case l.next <- b:
		case <-l.quit:
			f.Close()
			return
		}
		go func() { // the first audio, while Decode fills the buffer
			for i := 0; i < 100; i++ {
				if w, _ := b.Progress(); w > 0 {
					l.mu.Lock()
					l.audio = true
					l.mu.Unlock()
					firstOnce()
					return
				}
				time.Sleep(30 * time.Millisecond)
			}
		}()
		err := output.Decode(f, b)
		f.Close()
		if w, _ := b.Progress(); w == 0 { // nothing decoded: don't spin on a bad file
			if err == nil {
				err = fmt.Errorf("no audio in the file")
			}
			fail(err)
			return
		}
		select {
		case <-l.quit:
			return
		default:
		}
	}
}

// started waits for the first audio; false after a failure or the timeout.
func (l *loopSource) started(timeout time.Duration) bool {
	select {
	case <-l.first:
	case <-time.After(timeout):
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.audio
}

func (l *loopSource) Read(dst []float32) (int, bool) {
	for {
		if l.cur == nil {
			select {
			case l.cur = <-l.next:
			default:
				l.mu.Lock()
				over := l.done
				l.mu.Unlock()
				return 0, !over // the next pass is still opening: a short gap
			}
		}
		n, ok := l.cur.Read(dst)
		if ok || n > 0 {
			return n, true
		}
		ended := l.cur // closed by its decoder and drained: nothing waits on it, let it go
		l.mu.Lock()
		l.bufs = slices.DeleteFunc(l.bufs, func(b *output.Buffer) bool { return b == ended })
		l.mu.Unlock()
		l.cur = nil // this pass ended: on to the next
	}
}

func (l *loopSource) stop() {
	l.once.Do(func() {
		close(l.quit)
		l.mu.Lock()
		for _, b := range l.bufs {
			b.Abort()
		}
		l.mu.Unlock()
	})
}

// failure: why the file stopped playing (nil while it plays or after stop).
func (l *loopSource) failure() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

func (d *daemon) publishRinging(on bool) {
	if d.hw.alarmRinging != nil {
		d.hw.alarmRinging.Set(on)
	}
}

// ringingAlarm is the alarm ringing now ("" for none or a timer).
func (d *daemon) ringingAlarm() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.alarm == nil {
		return ""
	}
	return d.alarmID
}

// snoozeAlarm silences a ringing alarm for the snooze length; right after a
// snooze it steps the length instead (Home Assistant's Snooze pressed again).
func (d *daemon) snoozeAlarm() bool {
	id := d.ringingAlarm()
	if id == "" {
		return d.stepSnooze()
	}
	a, ok := d.alarms.byID(id)
	d.stopRinging()
	if ok {
		d.alarms.snooze(time.Now(), a)
		d.face.flash(fmt.Sprintf("%2d", int(d.snoozeFor().Minutes())), snoozeStepWindow)
	}
	return true
}

// stepSnooze: a button pressed again while the snooze minutes show steps the
// length (10 -> 15 -> 20 -> 5 ...); reports whether it did.
func (d *daemon) stepSnooze() bool {
	n, ok := d.alarms.stepSnooze(time.Now())
	if !ok {
		return false
	}
	d.out.Play(output.NewSamples(d.chimeTick, 0), 1, "alert")
	d.face.flash(fmt.Sprintf("%2d", int(n.Minutes())), snoozeStepWindow)
	return true
}

// rampSource raises the volume from `from` (relative to `to`) to `to` over
// its first total samples, and stays there. n counts what went through
// (atomic: the speech layer reads the ramp's level from its own goroutine).
type rampSource struct {
	src   output.Source
	n     atomic.Int64
	total int64
	from  float32 // where the ramp starts, as a share of to
	to    float32 // the alarm's full level: a profile's volume, 1 = the clock's
}

// newRamp is the alarm's start: from a quarter to full in 30 s, or with
// fade-in minutes from near silence (squared, so it creeps up as ears hear).
// "Full" is vol percent of the clock's volume (a profile's volume; 0 or 100
// = all of it): the start scales with it, so a quieter alarm creeps up too.
func newRamp(src output.Source, fade, vol int) *rampSource {
	to := float32(1)
	if vol > 0 && vol < 100 {
		to = float32(vol) / 100
	}
	if fade <= 0 {
		return &rampSource{src: src, total: int64(alarmRamp.Seconds() * output.Rate * output.Channels), from: 0.25, to: to}
	}
	return &rampSource{src: src, total: int64(fade * 60 * output.Rate * output.Channels), from: 0.02, to: to}
}

func (r *rampSource) Read(dst []float32) (int, bool) {
	n, ok := r.src.Read(dst)
	c := r.n.Load()
	for i := 0; i < n; i++ {
		s := c + int64(i)
		if s >= r.total {
			for ; i < n; i++ { // the ramp is through: the level stays at to
				dst[i] *= r.to
			}
			break
		}
		dst[i] *= r.gain(s) * r.to
	}
	r.n.Store(c + int64(n))
	return n, ok
}

// gain is the ramp's level at sample n: from to 1 (relative to to).
func (r *rampSource) gain(n int64) float32 {
	x := float32(n) / float32(r.total)
	if r.from < 0.25 {
		x *= x
	}
	return r.from + (1-r.from)*x
}

// level is the ramp's gain at the sample last read, relative to the alarm's
// full level (1 once the ramp is through): the speech clip over the sound
// follows it (alarmspeech.go).
func (r *rampSource) level() float32 {
	if r == nil {
		return 1
	}
	return r.gain(min(r.n.Load(), r.total))
}

// volume is the alarm's full level (a profile's volume; 1 = the clock's).
func (r *rampSource) volume() float32 {
	if r == nil {
		return 1
	}
	return r.to
}

// ---- web UI ----

func (b *webBackend) Alarms() any {
	c := b.d.alarms
	now := time.Now()
	at, a, ok := c.Next(now)
	next := map[string]any{}
	if ok {
		next = map[string]any{"at": at.Format(time.RFC3339), "id": a.ID, "label": a.Label}
	}
	sn := ""
	if s := c.snoozed(); !s.IsZero() {
		sn = s.Format(time.RFC3339)
	}
	// the music copies (alarmcopy.go): per usb: sound none/copying/ready/failed/too big,
	// and the budget, for the editor's copy line
	copies := c.copies.status()
	// can a radio alarm reach the stick now (else it rings the timer sound);
	// usb_mode says why not (the socket in device mode: adb)
	_, _, noStick := rtlsdr.Find()
	usbMode := ""
	if b.usb != nil {
		usbMode, _, _ = b.usb.mode()
	}
	return map[string]any{
		"radio_stick": noStick == nil, "usb_mode": usbMode,
		"today":  now.Format(time.DateOnly), // skip dates on or after it are still to come
		"alarms": c.List(), "next": next, "snoozed_until": sn, "ringing": b.d.ringingAlarm() != "",
		"all_off":    c.allOffOn(), // every alarm silenced (vacation); SetAlarmsOff / action alarms_off
		"time_known": b.d.timeOK(now), "snooze_minutes": int(b.d.snoozeFor().Minutes()), "max": alarms.Max,
		"music_copy": copies["states"], "music_copy_bytes": map[string]int64{"used": copies["used"].(int64), "max": copies["max"].(int64)},
	}
}

// SetAlarmsOff silences every alarm (vacation) or lets them ring again; the
// alarm list stays as it is. The answer to GET /api/alarms has it as "all_off".
func (b *webBackend) SetAlarmsOff(on bool) error { return b.d.setAlarmsOff(on) }

func (b *webBackend) SkipAlarm(id string, skip bool) error {
	return b.d.alarms.skip(time.Now(), id, skip)
}

func (b *webBackend) SetAlarms(raw json.RawMessage) error {
	var l alarms.List
	if err := json.Unmarshal(raw, &l); err != nil {
		return errors.New("alarms: " + err.Error())
	}
	return b.d.alarms.Set(l)
}

// Uploaded alarm sounds (alarmsound.go): the list, an upload (the file as
// the body, its role from ?role=: music unless asked otherwise), a role
// change and a delete. A refusal comes back as a web.StatusError with
// its status: 409 busy or in use, 415 not audio, 413 too big for the
// budget, 404 no such sound; the route answers a body over its limit with
// 413 itself, and a bad role (a plain error) with 400.
func (b *webBackend) Sounds() map[string]any { return b.d.alarms.copies.sounds() }

func (b *webBackend) SoundUpload(name, role string, body io.Reader) (map[string]any, error) {
	m, err := b.d.alarms.copies.upload(name, role, body, -1)
	return m, soundStatus(err)
}

// SoundRole sets an uploaded sound's role ("music" or "message") and
// answers the list; allowed while alarms or profiles use it.
func (b *webBackend) SoundRole(id, role string) (map[string]any, error) {
	m, err := b.d.alarms.copies.setRole(id, role)
	return m, soundStatus(err)
}

// SoundDelete removes an uploaded sound; refused (409) while an alarm's
// sound or speech is it, while an audio profile uses it, or while it is the
// clock's default speech (alarmCtl.deleteSound).
func (b *webBackend) SoundDelete(id string) error { return soundStatus(b.d.alarms.deleteSound(id)) }

// soundStatus gives a refusal the status the API answers with.
func soundStatus(err error) error {
	var se *web.StatusError
	if err == nil || errors.As(err, &se) {
		return err
	}
	switch {
	case errors.Is(err, errUploadBusy), errors.Is(err, errSoundInUse):
		return &web.StatusError{Code: http.StatusConflict, Err: err}
	case errors.Is(err, errNotAudio):
		return &web.StatusError{Code: http.StatusUnsupportedMediaType, Err: err}
	case errors.Is(err, errTooBig):
		return &web.StatusError{Code: http.StatusRequestEntityTooLarge, Err: err}
	case errors.Is(err, errNoSuchSound):
		return &web.StatusError{Code: http.StatusNotFound, Err: err}
	}
	return err
}

// ---- Home Assistant actions ----
//
// esphome.<clock>_set_alarm, _delete_alarm, _switch_alarm, _set_alarm_profile
// and _list_alarms. HA has no alarm ids, so an alarm is named by its label,
// or by its time when it has none. HA asks for every argument; "" picks the
// default.

var dayNames = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

// parseDays reads "once", "daily", "weekdays", "weekends" or a list of day
// names ("mon,wed,fri"; the first three letters count).
func parseDays(s string) ([]int, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	switch s {
	case "", "once":
		return nil, nil
	case "daily", "every day", "everyday", "all":
		return []int{0, 1, 2, 3, 4, 5, 6}, nil
	case "weekdays":
		return []int{1, 2, 3, 4, 5}, nil
	case "weekends":
		return []int{0, 6}, nil
	}
	var out []int
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		d, ok := dayNames[f[:min(3, len(f))]]
		if !ok {
			return nil, fmt.Errorf("days %q: use once, daily, weekdays, weekends or day names like mon,wed", s)
		}
		out = append(out, d)
	}
	return out, nil
}

// findAlarm: the alarm with this label (any case) or, failing that, this time.
func findAlarm(l alarms.List, name string) int {
	name = strings.TrimSpace(name)
	for i, a := range l {
		if a.Label != "" && strings.EqualFold(a.Label, name) {
			return i
		}
	}
	if h, m, err := (alarms.Alarm{Time: name}).HM(); err == nil {
		want := fmt.Sprintf("%02d:%02d", h, m)
		for i, a := range l {
			if a.Time == want {
				return i
			}
		}
	}
	return -1
}

// setAlarm adds an alarm, or changes the one with the same label (or, with no
// label, the same time). A changed alarm keeps its sound, speech, profile
// and sunrise setting; a new one takes the clock's default profile.
func setAlarm(l alarms.List, tm, days, label string) (alarms.List, error) {
	ds, err := parseDays(days)
	if err != nil {
		return nil, err
	}
	a := alarms.Alarm{Time: strings.TrimSpace(tm), Days: ds, On: true, Label: strings.TrimSpace(label)}
	if _, _, err := a.HM(); err != nil {
		return nil, err
	}
	key := a.Label
	if key == "" {
		key = a.Time
	}
	l = append(alarms.List{}, l...)
	if i := findAlarm(l, key); i >= 0 && (a.Label != "" || l[i].Label == "") {
		a.ID, a.Sound, a.Speech, a.SpeechEvery, a.Profile, a.Sunrise = l[i].ID, l[i].Sound, l[i].Speech, l[i].SpeechEvery, l[i].Profile, l[i].Sunrise
		l[i] = a
		return l, nil
	}
	return append(l, a), nil
}

func (d *daemon) alarmActions() []*esphome.Action {
	c := d.alarms
	str := func(n string) esphome.Arg { return esphome.Arg{Name: n, Type: esphome.ArgString} }
	return []*esphome.Action{{
		Name: "set_alarm",
		Args: []esphome.Arg{str("time"), str("days"), str("label")},
		Run: func(call esphome.Call) (any, error) {
			l, err := setAlarm(c.List(), call.String("time"), call.String("days"), call.String("label"))
			if err == nil {
				err = c.Set(l)
			}
			if err != nil {
				d.log.Warn("home assistant: alarm not set", "err", err)
				return nil, err
			}
			d.log.Info("home assistant: alarm set", "time", call.String("time"), "days", call.String("days"))
			return nil, nil
		},
	}, {
		Name: "delete_alarm",
		Args: []esphome.Arg{str("alarm")},
		Run: func(call esphome.Call) (any, error) {
			l := c.List()
			i := findAlarm(l, call.String("alarm"))
			if i < 0 {
				return nil, fmt.Errorf("no alarm %q (give its label or HH:MM)", call.String("alarm"))
			}
			d.log.Info("home assistant: alarm deleted", "time", l[i].Time)
			return nil, c.Set(append(l[:i], l[i+1:]...))
		},
	}, {
		Name: "switch_alarm",
		Args: []esphome.Arg{str("alarm"), {Name: "on", Type: esphome.ArgBool}},
		Run: func(call esphome.Call) (any, error) {
			l := c.List()
			i := findAlarm(l, call.String("alarm"))
			if i < 0 {
				return nil, fmt.Errorf("no alarm %q (give its label or HH:MM)", call.String("alarm"))
			}
			l[i].On = call.Bool("on")
			d.log.Info("home assistant: alarm switched", "time", l[i].Time, "on", l[i].On)
			return nil, c.Set(l)
		},
	}, {
		// an alarm's profile: a profile's name (any case), "none" (no profile
		// for this alarm) or "" (the clock's default); alarmprofile.go
		Name: "set_alarm_profile",
		Args: []esphome.Arg{str("alarm"), str("profile")},
		Run: func(call esphome.Call) (any, error) {
			l, err := setAlarmProfile(c.List(), d.cfg.Get().Voice, call.String("alarm"), call.String("profile"))
			if err == nil {
				err = c.Set(l)
			}
			if err != nil {
				d.log.Warn("home assistant: alarm profile not set", "err", err)
				return nil, err
			}
			d.log.Info("home assistant: alarm profile set", "alarm", call.String("alarm"), "profile", call.String("profile"))
			return nil, nil
		},
	}, {
		Name:    "list_alarms",
		Answers: true,
		Run: func(esphome.Call) (any, error) {
			at, a, ok := c.Next(time.Now())
			next := map[string]any{}
			if ok {
				next = map[string]any{"at": at.Format(time.RFC3339), "label": a.Label, "time": a.Time}
			}
			v := d.cfg.Get().Voice
			return map[string]any{"alarms": alarmListJSON(c.List(), v), "next": next, "default_profile": alarmProfileOption(v)}, nil
		},
	}}
}
