package main

import (
	"slices"

	"lenovo-satellite/internal/board"
)

// What a device has besides its display (board.Headless). The Lenovo clock,
// also when it is not recognised, has everything; the Echo Dot 2 lacks:
//
//   - usb: a USB host socket. Its micro-USB is the serial console: no drive,
//     so no radio stick either (usb.go keeps the socket's code from running).
//   - proximity: the STK3311's IR channel (shush; "wake on hand").
//   - soc_temp: a thermal zone we know of. The survey of Dot #1 shows none;
//     its kernel is built with THERMAL_BISCUIT, so one may exist: unverified.
//
// The Smart Clock with Alexa (board.Iris) lacks the USB socket (its port
// carries adb, the one way in, so clockd never switches it: noUSBSocket) and
// a night light. Its
// STK3311 light sensor and its thermal zone are the Essential's (measured on
// the live unit), so its proximity channel and SoC temperature are reported.
//
// The Echo Dot 2 has no night light either (hasNightLight). The status tells
// the page ("without": the page's data-needs names), and the Home Assistant
// entities and the loops that read these parts exist only where they are.
const (
	partUSB       = "usb"
	partProximity = "proximity"
	partSoCTemp   = "soc_temp"
	partNight     = "nightlight"
)

// noUSBSocket reports the boards without a USB socket clockd may switch: the
// Echo Dots (their micro-USB is the serial console) and the Smart Clock with
// Alexa, whose port carries adb. There nothing of the socket's code runs: no
// register read, no mode switch, no mount, no watcher (usb.go), at start or
// by the API, since switching the port would cut off the only way in.
func noUSBSocket(k board.Kind) bool { return k.Headless() || k == board.Iris }

// without lists the parts this device lacks, in a fixed order; nil on the clock.
func (d *daemon) without() []string {
	var w []string
	if noUSBSocket(d.board) {
		w = append(w, partUSB)
	}
	if d.board == board.Iris { // the Dots' page knows by the missing face
		w = append(w, partNight)
	}
	if d.board.Headless() { // the Echo Dots: no proximity channel, no thermal zone we know
		w = append(w, partProximity, partSoCTemp)
	}
	return w
}

// has tells whether the device has a part named as without lists it.
func (d *daemon) has(part string) bool { return !slices.Contains(d.without(), part) }

// hasNightLight: the clock's rear light. The Echo Dot 2 has none (its ring
// is its only light, ring.go), so nothing is written to the sysfs file there.
// Nor does the Smart Clock with Alexa: its one LED class device is the
// brightness of its red mute symbol (hw.SetIrisMuteLight).
func (d *daemon) hasNightLight() bool { return !d.board.Headless() && d.board != board.Iris }
