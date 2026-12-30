package main

import (
	"fmt"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
)

// The status LEDs' frame, before the board's LEDs take it. The state's
// colour and animation (ledFrame, from updateLEDs) are the same on every
// board with status LEDs; the Essential's four take the frame as it is (the
// SN3112), and the Smart Clock with Alexa's five take it with the four LEDs'
// levels interpolated (ledLevel, setLEDs). A classic colour set never
// reaches them: its settings turn one into white (config.OneColourLEDs),
// since the five sit behind one diffuser; ledPalette knows the palette's
// fifth colour for completeness. The Dots have no status LEDs: their ring
// draws the states its own way (ring.go).

// ledsN is how many status LEDs a device has: the Essential's four, the
// Smart Clock with Alexa's five. The page and the API keep the four there
// too (daemon.lights): LEDs 1, 2, 4 and 5 of the five.
func ledsN(k board.Kind) int {
	if k == board.Iris {
		return 5
	}
	return 4
}

// statusLEDsHW writes the Essential's four status LEDs: the SN3112's file on
// the clock, a stand-in in the tests (as nightLightHW).
var statusLEDsHW = (*hw.StatusLEDs).Set

// setLEDs writes a frame on this device's status LEDs: the Essential's four
// as they are, the Smart Clock with Alexa's five through its LED chip, which
// the page and the API then see as the four (hw.StatusLEDs.Record). A
// failure is the hardware's (the SN3112's file on a PC, a register the chip
// did not take): at debug level, as before.
func (d *daemon) setLEDs(c []hw.RGB) {
	var err error
	if ledsN(d.board) == 5 {
		var c5 [5]hw.RGB
		copy(c5[:], c)
		if err = d.hw.leds5.Set(c5); err == nil {
			d.hw.leds.Record([4]hw.RGB{c5[0], c5[1], c5[3], c5[4]})
		}
	} else {
		var c4 [4]hw.RGB
		copy(c4[:], c)
		err = statusLEDsHW(&d.hw.leds, c4)
	}
	if err != nil {
		d.log.Debug("status LEDs", "err", err)
	}
}

// ledFrame is what a state shows on the status LEDs before the LEDs of the
// board take it (updateLEDs): the colour as the LEDs' setting names it
// (spec, ledColours' forms) or, with no spec, one colour on every LED
// (colour: the idle colour Home Assistant set, a notification's); the
// animation's level per LED (levels, 0-1, all 1 when steady), which another
// number of LEDs takes interpolated (ledLevel); and for the back-to-stock
// hold the number of LEDs lit from the left (lit, their levels 0 or 1).
type ledFrame struct {
	spec   string
	colour [4]hw.RGB
	levels [4]float64
	lit    int
}

// oneColour is a setting's colour on every LED, steady.
func oneColour(spec string) ledFrame {
	return ledFrame{spec: spec, levels: [4]float64{1, 1, 1, 1}}
}

// thatColour is a colour as the four LEDs have it (one on all of them
// today), steady.
func thatColour(c [4]hw.RGB) ledFrame {
	return ledFrame{colour: c, levels: [4]float64{1, 1, 1, 1}}
}

// spread is one level on the four LEDs.
func spread(f float64) [4]float64 { return [4]float64{f, f, f, f} }

// level is the frame's level of LED i of n.
func (f ledFrame) level(i, n int) float64 {
	if f.lit > 0 {
		if i < min(f.lit, n) {
			return 1
		}
		return 0
	}
	return ledLevel(f.levels, i, n)
}

// leds is the frame on n LEDs: each LED's colour at its level, before the
// LED brightness (updateLEDs applies it) and before any write.
func (f ledFrame) leds(n int) []hw.RGB {
	var c []hw.RGB
	if f.spec != "" {
		c = ledPalette(f.spec, n)
	} else {
		c = make([]hw.RGB, n)
		for i := range c {
			c[i] = f.colour[min(i, 3)]
		}
	}
	for i := range c {
		c[i] = c[i].Scale(f.level(i, n))
	}
	return c
}

// ledPalette is the colour of each of n LEDs for a setting's colour
// (ledColours' forms): "classic" the classic palette (hw.Classic: blue, red,
// yellow, green, and blue again on a fifth LED), "classic_dim" the same at a
// fifth, "#rrggbb" that colour everywhere, "" none (off).
func ledPalette(spec string, n int) []hw.RGB {
	c := make([]hw.RGB, n)
	switch spec {
	case "classic", "classic_dim":
		for i := range c {
			c[i] = hw.Classic(i)
			if spec == "classic_dim" {
				c[i] = c[i].Scale(0.2)
			}
		}
	case "":
	default:
		var r, g, b uint8
		fmt.Sscanf(spec, "#%02x%02x%02x", &r, &g, &b)
		x := hw.RGB{R: r, G: g, B: b}
		for i := range c {
			c[i] = x
		}
	}
	return c
}

// ledLevel is the level of LED i of n for the four LEDs' levels l: on four
// LEDs the level itself; on another count, the four's line interpolated at
// position i*3/(n-1) (the five of the Smart Clock with Alexa at 0, 0.75,
// 1.5, 2.25 and 3), so an animation keeps its timing and its shape.
func ledLevel(l [4]float64, i, n int) float64 {
	if n == 4 {
		return l[i]
	}
	p := float64(i) * 3 / float64(max(1, n-1))
	lo := min(int(p), 3)
	frac := p - float64(lo)
	hi := min(lo+1, 3)
	return l[lo]*(1-frac) + l[hi]*frac
}

// ledColors is what updateLEDs writes for a state on n LEDs: the frame at
// its levels, the LED brightness applied, except for the ringing blink,
// which goes out at full brightness (it has to be noticed).
func ledColors(fr ledFrame, state int, lc config.LEDs, n int) []hw.RGB {
	c := fr.leds(n)
	if state != ledRinging && lc.Brightness < 100 {
		for i := range c {
			c[i] = c[i].Scale(float64(lc.Brightness) / 100)
		}
	}
	return c
}
