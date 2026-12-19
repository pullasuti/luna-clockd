package tui

import (
	"strings"
	"testing"
)

// A wake word that the level floor held back (cmd/clockd/wakefloor.go) has its
// own label in the list: its score is at the threshold, so "near" is wrong.
func TestWakeListLabelsATooQuietAttempt(t *testing.T) {
	m := sysFixture()
	m.Sys.Page, m.Sys.In = sysWake, true
	m.Sys.Wake.Events = []WakeEvent{{At: "2026-11-30T02:05:00+02:00", Kind: "too_quiet",
		Word: "Hey Jarvis", Score: 0.93, Threshold: 0.9, LevelDB: -45}}
	if got := draw(m, 80, 24); !strings.Contains(got, "[quiet]") {
		t.Fatalf("no [quiet] label:\n%s", got)
	}
}

// Each other kind that is not a detection stays a near miss.
func TestWakeListLabelsANearMiss(t *testing.T) {
	m := sysFixture()
	m.Sys.Page, m.Sys.In = sysWake, true
	m.Sys.Wake.Events = []WakeEvent{{At: "2026-11-30T02:05:00+02:00", Kind: "near_miss",
		Word: "Hey Jarvis", Score: 0.5, Threshold: 0.9, LevelDB: -45}}
	if got := draw(m, 80, 24); !strings.Contains(got, "[near ]") {
		t.Fatalf("no [near ] label:\n%s", got)
	}
}
