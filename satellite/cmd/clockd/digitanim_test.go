package main

import (
	"bytes"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/display"
)

// animFace is a face whose digits change in the style at the speed.
func animFace(t *testing.T, style string, speed int) *face {
	t.Helper()
	f := newFace(t, &bytes.Buffer{}, board.Luna)
	if err := f.cfg.Update(func(c *config.Config) { c.Display.DigitAnim, c.Display.DigitAnimSpeed = style, speed }); err != nil {
		t.Fatal(err)
	}
	return f
}

// clockFrame is the face's frame for a 24-hour time.
func clockFrame(h, m int) display.Frame {
	var fr display.Frame
	fr.Big(fmt.Sprintf("%02d%02d", h, m))
	fr.Set("colon", true)
	return fr
}

// animAt is one face-loop pass at the moment at: fr is the pass's frame,
// plain says whether its big digits show nothing but the time (as the loop
// works out for the animation).
func (f *face) animAt(t *testing.T, at time.Time, fr display.Frame, plain bool) display.Frame {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.animPass(fr, at, plain)
}

func digitGlyph(d int) byte { return display.Font[rune('0'+d)] }

// The styles, without Off; the default step; the minute that changes at
// animT1 (12:59 becomes 13:00).
var (
	animStyles = config.DigitAnims[1:]
	animStep   = config.DefaultAnimSpeed * time.Millisecond
	animT0     = time.Date(2026, 12, 12, 12, 59, 0, 0, time.UTC)
	animT1     = animT0.Add(time.Minute)
)

// fixedSeed makes the random styles reproducible for a test.
func fixedSeed(t *testing.T, seed uint64) {
	t.Helper()
	old := newAnimSeed
	newAnimSeed = func() uint64 { return seed }
	t.Cleanup(func() { newAnimSeed = old })
}

// The ten digits are ten different glyphs (the roll style counts them), and
// each pen writes exactly its digit's segments, one more per stroke.
func TestDigitGlyphs(t *testing.T) {
	seen := map[byte]int{}
	for d, g := range digitGlyphs {
		if g == 0 || g&^0x7f != 0 {
			t.Errorf("digit %d is the glyph %02x", d, g)
		}
		if other, dup := seen[g]; dup {
			t.Errorf("digits %d and %d are the same glyph", other, d)
		}
		seen[g] = d
		if penPrefix[d][0] != 0 || penPrefix[d][len(pen[d])] != g {
			t.Errorf("digit %d: the pen draws %02x after %d strokes, the digit is %02x", d, penPrefix[d][len(pen[d])], len(pen[d]), g)
		}
		for k := 1; k < len(penPrefix[d]); k++ {
			cur, prev := penPrefix[d][k], penPrefix[d][k-1]
			if cur&^g != 0 {
				t.Errorf("digit %d after %d strokes: %02x has a segment the digit has not", d, k, cur)
			}
			if k <= len(pen[d]) && (bits.OnesCount8(cur) != k || cur&prev != prev) {
				t.Errorf("digit %d after %d strokes: %02x (before %02x) is not one more of its segments", d, k, cur, prev)
			} else if k > len(pen[d]) && cur != g {
				t.Errorf("digit %d after %d strokes: %02x, the pen is done", d, k, cur)
			}
		}
		if dg, ok := glyphDigit(g); !ok || dg != d {
			t.Errorf("glyph %02x is digit %d, %v", g, dg, ok)
		}
	}
	if _, ok := glyphDigit(display.Font[' ']); ok {
		t.Error("the empty place passes for a digit")
	}
}

// Every style, every digit pair, every step: before it starts the old digit,
// from its last step on the new one, so the frame after it is the normal one.
func TestAnimEndsOnTheNewDigit(t *testing.T) {
	for _, style := range animStyles {
		for o := 0; o < 10; o++ {
			for n := 0; n < 10; n++ {
				from, to := digitGlyph(o), digitGlyph(n)
				steps := animSteps(style, from, to, animStep)
				if o != n && steps < 1 {
					t.Errorf("%s %d -> %d takes %d steps", style, o, n, steps)
				}
				if got := animGlyph(style, from, to, -1, animStep, 1); got != from {
					t.Errorf("%s %d -> %d before the start: %02x", style, o, n, got)
				}
				for k := 0; k <= steps; k++ {
					g := animGlyph(style, from, to, k, animStep, 1)
					if g&^0x7f != 0 {
						t.Errorf("%s %d -> %d, step %d: a segment outside the digit: %02x", style, o, n, k, g)
					}
					if k == steps && g != to {
						t.Errorf("%s %d -> %d, step %d (done): %02x, want the new digit", style, o, n, k, g)
					}
				}
				if o == n && steps != 0 {
					t.Errorf("%s: a digit that stays takes %d steps", style, steps)
				}
			}
		}
	}
}

// slide: three steps out (the old digit alone), a blank, two steps in (the
// new digit alone); each bar walks one row per step.
func TestAnimSlide(t *testing.T) {
	lit := func(g, seg byte) bool { return g&seg != 0 }
	style := config.DigitAnimSlide
	for o := 0; o < 10; o++ {
		for n := 0; n < 10; n++ {
			if o == n {
				continue // a digit that stays does not slide
			}
			from, to := digitGlyph(o), digitGlyph(n)
			var out1 byte // half a digit lower: a->g, f->e, b->c, g->d
			for _, m := range [][2]byte{{segA, segG}, {segF, segE}, {segB, segC}, {segG, segD}} {
				if lit(from, m[0]) {
					out1 |= m[1]
				}
			}
			out2 := byte(0) // a whole digit lower: only its top bar is left, at the bottom
			if lit(from, segA) {
				out2 = segD
			}
			in1 := byte(0) // the new digit's bottom bar arrives at the top
			if lit(to, segD) {
				in1 = segA
			}
			var in2 byte // its lower half in the upper half: g->a, e->f, c->b, d->g
			for _, m := range [][2]byte{{segG, segA}, {segE, segF}, {segC, segB}, {segD, segG}} {
				if lit(to, m[0]) {
					in2 |= m[1]
				}
			}
			for k, want := range []byte{out1, out2, 0, in1, in2} {
				if got := animGlyph(style, from, to, k, animStep, 1); got != want {
					t.Errorf("%d -> %d, step %d: %02x, want %02x", o, n, k, got, want)
				}
			}
		}
	}
	// never the old and the new digit in one frame: the way out is the old digit's alone,
	// the way in the new one's
	for o := 0; o < 10; o++ {
		for n := 0; n < 10; n++ {
			if o == n {
				continue
			}
			from, to := digitGlyph(o), digitGlyph(n)
			for _, k := range []int{0, 1, 2} {
				if animGlyph(style, from, to, k, animStep, 1) != animGlyph(style, from, from^0x08, k, animStep, 1) {
					t.Errorf("%d -> %d, step %d: the way out shows something of the new digit", o, n, k)
				}
			}
			for _, k := range []int{3, 4} {
				if animGlyph(style, from, to, k, animStep, 1) != animGlyph(style, to^0x08, to, k, animStep, 1) {
					t.Errorf("%d -> %d, step %d: the way in shows something of the old digit", o, n, k)
				}
			}
		}
	}
	// the look, pinned
	for _, c := range []struct {
		name                 string
		from, to             byte
		out1, out2, in1, in2 byte
	}{
		{"0 -> 1", digitGlyph(0), digitGlyph(1), 0x54, 0x08, 0x00, 0x02},
		{"9 -> 0", digitGlyph(9), digitGlyph(0), 0x5c, 0x08, 0x01, 0x62},
		{"1 -> 7: neither bar: blank for three steps", digitGlyph(1), digitGlyph(7), 0x04, 0x00, 0x00, 0x02},
		{"12-hour clock: the empty place fills", display.Font[' '], digitGlyph(1), 0x00, 0x00, 0x00, 0x02},
	} {
		for k, want := range []byte{c.out1, c.out2, 0, c.in1, c.in2} {
			if got := animGlyph(style, c.from, c.to, k, animStep, 1); got != want {
				t.Errorf("%s, step %d: %02x, want %02x", c.name, k, got, want)
			}
		}
	}
}

// glitch: a new random pattern with every face pass (40 ms), four speed steps
// long whatever the speed; the same seed and pass give the same frame; the old
// digit shows through early, the new one more often late; the new digit at
// the end.
func TestAnimGlitch(t *testing.T) {
	style := config.DigitAnimGlitch
	for o := 0; o < 10; o++ {
		for n := 0; n < 10; n++ {
			from, to := digitGlyph(o), digitGlyph(n)
			for _, ms := range []int{config.AnimSpeedMin, config.DefaultAnimSpeed, config.AnimSpeedMax} {
				step := time.Duration(ms) * time.Millisecond
				passes := 4 * ms / 40 // four speed steps, one pattern per face pass
				if o == n {
					if animSteps(style, from, to, step) != 0 {
						t.Errorf("%d -> %d at %d ms: a digit that stays glitches", o, n, ms)
					}
					continue
				}
				if got := animSteps(style, from, to, step); got != passes || animTick(style, step) != faceTick {
					t.Fatalf("%d -> %d at %d ms: %d steps of %v, want %d face passes", o, n, ms, got, animTick(style, step), passes)
				}
				for k := 0; k < passes; k++ {
					a, b := animGlyph(style, from, to, k, step, 42), animGlyph(style, from, to, k, step, 42)
					if a != b || a&^0x7f != 0 {
						t.Errorf("%d -> %d at %d ms, pass %d: %02x then %02x", o, n, ms, k, a, b)
					}
				}
				if got := animGlyph(style, from, to, passes, step, 42); got != to {
					t.Errorf("%d -> %d at %d ms, after the last pass: %02x", o, n, ms, got)
				}
			}
		}
	}
	// the pattern really changes from pass to pass (400 ms: 40 passes)
	step := config.AnimSpeedMax * time.Millisecond
	distinct := map[byte]bool{}
	for k := 0; k < glitchPasses(step); k++ {
		distinct[animGlyph(style, digitGlyph(2), digitGlyph(5), k, step, 7)] = true
	}
	if len(distinct) < 8 {
		t.Errorf("the flicker shows only %d different frames in %d passes", len(distinct), glitchPasses(step))
	}
	// how far the frame is from the new digit, over 400 seeds: the first quarter
	// of the passes is much further from it than the last quarter (the stray
	// flicker is the same all through, so it cancels out)
	for _, p := range [][2]int{{0, 1}, {2, 5}, {8, 3}, {6, 7}, {1, 4}} {
		from, to := digitGlyph(p[0]), digitGlyph(p[1])
		mean := func(lo, hi int) float64 {
			sum := 0
			for k := lo; k < hi; k++ {
				for seed := uint64(0); seed < 400; seed++ {
					sum += bits.OnesCount8(animGlyph(style, from, to, k, animStep, seed) ^ to)
				}
			}
			return float64(sum) / float64(400*(hi-lo))
		}
		n := glitchPasses(animStep)
		if first, last := mean(0, n/4), mean(n-n/4, n); first-last < 0.4*float64(bits.OnesCount8(from^to)) {
			t.Errorf("%d -> %d: the new digit is not nearer at the end (first quarter %.2f, last quarter %.2f segments away)", p[0], p[1], first, last)
		}
	}
}

// morph: the shared segments stay lit, and exactly one segment changes per
// step: the old digit's own go out in a..g order, then the new one's come on.
func TestAnimMorph(t *testing.T) {
	style := config.DigitAnimMorph
	for o := 0; o < 10; o++ {
		for n := 0; n < 10; n++ {
			from, to := digitGlyph(o), digitGlyph(n)
			gone, come := from&^to, to&^from
			if steps := animSteps(style, from, to, animStep); steps != bits.OnesCount8(gone)+bits.OnesCount8(come) {
				t.Fatalf("%d -> %d: %d steps", o, n, steps)
			}
			prev := from
			for k := 0; k < bits.OnesCount8(gone); k++ {
				g := animGlyph(style, from, to, k, animStep, 1)
				lost := firstSegs(gone, k+1) &^ firstSegs(gone, k) // the next of the old digit's own segments, in a..g order
				if g != from&^firstSegs(gone, k+1) || g&come != 0 || g^prev != lost {
					t.Errorf("%d -> %d, step %d: %02x (before %02x; the segment to lose is %02x)", o, n, k, g, prev, lost)
				}
				prev = g
			}
			for j := 0; j < bits.OnesCount8(come); j++ {
				g := animGlyph(style, from, to, bits.OnesCount8(gone)+j, animStep, 1)
				if g != from&to|firstSegs(come, j+1) || g&gone != 0 || bits.OnesCount8(g^prev) != 1 {
					t.Errorf("%d -> %d, building step %d: %02x (before %02x)", o, n, j, g, prev)
				}
				prev = g
			}
			if prev != to {
				t.Errorf("%d -> %d: ends on %02x", o, n, prev)
			}
		}
	}
}

// draw: blank, then the new digit's segments light one per step in its pen's order.
func TestAnimDraw(t *testing.T) {
	style := config.DigitAnimDraw
	for n := 0; n < 10; n++ {
		for o := 0; o < 10; o++ {
			from, to := digitGlyph(o), digitGlyph(n)
			if o == n {
				if animSteps(style, from, to, animStep) != 0 {
					t.Errorf("%d -> %d: a digit that stays is drawn", o, n)
				}
				continue
			}
			if steps := animSteps(style, from, to, animStep); steps != bits.OnesCount8(to) {
				t.Fatalf("-> %d: %d steps", n, steps)
			}
			if g := animGlyph(style, from, to, 0, animStep, 1); g != 0 {
				t.Errorf("%d -> %d, step 0: %02x, want blank", o, n, g)
			}
			for k := 1; k <= bits.OnesCount8(to); k++ {
				if g := animGlyph(style, from, to, k, animStep, 1); g != penPrefix[n][k] {
					t.Errorf("%d -> %d, step %d: %02x, want %02x", o, n, k, g, penPrefix[n][k])
				}
			}
		}
	}
	// pinned: the 2 is drawn a, b, g, e, d
	for k, want := range []byte{0x00, segA, segA | segB, segA | segB | segG, segA | segB | segG | segE, digitGlyph(2)} {
		if got := animGlyph(style, digitGlyph(8), digitGlyph(2), k, animStep, 1); got != want {
			t.Errorf("8 -> 2, step %d: %02x, want %02x", k, got, want)
		}
	}
	// the empty place of the 12-hour clock fills, and empties
	if steps := animSteps(style, display.Font[' '], digitGlyph(1), animStep); steps != 2 {
		t.Errorf("the empty place -> 1: %d steps", steps)
	}
	if animSteps(style, digitGlyph(1), display.Font[' '], animStep) != 0 {
		t.Error("1 -> the empty place draws something")
	}
}

// roll: four to six digits at half a step each, counting up to the one
// before the new digit, which only comes at the end; when the new digit is
// less than five ahead, the drum starts further back.
func TestAnimRoll(t *testing.T) {
	style := config.DigitAnimRoll
	for o := 0; o < 10; o++ {
		for n := 0; n < 10; n++ {
			from, to := digitGlyph(o), digitGlyph(n)
			start, count := roll(from, to)
			steps := 0 // a digit that stays does not roll
			if o != n {
				steps = count
			}
			if count < 4 || count > 6 || (start+count)%10 != n || animSteps(style, from, to, animStep) != steps {
				t.Fatalf("%d -> %d: %d digits from %d (%d steps)", o, n, count, start, animSteps(style, from, to, animStep))
			}
			if ahead := (n - o + 10) % 10; ahead >= 5 && ahead <= 7 && start != (o+1)%10 {
				t.Errorf("%d -> %d: starts on %d, not the next digit", o, n, start)
			}
			if o == n {
				continue // a digit that stays does not roll
			}
			for j := 0; j < count; j++ { // half a step per digit
				if got := animGlyph(style, from, to, j, animStep, 1); got != digitGlyphs[(start+j)%10] || got == to {
					t.Errorf("%d -> %d, step %d: %02x, want the %d", o, n, j, got, (start+j)%10)
				}
			}
			if got := animGlyph(style, from, to, count, animStep, 1); got != to {
				t.Errorf("%d -> %d after the roll: %02x", o, n, got)
			}
		}
	}
	// pinned: 3 -> 4 rewinds to 0 and rolls 0, 1, 2, 3; 5 -> 0 counts 6, 7, 8, 9
	for _, c := range []struct {
		from, to int
		want     []byte
	}{
		{3, 4, []byte{digitGlyph(0), digitGlyph(1), digitGlyph(2), digitGlyph(3), digitGlyph(4)}},
		{5, 0, []byte{digitGlyph(6), digitGlyph(7), digitGlyph(8), digitGlyph(9), digitGlyph(0)}},
		{1, 9, []byte{digitGlyph(3), digitGlyph(4), digitGlyph(5), digitGlyph(6), digitGlyph(7), digitGlyph(8), digitGlyph(9)}}, // six digits: the farthest the drum travels
	} {
		var got []byte
		for k := 0; k <= animSteps(style, digitGlyph(c.from), digitGlyph(c.to), animStep); k++ {
			got = append(got, animGlyph(style, digitGlyph(c.from), digitGlyph(c.to), k, animStep, 1))
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%d -> %d: % x, want % x", c.from, c.to, got, c.want)
		}
	}
}

// fallFrames is what the fall shows, step by step: one row of the old digit
// gone per step until it is blank, then one row of the new one come per step.
func fallFrames(from, to byte) []byte {
	var out []byte
	cur := from
	for _, g := range fallGroups {
		if from&g != 0 {
			cur &^= g
			out = append(out, cur)
		}
	}
	cur = 0
	for i := len(fallGroups) - 1; i >= 0; i-- {
		if g := fallGroups[i]; to&g != 0 {
			cur |= to & g
			out = append(out, cur)
		}
	}
	return out
}

// fall: one row of the old digit goes per step until it is blank, then one
// row of the new digit comes per step; top to bottom, then bottom to top.
func TestAnimFall(t *testing.T) {
	style := config.DigitAnimFall
	for o := 0; o < 10; o++ {
		for n := 0; n < 10; n++ {
			if o == n {
				continue // a digit that stays does not fall
			}
			from, to := digitGlyph(o), digitGlyph(n)
			want := fallFrames(from, to)
			if steps := animSteps(style, from, to, animStep); steps != len(want) {
				t.Fatalf("%d -> %d: %d steps, %d frames", o, n, steps, len(want))
			}
			prev := from
			for k, w := range want {
				g := animGlyph(style, from, to, k, animStep, 1)
				if g != w {
					t.Errorf("%d -> %d, step %d: %02x, want %02x", o, n, k, g, w)
				}
				if (prev&^g != 0 && g&^prev != 0) || prev == g {
					t.Errorf("%d -> %d, step %d: %02x after %02x is not purely out or purely in", o, n, k, g, prev)
				}
				prev = g
			}
		}
	}
	// pinned: the 1 falls to c, to blank, and the 2 rises d, d+e, d+e+g, +b, +a
	for k, want := range []byte{segC, 0, segD, segD | segE, segD | segE | segG, segD | segE | segG | segB, digitGlyph(2)} {
		if got := animGlyph(style, digitGlyph(1), digitGlyph(2), k, animStep, 1); got != want {
			t.Errorf("fall 1 -> 2, step %d: %02x, want %02x", k, got, want)
		}
	}
}

// wipe: one front over the digit, a column per step; as it passes a column,
// that column switches straight from the old digit's segments to the new
// one's. Three steps for every pair: no blank frame, and no segment that
// neither digit has.
func TestAnimWipe(t *testing.T) {
	style := config.DigitAnimWipe
	for o := 0; o < 10; o++ {
		for n := 0; n < 10; n++ {
			if o == n {
				continue // a digit that stays is not touched
			}
			from, to := digitGlyph(o), digitGlyph(n)
			if steps := animSteps(style, from, to, animStep); steps != len(wipeGroups) {
				t.Fatalf("%d -> %d: %d steps, want one per column (%d)", o, n, steps, len(wipeGroups))
			}
			passed, prev := byte(0), from
			for k, col := range wipeGroups {
				passed |= col
				g := animGlyph(style, from, to, k, animStep, 1)
				if want := from&^passed | to&passed; g != want {
					t.Errorf("%d -> %d, step %d: %02x, want %02x", o, n, k, g, want)
				}
				if g&^(from|to) != 0 {
					t.Errorf("%d -> %d, step %d: %02x shows a segment neither digit has", o, n, k, g)
				}
				if g^prev != (from^to)&col {
					t.Errorf("%d -> %d, step %d: %02x after %02x changes %02x, want the column's own %02x", o, n, k, g, prev, g^prev, (from^to)&col)
				}
				prev = g
			}
			if prev != to {
				t.Errorf("%d -> %d: the front leaves %02x, want the new digit", o, n, prev)
			}
		}
	}
	// pinned: the 0 loses its left column and is the 1; the 9 flashes an 8 and is the 0
	for _, c := range []struct {
		name                 string
		from, to, f0, f1, f2 byte
	}{
		{"0 -> 1", digitGlyph(0), digitGlyph(1), 0x0f, 0x06, 0x06},
		{"9 -> 0", digitGlyph(9), digitGlyph(0), 0x7f, 0x3f, 0x3f},
		{"5 -> 2", digitGlyph(5), digitGlyph(2), 0x5d, 0x5d, 0x5b},
		{"1 -> 8", digitGlyph(1), digitGlyph(8), 0x36, 0x7f, 0x7f},
		{"12-hour clock: the empty place fills", display.Font[' '], digitGlyph(1), 0x00, 0x00, 0x06},
	} {
		for k, want := range []byte{c.f0, c.f1, c.f2} {
			if got := animGlyph(style, c.from, c.to, k, animStep, 1); got != want {
				t.Errorf("wipe %s, step %d: %02x, want %02x", c.name, k, got, want)
			}
		}
	}
}

// frameOf is a face frame with these four big digits; has4 says fr shows them.
func frameOf(a [4]byte) display.Frame {
	var fr display.Frame
	copy(fr.A[:], a[:])
	fr.Set("colon", true)
	return fr
}

func has4(a [6]byte, w [4]byte) bool {
	return a[0] == w[0] && a[1] == w[1] && a[2] == w[2] && a[3] == w[3]
}

// The wipe is one front over all the changed digits: it starts at the
// leftmost and reaches each next digit three steps later, so digits that
// change together are swept in turn; a digit that stays is never touched,
// also not one between two that change.
func TestAnimWipeFront(t *testing.T) {
	f := animFace(t, config.DigitAnimWipe, config.DefaultAnimSpeed)
	// 12:09 -> 12:10: the 0 gives way to the 1 while the 9 still stands; then the front reaches the 9
	before, after := frameOf([4]byte{digitGlyph(1), digitGlyph(2), digitGlyph(0), digitGlyph(9)}), frameOf([4]byte{digitGlyph(1), digitGlyph(2), digitGlyph(1), digitGlyph(0)})
	f.animAt(t, animT1.Add(-100*time.Millisecond), before, true)
	for k, want := range [][4]byte{
		{0x06, 0x5b, 0x0f, 0x6f}, // the 0's left column goes
		{0x06, 0x5b, 0x06, 0x6f}, // it is the 1
		{0x06, 0x5b, 0x06, 0x6f}, // the front passes the 1's right column: nothing to change
		{0x06, 0x5b, 0x06, 0x7f}, // the 9's left column fills: an 8 for one step
		{0x06, 0x5b, 0x06, 0x3f}, // its middle column empties: the 0
		{0x06, 0x5b, 0x06, 0x3f},
	} {
		for _, dt := range []time.Duration{time.Duration(k) * animStep, time.Duration(k)*animStep + animStep - 1} {
			if got := f.animAt(t, animT1.Add(dt), after, true); !has4(got.A, want) || !f.animating() {
				t.Errorf("12:09 -> 12:10, step %d (%v): % x (animating %v), want % x", k, dt, got.A, f.animating(), want)
			}
		}
	}
	if got := f.animAt(t, animT1.Add(6*animStep), after, true); got != after || f.animating() {
		t.Errorf("12:09 -> 12:10 after six steps: % x, animating %v", got.A, f.animating())
	}
	// 09:59 -> 10:00: all four, twelve steps; the digits right of the front still show the old time
	var a digitAnim
	a.begin([4]byte{digitGlyph(0), digitGlyph(9), digitGlyph(5), digitGlyph(9)}, [4]byte{digitGlyph(1), digitGlyph(0), digitGlyph(0), digitGlyph(0)}, animT1, config.DigitAnimWipe, animStep)
	ten := frameOf([4]byte{digitGlyph(1), digitGlyph(0), digitGlyph(0), digitGlyph(0)})
	for _, c := range []struct {
		k    int
		want [4]byte
	}{
		{0, [4]byte{0x0f, 0x6f, 0x6d, 0x6f}},
		{3, [4]byte{0x06, 0x7f, 0x6d, 0x6f}},
		{6, [4]byte{0x06, 0x3f, 0x7d, 0x6f}},
		{9, [4]byte{0x06, 0x3f, 0x3f, 0x7f}},
		{11, [4]byte{0x06, 0x3f, 0x3f, 0x3f}},
	} {
		if got := a.frame(ten, animT1.Add(time.Duration(c.k)*animStep)); !a.on || !has4(got.A, c.want) {
			t.Errorf("09:59 -> 10:00, step %d: % x (on %v), want % x", c.k, got.A, a.on, c.want)
		}
	}
	if got := a.frame(ten, animT1.Add(12*animStep)); a.on || got != ten {
		t.Errorf("09:59 -> 10:00 after twelve steps: % x, on %v", got.A, a.on)
	}
	// a digit that stays between two that change is not touched, and still takes the front three steps
	a = digitAnim{}
	a.begin([4]byte{digitGlyph(1), digitGlyph(9), digitGlyph(1), digitGlyph(9)}, [4]byte{digitGlyph(2), digitGlyph(9), digitGlyph(2), digitGlyph(9)}, animT1, config.DigitAnimWipe, animStep)
	mixed := frameOf([4]byte{digitGlyph(2), digitGlyph(9), digitGlyph(2), digitGlyph(9)})
	for _, c := range []struct {
		k    int
		want [4]byte
	}{
		{1, [4]byte{0x5f, 0x6f, 0x06, 0x6f}},
		{5, [4]byte{0x5b, 0x6f, 0x06, 0x6f}},
		{7, [4]byte{0x5b, 0x6f, 0x5f, 0x6f}},
		{8, [4]byte{0x5b, 0x6f, 0x5b, 0x6f}},
	} {
		got := a.frame(mixed, animT1.Add(time.Duration(c.k)*animStep))
		if !a.on || !has4(got.A, c.want) {
			t.Errorf("two digits with one that stays, step %d: % x (on %v), want % x", c.k, got.A, a.on, c.want)
		}
	}
	if got := a.frame(mixed, animT1.Add(9*animStep)); a.on || got != mixed {
		t.Errorf("two digits with one that stays, after nine steps: % x, on %v", got.A, a.on)
	}
}

// blink: the new digit, dark, the new digit, dark, then it holds; never the old one.
func TestAnimBlink(t *testing.T) {
	style := config.DigitAnimBlink
	for o := 0; o < 10; o++ {
		for n := 0; n < 10; n++ {
			from, to := digitGlyph(o), digitGlyph(n)
			if o == n {
				continue // a digit that stays does not blink
			}
			for k, want := range []byte{to, 0, to, 0, to} {
				if got := animGlyph(style, from, to, k, animStep, 1); got != want {
					t.Errorf("%d -> %d, step %d: %02x, want %02x", o, n, k, got, want)
				}
			}
			if animSteps(style, from, to, animStep) != 4 || from != to && animGlyph(style, from, to, 2, animStep, 1) == from {
				t.Errorf("%d -> %d: %d steps", o, n, animSteps(style, from, to, animStep))
			}
		}
	}
}

// The setting is the pace: at 80 and at 240 ms a step, every style shows at
// step k what its function says, for exactly as many steps, and then the
// normal frame.
func TestAnimFollowsTheSpeed(t *testing.T) {
	fixedSeed(t, 7)
	before, after := clockFrame(12, 41), clockFrame(12, 42) // the last digit: 1 -> 2
	from, to := digitGlyph(1), digitGlyph(2)
	for _, style := range animStyles {
		for _, ms := range []int{config.AnimSpeedMin, config.AnimSpeedMax} {
			f := animFace(t, style, ms)
			step := time.Duration(ms) * time.Millisecond
			f.animAt(t, animT1.Add(-100*time.Millisecond), before, true)
			steps, tick := animSteps(style, from, to, step), animTick(style, step)
			for k := 0; k <= steps; k++ {
				got := f.animAt(t, animT1.Add(time.Duration(k)*tick), after, true)
				want := animGlyph(style, from, to, k, step, 7)
				if got.A != [6]byte{0x06, 0x5b, 0x66, want, 0, 0} || got.B != after.B {
					t.Errorf("%s at %d ms, step %d: % x, want the last digit %02x", style, ms, k, got.A, want)
				}
				if moving := f.animating(); moving != (k < steps) {
					t.Errorf("%s at %d ms, step %d: animating %v", style, ms, k, moving)
				}
			}
		}
	}
}

// All changed digits move in step, each as long as its own change takes, and
// a digit that does not change never moves.
func TestAnimDigitsTogether(t *testing.T) {
	// six is a big-digit row as the frame carries it.
	six := func(w [4]byte) [6]byte { return [6]byte{w[0], w[1], w[2], w[3], 0, 0} }
	for _, c := range []struct {
		before, after display.Frame
		steps         [5][6]byte // each step from its start to its last moment
		when          string
	}{
		{clockFrame(9, 59), clockFrame(10, 0),
			[5][6]byte{six([4]byte{0x54, 0x5c, 0x58, 0x5c}), six([4]byte{0x08, 0x08, 0x08, 0x08}), {0, 0, 0, 0, 0, 0}, six([4]byte{0x00, 0x01, 0x01, 0x01}), six([4]byte{0x02, 0x62, 0x62, 0x62})},
			"9:59 -> 10:00"},
		{clockFrame(11, 59), clockFrame(12, 0),
			[5][6]byte{six([4]byte{0x06, 0x04, 0x58, 0x5c}), six([4]byte{0x06, 0x00, 0x08, 0x08}), {0x06, 0, 0, 0, 0, 0}, six([4]byte{0x06, 0x01, 0x01, 0x01}), six([4]byte{0x06, 0x61, 0x62, 0x62})},
			"11:59 -> 12:00"},
	} {
		f := animFace(t, config.DigitAnimSlide, config.DefaultAnimSpeed)
		f.animAt(t, animT1.Add(-100*time.Millisecond), c.before, true)
		for k, want := range c.steps {
			for _, dt := range []time.Duration{time.Duration(k) * animStep, time.Duration(k)*animStep + animStep - 1} {
				if got := f.animAt(t, animT1.Add(dt), c.after, true); got.A != want || !f.animating() {
					t.Errorf("%s, %v into the change: % x (animating %v), want % x", c.when, dt, got.A, f.animating(), want)
				}
			}
		}
		if got := f.animAt(t, animT1.Add(5*animStep), c.after, true); got != c.after || f.animating() {
			t.Errorf("%s, after the change: % x, animating %v", c.when, got.A, f.animating())
		}
	}
	// a style whose length depends on the pair: each digit ends on its own, all start together
	f := animFace(t, config.DigitAnimDraw, config.DefaultAnimSpeed)
	before, after := clockFrame(10, 0), clockFrame(10, 1) // the last digit: blank -> 1 (two strokes)
	f.animAt(t, animT1.Add(-100*time.Millisecond), before, true)
	for _, c := range []struct {
		dt   time.Duration
		want byte
	}{{0, 0x00}, {animStep - 1, 0x00}, {animStep, 0x02}, {2*animStep - 1, 0x02}, {2 * animStep, 0x06}} {
		if got := f.animAt(t, animT1.Add(c.dt), after, true); got.A != [6]byte{0x06, 0x3f, 0x3f, c.want, 0, 0} {
			t.Errorf("draw, %v into the change: % x (want the last digit %02x)", c.dt, got.A, c.want)
		}
	}
	if f.animating() {
		t.Error("draw: still animating after its two strokes")
	}
}

// An animation starts when the digits change into the neighbouring minute
// since the pass before, and on nothing else: a jump only switches.
func TestAnimStartsOnAMinuteChange(t *testing.T) {
	for _, c := range []struct {
		name          string
		before        time.Time // the pass showing first ...
		shown         bool      // ... which the face did show
		first         display.Frame
		after         time.Time // ... and the next plain one, showing next
		next          display.Frame
		gap           bool // something else was on the face in between
		wantAnimating bool
	}{
		{"the minute", animT1.Add(-100 * time.Millisecond), true, clockFrame(12, 59), animT1, clockFrame(13, 0), false, true},
		{"a time sync stepping across the minute", animT1.Add(-2 * time.Second), true, clockFrame(12, 59), animT1.Add(30 * time.Second), clockFrame(13, 0), false, true},
		{"a step back across the minute", animT1.Add(-49*time.Minute - 30*time.Second), true, clockFrame(12, 10), animT1.Add(-50*time.Minute - 30*time.Second), clockFrame(12, 9), false, true},
		{"a jump of two minutes", animT1.Add(-50 * time.Second), true, clockFrame(12, 59), animT1.Add(time.Minute), clockFrame(13, 1), false, false},
		{"a time zone change", animT0, true, clockFrame(12, 59), animT1.Add(time.Hour), clockFrame(13, 59), false, false},
		{"the 12-hour format", animT0, true, clockFrame(13, 59), animT0.Add(faceTick), clockFrame(1, 59), false, false},
		{"after a message, the teaser or a dark face", animT1.Add(-100 * time.Millisecond), true, clockFrame(12, 59), animT1, clockFrame(13, 0), true, false},
		{"the first time the face shows", animT1.Add(-100 * time.Millisecond), false, clockFrame(12, 59), animT1, clockFrame(13, 0), false, false},
	} {
		f := animFace(t, config.DigitAnimSlide, config.DefaultAnimSpeed)
		if c.shown {
			f.animAt(t, c.before, c.first, true)
		}
		if c.gap {
			f.animAt(t, c.before.Add(time.Millisecond), c.first, false)
		}
		got := f.animAt(t, c.after, c.next, true)
		if animating := f.animating(); animating != c.wantAnimating {
			t.Errorf("%s: animating %v", c.name, animating)
		}
		if !c.wantAnimating && got != c.next {
			t.Errorf("%s: the digits moved without an animation: % x", c.name, got.A)
		}
		if c.wantAnimating && got == c.next {
			t.Errorf("%s: the new digits at once", c.name)
		}
	}
	// the same digits in the passes meanwhile leave a running animation alone
	f := animFace(t, config.DigitAnimSlide, config.DefaultAnimSpeed)
	before, after := clockFrame(12, 41), clockFrame(12, 42)
	f.animAt(t, animT1.Add(-100*time.Millisecond), before, true)
	if got := f.animAt(t, animT1.Add(faceTick), after, true); got.A[3] != 0x04 || !f.animating() {
		t.Errorf("a pass with the same digits cut the animation: % x, animating %v", got.A, f.animating())
	}
}

// Off (the default), or a style the clock does not know: the time changes as
// before, nothing moves; switched off while one runs, the new digits show at
// once.
func TestAnimOff(t *testing.T) {
	for _, style := range []string{config.DigitAnimOff, "", "tumble"} {
		f := animFace(t, style, config.DefaultAnimSpeed)
		f.animAt(t, animT1.Add(-100*time.Millisecond), clockFrame(9, 59), true)
		after := clockFrame(10, 0)
		for dt := time.Duration(0); dt <= 12*animStep; dt += faceTick {
			if got := f.animAt(t, animT1.Add(dt), after, true); got != after || f.animating() {
				t.Fatalf("%q, %v after the change: % x, animating %v", style, dt, got.A, f.animating())
			}
		}
	}
	f := animFace(t, config.DigitAnimOff, config.DefaultAnimSpeed)
	f.animAt(t, animT1.Add(-100*time.Millisecond), clockFrame(10, 1), true)
	f.cfg.Apply(func(c *config.Config) { c.Display.DigitAnim = config.DigitAnimSlide })
	t2 := animT1.Add(time.Minute)
	f.animAt(t, t2.Add(-100*time.Millisecond), clockFrame(10, 1), true)
	if got := f.animAt(t, t2, clockFrame(10, 2), true); !f.animating() || got.A[3] == digitGlyph(2) {
		t.Fatalf("no animation with the style on: % x, animating %v", got.A, f.animating())
	}
	f.cfg.Apply(func(c *config.Config) { c.Display.DigitAnim = config.DigitAnimOff })
	if got := f.animAt(t, t2.Add(faceTick), clockFrame(10, 2), true); got != clockFrame(10, 2) || f.animating() {
		t.Errorf("switched off mid-animation: % x, animating %v", got.A, f.animating())
	}
}

// No animation in the face's other states: a text or a message over the
// digits, the alarm view, the eyes, the teaser, the test pattern, the face
// off for the night, the "time not set" blink. The loop passes them as not
// plain: nothing starts there, and one that runs is dropped, so the time's
// return is a plain switch.
func TestAnimOnlyOverThePlainTime(t *testing.T) {
	almost := animT1.Add(-100 * time.Millisecond)
	before, after := clockFrame(12, 59), clockFrame(13, 0)
	for _, style := range animStyles {
		for _, state := range []string{"a volume flash", "a scrolling message", "the alarm view", "the eyes", "the teaser", "the test pattern", "the face off for the night", `"time not set" blinking`} {
			f := animFace(t, style, config.DefaultAnimSpeed)
			f.animAt(t, almost, before, state != `"time not set" blinking`)
			if got := f.animAt(t, animT1, after, false); got != after {
				t.Errorf("%s, %s: the pass's frame was changed: % x", style, state, got.A)
			}
			for dt := time.Duration(0); dt <= 12*animStep; dt += faceTick {
				if got := f.animAt(t, animT1.Add(dt), after, true); got != after || f.animating() {
					t.Errorf("%s, %s: the time's return animated (%v: % x, animating %v)", style, state, dt, got.A, f.animating())
					break
				}
			}
			f = animFace(t, style, config.DefaultAnimSpeed)
			f.animAt(t, animT0.Add(-100*time.Millisecond), before, true)
			f.animAt(t, animT0, after, true)
			if !f.animating() {
				t.Fatalf("%s, %s: no animation to drop", style, state)
			}
			f.animAt(t, animT0.Add(2*faceTick), after, false)
			if got := f.animAt(t, animT0.Add(3*faceTick), after, true); got != after || f.animating() {
				t.Errorf("%s, %s: the animation went on after it: % x, animating %v", style, state, got.A, f.animating())
			}
		}
	}
}

// The Preview button: the chosen style plays once over the time now, as if
// the minute had just changed (the digits of a minute before give way); it
// waits for a message to end, works with the setting off, and the minute
// after it still changes as usual.
func TestAnimPreview(t *testing.T) {
	f := animFace(t, config.DigitAnimSlide, config.DefaultAnimSpeed)
	mid := time.Date(2026, 12, 12, 12, 58, 30, 0, time.UTC) // 12:58:30: the time stands
	now := clockFrame(12, 58)
	f.animAt(t, mid.Add(-time.Second), now, true)
	if f.animating() {
		t.Fatal("animating before the preview")
	}
	f.playAnim(config.DigitAnimSlide)
	got := f.animAt(t, mid, now, true) // as if the minute had changed from 12:57: the 8 arrives out of a 7
	want := now
	want.A[3] = segDown(digitGlyph(7))
	if got.A != want.A || !f.animating() {
		t.Fatalf("the preview: % x (animating %v), want % x", got.A, f.animating(), want.A)
	}
	if got := f.animAt(t, mid.Add(5*animStep), now, true); got != now || f.animating() {
		t.Errorf("after the preview: % x, animating %v", got.A, f.animating())
	}
	// the real minute change after it animates as usual
	if got := f.animAt(t, mid.Add(30*time.Second), clockFrame(12, 59), true); !f.animating() || got.A[3] != segDown(digitGlyph(8)) {
		t.Errorf("the minute change after a preview: % x, animating %v", got.A, f.animating())
	}
	// a preview asked for while something else is on the face waits for the plain time
	f = animFace(t, config.DigitAnimBlink, config.DefaultAnimSpeed)
	f.animAt(t, mid.Add(-time.Second), now, true)
	f.playAnim(config.DigitAnimBlink)
	f.animAt(t, mid.Add(-faceTick), now, false)
	if got := f.animAt(t, mid, now, true); got.A[3] != digitGlyph(8) || !f.animating() { // blink, step 0: the new digit
		t.Errorf("the waiting preview did not play: % x, animating %v", got.A, f.animating())
	}
	if got := f.animAt(t, mid.Add(animStep), now, true); got.A[3] != 0 {
		t.Errorf("blink, step 1: %02x, want dark", got.A[3])
	}
	// with the setting off, a style asked for still plays; "off" asked for does nothing
	f = animFace(t, config.DigitAnimOff, config.DefaultAnimSpeed)
	f.animAt(t, mid.Add(-time.Second), now, true)
	f.playAnim(config.DigitAnimOff)
	f.animAt(t, mid, now, true)
	if f.animating() {
		t.Error("a preview of off animates")
	}
	f.cfg.Apply(func(c *config.Config) { c.Display.DigitAnim = config.DigitAnimOff })
	f.playAnim(config.DigitAnimFall)
	if got := f.animAt(t, mid.Add(2*faceTick), now, true); !f.animating() || got.A[3] != 0x06 { // the old 7 loses its top bar first
		t.Errorf("a preview with the setting off: % x, animating %v", got.A, f.animating())
	}
	// the web action: a style's index after Off
	d := statusDaemon(t, board.Luna)
	b := &webBackend{d: d, tk: d.tk, usb: &usbSock{}}
	d.face = animFace(t, config.DigitAnimOff, config.DefaultAnimSpeed)
	for _, bad := range []float64{-1, 8, 99} {
		if err := b.Action("digit_anim", float64(bad)); err == nil {
			t.Errorf("index %v: no error", bad)
		}
	}
	if err := b.Action("digit_anim", 5); err != nil { // index 5 after Off: fall
		t.Fatal(err)
	}
	d.face.mu.Lock()
	style := d.face.anim.previewStyle
	d.face.mu.Unlock()
	if style != config.DigitAnimFall {
		t.Errorf("the action queued %q", style)
	}
}

// The web UI's face picture follows moving digits: "moving" is set while an
// animation runs.
func TestFaceMovingWhileAnimating(t *testing.T) {
	d := statusDaemon(t, board.Luna)
	d.face = animFace(t, config.DigitAnimSlide, config.DefaultAnimSpeed)
	b := &webBackend{d: d, tk: d.tk, usb: &usbSock{}}
	f := d.face
	f.animAt(t, animT1.Add(-100*time.Millisecond), clockFrame(12, 59), true)
	if b.Face()["moving"] != false {
		t.Fatalf("moving before: %v", b.Face()["moving"])
	}
	f.animAt(t, animT1, clockFrame(13, 0), true)
	if b.Face()["moving"] != true {
		t.Errorf("moving during the animation: %v", b.Face()["moving"])
	}
	f.animAt(t, animT1.Add(5*animStep), clockFrame(13, 0), true)
	if b.Face()["moving"] != false {
		t.Errorf("moving after: %v", b.Face()["moving"])
	}
}

// clockText is the time as the loop shows it, 24-hour or not.
func TestClockText(t *testing.T) {
	at := time.Date(2026, 12, 12, 0, 5, 0, 0, time.UTC)
	for h := 0; h < 24; h++ {
		x := at.Add(time.Duration(h) * time.Hour)
		want24 := fmt.Sprintf("%02d%02d", x.Hour(), 5)
		h12 := x.Hour() % 12
		if h12 == 0 {
			h12 = 12
		}
		if got := clockText(x, true); got != want24 {
			t.Errorf("%d h, 24-hour: %q", x.Hour(), got)
		}
		if got := clockText(x, false); got != fmt.Sprintf("%2d%02d", h12, 5) {
			t.Errorf("%d h, 12-hour: %q", x.Hour(), got)
		}
	}
}

// The settings are off and at the default pace unless the user changes them;
// a file from before the keys, and the feature's earlier keys, load right.
func TestAnimConfig(t *testing.T) {
	def := config.Defaults().Display
	if def.DigitAnim != config.DigitAnimOff || def.DigitAnimSpeed != 120 {
		t.Errorf("defaults: %q at %d ms", def.DigitAnim, def.DigitAnimSpeed)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	for file, want := range map[string][2]any{
		`{"display":{"enabled":true}}`:                                             {config.DigitAnimOff, 120},
		`{"display":{"digit_anim":"tumble","digit_anim_speed":9999}}`:              {config.DigitAnimOff, 400},
		`{"display":{"slide_digits":true,"slide_speed":240}}`:                      {config.DigitAnimSlide, 240},
		`{"display":{"slide_digits":true}}`:                                        {config.DigitAnimSlide, 120},
		`{"display":{"slide_digits":false,"slide_speed":240}}`:                     {config.DigitAnimOff, 240},
		`{"display":{"digit_anim":"glitch","slide_digits":true}}`:                  {config.DigitAnimGlitch, 120},
		`{"display":{"digit_anim":"blink","digit_anim_speed":0,"slide_speed":80}}`: {config.DigitAnimBlink, 120},
	} {
		if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if d := s.Get().Display; d.DigitAnim != want[0] || d.DigitAnimSpeed != want[1] {
			t.Errorf("%s: %q at %d ms, want %v at %v ms", file, d.DigitAnim, d.DigitAnimSpeed, want[0], want[1])
		}
	}
	// the web API: unknown styles are refused, as is a speed that is not one of the face's steps
	r := newProfileRig(t)
	for _, c := range []struct {
		style string
		speed int
		ok    bool
	}{
		{config.DigitAnimSlide, 240, true}, {config.DigitAnimOff, 0, true}, {config.DigitAnimOff, 400, true},
		{"tumble", 120, false}, {"", 120, false}, {config.DigitAnimSlide, 130, false}, {config.DigitAnimSlide, 40, false},
	} {
		cf := r.d.cfg.Get()
		cf.Display.DigitAnim, cf.Display.DigitAnimSpeed = c.style, c.speed
		err := r.b.ApplyConfig(cf)
		if (err == nil) != c.ok {
			t.Errorf("%q at %d ms: err %v", c.style, c.speed, err)
		}
	}
	cf := r.d.cfg.Get()
	cf.Display.DigitAnim, cf.Display.DigitAnimSpeed = config.DigitAnimOff, 0
	if err := r.b.ApplyConfig(cf); err != nil || r.d.cfg.Get().Display.DigitAnimSpeed != config.DefaultAnimSpeed {
		t.Errorf("unset speed: saved %d, %v", r.d.cfg.Get().Display.DigitAnimSpeed, err)
	}
	// the file keeps the old keys out once saved
	if err := os.WriteFile(path, []byte(`{"display":{"slide_digits":true,"slide_speed":240}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *config.Config) {}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if strings.Contains(string(data), "slide_") || !strings.Contains(string(data), `"digit_anim": "slide"`) {
		t.Errorf("the saved file: %s", data)
	}
}
