package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/output"
)

// testAlarmCtl is the alarm engine on a bare daemon with its files (alarms.json,
// state.json, config.json) in a temporary directory.
func testAlarmCtl(t *testing.T, l alarms.List) *alarmCtl {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: slog.New(slog.NewTextHandler(io.Discard, nil)), cfg: cfg,
		statePath: filepath.Join(dir, "state.json")}
	d.initSavers() // setAlarmsOff saves through them
	c := &alarmCtl{d: d, path: filepath.Join(dir, "alarms.json"), list: l}
	d.alarms = c
	return c
}

// alarmAt is a clock time on Wednesday 2026-11-25.
func alarmAt(h, m int) time.Time { return time.Date(2026, 11, 25, h, m, 0, 0, time.Local) }

func TestAlarmDue(t *testing.T) {
	at := func(h, m, s int) time.Time { return time.Date(2026, 11, 11, h, m, s, 0, time.Local) }
	c := testAlarmCtl(t, alarms.List{
		{ID: "d", Time: "07:00", Days: []int{0, 1, 2, 3, 4, 5, 6}, On: true},
		{ID: "o", Time: "07:30", On: true},
	})
	if c.due(time.Date(2015, 1, 1, 7, 0, 0, 0, time.Local)) != nil {
		t.Fatal("rang with the time unknown")
	}
	if a := c.due(at(6, 59, 59)); a != nil {
		t.Fatalf("early: %+v", a)
	}
	if a := c.due(at(7, 0, 0)); a == nil || a.ID != "d" {
		t.Fatalf("7:00: %+v", a)
	}
	if a := c.due(at(7, 0, 1)); a != nil {
		t.Fatalf("rang twice: %+v", a)
	}
	// clockd busy or the clock suspended for 10 minutes: the one-time 7:30 alarm is skipped and turned off
	c.due(at(7, 20, 0))
	if a := c.due(at(7, 40, 0)); a != nil {
		t.Fatalf("late alarm rang: %+v", a)
	}
	if l := c.List(); l[1].On {
		t.Error("missed one-time alarm still on")
	}
	// snooze
	c.snoozeAt, c.snoozeOf = at(7, 50, 0), alarms.Alarm{ID: "d", Time: "07:00"}
	if a := c.due(at(7, 50, 0)); a == nil || a.ID != "d" || !c.snoozed().IsZero() {
		t.Fatalf("snooze: %+v", a)
	}
	// a time jump back (DST) does not ring the same alarm again
	c2 := testAlarmCtl(t, alarms.List{{ID: "d", Time: "07:00", Days: []int{0, 1, 2, 3, 4, 5, 6}, On: true}})
	c2.due(at(7, 0, 0))
	if a := c2.due(at(6, 59, 0)); a != nil {
		t.Fatal("prepared to ring again after the jump back")
	}
	if a := c2.due(at(7, 0, 0)); a != nil {
		t.Fatalf("rang again after a jump back: %+v", a)
	}
}

func TestRampSource(t *testing.T) {
	src := &rampSource{src: constSource{}, total: 100, from: 0.25, to: 1}
	buf := make([]float32, 200)
	src.Read(buf)
	if buf[0] != 0.25 || buf[99] < 0.99 || buf[150] != 1 {
		t.Errorf("ramp %v %v %v", buf[0], buf[99], buf[150])
	}
	// fade-in: from near silence, a quarter of the way still quiet
	f := newRamp(constSource{}, 2, 100)
	if f.total != 2*60*48000*2 {
		t.Fatalf("fade total %d", f.total)
	}
	buf = make([]float32, f.total+10)
	f.Read(buf)
	if q := buf[f.total/4]; buf[0] > 0.03 || q > 0.1 || buf[f.total-1] < 0.99 || buf[f.total+5] != 1 {
		t.Errorf("fade %v %v %v", buf[0], q, buf[f.total-1])
	}
	// level: the gain at the sample last read (the speech clip follows it);
	// a nil ramp is full volume
	s := &rampSource{src: constSource{}, total: 100, from: 0.25, to: 1}
	if l := s.level(); l != 0.25 {
		t.Errorf("level before anything was read: %v", l)
	}
	s.Read(make([]float32, 50))
	if l := s.level(); l < 0.62 || l > 0.63 {
		t.Errorf("level halfway: %v, want 0.625", l)
	}
	s.Read(make([]float32, 150))
	if l := s.level(); l != 1 {
		t.Errorf("level after the ramp: %v", l)
	}
	var none *rampSource
	if none.level() != 1 || none.volume() != 1 {
		t.Error("a nil ramp's level is not 1")
	}
}

type constSource struct{}

func (constSource) Read(dst []float32) (int, bool) {
	for i := range dst {
		dst[i] = 1
	}
	return len(dst), true
}

// pressing again right after a snooze steps its length 10 -> 15 -> 20 -> 5,
// counted from the snooze; later presses don't
func TestStepSnooze(t *testing.T) {
	c := testAlarmCtl(t, alarms.List{{ID: "a", Time: "07:00", Days: []int{1}, On: true}})
	t0 := time.Date(2026, 11, 23, 7, 0, 0, 0, time.Local)
	c.snoozeAt, c.snoozeOf = t0.Add(10*time.Minute), c.list[0]
	c.snoozeFrom, c.snoozeTouch, c.snoozeLen = t0, t0, 10*time.Minute
	want := []int{15, 20, 5, 10}
	for i, m := range want {
		now := t0.Add(time.Duration(i+1) * time.Second)
		n, ok := c.stepSnooze(now)
		if !ok || int(n.Minutes()) != m || !c.snoozeAt.Equal(t0.Add(n)) {
			t.Fatalf("step %d: %v %v, rings %v; want %d min from the snooze", i+1, n, ok, c.snoozeAt, m)
		}
	}
	if _, ok := c.stepSnooze(t0.Add(4*time.Second + snoozeStepWindow + time.Millisecond)); ok {
		t.Error("stepped after the window")
	}
	c.snoozeAt = time.Time{}
	if _, ok := c.stepSnooze(t0); ok {
		t.Error("stepped without a snooze")
	}
}

// skip: the next ring of the alarm is left out, and back
func TestAlarmSkip(t *testing.T) {
	c := testAlarmCtl(t, alarms.List{{ID: "w", Time: "06:45", Days: []int{1, 2, 3, 4, 5}, On: true}})
	if err := c.skip(time.Now(), "w", true); err != nil {
		t.Fatal(err)
	}
	if !c.List()[0].Skipping(time.Now()) {
		t.Error("not skipping")
	}
	if err := c.skip(time.Now(), "w", false); err != nil || c.List()[0].Skip != "" {
		t.Errorf("unskip: %v %q", err, c.List()[0].Skip)
	}
	if c.skip(time.Now(), "nope", true) == nil {
		t.Error("unknown alarm skipped")
	}
}

// An alarm nobody answers (its ring ends by itself at the 5-minute limit)
// rings again after the snooze length, at most Voice.AlarmRepeats times (the
// default 2: 07:00, 07:15, 07:30), then stays quiet. The re-ring is the next
// alarm until then, and no button step moves it.
func TestAlarmRingsAgainWhenUnanswered(t *testing.T) {
	daily := []int{0, 1, 2, 3, 4, 5, 6}
	c := testAlarmCtl(t, alarms.List{{ID: "a", Time: "07:00", Days: daily, On: true}})
	rings := 0
	// ring: what tick() does at now (the tick a second before arms the
	// clock); the ring ends by itself five minutes later (the 5-minute
	// limit, nobody answered)
	ring := func(now time.Time) {
		t.Helper()
		c.due(now.Add(-time.Second))
		if a := c.due(now); a != nil {
			rings++
			c.d.ringEnded(now.Add(alarmMs*time.Millisecond), a.ID)
		}
	}
	ring(alarmAt(7, 0))
	if at := c.snoozed(); !at.Equal(alarmAt(7, 15)) {
		t.Fatalf("after the first ring: rings again at %v, want 07:15", at)
	}
	if _, _, ok := c.Next(alarmAt(7, 5)); !ok {
		t.Error("the re-ring is not shown as the next alarm")
	}
	if _, ok := c.stepSnooze(alarmAt(7, 5)); ok {
		t.Error("a re-ring was stepped like a snooze")
	}
	ring(alarmAt(7, 15))
	if at := c.snoozed(); !at.Equal(alarmAt(7, 30)) {
		t.Fatalf("after the second ring: rings again at %v, want 07:30", at)
	}
	ring(alarmAt(7, 30))
	if at := c.snoozed(); !at.IsZero() {
		t.Fatalf("a fourth ring scheduled at %v (two re-rings is the default)", at)
	}
	ring(alarmAt(7, 45))
	if rings != 3 {
		t.Errorf("%d rings, want 3", rings)
	}

	// AlarmRepeats 0: the old behaviour, one ring
	c = testAlarmCtl(t, alarms.List{{ID: "a", Time: "07:00", Days: daily, On: true}})
	c.d.cfg.Update(func(x *config.Config) { x.Voice.AlarmRepeats = 0 })
	ring(alarmAt(7, 0))
	if !c.snoozed().IsZero() {
		t.Fatalf("AlarmRepeats 0: rings again at %v", c.snoozed())
	}

	// A stop ends the chain; the alarm's next ring starts a new one
	c = testAlarmCtl(t, alarms.List{{ID: "a", Time: "07:00", Days: daily, On: true}})
	rings = 0
	ring(alarmAt(7, 0))
	ring(alarmAt(7, 15))
	c.clearSnooze() // what the alarm button, "stop" and HA's Stop alarm do
	if !c.snoozed().IsZero() {
		t.Fatalf("the re-ring waits on after a stop: %v", c.snoozed())
	}
	ring(alarmAt(7, 30))
	if rings != 2 {
		t.Errorf("%d rings after the stop, want 2", rings)
	}
	next := alarmAt(7, 0).AddDate(0, 0, 1)
	ring(next)
	if at := c.snoozed(); !at.Equal(next.Add(15 * time.Minute)) {
		t.Fatalf("the next day: rings again at %v", at)
	}
	ring(next.Add(15 * time.Minute))
	ring(next.Add(30 * time.Minute))
	if !c.snoozed().IsZero() || rings != 5 {
		t.Errorf("after a stop the chain has its full count again: rings %d, waiting %v", rings, c.snoozed())
	}

	// A snooze by hand ends the chain too; the snoozed ring starts a new one
	// (it rings again if nobody answers it)
	c = testAlarmCtl(t, alarms.List{{ID: "a", Time: "07:00", Days: daily, On: true}})
	ring(alarmAt(7, 0))
	ring(alarmAt(7, 15)) // two re-rings scheduled: the chain is used up
	c.snooze(time.Now(), alarms.Alarm{ID: "a", Time: "07:00"})
	if at := c.snoozed(); at.IsZero() || time.Until(at) < 9*time.Minute {
		t.Fatalf("snoozed until %v", at)
	}
	// snoozeRang: the snoozed ring sounds and ends by itself, unanswered
	snoozeRang := 0
	snoozeRing := func() {
		t.Helper()
		at := c.snoozed().Add(time.Second)
		if a := c.due(at); a == nil || a.ID != "a" {
			t.Fatalf("the snoozed ring did not sound: %+v", a)
		}
		snoozeRang++
		c.d.ringEnded(at.Add(alarmMs*time.Millisecond), "a")
	}
	snoozeRing()
	snoozeRing()
	if snoozeRang != 2 || c.snoozed().IsZero() {
		t.Fatalf("after the snooze %d rings, waiting %v: the snoozed ring should ring again like a first one", snoozeRang, c.snoozed())
	}
	snoozeRing()
	if !c.snoozed().IsZero() {
		t.Fatal("a third re-ring after the snooze")
	}

	// an alarm deleted while it waits does not ring again
	c = testAlarmCtl(t, alarms.List{{ID: "a", Time: "07:00", Days: daily, On: true}})
	c.d.ringEnded(alarmAt(7, 5), "gone")
	if !c.snoozed().IsZero() {
		t.Error("an unknown alarm rings again")
	}
}

// A timer from Home Assistant rings once: only an alarm (with an id) rings
// again. The hook sits where a ring ends by itself (the mixer drops the
// finished source, the 5-minute limit stops the radio); a ring stopped by
// hand is answered.
func TestTimerDoesNotRingAgain(t *testing.T) {
	c := testAlarmCtl(t, alarms.List{{ID: "a", Time: "07:00", On: true}})
	d := c.d
	d.out, d.face, d.alarms = output.New(d.log), &face{}, c
	// start a ring and let it end by itself (what the 5-minute limit does)
	start := func(id string) {
		t.Helper()
		d.ring("", id, 0, 100)
		d.mu.Lock()
		v := d.alarm
		d.mu.Unlock()
		if v == nil {
			t.Fatal("nothing rings")
		}
		d.out.Stop(v) // the mixer does the same when the samples are over
		deadline := time.Now().Add(2 * time.Second)
		for d.ringingAlarm() != "" && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if d.ringingAlarm() != "" {
			t.Fatal("still ringing")
		}
	}
	// ringsAgain: whether a re-ring was scheduled within 100 ms of the end
	ringsAgain := func() bool {
		for deadline := time.Now().Add(100 * time.Millisecond); time.Now().Before(deadline); {
			if !c.snoozed().IsZero() {
				return true
			}
			time.Sleep(5 * time.Millisecond)
		}
		return false
	}
	start("") // a timer
	if ringsAgain() {
		t.Fatalf("a timer rings again at %v", c.snoozed())
	}
	start("a")
	if !ringsAgain() {
		t.Fatal("an unanswered alarm does not ring again")
	}
	c.clearSnooze()
	d.ring("", "a", 0, 100)
	d.stopAlarm() // by hand: the ring is answered, the goroutine sees it
	if ringsAgain() {
		t.Fatalf("a stopped alarm rings again at %v", c.snoozed())
	}
}

// All alarms off (vacation): nothing rings, no sunrise light, the next alarm
// is none; the list and each alarm's own switch stay as they are (a one-time
// alarm that passed is off like a missed one). The flag is in state.json,
// written only when it changes, and is back after a restart.
func TestAlarmAllOff(t *testing.T) {
	c := testAlarmCtl(t, alarms.List{
		{ID: "d", Time: "07:00", Days: []int{0, 1, 2, 3, 4, 5, 6}, On: true, Sunrise: true},
		{ID: "o", Time: "07:30", On: true},
	})
	c.d.hw.nextAlarm = &esphome.TextSensor{}
	c.d.night = newNightCtl(c.d)
	c.publish(alarmAt(6, 0))
	if got := c.d.hw.nextAlarm.Get(); got != alarmAt(7, 0).Format(time.RFC3339) {
		t.Fatalf("next alarm %q before switching off", got)
	}
	// the sunrise light would come on before 07:00 in a dark room
	c.d.night.mu.Lock()
	c.d.night.dark = true
	c.d.night.mu.Unlock()
	c.sunrise(alarmAt(6, 55))
	if c.sunFor.IsZero() || !c.d.night.sunriseOn() {
		t.Fatal("no sunrise light before switching off")
	}

	if err := c.setAllOff(true); err != nil {
		t.Fatal(err)
	}
	if !c.allOffOn() || !config.LoadState(c.d.statePath).AlarmsOff {
		t.Fatal("not off, or not in state.json")
	}
	if _, _, ok := c.Next(alarmAt(6, 0)); ok {
		t.Error("a next alarm while all are off")
	}
	c.publish(alarmAt(6, 0))
	if got := c.d.hw.nextAlarm.Get(); got != "" {
		t.Errorf("next alarm %q published while all are off", got)
	}
	// the sunrise light that was up ends
	c.sunrise(alarmAt(6, 56))
	if !c.sunFor.IsZero() || c.d.night.sunriseOn() {
		t.Error("the sunrise light stays on with all alarms off")
	}
	c.d.night.cancelFade()
	for _, at := range []time.Time{alarmAt(7, 0), alarmAt(7, 30)} {
		if a := c.due(at); a != nil {
			t.Errorf("rang at %v with all alarms off: %+v", at, a)
		}
	}
	if l := c.List(); !l[0].On || l[1].On {
		t.Errorf("list changed: %+v (the repeating alarm stays on, the one-time one is off like a missed one)", l)
	}
	// a snooze waiting while it is switched off goes
	c.snooze(time.Now(), alarms.Alarm{ID: "d", Time: "07:00"})
	c.setAllOff(true)
	if !c.snoozed().IsZero() {
		t.Error("a snooze waits while all alarms are off")
	}
	// the same value again: no write
	c.d.night.cancelFade()
	old := time.Unix(1_000_000_000, 0)
	os.Chtimes(c.d.statePath, old, old)
	if err := c.setAllOff(true); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(c.d.statePath); !fi.ModTime().Equal(old) {
		t.Errorf("state.json rewritten for the same value (mtime %v)", fi.ModTime())
	}
	// back after a restart
	c2 := newAlarmCtl(c.d, c.path)
	if !c2.allOffOn() || len(c2.List()) != 2 {
		t.Errorf("after a restart: off %v, %d alarms", c2.allOffOn(), len(c2.List()))
	}

	// back on: the repeating alarm rings the next day, the one-time one is gone
	if err := c.setAllOff(false); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := c.Next(alarmAt(8, 0)); !ok {
		t.Error("no next alarm after switching back on")
	}
	c.sunrise(alarmAt(6, 55).AddDate(0, 0, 1))
	if c.sunFor.IsZero() {
		t.Error("no sunrise light after switching back on")
	}
	c.d.night.cancelFade()
	if a := c.due(alarmAt(7, 0).AddDate(0, 0, 1)); a == nil || a.ID != "d" {
		t.Errorf("the repeating alarm after switching back on: %+v", a)
	}
	if config.LoadState(c.d.statePath).AlarmsOff {
		t.Error("still off in state.json")
	}
}

// alarms.json is written only when its content changes: Home Assistant's
// set_alarm with the alarm as it is, switch_alarm with the value it has, or
// the web UI saving what it loaded leave the file alone; any change writes.
func TestAlarmSetUnchangedSkipsWrite(t *testing.T) {
	c := testAlarmCtl(t, nil)
	l, err := setAlarm(nil, "7:00", "weekdays", "Work")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Set(l); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1_000_000_000, 0)
	os.Chtimes(c.path, old, old)
	same, _ := setAlarm(c.List(), "07:00", "weekdays", "Work") // set_alarm with the alarm as it is
	l3 := append(alarms.List{}, c.List()...)
	l3[0].On = true // switch_alarm with the value it has
	for _, l := range []alarms.List{same, l3, append(alarms.List{}, c.List()...)} {
		if err := c.Set(l); err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Stat(c.path); !fi.ModTime().Equal(old) {
			t.Errorf("alarms.json rewritten though nothing changed (mtime %v)", fi.ModTime())
		}
	}
	os.Chtimes(c.path, old, old)
	relabeled, _ := setAlarm(c.List(), "07:00", "weekdays", "work") // the label as given: a change
	if err := c.Set(relabeled); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(c.path); fi.ModTime().Equal(old) {
		t.Error("a changed label was not written")
	}
	os.Chtimes(c.path, old, old)
	l3[0].On = false
	if err := c.Set(l3); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(c.path); fi.ModTime().Equal(old) {
		t.Error("a switched-off alarm was not written")
	}
	if l := c.List(); l[0].On || len(l) != 1 {
		t.Errorf("list: %+v", l)
	}
}

// The Home Assistant switch reads and sets "all alarms off" (kept in
// state.json), the web backend exposes it too: in the /api/alarms answer,
// as a method and as an action for the existing POST /api/action path.
func TestHAAlarmsOffSwitch(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: slog.New(slog.NewTextHandler(io.Discard, nil)), cfg: cfg,
		statePath: filepath.Join(dir, "state.json")}
	d.initSavers() // the switch's save goes through them (2 s, like the volume)
	if err := config.UpdateState(d.statePath, func(s *config.State) { s.AlarmsOff = true }); err != nil {
		t.Fatal(err)
	}
	d.alarms = newAlarmCtl(d, filepath.Join(dir, "alarms.json"))
	ents := d.buildPeripherals()
	sw := d.hw.alarmsOff
	if sw == nil || sw.ObjectID != "alarms_off" || sw.Category != 0 {
		t.Fatalf("switch: %+v", sw)
	}
	found := false
	for _, e := range ents {
		if e == esphome.Entity(sw) {
			found = true
		}
	}
	if !found {
		t.Error("the switch is not among the device's entities")
	}
	b := &webBackend{d: d}
	apiAllOff := func() any { return b.Alarms().(map[string]any)["all_off"] }
	if !sw.Get() || apiAllOff() != true {
		t.Fatalf("switch %v, api %v: the alarms are off", sw.Get(), apiAllOff())
	}
	sw.OnCommand(false)
	if sw.Get() || d.alarms.allOffOn() || apiAllOff() != false {
		t.Error("switched off from Home Assistant: still off somewhere")
	}
	if !config.LoadState(d.statePath).AlarmsOff {
		t.Error("state.json written before the 2 s debounce ended")
	}
	d.flushSavers() // what a shutdown does with the waiting save
	if config.LoadState(d.statePath).AlarmsOff {
		t.Error("switched off from Home Assistant: still off on disk after the flush")
	}
	sw.OnCommand(true)
	if !sw.Get() || !d.alarms.allOffOn() {
		t.Error("switched on from Home Assistant: not off")
	}
	d.flushSavers()
	if !config.LoadState(d.statePath).AlarmsOff {
		t.Error("switched on from Home Assistant: not off on disk after the flush")
	}
	if err := b.SetAlarmsOff(false); err != nil {
		t.Fatal(err)
	}
	if sw.Get() || apiAllOff() != false {
		t.Error("the web backend's method does not reach the switch")
	}
	if err := b.Action("alarms_off", 1); err != nil {
		t.Fatal(err)
	}
	if !sw.Get() || !d.alarms.allOffOn() {
		t.Error("action alarms_off=1: not off")
	}
	if err := b.Action("alarms_off", 0); err != nil {
		t.Fatal(err)
	}
	if sw.Get() || d.alarms.allOffOn() {
		t.Error("action alarms_off=0: still off")
	}
}
