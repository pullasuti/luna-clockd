package tui

import (
	"math/rand/v2"
	"time"

	"lenovo-satellite/internal/display"
)

// A short version of the luna teaser (cmd/clockd/teaser.go) on the
// terminal's four digits at start: the time starts to glitch, the noise
// grows until nothing of the time is left, dies away into a dark face where
// a lone segment sparks now and then, then the segments settle into "luna",
// which holds for a moment before the clock comes back. Any key skips it.
//
// teaserTiming: the phase boundaries, counted from the start. Zero fade and
// dark skip those phases.
type teaserTiming struct {
	step      time.Duration // a new noise pattern every step
	calm      time.Duration // the normal face with a few stray flickers
	chaos     time.Duration // the noise grows until the face is gone
	fade      time.Duration // the noise dies away
	dark      time.Duration // dark, a lone segment sparks now and then
	form      time.Duration // the segments settle into "luna"
	hold      time.Duration // "luna" holds, now and then a segment flickers
	length    time.Duration // dissolves back into the clock
	formStep  time.Duration // noise cadence while "luna" forms (0: step)
	formNoise float64       // segment noise as "luna" starts to form
	formFades bool          // the noise thins out as "luna" forms
}

// teaserIntro: the clock's teaser at about half speed: 6.2 s instead of
// 11.6 s, long enough to read, short enough not to be in the way.
var teaserIntro = teaserTiming{
	step:      80 * time.Millisecond,
	calm:      600 * time.Millisecond,
	chaos:     2000 * time.Millisecond,
	fade:      2800 * time.Millisecond,
	dark:      3600 * time.Millisecond,
	form:      4800 * time.Millisecond,
	hold:      5600 * time.Millisecond,
	length:    6200 * time.Millisecond,
	formStep:  160 * time.Millisecond,
	formNoise: 0.25,
	formFades: true,
}

// teaserMask: the segments that exist on the four big digits.
var teaserMask = [4]byte{0x7f, 0x7f, 0x7f, 0x7f}

// Teaser plays the intro once.
type Teaser struct {
	start time.Time
	seed  uint64
	tm    teaserTiming
}

func NewTeaser(now time.Time) *Teaser {
	return &Teaser{start: now, seed: rand.Uint64(), tm: teaserIntro}
}

// Frame is what the digits show t into the teaser, given the normal frame;
// ok is false when the teaser is over. The same seed and t give the same
// frame.
func (t *Teaser) Frame(normal [4]byte, now time.Time) ([4]byte, bool) {
	tm := t.tm
	d := now.Sub(t.start)
	if d < 0 || d >= tm.length {
		return normal, false
	}
	rng := rand.New(rand.NewPCG(t.seed, uint64(d/tm.step)))
	var luna [4]byte
	var f display.Frame
	f.Big("luna")
	copy(luna[:], f.A[:4])
	ramp := func(a, b time.Duration) float64 { return float64(d-a) / float64(b-a) }
	switch {
	case d < tm.calm:
		return glitch(normal, rng, 0.012), true
	case d < tm.chaos:
		p := ramp(tm.calm, tm.chaos)
		out := glitch(normal, rng, 0.02+0.45*p*p)
		if rng.Float64() < 0.3*p { // a whole digit drops out or lights fully
			i := rng.IntN(4)
			out[i] = 0x7f * byte(rng.IntN(2))
		}
		return out, true
	case d < tm.fade:
		return segNoise(rng, 0.45*(1-ease(ramp(tm.chaos, tm.fade)))), true
	case d < tm.dark:
		var out [4]byte
		if rng.Float64() < 0.07 { // one spark on the big digits
			out[rng.IntN(4)] = 1 << rng.IntN(7)
		}
		return out, true
	case d < tm.form:
		fs := tm.formStep
		if fs == 0 {
			fs = tm.step
		}
		rng := rand.New(rand.NewPCG(t.seed, uint64(d/fs)))
		from := tm.dark
		if tm.dark == 0 { // the first version forms straight out of the chaos
			from = tm.chaos
		}
		q := ease(ramp(from, tm.form))
		p := tm.formNoise
		if tm.formFades {
			p *= 1 - q
		}
		return blend(segNoise(rng, p), luna, rng, q), true
	case d < tm.hold:
		out := luna
		if rng.Float64() < 0.12 {
			out[rng.IntN(4)] ^= 1 << rng.IntN(7)
		}
		return out, true
	default:
		return blend(glitch(luna, rng, 0.08), normal, rng, ease(ramp(tm.hold, tm.length))), true
	}
}

// glitch flips each segment of f with probability p.
func glitch(f [4]byte, rng *rand.Rand, p float64) [4]byte {
	for i := range f {
		f[i] ^= randBits(rng, teaserMask[i], p)
	}
	return f
}

// segNoise lights each segment with probability p.
func segNoise(rng *rand.Rand, p float64) [4]byte {
	var f [4]byte
	for i := range f {
		f[i] = randBits(rng, teaserMask[i], p)
	}
	return f
}

// blend shows each segment as in to with probability q, else as in from.
func blend(from, to [4]byte, rng *rand.Rand, q float64) [4]byte {
	var f [4]byte
	for i := range f {
		m := randBits(rng, 0xff, q)
		f[i] = from[i]&^m | to[i]&m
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
