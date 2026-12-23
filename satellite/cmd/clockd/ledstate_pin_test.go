package main

import (
	"fmt"
	"testing"
	"time"

	"lenovo-satellite/internal/output"
)

// ledMatrix runs ledState over every combination of what decides it: the web
// UI preview, the stock hold, an error flash, a ringing alarm, the turn state
// with its speaking flag, a notification and the mute; one digit per case (the
// state's number) in a fixed order. Pinned before the ring work (the Dot's
// ring reads the same states): the clock's order is preview > stock > error >
// ringing > listening > thinking > speaking > notify > muted > idle.
func ledMatrix(d *daemon) string {
	now := time.Now()
	on, off := now.Add(time.Minute), now.Add(-time.Minute)
	var s string
	for _, preview := range []bool{false, true} {
		for _, stock := range []bool{false, true} {
			for _, errAt := range []time.Time{off, on} {
				for _, alarm := range []bool{false, true} {
					for _, st := range []state{stIdle, stListening, stResponding} {
						for _, speaking := range []bool{false, true} {
							for _, notify := range []time.Time{off, on} {
								for _, muted := range []bool{false, true} {
									d.mu.Lock()
									d.hw.previewUntil, d.hw.previewState = off, ledRinging // a preview shows that state whatever else
									d.stockAt = time.Time{}
									if stock {
										d.stockAt = now
									}
									d.hw.errorUntil = errAt
									d.alarm = nil
									if alarm {
										d.alarm = &output.Voice{}
									}
									d.st, d.speaking = st, speaking
									d.hw.notifyUntil = notify
									d.muted = muted
									if preview {
										d.hw.previewUntil = on
									}
									d.mu.Unlock()
									s += fmt.Sprint(d.ledState())
								}
							}
						}
					}
				}
			}
		}
	}
	return s
}

func TestLedStatePinned(t *testing.T) {
	d := &daemon{}
	got := ledMatrix(d)
	// 384 cases, the digits of the states 0-8 in the loops' order (preview,
	// stock, error, alarm, turn state, speaking, notify, mute), read from the
	// clock's code as it was before the Dot's ring (dot/halo 213f8b2):
	want := "538853880000000011112222444444444444444444444444666666666666666666666666666666666666666666666666777777777777777777777777777777777777777777777777777777777777777777777777777777777777777777777777" + //
		"444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444444"
	if got != want {
		t.Errorf("ledState matrix changed:\n got %s\nwant %s", got, want)
	}
}
