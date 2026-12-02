package main

import (
	"testing"
	"time"

	"lenovo-satellite/internal/alarms"
)

// A stop pressed just as a ring ends by itself still stops: before the
// ring's end is handled (no re-ring is scheduled) and after it (the
// scheduled re-ring goes). The user's rule: it stops when stopped.
func TestStopAsTheRingEnds(t *testing.T) {
	r := newProfileRig(t)
	d := r.d
	if err := d.alarms.Set(alarms.List{{ID: "w", Time: "07:00", Days: []int{0, 1, 2, 3, 4, 5, 6}, On: true}}); err != nil {
		t.Fatal(err)
	}
	// stop first, then the ring's end arrives
	if d.stopAlarm() {
		t.Fatal("nothing rings: the stop alone does nothing")
	}
	d.ringEnded(time.Now(), "w")
	if !d.alarms.snoozed().IsZero() {
		t.Fatal("a stop just before the end still scheduled a re-ring")
	}
	// the end first (re-ring scheduled), then the stop
	d.mu.Lock()
	d.lastStop = time.Time{}
	d.mu.Unlock()
	d.ringEnded(time.Now(), "w")
	if d.alarms.snoozed().IsZero() {
		t.Fatal("an unanswered ring should ring again")
	}
	if !d.stopAlarm() || !d.alarms.snoozed().IsZero() {
		t.Fatal("a stop just after the end left the re-ring waiting")
	}
	// long after: a stop is no longer about that ring
	d.mu.Lock()
	d.lastStop, d.alarmEnded = time.Time{}, time.Time{}
	d.mu.Unlock()
	d.ringEnded(time.Now().Add(-time.Minute), "w")
	d.mu.Lock()
	d.alarmEnded = time.Now().Add(-time.Minute)
	d.mu.Unlock()
	if d.stopAlarm() || d.alarms.snoozed().IsZero() {
		t.Fatal("a stop a minute after the end cancelled the re-ring (that's snooze cancel's job)")
	}
}
