package main

import "testing"

// rawLoud gives the levels of an attempt of which only the loudest 50 ms
// into the canceller matter here.
func rawLoud(loudDB, headroomDB float64) *wakeLevels {
	return &wakeLevels{Raw: &levelStat{LoudDB: loudDB}, HeadroomDB: headroomDB}
}

// The floor is off until someone sets it: 0 never holds a wake word back.
func TestTooQuietIsOffAtZero(t *testing.T) {
	if tooQuiet(0, false, rawLoud(-90, 0)) {
		t.Error("floor 0 held back a wake word")
	}
}

// A wake word score from sound below the floor is not a spoken word.
func TestTooQuietBelowTheFloor(t *testing.T) {
	if !tooQuiet(-37, false, rawLoud(-45, 0)) {
		t.Error("-45 dB passed a floor of -37 dB")
	}
}

// Sound at the floor passes: only sound below it is held back.
func TestTooQuietAtTheFloorPasses(t *testing.T) {
	if tooQuiet(-37, false, rawLoud(-37, 0)) {
		t.Error("-37 dB did not pass a floor of -37 dB")
	}
}

// While the clock plays sound the canceller's input holds the clock's own
// speaker, so the level says nothing about a voice: the floor does not apply.
func TestTooQuietNeverWhileTheClockSounds(t *testing.T) {
	if tooQuiet(-37, true, rawLoud(-45, 0)) {
		t.Error("the floor held back a wake word while the clock played sound")
	}
}

// Without the canceller's input (the original microphone source, or nothing
// heard yet) there is nothing to measure: the wake word goes through.
func TestTooQuietNeedsTheCancellerInput(t *testing.T) {
	if tooQuiet(-37, false, nil) {
		t.Error("held back without levels")
	}
	if tooQuiet(-37, false, &wakeLevels{Clean: &levelStat{LoudDB: -45}}) {
		t.Error("held back on the level at the detector")
	}
}

// The automatic headroom lowers the capture gain after loud sound. The
// floor is about the level in the room, so the headroom is added back.
func TestTooQuietAddsTheHeadroomBack(t *testing.T) {
	if tooQuiet(-37, false, rawLoud(-40, -6)) { // -34 dB in the room
		t.Error("-40 dB at 6 dB of headroom is -34 dB: it should pass a floor of -37 dB")
	}
	if !tooQuiet(-37, false, rawLoud(-40, 0)) {
		t.Error("-40 dB without headroom passed a floor of -37 dB")
	}
}
