package tui

import (
	"encoding/json"
	"strings"
	"testing"
)

// A wake word that the level floor held back (cmd/clockd/wakefloor.go) has its
// own label in the list: its score reached the threshold, so "near" is wrong.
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

// The level in the list is the one the web page shows: before any
// processing (headroom added back) when the clock sent it and played
// nothing, else the level after the processing (older clocks, playing).
func TestWakeEventMicDB(t *testing.T) {
	var evs []WakeEvent
	if err := json.Unmarshal([]byte(`[
		{"kind":"detected","level_db":-12,"levels":{"raw":{"loud_db":-44.5},"headroom_db":-3}},
		{"kind":"detected","level_db":-12,"playing":true,"levels":{"raw":{"loud_db":-20},"headroom_db":0}},
		{"kind":"detected","level_db":-12,"levels":{"clean":{"loud_db":-15},"headroom_db":0}},
		{"kind":"detected","level_db":-12}]`), &evs); err != nil {
		t.Fatal(err)
	}
	for i, want := range []float64{-41.5, -12, -12, -12} {
		if got := evs[i].MicDB(); got != want {
			t.Errorf("event %d: %v dB, want %v", i, got, want)
		}
	}
	m := sysFixture()
	m.Sys.Page, m.Sys.In = sysWake, true
	m.Sys.Wake.Events = evs[:1]
	if got := draw(m, 160, 24); !strings.Contains(got, "-42 dB") { // wide: the level is the row's last column
		t.Fatalf("no -42 dB in the row:\n%s", got)
	}
}
