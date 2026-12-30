package main

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
	"lenovo-satellite/internal/is31"
	"lenovo-satellite/internal/is31/is31test"
	"lenovo-satellite/internal/output"
)

// oldColours is ledColours as it was before the frame (frozen for the
// comparison below): the Essential's four LEDs' colour for a setting.
func oldColours(spec string) [4]hw.RGB {
	switch spec {
	case "classic":
		return hw.ClassicColours
	case "classic_dim":
		var c [4]hw.RGB
		for i, g := range hw.ClassicColours {
			c[i] = g.Scale(0.2)
		}
		return c
	case "":
		return [4]hw.RGB{}
	}
	var r, g, b uint8
	fmt.Sscanf(spec, "#%02x%02x%02x", &r, &g, &b)
	return [4]hw.RGB{{R: r, G: g, B: b}, {R: r, G: g, B: b}, {R: r, G: g, B: b}, {R: r, G: g, B: b}}
}

// before is updateLEDs' switch as it was before the frame was a thing
// (frozen here): the four LEDs' colours for a state at now, the LED
// brightness applied, the ringing blink as it goes out.
func before(d *daemon, state int, now time.Duration, lc config.LEDs, idle [4]hw.RGB) [4]hw.RGB {
	var c [4]hw.RGB
	switch state {
	case ledError:
		c = oldColours("#ff0000")
	case ledStock:
		// warm amber, one more LED every 3 s
		n := 1 + int(d.stockHeld()/(3*time.Second))
		amber := oldColours("#ff8000")
		for i := 0; i < min(n, 4); i++ {
			c[i] = amber[i]
		}
	case ledRinging:
		// blink 0.5 s on / 0.5 s off at full brightness: it has to be noticed
		if (now/(500*time.Millisecond))%2 == 0 {
			c = oldColours(lc.Ringing)
		}
		return c
	case ledListening:
		c = oldColours(lc.Listening)
		if lc.Animate {
			f := pulse(now)
			for i := range c {
				c[i] = c[i].Scale(f)
			}
		}
	case ledThinking:
		c = oldColours(lc.Thinking)
		if lc.Animate {
			l := chase(now)
			for i := range c {
				c[i] = c[i].Scale(l[i])
			}
		}
	case ledSpeaking:
		c = oldColours(lc.Responding)
		if lc.Animate {
			l := d.speakLevels(now)
			for i := range c {
				c[i] = c[i].Scale(l[i])
			}
		}
	case ledNotify:
		c = d.notifyFrame(now)
	case ledMuted:
		c = oldColours(lc.Muted)
		if lc.Muted == "" {
			c = idle
		}
	default:
		c = idle
	}
	if lc.Brightness < 100 {
		for i := range c {
			c[i] = c[i].Scale(float64(lc.Brightness) / 100)
		}
	}
	return c
}

// The Essential's writes stay what they were: for every state, at fixed
// times, under the settings that change the frame (the palette, the
// animation, the LED brightness, the notification's style), the frame the
// refactored updateLEDs puts on the four LEDs is the one its switch wrote
// before (before, frozen above).
func TestLEDFramesAsBefore(t *testing.T) {
	d := statusDaemon(t, board.Luna)
	d.out = output.New(d.log)
	d.stockAt = time.Now().Add(-4200 * time.Millisecond) // two LEDs lit
	idles := [][4]hw.RGB{{{R: 255}, {R: 255}, {R: 255}, {R: 255}}, oldColours("classic_dim")}
	settings := []config.LEDs{
		{Brightness: 100, Animate: true, Listening: "#ffffff", Thinking: "#ffffff", Responding: "#333333", Ringing: "#ffffff"},
		{Brightness: 50, Animate: true, Listening: "classic", Thinking: "classic", Responding: "classic_dim", Muted: "classic", Ringing: "classic_dim"},
		{Brightness: 0, Animate: false, Listening: "#102030", Thinking: "", Responding: "#ff8000", Muted: "#abcdef", Ringing: ""},
		{Brightness: 33, Animate: true, Listening: "classic_dim", Thinking: "#123456", Responding: "classic", Muted: "", Ringing: "#00ff00", SpeakNightLight: true},
	}
	var compared int
	for si, lc := range settings {
		for _, idle := range idles {
			for _, style := range []string{"pulse", "blink", "solid"} {
				d.mu.Lock()
				d.hw.notifyColour, d.hw.notifyStyle = oldColours("#ff6000"), style
				d.hw.idleColour = idle
				d.mu.Unlock()
				for _, state := range []int{ledError, ledStock, ledRinging, ledListening, ledThinking, ledSpeaking, ledNotify, ledMuted, ledIdle} {
					for _, ms := range []int{0, 137, 250, 500, 601, 1100, 2000, 3333} {
						now := time.Duration(at(ms).UnixNano())
						want := before(d, state, now, lc, idle)
						got := ledColors(d.ledFrame(state, now, lc, idle), state, lc, 4)
						if !slices.Equal(got, want[:]) {
							t.Errorf("setting %d, style %s, state %s, %d ms: got %v, want %v", si, style, ledStateName(state), ms, got, want)
						}
						compared++
					}
				}
			}
		}
	}
	// the speaking state with the night light following: the frame is the same
	// (the night light is written beside it, not in it)
	lc := settings[0]
	lc.SpeakNightLight = true
	for _, ms := range []int{0, 500, 1500} {
		now := time.Duration(at(ms).UnixNano())
		want := before(d, ledSpeaking, now, lc, [4]hw.RGB{})
		if got := ledColors(d.ledFrame(ledSpeaking, now, lc, [4]hw.RGB{}), ledSpeaking, lc, 4); !slices.Equal(got, want[:]) {
			t.Errorf("speaking with the night light, %d ms: got %v, want %v", ms, got, want)
		}
	}
	if compared != 4*2*3*9*8 {
		t.Errorf("%d frames compared", compared)
	}
}

// Four LEDs take the levels as they are; five take them at 0, 0.75, 1.5,
// 2.25 and 3 of the four's line: the ends are the four's ends, the middle
// between, so the chase keeps its timing and shape.
func TestLEDLevel(t *testing.T) {
	l := [4]float64{0, 1, 0.5, 1}
	for i := 0; i < 4; i++ {
		if got := ledLevel(l, i, 4); got != l[i] {
			t.Errorf("four LEDs, %d: %v, want %v", i, got, l[i])
		}
	}
	want := []float64{0, 0.75, 0.75, 0.625, 1}
	for i := 0; i < 5; i++ {
		if got := ledLevel(l, i, 5); got < want[i]-1e-12 || got > want[i]+1e-12 {
			t.Errorf("five LEDs, %d: %v, want %v", i, got, want[i])
		}
	}
	// a level the same on the four is the same on the five; the chase on five
	// keeps its ends, and its middle is the four's middle two averaged
	for _, f := range []float64{0, 0.03, 0.5, 1} {
		for i := 0; i < 5; i++ {
			if got := ledLevel(spread(f), i, 5); got != f {
				t.Errorf("one level %v on five, %d: %v", f, i, got)
			}
		}
	}
	for ms := 0; ms < 1200; ms += 40 {
		c4 := chase(time.Duration(ms) * time.Millisecond)
		if ledLevel(c4, 0, 5) != c4[0] || ledLevel(c4, 4, 5) != c4[3] || ledLevel(c4, 2, 5) != (c4[1]+c4[2])/2 {
			t.Errorf("%d ms: the chase's ends or middle moved: %v -> %v", ms, c4,
				[]float64{ledLevel(c4, 0, 5), ledLevel(c4, 1, 5), ledLevel(c4, 2, 5), ledLevel(c4, 3, 5), ledLevel(c4, 4, 5)})
		}
	}
	// on one LED: the first level; on three: 0, the middle two averaged, 1
	if ledLevel(l, 0, 1) != 0 || ledLevel(l, 1, 3) != 0.75 || ledLevel(l, 2, 3) != 1 {
		t.Errorf("one and three LEDs: %v %v %v", ledLevel(l, 0, 1), ledLevel(l, 1, 3), ledLevel(l, 2, 3))
	}
}

// The palette on five: the classic one's fifth colour is the first again,
// dimmed as the rest; one colour is on all five; ledColours is the palette
// on four.
func TestLEDPalette(t *testing.T) {
	c := ledPalette("classic", 5)
	if !slices.Equal(c, []hw.RGB{{B: 255}, {R: 255}, {R: 255, G: 180}, {G: 255}, {B: 255}}) {
		t.Errorf("classic on five: %v", c)
	}
	d := ledPalette("classic_dim", 5)
	if d[0] != (hw.RGB{B: 51}) || d[4] != d[0] || d[1] != (hw.RGB{R: 51}) {
		t.Errorf("classic_dim on five: %v", d)
	}
	if x := ledPalette("#102030", 5); !slices.Equal(x, []hw.RGB{{R: 16, G: 32, B: 48}, {R: 16, G: 32, B: 48}, {R: 16, G: 32, B: 48}, {R: 16, G: 32, B: 48}, {R: 16, G: 32, B: 48}}) {
		t.Errorf("one colour on five: %v", x)
	}
	if !slices.Equal(ledPalette("", 5), make([]hw.RGB, 5)) {
		t.Error("\"\" is off")
	}
	for _, spec := range []string{"classic", "classic_dim", "", "#ff8000", "#abcdef"} {
		if c4 := ledColours(spec); !slices.Equal(c4[:], ledPalette(spec, 4)) || c4 != oldColours(spec) {
			t.Errorf("%q on four: %v, %v, %v", spec, c4, ledPalette(spec, 4), oldColours(spec))
		}
	}
	// the stock hold counts from the left: on five, five can light
	fr := ledFrame{spec: "#ff8000", lit: 7}
	if got := fr.leds(5); !slices.Equal(got, []hw.RGB{{R: 255, G: 128}, {R: 255, G: 128}, {R: 255, G: 128}, {R: 255, G: 128}, {R: 255, G: 128}}) {
		t.Errorf("seven lit on five: %v", got)
	}
	fr.lit = 2
	if got := fr.leds(5); !slices.Equal(got, []hw.RGB{{R: 255, G: 128}, {R: 255, G: 128}, {}, {}, {}}) {
		t.Errorf("two lit on five: %v", got)
	}
	// a colour set on the four goes on the fifth as the fourth's
	fr = thatColour([4]hw.RGB{{R: 1}, {G: 2}, {B: 3}, {R: 4, G: 5, B: 6}})
	if got := fr.leds(5); got[4] != (hw.RGB{R: 4, G: 5, B: 6}) {
		t.Errorf("the fifth LED: %v", got[4])
	}
}

// ledsN: the Essential's four, the Smart Clock with Alexa's five; the Dots
// have none (their ring is their lights), and ledsN says four as before.
func TestLedsN(t *testing.T) {
	for k, want := range map[board.Kind]int{board.Luna: 4, board.Kind(9): 4, board.Iris: 5, board.Biscuit: 4, board.Donut: 4, board.Unsupported: 4} {
		if got := ledsN(k); got != want {
			t.Errorf("%v: %d, want %d", k, got, want)
		}
	}
	if (&daemon{board: board.Iris}).lights() != 4 {
		t.Error("the page and the API keep the four")
	}
}

// startedChip is the Smart Clock with Alexa's chip as Open leaves it, on a
// stand-in: every register written once, off, the writes forgotten.
func startedChip(dev *is31test.Chip) *is31.Chip {
	chip := is31.New(dev.Write, nil)
	for reg := 0; reg < 256; reg++ {
		if is31.FaceReg(byte(reg)) || is31.LEDReg(byte(reg)) {
			chip.Set(byte(reg), 0)
		}
	}
	dev.Reset()
	return chip
}
