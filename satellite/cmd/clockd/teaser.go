package main

import (
	"math/rand/v2"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/display"
)

// The teaser (web UI: Display > Clock face; action face_teaser): the normal
// face starts to glitch (segments flicker, symbols blink), the noise grows
// until nothing of the time is left, dies away into a dark face where a lone
// segment sparks now and then (the suspense), then the segments settle into
// the clock's word, which holds for a few seconds before the clock comes
// back. With Display.StartupAnimation on, the original first version of the
// teaser (faster, without the suspense) plays once when clockd starts.
//
// The word is the board's (teaserBoard): "luna" on the Essential, "IrIS" on
// the Smart Clock with Alexa. The animation and its timings are the same on
// every board with a face.

// teaserTiming is one variant of the teaser: the phase boundaries, counted
// from its start. Zero fade and dark skip those phases (the first version).
type teaserTiming struct {
	step      time.Duration // a new noise pattern every step
	calm      time.Duration // the normal face with a few stray flickers
	chaos     time.Duration // the noise grows until the face is gone
	fade      time.Duration // the noise dies away
	dark      time.Duration // dark, a lone segment sparks now and then
	form      time.Duration // the segments settle into the word
	hold      time.Duration // the word holds, now and then a segment flickers
	length    time.Duration // dissolves back into the clock
	formStep  time.Duration // noise cadence while the word forms (0: step)
	formNoise float64       // segment noise as the word starts to form
	formFades bool          // the noise thins out as the word forms
}

var (
	// teaserSlow: the teaser as it plays on demand, since v0.107.2.
	teaserSlow = teaserTiming{
		step:      80 * time.Millisecond,
		calm:      1200 * time.Millisecond,
		chaos:     3400 * time.Millisecond,
		fade:      3800 * time.Millisecond,
		dark:      5600 * time.Millisecond,
		form:      7800 * time.Millisecond,
		hold:      10800 * time.Millisecond,
		length:    11600 * time.Millisecond,
		formStep:  160 * time.Millisecond,
		formNoise: 0.25,
		formFades: true,
	}
	// teaserFirst: the original v0.107.0 teaser, faster and without the dark
	// suspense. It plays once at startup when Display.StartupAnimation is on.
	teaserFirst = teaserTiming{
		step:      80 * time.Millisecond,
		calm:      1200 * time.Millisecond,
		chaos:     3400 * time.Millisecond,
		form:      4800 * time.Millisecond,
		hold:      7800 * time.Millisecond,
		length:    8600 * time.Millisecond,
		formNoise: 0.45,
	}
)

// teaserBoard is what a board brings to the teaser: the word its segments
// settle into, on the four big digits with nothing else lit (the colon stays
// off), and the mask, the segments and symbols the face has, which the noise
// never leaves. The glitch flips bits within the mask, the noise lights bits
// within it, the word lies within it and the normal frame is masked before
// it enters (the Smart Clock with Alexa's face loop sets a mute bit that
// lights nothing there), so no frame of the teaser has a segment the face
// lacks; and as every mask leaves at least one bit of some register dark, no
// noise frame can be the all-on test pattern the face loop sends for
// face_test (display.Frame.testPattern lights every register).
type teaserBoard struct {
	word display.Frame
	mask display.Frame
}

var (
	// teaserLuna: the Essential's. Its chip A has four big digits and nothing
	// on its grids 4 and 5; chip B the small digits, the status row with the
	// mute symbol, the temperature row, the weather and the weekdays.
	teaserLuna = teaserBoard{
		word: display.Frame{A: [6]byte{0x38, 0x1c, 0x54, 0x77}}, // l u n a, as display.Font draws them
		mask: display.Frame{
			A: [6]byte{0x7f, 0x7f, 0x7f, 0x7f, 0, 0},
			B: [6]byte{0x7f, 0x7f, 0x3f, 0x7f, 0x3f, 0x7f},
		},
	}
	// teaserIris: the Smart Clock with Alexa's. The same Frame bits drive its
	// LED chip (display.FaceRegs), with two differences: the second small
	// pair is on Frame.A[4] and A[5] (the humidity; nothing without one, so
	// only the teaser's noise and the test pattern light it), and there is
	// no mute symbol on the chip (the red one is the mute light, not a
	// segment), so the Frame's mute bit, B[2] bit 1, lights nothing and is
	// left out of the mask. The word is "IrIS": an I as the 1's two right
	// segments, an r, and an S as the 5.
	teaserIris = teaserBoard{
		word: display.Frame{A: [6]byte{0x06, 0x50, 0x06, 0x6d}}, // I r I S
		mask: display.Frame{
			A: [6]byte{0x7f, 0x7f, 0x7f, 0x7f, 0x7f, 0x7f},
			B: [6]byte{0x7f, 0x7f, 0x3d, 0x7f, 0x3f, 0x7f},
		},
	}
)

// teaserFor is the board's teaser data: the Smart Clock with Alexa's, or the
// Essential's for every other board (a board without a face never plays it).
func teaserFor(k board.Kind) teaserBoard {
	if k == board.Iris {
		return teaserIris
	}
	return teaserLuna
}

// teaser plays the slow teaser once, over whatever the face shows.
func (f *face) teaser() { f.playTeaser(teaserSlow) }

// playTeaser starts a teaser variant, over whatever the face shows: with
// this board's word and mask.
func (f *face) playTeaser(tm teaserTiming) {
	f.mu.Lock()
	f.teaserStart, f.teaserSeed, f.teaserV, f.teaserB = time.Now(), rand.Uint64(), tm, teaserFor(f.kind)
	f.mu.Unlock()
}

// teaserOn: a teaser is playing (the web UI's face picture follows it closely).
func (f *face) teaserOn() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.teaserStart.IsZero()
}

// teaserFrame is what the face shows t into the teaser, given the normal
// frame; ok is false when the teaser is over. The same seed and t give the
// same frame.
func teaserFrame(normal display.Frame, t time.Duration, seed uint64, tm teaserTiming, tb teaserBoard) (display.Frame, bool) {
	if t < 0 || t >= tm.length {
		return normal, false
	}
	normal = tb.masked(normal) // the face's own bits outside the mask light nothing: not in the teaser either
	rng := rand.New(rand.NewPCG(seed, uint64(t/tm.step)))
	word := tb.word
	ramp := func(a, b time.Duration) float64 { return float64(t-a) / float64(b-a) }
	switch {
	case t < tm.calm:
		return tb.glitch(normal, rng, 0.012), true
	case t < tm.chaos:
		p := ramp(tm.calm, tm.chaos)
		out := tb.glitch(normal, rng, 0.02+0.45*p*p)
		if rng.Float64() < 0.3*p { // a whole big digit drops out or lights fully
			i := rng.IntN(4)
			out.A[i] = 0x7f * byte(rng.IntN(2))
		}
		return out, true
	case t < tm.fade:
		return tb.noise(rng, 0.45*(1-ease(ramp(tm.chaos, tm.fade)))), true
	case t < tm.dark:
		var out display.Frame
		if rng.Float64() < 0.07 { // one spark on the big digits
			out.A[rng.IntN(4)] = 1 << rng.IntN(7)
		}
		return out, true
	case t < tm.form:
		fs := tm.formStep
		if fs == 0 {
			fs = tm.step
		}
		rng := rand.New(rand.NewPCG(seed, uint64(t/fs)))
		from := tm.dark
		if tm.dark == 0 { // the first version forms straight out of the chaos
			from = tm.chaos
		}
		q := ease(ramp(from, tm.form))
		p := tm.formNoise
		if tm.formFades {
			p *= 1 - q
		}
		return blend(tb.noise(rng, p), word, rng, q), true
	case t < tm.hold:
		out := word
		if rng.Float64() < 0.12 {
			out.A[rng.IntN(4)] ^= 1 << rng.IntN(7)
		}
		return out, true
	default:
		return blend(tb.glitch(word, rng, 0.08), normal, rng, ease(ramp(tm.hold, tm.length))), true
	}
}

// masked clears the segments the face lacks.
func (tb teaserBoard) masked(f display.Frame) display.Frame {
	for i := range f.A {
		f.A[i] &= tb.mask.A[i]
		f.B[i] &= tb.mask.B[i]
	}
	return f
}

// glitch flips each segment of f with probability p, within the mask.
func (tb teaserBoard) glitch(f display.Frame, rng *rand.Rand, p float64) display.Frame {
	for i := range f.A {
		f.A[i] ^= randBits(rng, tb.mask.A[i], p)
		f.B[i] ^= randBits(rng, tb.mask.B[i], p)
	}
	return f
}

// noise lights each segment with probability p, within the mask.
func (tb teaserBoard) noise(rng *rand.Rand, p float64) display.Frame {
	var f display.Frame
	for i := range f.A {
		f.A[i] = randBits(rng, tb.mask.A[i], p)
		f.B[i] = randBits(rng, tb.mask.B[i], p)
	}
	return f
}

// blend shows each segment as in to with probability q, else as in from.
func blend(from, to display.Frame, rng *rand.Rand, q float64) display.Frame {
	var f display.Frame
	for i := range f.A {
		m := randBits(rng, 0xff, q)
		f.A[i] = from.A[i]&^m | to.A[i]&m
		m = randBits(rng, 0xff, q)
		f.B[i] = from.B[i]&^m | to.B[i]&m
	}
	return f
}

// randBits sets each bit of mask with probability p.
func randBits(rng *rand.Rand, mask byte, p float64) byte {
	var b byte
	for k := 0; k < 8; k++ {
		if mask&(1<<k) != 0 && rng.Float64() < p {
			b |= 1 << k
		}
	}
	return b
}

func ease(x float64) float64 { return x * x * (3 - 2*x) }
