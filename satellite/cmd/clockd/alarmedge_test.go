package main

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/output"
)

// Edge cases of the alarm engine (alarms.go): DST, the clock's time unknown
// or jumping, all alarms off and a stop against a re-ring chain, a one-time
// alarm, skip next, two alarms at the same minute. The times come in as
// arguments (due, tick, unanswered, snooze, skip): nothing waits for real
// minutes, and a ring is started on a mixer without a device, where it sounds
// until the test stops it (or out.Stop ends it, as the 5-minute limit does).

var everyDay = []int{0, 1, 2, 3, 4, 5, 6}

// hel: Helsinki's zone with its DST rules (time/tzdata is linked in).
var hel = func() *time.Location {
	l, err := time.LoadLocation("Europe/Helsinki")
	if err != nil {
		panic(err)
	}
	return l
}()

// wedAt is a time on Wednesday 2026-11-25 (alarmAt without the seconds).
func wedAt(h, m, s int) time.Time { return time.Date(2026, 11, 25, h, m, s, 0, time.Local) }

// ringRig is testAlarmCtl with a mixer and a face, so tick rings for real;
// no speech clip in the test.
func ringRig(t *testing.T, l alarms.List) (*alarmCtl, *daemon) {
	t.Helper()
	quickSpeech(t, time.Hour, 100*time.Millisecond)
	c := testAlarmCtl(t, l)
	c.d.out, c.d.face = output.New(c.d.log), &face{}
	t.Cleanup(func() { c.d.stopRinging() })
	return c, c.d
}

// ringAt: what the tick does at at (the second before arms the clock).
func ringAt(c *alarmCtl, at time.Time) {
	c.due(at.Add(-time.Second))
	c.tick(at)
}

// quiet: nothing rings and no snooze or re-ring appears within a moment (the
// goroutine of a ring that just ended runs until then).
func quiet(t *testing.T, c *alarmCtl, d *daemon) {
	t.Helper()
	d.waitSilent()
	for deadline := time.Now().Add(100 * time.Millisecond); time.Now().Before(deadline); {
		if !c.snoozed().IsZero() {
			t.Fatalf("a re-ring waits at %v after the stop", c.snoozed())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if d.ringingAlarm() != "" {
		t.Fatal("still ringing")
	}
}

// dueAt asserts nothing is due at these times.
func dueAt(t *testing.T, c *alarmCtl, at ...time.Time) {
	t.Helper()
	for _, now := range at {
		if a := c.due(now); a != nil {
			t.Fatalf("rang at %s: %+v", now.Format("Mon 15:04:05"), a)
		}
	}
}

// DST in Helsinki: spring forward on 2026-03-29 (03:00 -> 04:00) and fall back
// on 2026-10-25 (04:00 -> 03:00). Tick by tick over the night, an alarm rings
// exactly once, at the instant time.Date gives its wall time: 03:30 on the
// spring day is 04:30 EEST, on the fall-back day the second 03:30 (EET), never
// the first; the hour that comes twice does not ring anything twice, and the
// one-time alarms switch themselves off like on any day.
func TestAlarmDST(t *testing.T) {
	for _, tc := range []struct {
		name   string
		night  time.Time // 00:00 local of the DST night
		h, m   int
		wantHM string // the wall time it rings at, if not its own
	}{
		{"spring 03:30 (in the gap)", time.Date(2026, 3, 29, 0, 0, 0, 0, hel), 3, 30, "04:30"},
		{"spring 02:59 (just before the gap)", time.Date(2026, 3, 29, 0, 0, 0, 0, hel), 2, 59, "02:59"},
		{"spring 04:00 (the jump itself)", time.Date(2026, 3, 29, 0, 0, 0, 0, hel), 4, 0, "04:00"},
		{"fall back 03:30 (twice on the clock)", time.Date(2026, 10, 25, 0, 0, 0, 0, hel), 3, 30, "03:30"},
		{"fall back 03:59", time.Date(2026, 10, 25, 0, 0, 0, 0, hel), 3, 59, "03:59"},
		{"fall back 04:30", time.Date(2026, 10, 25, 0, 0, 0, 0, hel), 4, 30, "04:30"},
	} {
		for _, once := range []bool{false, true} {
			name := tc.name + " daily"
			days := everyDay
			if once {
				name, days = tc.name+" once", nil
			}
			c := testAlarmCtl(t, alarms.List{{ID: "a", Time: fmt.Sprintf("%02d:%02d", tc.h, tc.m), Days: days, On: true}})
			var rings []time.Time
			for now := tc.night.Add(2 * time.Hour); now.Before(tc.night.Add(6 * time.Hour)); now = now.Add(time.Second) {
				if a := c.due(now); a != nil {
					rings = append(rings, now)
				}
			}
			want := time.Date(tc.night.Year(), tc.night.Month(), tc.night.Day(), tc.h, tc.m, 0, 0, hel)
			if len(rings) != 1 || !rings[0].Equal(want) {
				t.Errorf("%s: %d rings %v, want one at %s", name, len(rings), rings, want.Format(time.RFC3339))
				continue
			}
			if got := rings[0].Format("15:04"); got != tc.wantHM {
				t.Errorf("%s: rang at %s local, want %s", name, got, tc.wantHM)
			}
			if on := c.List()[0].On; on == once {
				t.Errorf("%s: on afterwards %v", name, on)
			}
			// and again the next day, at its wall time
			day := time.Date(tc.night.Year(), tc.night.Month(), tc.night.Day()+1, tc.h, tc.m, 0, 0, hel)
			if a := c.due(day); (a != nil) != !once {
				t.Errorf("%s the next day: %+v", name, a)
			}
		}
	}
}

// The clock has no time yet (after a power cut, before the first sync), or
// its time jumps (an NTP correction): nothing rings before the time is set,
// the alarms missed are not rung in a burst, nothing rings twice, and what is
// due from then on rings.
func TestAlarmTimeUnknownAndJumps(t *testing.T) {
	at := func(h, m, s int) time.Time { return time.Date(2026, 11, 11, h, m, s, 0, time.Local) }

	// before the first time sync: the time keeper's "not set", and the
	// clock's own 2015 after a power cut
	c := testAlarmCtl(t, alarms.List{{ID: "d", Time: "07:00", Days: everyDay, On: true}, {ID: "o", Time: "07:30", On: true}})
	c.d.tk = newTimeKeeper(c.d.log, c.d.cfg, c.d.statePath)
	for _, now := range []time.Time{time.Date(2015, 1, 1, 7, 0, 0, 0, time.Local), time.Date(2026, 11, 11, 7, 0, 0, 0, hel)} {
		if a := c.due(now); a != nil {
			t.Fatalf("rang before the time was set: %+v at %v", a, now)
		}
	}
	c.mu.Lock()
	armed := c.armed
	c.mu.Unlock()
	if !armed.IsZero() {
		t.Fatal("armed before the time was set")
	}
	// set at 07:40: the 07:00 and 07:30 that passed do not ring in a burst;
	// the daily one rings the next day
	c.d.tk.mu.Lock()
	c.d.tk.set = true
	c.d.tk.mu.Unlock()
	dueAt(t, c, at(7, 40, 0), at(7, 40, 1), at(7, 45, 0), at(8, 0, 0))
	if a := c.due(at(7, 0, 0).AddDate(0, 0, 1)); a == nil || a.ID != "d" {
		t.Errorf("the next day after the time was set: %+v", a)
	}

	// a jump forward by hours once the time is set: what was missed does not
	// ring (one at a time or all at once), a one-time one missed is off, and
	// the alarm due from here on rings
	c = testAlarmCtl(t, alarms.List{{ID: "d", Time: "07:00", Days: everyDay, On: true}, {ID: "o", Time: "07:30", On: true}, {ID: "n", Time: "09:00", Days: everyDay, On: true}})
	c.due(at(6, 59, 59))
	a := c.due(at(9, 0, 0))
	if a == nil || a.ID != "n" {
		t.Fatalf("after the jump: %+v, want the 09:00 alarm", a)
	}
	if l := c.List(); !l[0].On || l[1].On || !l[2].On {
		t.Errorf("after the jump: %+v (only the missed one-time one is off)", l)
	}
	if l, _ := alarms.Load(c.path); l[1].On {
		t.Error("the missed one-time alarm is still on in alarms.json")
	}
	dueAt(t, c, at(9, 0, 1), at(9, 1, 0))
	// a few minutes late is still rung (alarmLate), an hour is not
	c = testAlarmCtl(t, alarms.List{{ID: "d", Time: "07:00", Days: everyDay, On: true}})
	c.due(at(6, 59, 59))
	if a := c.due(at(7, 1, 30)); a == nil {
		t.Error("90 seconds late: not rung")
	}
	c = testAlarmCtl(t, alarms.List{{ID: "d", Time: "07:00", Days: everyDay, On: true}})
	c.due(at(6, 59, 59))
	dueAt(t, c, at(7, 2, 1))

	// a jump back: what rang does not ring again (the engine does not go back
	// with the clock: armed never moves back, so the DST hour never rings
	// twice); what did not ring yet rings when the clock reaches it again.
	// The price: an alarm between the new time and the old one (06:50 here)
	// is missed that day.
	c = testAlarmCtl(t, alarms.List{{ID: "d", Time: "07:00", Days: everyDay, On: true}, {ID: "e", Time: "07:30", Days: everyDay, On: true}, {ID: "f", Time: "06:50", Days: everyDay, On: true}})
	c.due(at(6, 59, 59))
	if a := c.due(at(7, 0, 0)); a == nil || a.ID != "d" {
		t.Fatalf("07:00: %+v", a)
	}
	for now := at(6, 45, 0); now.Before(at(7, 30, 0)); now = now.Add(time.Second) {
		if a := c.due(now); a != nil {
			t.Fatalf("rang after the jump back: %+v at %s", a, now.Format("15:04:05"))
		}
	}
	if a := c.due(at(7, 30, 0)); a == nil || a.ID != "e" {
		t.Errorf("07:30 the second time round: %+v", a)
	}
	if n, a, _ := c.Next(at(7, 30, 1)); !n.Equal(at(6, 50, 0).AddDate(0, 0, 1)) || a.ID != "f" {
		t.Errorf("next after the jump back: %s %+v", n, a)
	}
	if a := c.due(at(6, 50, 0).AddDate(0, 0, 1)); a == nil || a.ID != "f" {
		t.Errorf("06:50 the next day: %+v", a)
	}

	// a waiting snooze the jump runs past is dropped, not rung late
	c = testAlarmCtl(t, alarms.List{{ID: "d", Time: "07:00", Days: everyDay, On: true}})
	c.snoozeAt, c.snoozeOf = at(7, 10, 0), alarms.Alarm{ID: "d", Time: "07:00"}
	dueAt(t, c, at(8, 0, 0))
	if !c.snoozed().IsZero() {
		t.Error("a snooze two hours past still waits")
	}
	c.snoozeAt, c.snoozeOf = at(7, 10, 0), alarms.Alarm{ID: "d", Time: "07:00"}
	if a := c.due(at(7, 11, 0)); a == nil || a.ID != "d" {
		t.Errorf("a snooze a minute late: %+v", a)
	}
}

// "All alarms off" while an alarm rings, while it is snoozed and while a
// re-ring waits: the ring stops, the chain is gone, nothing rings from it
// later, and switching all-off off again does not bring it back. The ring's
// own goroutine (unanswered, when a ring ends by itself) must not schedule a
// re-ring under all-off either.
func TestAlarmAllOffStopsTheChain(t *testing.T) {
	l := alarms.List{{ID: "a", Time: "07:00", Days: everyDay, On: true}}
	next := alarmAt(7, 0).AddDate(0, 0, 1)
	off := func(d *daemon, on bool) {
		t.Helper()
		if err := d.setAlarmsOff(on); err != nil {
			t.Fatal(err)
		}
	}

	// while it rings
	c, d := ringRig(t, l)
	ringAt(c, alarmAt(7, 0))
	if d.ringingAlarm() != "a" {
		t.Fatal("not ringing")
	}
	off(d, true)
	quiet(t, c, d)
	off(d, false)
	dueAt(t, c, alarmAt(7, 5), alarmAt(7, 10), alarmAt(7, 15), alarmAt(7, 16), alarmAt(7, 30), alarmAt(7, 45))
	if a := c.due(next); a == nil || a.ID != "a" {
		t.Errorf("the alarm itself the next day: %+v", a)
	}

	// while it is snoozed (the alarm button's other buttons: snoozeAlarm)
	c, d = ringRig(t, l)
	ringAt(c, alarmAt(7, 0))
	d.snoozeAlarm()
	until := c.snoozed()
	if until.IsZero() || d.ringingAlarm() != "" {
		t.Fatalf("snoozed until %v, ringing %q", until, d.ringingAlarm())
	}
	off(d, true)
	off(d, false)
	dueAt(t, c, until, until.Add(time.Second))

	// while a re-ring waits (nothing rings then: Home Assistant's Stop alarm
	// is the only stop that reaches it, and so is all-off)
	c, d = ringRig(t, l)
	ringAt(c, alarmAt(7, 0))
	d.stopRinging()
	d.waitSilent()
	c.unanswered(alarmAt(7, 5), "a")
	if !c.snoozed().Equal(alarmAt(7, 15)) {
		t.Fatalf("no re-ring waiting: %v", c.snoozed())
	}
	off(d, true)
	dueAt(t, c, alarmAt(7, 15), alarmAt(7, 16))
	off(d, false)
	dueAt(t, c, alarmAt(7, 15), alarmAt(7, 16), alarmAt(7, 30), alarmAt(7, 45))

	// the ring ended by itself just as all-off came: its goroutine's
	// unanswered runs after setAllOff cleared the slot
	c, d = ringRig(t, l)
	ringAt(c, alarmAt(7, 0))
	off(d, true)
	quiet(t, c, d)
	c.unanswered(alarmAt(7, 5), "a")
	if !c.snoozed().IsZero() {
		t.Errorf("a re-ring waits at %v with all alarms off", c.snoozed())
	}
	dueAt(t, c, alarmAt(7, 15), alarmAt(7, 16))
	off(d, false)
	dueAt(t, c, alarmAt(7, 15), alarmAt(7, 16))
}

// A stop ends the chain for good, wherever it is caught: while the first
// ring sounds, while a re-ring waits (Home Assistant's Stop alarm), while a
// re-ring itself sounds and while it is snoozed. Nothing of that chain rings
// afterwards; the alarm's next ring starts a new one.
func TestAlarmStopEndsTheChain(t *testing.T) {
	l := alarms.List{{ID: "a", Time: "07:00", Days: everyDay, On: true}}
	next := alarmAt(7, 0).AddDate(0, 0, 1)

	// while the first ring sounds (the alarm button, "stop", HA's Stop alarm)
	c, d := ringRig(t, l)
	ringAt(c, alarmAt(7, 0))
	if !d.stopAlarm() {
		t.Fatal("nothing to stop")
	}
	quiet(t, c, d)
	dueAt(t, c, alarmAt(7, 5), alarmAt(7, 15), alarmAt(7, 16), alarmAt(7, 25), alarmAt(7, 30), alarmAt(7, 45))
	if !c.snoozed().IsZero() || d.ringingAlarm() != "" {
		t.Error("something waits or rings after the stop")
	}

	// while a re-ring waits: the ring ended by itself, nobody answered
	c, d = ringRig(t, l)
	ringAt(c, alarmAt(7, 0))
	d.stopRinging() // as the 5-minute limit ends it: the test answers for the goroutine
	d.waitSilent()
	c.unanswered(alarmAt(7, 5), "a")
	if !c.snoozed().Equal(alarmAt(7, 15)) {
		t.Fatalf("no re-ring waiting: %v", c.snoozed())
	}
	if !d.cancelSnooze() {
		t.Fatal("the waiting re-ring was not found to stop")
	}
	dueAt(t, c, alarmAt(7, 15), alarmAt(7, 16), alarmAt(7, 30), alarmAt(7, 45))
	// the next day's ring has its full chain again
	ringAt(c, next)
	d.stopRinging()
	d.waitSilent()
	c.unanswered(next.Add(5*time.Minute), "a")
	if at := c.snoozed(); !at.Equal(next.Add(15 * time.Minute)) {
		t.Errorf("the next day: re-ring at %v", at)
	}

	// while a re-ring itself sounds (the second ring of the chain)
	c, d = ringRig(t, l)
	ringAt(c, alarmAt(7, 0))
	d.stopRinging()
	d.waitSilent()
	c.unanswered(alarmAt(7, 5), "a")
	ringAt(c, alarmAt(7, 15))
	if d.ringingAlarm() != "a" {
		t.Fatal("the re-ring does not sound")
	}
	if !d.stopAlarm() {
		t.Fatal("nothing to stop")
	}
	quiet(t, c, d)
	dueAt(t, c, alarmAt(7, 20), alarmAt(7, 25), alarmAt(7, 30), alarmAt(7, 31), alarmAt(7, 45))

	// while it is snoozed by hand
	c, d = ringRig(t, l)
	ringAt(c, alarmAt(7, 0))
	if !d.snoozeAlarm() {
		t.Fatal("not snoozed")
	}
	until := c.snoozed()
	if until.IsZero() || d.ringingAlarm() != "" {
		t.Fatalf("snoozed until %v, ringing %q", until, d.ringingAlarm())
	}
	if !d.cancelSnooze() {
		t.Fatal("the snooze was not found to stop")
	}
	quiet(t, c, d)
	dueAt(t, c, until, until.Add(time.Second))

	// a restart while a snooze waits: the snooze is not kept (state.json has
	// all-off only), so nothing of it rings; the list is as it was
	c, d = ringRig(t, l)
	ringAt(c, alarmAt(7, 0))
	c.snooze(alarmAt(7, 5), alarms.Alarm{ID: "a", Time: "07:00"})
	d.stopRinging()
	if err := alarms.Save(c.path, l); err != nil {
		t.Fatal(err)
	}
	c2 := newAlarmCtl(c.d, c.path)
	if !c2.snoozed().IsZero() || len(c2.List()) != 1 || !c2.List()[0].On {
		t.Errorf("after a restart: snooze %v, list %+v", c2.snoozed(), c2.List())
	}
}

// A re-ring with a profile that fades in: every ring of the chain starts at
// the fade's start and never goes above the profile's volume, rung as the
// profile (its sound too).
func TestAlarmReringWithProfileFade(t *testing.T) {
	quickSpeech(t, time.Hour, 100*time.Millisecond)
	c := testAlarmCtl(t, alarms.List{{ID: "a", Time: "07:00", Days: everyDay, On: true, Profile: "abc123"}})
	c.copies = newAlarmCopies(filepath.Join(filepath.Dir(c.path), alarmCopyDir), c.d.log, nil)
	t.Cleanup(c.copies.Close)
	c.d.cfg.Update(func(x *config.Config) {
		x.Voice.AlarmProfiles = []config.AlarmProfile{{ID: "abc123", Name: "Morning", Sound: "classic", Fade: 1, Volume: 40}}
	})
	d := c.d
	var logs syncBuffer
	d.log = slog.New(slog.NewTextHandler(&logs, nil))
	c.d.log = d.log
	d.out, d.face = output.New(d.log), &face{}
	t.Cleanup(func() { d.stopRinging() })
	ramp := func() *rampSource {
		t.Helper()
		d.mu.Lock()
		stage := d.alarmStage
		d.mu.Unlock()
		if stage == nil {
			t.Fatal("nothing rings")
		}
		return stage.src.(*rampSource)
	}
	var last *rampSource
	check := func(what string) {
		t.Helper()
		r := ramp()
		if r == last {
			t.Fatalf("%s: the old ramp again", what)
		}
		if r.to != 0.4 || r.total != int64(60*output.Rate*output.Channels) {
			t.Errorf("%s: to %v total %d, want the profile's 40 %% and 1-minute fade", what, r.to, r.total)
		}
		if l := r.level(); l > 0.05 {
			t.Errorf("%s: starts at level %v, want the fade's start (0.02)", what, l)
		}
		if top := r.gain(r.total-1) * r.to; top > r.to+1e-6 {
			t.Errorf("%s: the ramp goes to %v above the profile's volume %v", what, top, r.to)
		}
		if line := logs.last("alarm ringing"); !strings.Contains(line, "profile=Morning") || !strings.Contains(logs.last("alarm: built-in sound"), "sound=classic") {
			t.Errorf("%s: not rung as the profile: %q / %q", what, logs.last("alarm ringing"), logs.last("alarm: built-in sound"))
		}
		last = r
	}
	// the first ring, then two re-rings (each after a ring that ended by itself)
	ringAt(c, alarmAt(7, 0))
	check("the first ring")
	d.stopRinging()
	d.waitSilent()
	c.unanswered(alarmAt(7, 5), "a")
	ringAt(c, alarmAt(7, 15))
	check("the first re-ring")
	d.stopRinging()
	d.waitSilent()
	c.unanswered(alarmAt(7, 20), "a")
	ringAt(c, alarmAt(7, 30))
	check("the second re-ring")
	// and the chain is over: no third
	d.stopRinging()
	d.waitSilent()
	c.unanswered(alarmAt(7, 35), "a")
	if !c.snoozed().IsZero() {
		t.Errorf("a third re-ring at %v", c.snoozed())
	}
}

// A one-time alarm rings once and switches itself off, in the file too, and
// not the next day; snoozed past midnight, the snoozed rings come (the chain
// as for any alarm) while it stays off; editing the list while it rings (it
// deleted, its time changed) neither leaves it ringing for good nor crashes.
func TestAlarmOneTime(t *testing.T) {
	// once, and off
	c := testAlarmCtl(t, alarms.List{{ID: "o", Time: "07:00", On: true}})
	c.due(wedAt(6, 59, 59))
	if a := c.due(wedAt(7, 0, 0)); a == nil || a.ID != "o" {
		t.Fatalf("07:00: %+v", a)
	}
	if l := c.List(); l[0].On {
		t.Error("still on after its ring")
	}
	if l, _ := alarms.Load(c.path); l[0].On {
		t.Error("still on in alarms.json after its ring")
	}
	dueAt(t, c, wedAt(7, 0, 1), wedAt(7, 5, 0), wedAt(7, 0, 0).AddDate(0, 0, 1))

	// snoozed past midnight
	c = testAlarmCtl(t, alarms.List{{ID: "n", Time: "23:55", On: true}})
	night := time.Date(2026, 11, 25, 23, 55, 0, 0, time.Local)
	after := func(d, h, m int) time.Time { return time.Date(2026, 11, 25+d, h, m, 0, 0, time.Local) }
	c.due(night.Add(-time.Second))
	if a := c.due(night); a == nil || a.ID != "n" {
		t.Fatalf("23:55: %+v", a)
	}
	c.snooze(night, alarms.Alarm{ID: "n", Time: "23:55"}) // by hand at 23:55
	rings := 1
	for _, at := range []time.Time{after(1, 0, 5), after(1, 0, 20), after(1, 0, 35)} {
		dueAt(t, c, at.Add(-time.Second))
		if a := c.due(at); a == nil || a.ID != "n" {
			t.Fatalf("the snoozed ring at %s: %+v", at.Format("Mon 15:04"), a)
		}
		rings++
		c.unanswered(at.Add(5*time.Minute), "n")
	}
	dueAt(t, c, after(1, 0, 50), after(1, 1, 5), after(2, 0, 5))
	if rings != 4 || c.List()[0].On {
		t.Errorf("%d rings (23:55, 00:05, 00:20, 00:35), on %v", rings, c.List()[0].On)
	}
	// the alarm is off for good: not the next evening
	dueAt(t, c, night.AddDate(0, 0, 1))

	// edited while it rings: deleted
	c, d := ringRig(t, alarms.List{{ID: "o", Time: "07:00", On: true}, {ID: "d", Time: "08:00", Days: everyDay, On: true}})
	ringAt(c, alarmAt(7, 0))
	if d.ringingAlarm() != "o" {
		t.Fatal("not ringing")
	}
	if err := c.Set(alarms.List{{ID: "d", Time: "08:00", Days: everyDay, On: true}}); err != nil {
		t.Fatal(err)
	}
	if d.ringingAlarm() != "o" {
		t.Fatal("deleting the alarm stopped its ring (a stop is the user's)")
	}
	// the ring ends by itself (the 5-minute limit): no re-ring of an alarm
	// that is gone, and nothing else comes of it
	d.mu.Lock()
	v := d.alarm
	d.mu.Unlock()
	d.out.Stop(v)
	quiet(t, c, d)
	dueAt(t, c, alarmAt(7, 5), alarmAt(7, 15), alarmAt(7, 30), alarmAt(7, 45))

	// edited while it rings: its time changed; the ring goes on and ends
	c, d = ringRig(t, alarms.List{{ID: "o", Time: "07:00", On: true}})
	ringAt(c, alarmAt(7, 0))
	l := c.List()
	l[0].Time = "09:00"
	if err := c.Set(l); err != nil {
		t.Fatal(err)
	}
	if d.ringingAlarm() != "o" {
		t.Fatal("changing the time stopped the ring")
	}
	d.mu.Lock()
	v = d.alarm
	d.mu.Unlock()
	d.out.Stop(v)
	d.waitSilent()
	for deadline := time.Now().Add(time.Second); c.snoozed().IsZero() && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if at := c.snoozed(); at.IsZero() || c.snoozeOf.Time != "09:00" {
		t.Errorf("the re-ring after the edit: %v with %+v", at, c.snoozeOf)
	}
	d.stopRinging()
	d.cancelSnooze()
	dueAt(t, c, alarmAt(7, 15), alarmAt(7, 30))
}

// Skip next leaves out exactly one ring: the next day's comes, also for a
// one-time alarm (it rings the next day instead); a skipped ring that lies in
// the past after a time jump is not rung late, and the skip is used up.
func TestAlarmSkipNextOccurrence(t *testing.T) {
	// daily: nothing on the day skipped, the next day's ring
	c := testAlarmCtl(t, alarms.List{{ID: "d", Time: "07:00", Days: everyDay, On: true}})
	if err := c.skip(wedAt(6, 0, 0), "d", true); err != nil {
		t.Fatal(err)
	}
	if l := c.List(); l[0].Skip != "2026-11-25" {
		t.Fatalf("skip %q", l[0].Skip)
	}
	var rings []string
	for now := wedAt(6, 59, 0); now.Before(wedAt(8, 0, 0).AddDate(0, 0, 2)); now = now.Add(time.Minute) {
		if a := c.due(now); a != nil {
			rings = append(rings, now.Format("Mon 15:04"))
		}
	}
	if fmt.Sprint(rings) != "[Thu 07:00 Fri 07:00]" {
		t.Errorf("rings %v, want Thursday's and Friday's only", rings)
	}

	// one-time: its one ring is the next day's
	c = testAlarmCtl(t, alarms.List{{ID: "o", Time: "07:00", On: true}})
	if err := c.skip(wedAt(6, 0, 0), "o", true); err != nil {
		t.Fatal(err)
	}
	c.due(wedAt(6, 59, 59))
	dueAt(t, c, wedAt(7, 0, 0), wedAt(7, 30, 0))
	if !c.List()[0].On {
		t.Error("switched off on the day it skips")
	}
	if a := c.due(wedAt(7, 0, 0).AddDate(0, 0, 1)); a == nil || a.ID != "o" {
		t.Errorf("the next day: %+v", a)
	}
	if c.List()[0].On {
		t.Error("still on after its ring the next day")
	}

	// the skipped rings lie in the past after a jump forward (to 08:00 the
	// next day): the daily one is not rung late, the one-time one is off
	// like a missed alarm, and the skip is used up
	c = testAlarmCtl(t, alarms.List{{ID: "d", Time: "07:00", Days: everyDay, On: true}, {ID: "o", Time: "07:30", On: true}})
	if err := c.skip(wedAt(6, 0, 0), "d", true); err != nil {
		t.Fatal(err)
	}
	if err := c.skip(wedAt(6, 0, 0), "o", true); err != nil {
		t.Fatal(err)
	}
	c.due(wedAt(6, 59, 59))
	dueAt(t, c, wedAt(8, 0, 0).AddDate(0, 0, 1), wedAt(8, 0, 1).AddDate(0, 0, 1))
	if l := c.List(); !l[0].On || l[1].On {
		t.Errorf("after the jump: %+v (the one-time one, a day late, is off)", l)
	}
	if n, _, _ := c.Next(wedAt(8, 0, 1).AddDate(0, 0, 1)); !n.Equal(wedAt(7, 0, 0).AddDate(0, 0, 2)) {
		t.Errorf("next after the jump: %s", n)
	}

	// skip pressed while the time is not set: a harmless past day
	c = testAlarmCtl(t, alarms.List{{ID: "d", Time: "07:00", Days: everyDay, On: true}})
	if err := c.skip(time.Date(2015, 1, 1, 7, 0, 0, 0, time.Local), "d", true); err != nil {
		t.Fatal(err)
	}
	c.due(wedAt(6, 59, 59))
	if a := c.due(wedAt(7, 0, 0)); a == nil {
		t.Error("a skip dated 2015 kept the alarm from ringing")
	}
}

// Two alarms at the same minute: one ring; both one-time ones switch
// themselves off, in the file too.
func TestAlarmSameMinute(t *testing.T) {
	c := testAlarmCtl(t, alarms.List{
		{ID: "d", Time: "07:00", Days: everyDay, On: true},
		{ID: "o1", Time: "07:00", On: true},
		{ID: "o2", Time: "07:00", On: true},
	})
	c.due(wedAt(6, 59, 59))
	a := c.due(wedAt(7, 0, 0))
	if a == nil || a.Time != "07:00" {
		t.Fatalf("07:00: %+v", a)
	}
	dueAt(t, c, wedAt(7, 0, 1), wedAt(7, 0, 30))
	l := c.List()
	if !l[0].On || l[1].On || l[2].On {
		t.Errorf("after the ring: on %v %v %v, want the daily one only", l[0].On, l[1].On, l[2].On)
	}
	if l, _ := alarms.Load(c.path); l[1].On || l[2].On {
		t.Error("the one-time ones still on in alarms.json")
	}

	// with the sound: one ring, and a second start changes nothing
	c, d := ringRig(t, alarms.List{{ID: "d", Time: "07:00", Days: everyDay, On: true}, {ID: "o", Time: "07:00", On: true}})
	ringAt(c, alarmAt(7, 0))
	if d.ringingAlarm() == "" {
		t.Fatal("nothing rings")
	}
	d.mu.Lock()
	v := d.alarm
	d.mu.Unlock()
	d.ring("", "o", 0, 100)
	d.mu.Lock()
	same := d.alarm == v
	d.mu.Unlock()
	if !same {
		t.Error("a second ring started over the first")
	}
	if l := c.List(); l[1].On {
		t.Error("the second one-time alarm is still on")
	}
}
