package main

import (
	"strings"
	"testing"
)

// A sleep request (POST /api/sleep) is checked whole before anything starts:
// a sound with a refused timer is refused for the timer, so the sound does
// not play on; "" (stop) and 0 (cancel) are fine, as is nothing asked.
func TestSleepCheckRefusesBeforeAnythingStarts(t *testing.T) {
	s := &sleepCtl{}
	rain, none, bad := "rain", "", "x"
	timer := func(min int) *int { return &min }
	if err := s.check(&rain, timer(45)); err != nil {
		t.Fatalf("rain for 45 minutes: %v", err)
	}
	if err := s.check(nil, timer(0)); err != nil {
		t.Fatalf("timer off: %v", err)
	}
	if err := s.check(&none, nil); err != nil {
		t.Fatalf("sound off: %v", err)
	}
	if err := s.check(nil, nil); err != nil {
		t.Fatalf("nothing asked: %v", err)
	}
	if err := s.check(&rain, timer(999)); err == nil || !strings.Contains(err.Error(), "0-720") {
		t.Fatalf("a timer out of range: %v, want the timer's refusal", err)
	}
	if err := s.check(&bad, timer(45)); err == nil || !strings.Contains(err.Error(), "unknown sleep sound") {
		t.Fatalf("an unknown sound: %v, want the sound's refusal", err)
	}
}
