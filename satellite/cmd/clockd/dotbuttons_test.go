package main

import (
	"io"
	"log/slog"
	"slices"
	"testing"

	"lenovo-satellite/internal/hw"
)

// The Dot's keys reach the clock's handler as the clock's codes; a press of
// a key that is down (the volume-down button on two devices) and a repeat
// without a press are dropped; the mute button is the hardware's.
func TestDotKeys(t *testing.T) {
	d := &daemon{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ke := func(code uint16, value int32) hw.KeyEvent { return hw.KeyEvent{Code: code, Value: value} }
	var got []hw.KeyEvent
	k := &dotKeys{d: d, onKey: func(e hw.KeyEvent) { got = append(got, e) }, down: map[uint16]bool{}}
	k.event(hw.KeyEvent{Code: hw.KeyDotVolumeUp, Value: 2})                                                         // a repeat before any press
	for _, e := range []hw.KeyEvent{ke(hw.KeyDotVolumeUp, 1), ke(hw.KeyDotVolumeUp, 2), ke(hw.KeyDotVolumeUp, 0)} { // gpio-keys autorepeats
		k.event(e)
	}
	for _, e := range []hw.KeyEvent{ke(hw.KeyDotVolumeDown, 1), ke(hw.KeyDotVolumeDown, 1), ke(hw.KeyDotVolumeDown, 2), ke(hw.KeyDotVolumeDown, 0), ke(hw.KeyDotVolumeDown, 0)} { // both devices
		k.event(e)
	}
	k.event(hw.KeyEvent{Code: hw.KeyDotAction, Value: 1})
	k.event(hw.KeyEvent{Code: hw.KeyDotAction, Value: 0})
	k.event(hw.KeyEvent{Code: hw.KeyDotMute, Value: 1}) // the hardware's (followMute reads the line)
	k.event(hw.KeyEvent{Code: hw.KeyDotMute, Value: 0})
	k.event(hw.KeyEvent{Code: 116, Value: 1}) // nothing of the Dot's
	k.event(hw.KeyEvent{Code: 116, Value: 0})
	want := []hw.KeyEvent{
		ke(hw.KeyVolumeUp, 1), ke(hw.KeyVolumeUp, 2), ke(hw.KeyVolumeUp, 0),
		ke(hw.KeyVolumeDown, 1), ke(hw.KeyVolumeDown, 2), ke(hw.KeyVolumeDown, 0),
		ke(hw.KeyPlay, 1), ke(hw.KeyPlay, 0),
	}
	if !slices.Equal(got, want) {
		t.Errorf("the clock's handler got %v, want %v", got, want)
	}
	if len(k.down) != 0 {
		t.Errorf("keys left down: %v", k.down)
	}
	// the Dot's mute is not the clock's mute switch code
	if hw.KeyDotMute == hw.KeyMute || hw.KeyDotAction == hw.KeyPlay || hw.KeyDotVolumeUp != hw.KeyVolumeUp {
		t.Error("the Dot's codes are not what the comment says")
	}
}
