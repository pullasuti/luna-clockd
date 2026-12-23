package main

import "slices"

// What a device has besides its display (board.Headless). The Lenovo clock,
// also when it is not recognised, has everything; the Echo Dot 2 lacks:
//
//   - usb: a USB host socket. Its micro-USB is the serial console: no drive,
//     so no radio stick either (usb.go keeps the socket's code from running).
//   - proximity: the STK3311's IR channel (shush; "wake on hand").
//   - soc_temp: a thermal zone we know of. The survey of Dot #1 shows none;
//     its kernel is built with THERMAL_BISCUIT, so one may exist: unverified.
//
// It has no night light either (hasNightLight). The status tells the page
// ("without": the page's data-needs names), and the Home Assistant entities
// and the loops that read these parts exist only where they are.
const (
	partUSB       = "usb"
	partProximity = "proximity"
	partSoCTemp   = "soc_temp"
)

// without lists the parts this device lacks, in a fixed order; nil on the clock.
func (d *daemon) without() []string {
	if !d.board.Headless() {
		return nil
	}
	return []string{partUSB, partProximity, partSoCTemp}
}

// has tells whether the device has a part named as without lists it.
func (d *daemon) has(part string) bool { return !slices.Contains(d.without(), part) }

// hasNightLight: the clock's rear light. The Echo Dot 2 has none (its ring
// is its only light, ring.go), so nothing is written to the sysfs file there.
func (d *daemon) hasNightLight() bool { return !d.board.Headless() }
