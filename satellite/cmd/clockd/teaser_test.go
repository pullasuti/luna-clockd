package main

import (
	"bytes"
	"math/rand/v2"
	"path/filepath"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/display"
	"lenovo-satellite/internal/is31"
	"lenovo-satellite/internal/is31/is31test"
)

// The Essential's teaser, both variants: the same frames as before the word
// and the mask became the board's data. The first variant against the
// v0.107.0 code, the slow one against the code as it was before.
func TestTeaserFrame(t *testing.T) {
	var normal, luna display.Frame
	normal.Big("2147")
	normal.Set("colon", true)
	normal.Set("snow", true)
	normal.Weekday(time.Thursday)
	luna = teaserLuna.word
	const seed = 42

	for _, tm := range []teaserTiming{teaserSlow, teaserFirst} {
		if fr, ok := teaserFrame(normal, tm.length, seed, tm, teaserLuna); ok || fr != normal {
			t.Errorf("%+v: after the end: ok %v", tm, ok)
		}
		a, _ := teaserFrame(normal, 2*time.Second, seed, tm, teaserLuna)
		b, _ := teaserFrame(normal, 2*time.Second+10*time.Millisecond, seed, tm, teaserLuna) // same 80 ms step
		if a != b {
			t.Error("same seed and step gave different frames")
		}
		// never a segment that doesn't exist
		for ms := time.Duration(0); ms < tm.length; ms += tm.step {
			fr, ok := teaserFrame(normal, ms, seed, tm, teaserLuna)
			if !ok {
				t.Fatalf("over early at %v", ms)
			}
			for i := range fr.A {
				if fr.A[i]&^teaserLuna.mask.A[i] != 0 || fr.B[i]&^teaserLuna.mask.B[i] != 0 {
					t.Fatalf("%v: segment outside the face: %x %x", ms, fr.A, fr.B)
				}
			}
		}
		// the hold shows the word (at most one segment flickering) and nothing else
		for ms := tm.form; ms < tm.hold; ms += tm.step {
			fr, _ := teaserFrame(normal, ms, seed, tm, teaserLuna)
			diff := 0
			for i := range fr.A {
				for x := fr.A[i] ^ luna.A[i]; x != 0; x &= x - 1 {
					diff++
				}
			}
			if diff > 1 || fr.B != luna.B {
				t.Fatalf("%v: not the word: %x %x", ms, fr.A, fr.B)
			}
		}
		// the suspense: a dark face, at most one spark (the first version has none)
		if tm.fade > 0 {
			for ms := tm.fade; ms < tm.dark; ms += tm.step {
				fr, _ := teaserFrame(normal, ms, seed, tm, teaserLuna)
				lit := 0
				for i := range fr.A {
					for x := fr.A[i] | fr.B[i]; x != 0; x &= x - 1 {
						lit++
					}
				}
				if lit > 1 {
					t.Fatalf("%v: %d segments lit in the dark", ms, lit)
				}
			}
		}
		// the chaos really hides the time at its peak
		changed := 0
		for s := uint64(0); s < 20; s++ {
			fr, _ := teaserFrame(normal, tm.chaos-tm.step, s, tm, teaserLuna)
			if fr.A != normal.A {
				changed++
			}
		}
		if changed < 19 {
			t.Errorf("peak noise left the time as it was in %d of 20 runs", 20-changed)
		}
		// frame for frame as before
		for ms := time.Duration(0); ms < tm.length; ms += tm.step {
			fr, ok := teaserFrame(normal, ms, seed, tm, teaserLuna)
			if old := beforeBoards(normal, ms, seed, tm); !ok || fr != old {
				t.Fatalf("%+v at %v: differs from the teaser before the boards", tm.step, ms)
			}
		}
	}

	// the first variant matches the original v0.107.0 teaser frame for frame
	for ms := time.Duration(0); ms < 8600*time.Millisecond; ms += 80 * time.Millisecond {
		fr, ok := teaserFrame(normal, ms, seed, teaserFirst, teaserLuna)
		if old := v107Frame(normal, ms, seed); !ok || fr != old {
			t.Fatalf("%v: teaserFirst differs from the v0.107.0 teaser", ms)
		}
	}
}

// The Smart Clock with Alexa's teaser: its board's word and mask, nothing
// outside them, and no frame that is the all-on test pattern on any board.
func TestTeaserBoards(t *testing.T) {
	// which board plays what: the Smart Clock with Alexa's data there, the
	// Essential's on every other board
	for k, want := range map[board.Kind]teaserBoard{board.Luna: teaserLuna, board.Biscuit: teaserLuna, board.Donut: teaserLuna,
		board.Unsupported: teaserLuna, board.Kind(9): teaserLuna, board.Iris: teaserIris} {
		if got := teaserFor(k); got != want {
			t.Errorf("%v: teaser data of another board", k)
		}
	}
	// the words: on the big digits, nothing else lit (the colon off)
	var irIS display.Frame
	copy(irIS.A[:4], []byte{0x06, 0x50, 0x06, 0x6d})
	if teaserIris.word != irIS || teaserLuna.word.A != [6]byte{0x38, 0x1c, 0x54, 0x77, 0, 0} {
		t.Errorf("words: iris %x %x, luna %x %x", teaserIris.word.A, teaserIris.word.B, teaserLuna.word.A, teaserLuna.word.B)
	}
	for _, tb := range []teaserBoard{teaserLuna, teaserIris} {
		if tb.word.B != [6]byte{} || tb.word.A[4]|tb.word.A[5] != 0 || tb.word.A[0]|tb.word.A[1]|tb.word.A[2]|tb.word.A[3] == 0 {
			t.Errorf("word %x %x: not on the four big digits alone", tb.word.A, tb.word.B)
		}
		// the word lies within the mask
		for i := range tb.word.A {
			if tb.word.A[i]&^tb.mask.A[i] != 0 || tb.word.B[i]&^tb.mask.B[i] != 0 {
				t.Errorf("word %x %x outside the mask %x %x", tb.word.A, tb.word.B, tb.mask.A, tb.mask.B)
			}
		}
		// every mask leaves a bit dark somewhere, so no noise within it can
		// be the test pattern (every register 0x7f)
		dark := false
		for i := range tb.mask.A {
			dark = dark || tb.mask.A[i] != 0x7f || tb.mask.B[i] != 0x7f
		}
		if !dark {
			t.Errorf("mask %x %x leaves no register with a dark bit", tb.mask.A, tb.mask.B)
		}
	}
	// the masks are what each face has: the Essential's second small pair
	// absent, its mute symbol there; the Smart Clock with Alexa's the other
	// way round (the mute is its red light, not a segment)
	if teaserLuna.mask != (display.Frame{A: [6]byte{0x7f, 0x7f, 0x7f, 0x7f, 0, 0}, B: [6]byte{0x7f, 0x7f, 0x3f, 0x7f, 0x3f, 0x7f}}) {
		t.Errorf("the Essential's mask %x %x", teaserLuna.mask.A, teaserLuna.mask.B)
	}
	if teaserIris.mask != (display.Frame{A: [6]byte{0x7f, 0x7f, 0x7f, 0x7f, 0x7f, 0x7f}, B: [6]byte{0x7f, 0x7f, 0x3d, 0x7f, 0x3f, 0x7f}}) {
		t.Errorf("the Smart Clock with Alexa's mask %x %x", teaserIris.mask.A, teaserIris.mask.B)
	}

	// the frames, both variants, a handful of seeds: within the mask, never
	// the test pattern, the word formed and held; on the Smart Clock with
	// Alexa the noise reaches the second small pair, on the Essential never
	var normal display.Frame
	normal.Big("2147")
	normal.Set("colon", true)
	normal.Set("mute", true)
	normal.Weekday(time.Friday)
	for _, tb := range []teaserBoard{teaserLuna, teaserIris} {
		for _, tm := range []teaserTiming{teaserSlow, teaserFirst} {
			small := false
			for s := uint64(0); s < 8; s++ {
				for ms := time.Duration(0); ms < tm.length; ms += tm.step {
					fr, ok := teaserFrame(normal, ms, s, tm, tb)
					if !ok {
						t.Fatalf("over early at %v", ms)
					}
					if fr == (display.Frame{A: [6]byte{0x7f, 0x7f, 0x7f, 0x7f, 0x7f, 0x7f}, B: [6]byte{0x7f, 0x7f, 0x7f, 0x7f, 0x7f, 0x7f}}) {
						t.Fatalf("seed %d at %v: the test pattern", s, ms)
					}
					for i := range fr.A {
						if fr.A[i]&^tb.mask.A[i] != 0 || fr.B[i]&^tb.mask.B[i] != 0 {
							t.Fatalf("seed %d at %v: segment outside the face: %x %x", s, ms, fr.A, fr.B)
						}
					}
					small = small || fr.A[4]|fr.A[5] != 0
					if ms >= tm.form && ms < tm.hold {
						diff := 0
						for i := range fr.A {
							for x := fr.A[i] ^ tb.word.A[i]; x != 0; x &= x - 1 {
								diff++
							}
						}
						if diff > 1 || fr.B != tb.word.B {
							t.Fatalf("seed %d at %v: not the word: %x %x", s, ms, fr.A, fr.B)
						}
					}
				}
			}
			if small != (tb == teaserIris) {
				t.Errorf("%+v on %x %x: the second small pair lit %v", tm.step, tb.mask.A, tb.mask.B, small)
			}
		}
	}
	// the mute bit never lights on the Smart Clock with Alexa, not even in
	// the glitch over a muted face
	for ms := time.Duration(0); ms < teaserFirst.length; ms += teaserFirst.step {
		if fr, _ := teaserFrame(normal, ms, 3, teaserFirst, teaserIris); fr.B[2]&0x02 != 0 {
			t.Fatalf("%v: the mute bit lit", ms)
		}
	}
}

// The face starts each variant with its board's data.
func TestFaceTeaserBoard(t *testing.T) {
	for k, want := range map[board.Kind]teaserBoard{board.Luna: teaserLuna, board.Iris: teaserIris} {
		f := newFace(t, &bytes.Buffer{}, k)
		f.teaser() // on demand: the slow one
		on := f.teaserOn()
		f.mu.Lock()
		v, b := f.teaserV, f.teaserB
		f.mu.Unlock()
		if !on || v != teaserSlow || b != want {
			t.Errorf("%v: teaser on %v, variant %+v, data %x %x", k, on, v, b.word.A, b.mask.A)
		}
	}

	// the startup teaser on the Smart Clock with Alexa: its word and mask,
	// and the frames reach the chip's face registers only
	var buf bytes.Buffer
	dev := is31test.New()
	f := newFace(t, &buf, board.Iris)
	f.chip = startedChip(dev)
	f.tk = newTimeKeeper(f.log, f.cfg, filepath.Join(t.TempDir(), "state.json"))
	f.cfg.Update(func(c *config.Config) { c.Display.StartupAnimation = true })
	dev.Reset()
	if started := runFace(t, f, true); !started {
		t.Fatal("the face loop did not start with the chip")
	}
	f.mu.Lock()
	started, v, b := !f.teaserStart.IsZero(), f.teaserV, f.teaserB
	f.mu.Unlock()
	if !started || v != teaserFirst || b != teaserIris {
		t.Errorf("startup teaser started %v, variant %+v, data %x %x", started, v, b.word.A, b.mask.A)
	}
	if !bytes.Contains(buf.Bytes(), []byte("startup teaser")) {
		t.Errorf("logged %q, want the startup teaser line", logLines(&buf))
	}
	writes := dev.Writes()
	if len(writes) == 0 {
		t.Fatal("the face wrote nothing")
	}
	for _, w := range writes {
		if !is31.FaceReg(w[0]) {
			t.Errorf("%#02x written: not one of the face's registers", w[0])
		}
	}
}

// frozenLuna is the Essential's mask as it was before the boards had their own,
// written out here: the comparisons below must not use the code's own.
var frozenLuna = teaserBoard{mask: display.Frame{
	A: [6]byte{0x7f, 0x7f, 0x7f, 0x7f, 0, 0},
	B: [6]byte{0x7f, 0x7f, 0x3f, 0x7f, 0x3f, 0x7f},
}}

// beforeBoards is teaserFrame as it was before the word and the mask became
// the board's data: one word, "luna", and the Essential's mask. Kept here to
// prove that the Essential's two variants play the same frames as before.
func beforeBoards(normal display.Frame, t time.Duration, seed uint64, tm teaserTiming) display.Frame {
	if t < 0 || t >= tm.length {
		return normal
	}
	rng := rand.New(rand.NewPCG(seed, uint64(t/tm.step)))
	var luna display.Frame
	luna.Big("luna")
	ramp := func(a, b time.Duration) float64 { return float64(t-a) / float64(b-a) }
	switch {
	case t < tm.calm:
		return frozenLuna.glitch(normal, rng, 0.012)
	case t < tm.chaos:
		p := ramp(tm.calm, tm.chaos)
		out := frozenLuna.glitch(normal, rng, 0.02+0.45*p*p)
		if rng.Float64() < 0.3*p {
			i := rng.IntN(4)
			out.A[i] = 0x7f * byte(rng.IntN(2))
		}
		return out
	case t < tm.fade:
		return frozenLuna.noise(rng, 0.45*(1-ease(ramp(tm.chaos, tm.fade))))
	case t < tm.dark:
		var out display.Frame
		if rng.Float64() < 0.07 {
			out.A[rng.IntN(4)] = 1 << rng.IntN(7)
		}
		return out
	case t < tm.form:
		fs := tm.formStep
		if fs == 0 {
			fs = tm.step
		}
		rng := rand.New(rand.NewPCG(seed, uint64(t/fs)))
		from := tm.dark
		if tm.dark == 0 {
			from = tm.chaos
		}
		q := ease(ramp(from, tm.form))
		p := tm.formNoise
		if tm.formFades {
			p *= 1 - q
		}
		return blend(frozenLuna.noise(rng, p), luna, rng, q)
	case t < tm.hold:
		out := luna
		if rng.Float64() < 0.12 {
			out.A[rng.IntN(4)] ^= 1 << rng.IntN(7)
		}
		return out
	default:
		return blend(frozenLuna.glitch(luna, rng, 0.08), normal, rng, ease(ramp(tm.hold, tm.length)))
	}
}

// v107Frame is the v0.107.0 teaserFrame, kept here to prove that teaserFirst
// plays the original animation frame for frame.
func v107Frame(normal display.Frame, t time.Duration, seed uint64) display.Frame {
	const (
		calm, chaos = 1200 * time.Millisecond, 3400 * time.Millisecond
		form, hold  = 4800 * time.Millisecond, 7800 * time.Millisecond
		length      = 8600 * time.Millisecond
		step        = 80 * time.Millisecond
	)
	if t < 0 || t >= length {
		return normal
	}
	rng := rand.New(rand.NewPCG(seed, uint64(t/step)))
	var luna display.Frame
	luna.Big("luna")
	ramp := func(a, b time.Duration) float64 { return float64(t-a) / float64(b-a) }
	switch {
	case t < calm:
		return frozenLuna.glitch(normal, rng, 0.012)
	case t < chaos:
		p := ramp(calm, chaos)
		out := frozenLuna.glitch(normal, rng, 0.02+0.45*p*p)
		if rng.Float64() < 0.3*p {
			i := rng.IntN(4)
			out.A[i] = 0x7f * byte(rng.IntN(2))
		}
		return out
	case t < form:
		return blend(frozenLuna.noise(rng, 0.45), luna, rng, ease(ramp(chaos, form)))
	case t < hold:
		out := luna
		if rng.Float64() < 0.12 {
			out.A[rng.IntN(4)] ^= 1 << rng.IntN(7)
		}
		return out
	default:
		return blend(frozenLuna.glitch(luna, rng, 0.08), normal, rng, ease(ramp(hold, length)))
	}
}
