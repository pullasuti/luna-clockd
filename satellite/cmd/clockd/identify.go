package main

import (
	"fmt"
	"math"
	"time"
)

// identify shows which device on the network is this one, for the clock
// picker (the web UI's device list, the TUI's): the user picks a device in
// the list and the one that lights up is the one to name or switch to.
// Never a sound. For the time:
//   - the clock: the face shows "HI" blinking (the overlay wakes a face that
//     is off for the night, as an alarm's ring does) and the four status
//     LEDs run a light to and fro (the thinking state's chase; with Animate
//     off in the settings the colour stands still for the time, and with
//     the thinking colour switched off the LEDs stay dark: the face alone
//     answers, as the web UI's own preview of that state does);
//   - the Echo Dot 2 (no face): the ring plays its start-up sweep.
//
// A second identify restarts the time. Action "identify": value = seconds,
// 0 = identifyDefault, more than identifyMax = identifyMax.

const (
	identifyDefault = 5 * time.Second
	identifyMax     = 10 * time.Second
	// centred on the four big digits (Frame.Big right-aligns; a bare "HI"
	// sat on the last two); both letters are in the 7-segment font
	identifyText = " HI "
	// identifyGlow is the night light's level while it blinks for identify
	// with the light off (about a quarter: seen in a lit room, not glaring
	// at night); a lit night light blinks off and back to its own level
	identifyGlow = 64
)

// identifyFor is the identify time for the action's value.
func identifyFor(v float64) (time.Duration, error) {
	switch {
	case math.IsNaN(v) || v < 0:
		return 0, fmt.Errorf("identify: seconds, 0 or more (0 = %d)", int(identifyDefault.Seconds()))
	case v == 0:
		return identifyDefault, nil
	}
	return time.Duration(math.Min(v, identifyMax.Seconds()) * float64(time.Second)), nil
}

// identify runs it on this device for v seconds (identifyFor).
func (d *daemon) identify(v float64) error {
	dur, err := identifyFor(v)
	if err != nil {
		return err
	}
	if d.board.Headless() {
		d.previewLEDsFor(ledSweep, dur)
	} else {
		d.face.flashBlink(identifyText, dur)
		d.previewLEDsFor(ledThinking, dur)
	}
	if d.hasNightLight() {
		go d.identifyNightLight(d.identifyGen.Add(1), dur)
	}
	d.log.Info("identify", "seconds", dur.Seconds())
	return nil
}

// identifyNightLight blinks the night light with the face's half-second
// blink for dur: to identifyGlow and off when it is off, off and back to its
// level when it is on. It writes only the hardware, never the light's state
// (Home Assistant's entity, state.json), and at the end puts back the level
// the light should have then (nightLevel: a change by hand or by the
// schedule during the blink wins). A newer identify (gen) takes over the
// blinking; the old one stops without touching the light.
func (d *daemon) identifyNightLight(gen uint64, dur time.Duration) {
	end := time.Now().Add(dur)
	for on := true; time.Now().Before(end); on = !on {
		if d.identifyGen.Load() != gen {
			return
		}
		if err := d.identifyLight(identifyBlinkLevel(d.nightLevel(), on)); err != nil {
			d.log.Warn("identify: night light", "err", err)
			return
		}
		time.Sleep(min(identifyBlink, time.Until(end)))
	}
	if d.identifyGen.Load() == gen {
		if err := d.identifyLight(d.nightLevel()); err != nil {
			d.log.Warn("identify: night light", "err", err)
		}
	}
}

// identifyBlink is the night light's on/off half period, the face's blink.
const identifyBlink = 500 * time.Millisecond

// identifyLight writes the night light's hardware level for the blink:
// d.identifyHW when a test set one (it records the writes), else this
// device's write (writeNightLight: the sysfs file on the Essential).
func (d *daemon) identifyLight(level int) error {
	if d.identifyHW != nil {
		return d.identifyHW(level)
	}
	return d.writeNightLight(level)
}

// identifyBlinkLevel is the night light's level in one half of the blink:
// the opposite of how it stands (level: its own level, 0 = off).
func identifyBlinkLevel(level int, on bool) int {
	switch {
	case level == 0 && on:
		return identifyGlow
	case level > 0 && !on:
		return level
	}
	return 0
}
