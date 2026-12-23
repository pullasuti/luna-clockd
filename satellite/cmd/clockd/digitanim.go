package main

import (
	"fmt"
	"math/bits"
	"math/rand/v2"
	"time"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/display"
)

// Digit-change animations (web UI: Display > Clock face > "Digit change",
// its "Animation speed" and a Preview button; display.digit_anim and
// display.digit_anim_speed): when the time changes, each changed digit gives
// way to the new one the way the style says, all changed digits together,
// one step per speed ms. Off by default.
//
// Every style is a pure function of the old glyph, the new one and the step
// (and a seed where it is random): animSteps says how many steps it takes a
// pair, animGlyph what it shows at step k; from animSteps on that is the new
// digit, so the frame after the animation is the normal one.
//
//   - slide: two phases, never a segment of the old and of the new digit in
//     one frame (one frame with both, each halfway, read as nothing on the
//     clock, 2026-12-12). Out: the old digit half a digit lower (a->g, f->e,
//     b->c, g->d), then a whole digit lower, where only its top bar is left,
//     at the bottom (a->d), then blank. In: the new digit's bottom bar at the
//     top (d->a), its lower half in the upper half (g->a, e->f, c->b, d->g),
//     then the whole digit. Five steps.
//   - glitch: four speed steps of flicker, a new random pattern with every
//     face pass (40 ms) whatever the speed: each segment is the old digit's
//     more often at first and the new one's more often late, with a stray
//     segment now and then.
//   - morph: the segments both digits share stay lit; the old digit's own go
//     out one per step, then the new one's come on one per step (a, b, c, d,
//     e, f, g).
//   - draw: blank, then the new digit is drawn segment by segment in a pen's
//     order for that digit.
//   - roll: the digit rolls up to the new one like an odometer, four to six
//     digits at half a step each; when the new digit is less than five
//     ahead, the drum first jumps back, so that it always rolls into place.
//   - fall: the old digit's segments drop out top to bottom (a; f,b; g; e,c;
//     d), then the new one builds bottom to top (d; e,c; g; f,b; a).
//   - wipe: one front sweeps left to right over the changed digits, a column
//     per step (f,e; a,g,d; b,c); as it passes a column it switches straight
//     from the old digit's segments to the new one's. No blank, and no frame
//     with a segment neither digit has (the first version cleared the old
//     digit first and filled the new one afterwards: on the clock the halves
//     read as other digits, 2026-12-12).
//   - blink: the new digit shows, goes dark, shows, dark, then holds.

// The seven segments of a digit, as internal/display numbers them.
const (
	segA = 1 << iota // top
	segB             // upper right
	segC             // lower right
	segD             // bottom
	segE             // lower left
	segF             // upper left
	segG             // middle
)

// digitGlyphs are the ten digits as the face draws them; pen is the order in
// which the draw style lights each digit's segments (a pen's way of writing
// it), and penPrefix the digit after that many strokes.
var (
	digitGlyphs [10]byte
	pen         = [10]string{"abcdef", "bc", "abged", "abgcd", "fgbc", "afgcd", "afgedc", "abc", "abcdefg", "afgbcd"}
	penPrefix   [10][8]byte
)

func init() {
	for d := range digitGlyphs {
		digitGlyphs[d] = display.Font[rune('0'+d)]
		g := byte(0)
		for k := range pen[d] {
			g |= 1 << (pen[d][k] - 'a')
			penPrefix[d][k+1] = g
		}
		for k := len(pen[d]) + 1; k < len(penPrefix[d]); k++ {
			penPrefix[d][k] = g
		}
	}
}

// newAnimSeed is where a random style (glitch) takes its seed: replaced in tests.
var newAnimSeed = rand.Uint64

// glyphDigit is the digit a glyph draws (false: not one of the ten).
func glyphDigit(g byte) (int, bool) {
	for d, gl := range digitGlyphs {
		if g == gl {
			return d, true
		}
	}
	return 0, false
}

// firstSegs is the mask of the first n set segments of m, in a..g order.
func firstSegs(m byte, n int) byte {
	var out byte
	for seg, c := byte(1), 0; seg <= segG && c < n; seg <<= 1 {
		if m&seg != 0 {
			out |= seg
			c++
		}
	}
	return out
}

// fallGroups: the rows a digit's segments hang in, top to bottom; wipeGroups:
// its columns, left to right.
var (
	fallGroups = [5]byte{segA, segF | segB, segG, segE | segC, segD}
	wipeGroups = [3]byte{segF | segE, segA | segG | segD, segB | segC}
)

// fallSteps is how long the fall takes a pair: one step per row one of the
// digits has.
func fallSteps(from, to byte) int {
	n := 0
	for _, g := range fallGroups {
		if from&g != 0 {
			n++
		}
		if to&g != 0 {
			n++
		}
	}
	return n
}

// fallGlyph is the fall's step k: the first k+1 rows the old digit has are
// gone; once they all are, the new digit's rows come, one per step, from the
// bottom up.
func fallGlyph(from, to byte, k int) byte {
	out, need := from, k+1
	for _, g := range fallGroups { // the way out, top to bottom
		if from&g == 0 {
			continue
		}
		out &^= g
		need--
		if need == 0 {
			return out
		}
	}
	out, need = 0, k-fallSteps(from, 0)+1
	for i := len(fallGroups) - 1; i >= 0; i-- { // the way in, bottom to top
		g := fallGroups[i]
		if to&g == 0 {
			continue
		}
		out |= to & g
		need--
		if need == 0 {
			break
		}
	}
	return out
}

// wipeGlyph is the wipe's step k of one digit: the front has passed its first
// k+1 columns from the left, which show the new digit's segments now; the
// columns right of it still show the old one's.
func wipeGlyph(from, to byte, k int) byte {
	out := from
	for _, g := range wipeGroups[:min(k+1, len(wipeGroups))] {
		out &^= g
		out |= to & g
	}
	return out
}

// glitchPasses is how many face passes a glitch lasts: four speed steps, and
// a new pattern with every pass (40 ms) whatever the speed.
func glitchPasses(step time.Duration) int { return int(4 * step / faceTick) }

// segDown is a glyph moved down by half a digit.
func segDown(g byte) byte {
	return (g&segA)<<6 | (g&segF)>>1 | (g&segB)<<1 | (g&segG)>>3
}

// segUp is a glyph's lower half moved up into the upper half.
func segUp(g byte) byte {
	return (g&segG)>>6 | (g&segE)<<1 | (g&segC)>>1 | (g&segD)<<3
}

// roll is the odometer's way from one digit to another: n digits counting
// up from start to the one before `to`, four to six of them. When the new
// digit is less than five ahead there are not enough digits in between, so
// the drum starts further back: 3 -> 4 shows 0, 1, 2, 3, then the 4.
func roll(from, to byte) (start, n int) {
	f, okFrom := glyphDigit(from)
	t, okTo := glyphDigit(to)
	switch {
	case !okFrom && !okTo:
		return 0, 4
	case !okFrom:
		return (t - 4 + 10) % 10, 4
	case !okTo:
		return (f + 1) % 10, 4
	}
	n = min(max((t-f+10)%10-1, 4), 6)
	return (t - n + 10) % 10, n
}

// animSteps is how many steps a style takes from the old digit to the new one
// (none for a digit that stays), at step per speed step. A step is what
// animTick says for the style; only the glitch's count depends on the speed,
// since it changes with every face pass and the speed says how long it lasts.
func animSteps(style string, from, to byte, step time.Duration) int {
	if from == to {
		return 0
	}
	switch style {
	case config.DigitAnimSlide:
		return 5
	case config.DigitAnimGlitch:
		return glitchPasses(step)
	case config.DigitAnimBlink:
		return 4
	case config.DigitAnimMorph:
		return bits.OnesCount8(from&^to) + bits.OnesCount8(to&^from)
	case config.DigitAnimDraw:
		return bits.OnesCount8(to)
	case config.DigitAnimRoll:
		_, n := roll(from, to)
		return n // one digit per half a step
	case config.DigitAnimFall:
		return fallSteps(from, to)
	case config.DigitAnimWipe:
		return len(wipeGroups) // one column per step, whatever the digits
	}
	return 0
}

// animGlyph is one digit at step k of its way from the old glyph to the new
// one, in the style at the speed (the seed is the random styles'; k counts
// animTicks): the old one before it starts, the new one from animSteps on.
func animGlyph(style string, from, to byte, k int, step time.Duration, seed uint64) byte {
	switch {
	case k < 0:
		return from
	case from == to || k >= animSteps(style, from, to, step):
		return to
	}
	switch style {
	case config.DigitAnimSlide:
		switch {
		case k < 1: // out, halfway down
			return segDown(from)
		case k < 2: // out, a whole digit down: its top bar is all that is left, at the bottom
			return (from & segA) << 3
		case k < 3: // gone
			return 0
		case k < 4: // in, the new digit's bottom bar arrives at the top
			return (to & segD) >> 3
		}
		return segUp(to) // in, its lower half in the upper half
	case config.DigitAnimGlitch:
		rng := rand.New(rand.NewPCG(seed, uint64(k)))
		share := float64(k+1) / float64(glitchPasses(step)) // the new digit's segments: a few at first, all at the end
		m := randBits(rng, 0x7f, share)
		base := from&^m | to&m
		return base ^ randBits(rng, 0x7f, 0.12) // and a stray segment now and then
	case config.DigitAnimMorph:
		gone, come := from&^to, to&^from
		if n := bits.OnesCount8(gone); k < n {
			return from &^ firstSegs(gone, k+1) // the old digit's own segments go out, one per step
		}
		return from&to | firstSegs(come, k-bits.OnesCount8(gone)+1) // then the new one's come on
	case config.DigitAnimDraw:
		if k == 0 {
			return 0 // blank first
		}
		if d, ok := glyphDigit(to); ok {
			return penPrefix[d][min(k, len(pen[d]))]
		}
		return firstSegs(to, min(k, bits.OnesCount8(to)))
	case config.DigitAnimRoll:
		if start, n := roll(from, to); k < n {
			return digitGlyphs[(start+k)%10]
		}
		return to
	case config.DigitAnimFall:
		return fallGlyph(from, to, k)
	case config.DigitAnimWipe:
		return wipeGlyph(from, to, k)
	case config.DigitAnimBlink:
		if k%2 == 1 {
			return 0
		}
		return to
	}
	return to
}

// animTick is the style's step as the face's clock sees it: the speed, half
// of it for a style that moves twice per step (roll), or the face's own pass
// for one that moves with every pass whatever the speed (glitch).
func animTick(style string, step time.Duration) time.Duration {
	switch style {
	case config.DigitAnimGlitch:
		return faceTick
	case config.DigitAnimRoll:
		return step / 2
	}
	return step
}

// digitAnim is the face's digit-change animation: which digits move, how,
// and since when.
type digitAnim struct {
	on           bool
	style        string
	speed        time.Duration
	seed         uint64
	start, until time.Time
	from         [4]byte // the digits shown before
	moves        [4]bool // which of them change
	delay        [4]int  // steps before a digit's own way starts: the wipe's front reaches it after the digits left of it
	preview      bool    // play once over the plain time (the web UI's Preview button)
	previewStyle string  // the style to preview: the chosen one, or the one asked for

	seen bool      // the pass before showed the plain time
	prev [4]byte   // its digits
	at   time.Time // at this minute
}

// idle ends a running animation and forgets the digits shown: the next plain
// time is a first one, so it never animates in.
func (a *digitAnim) idle() {
	a.on, a.seen = false, false
}

// begin starts the animation of the digits that differ between from and
// digits, in style at step per step.
func (a *digitAnim) begin(from, digits [4]byte, now time.Time, style string, step time.Duration) {
	longest, first := 0, -1
	for i := range a.moves {
		a.from[i], a.moves[i], a.delay[i] = from[i], from[i] != digits[i], 0
		if !a.moves[i] {
			continue
		}
		if first < 0 {
			first = i
		}
		if style == config.DigitAnimWipe {
			a.delay[i] = len(wipeGroups) * (i - first) // one front over them all: this digit's turn comes after the digits left of it
		}
		longest = max(longest, a.delay[i]+animSteps(style, from[i], digits[i], step))
	}
	a.on, a.style, a.speed, a.seed = true, style, step, newAnimSeed()
	a.start, a.until = now, now.Add(time.Duration(longest)*animTick(style, step))
	a.prev, a.at, a.seen = digits, now.Truncate(time.Minute), true
}

// feed is a pass whose big digits show the plain time (digits, at now). An
// animation starts when the digits changed into the neighbouring minute
// since the pass before: the usual minute change, also one a time sync steps
// over. Any other change only switches: a jump of two minutes or more (a
// time zone change, the first time after a sync), or the 12/24-hour format.
func (a *digitAnim) feed(digits [4]byte, now time.Time, style string, step time.Duration) {
	if a.seen && digits != a.prev {
		a.on = false
		if d := now.Truncate(time.Minute).Sub(a.at); d == time.Minute || d == -time.Minute {
			a.begin(a.prev, digits, now, style, step)
			return
		}
	}
	a.prev, a.at, a.seen = digits, now.Truncate(time.Minute), true
}

// frame is fr with the animation's digits as they stand at now. fr itself
// once it is over.
func (a *digitAnim) frame(fr display.Frame, now time.Time) display.Frame {
	if !a.on {
		return fr
	}
	if !now.Before(a.until) {
		a.on = false
		return fr
	}
	k := int(now.Sub(a.start) / animTick(a.style, a.speed))
	for i := range a.moves {
		if a.moves[i] {
			fr.A[i] = animGlyph(a.style, a.from[i], fr.A[i], k-a.delay[i], a.speed, a.seed)
		}
	}
	return fr
}

// animPass is the digit change's part of a face-loop pass (under f.mu).
// plain is true when the big digits show nothing but the time, on a lit face
// with nothing playing over them; fr is the pass's frame and comes back with
// the animation over it. With the style off, or on any other frame (a
// message, the alarm view, the teaser, the test pattern, the face off for
// the night), the frame passes as it is and a running animation is dropped,
// so the time's return is never an animation.
func (f *face) animPass(fr display.Frame, now time.Time, plain bool) display.Frame {
	c := f.cfg.Get().Display
	style := c.DigitAnim
	if f.anim.preview && f.anim.previewStyle != config.DigitAnimOff && config.ValidDigitAnim(f.anim.previewStyle) {
		style = f.anim.previewStyle // the Preview button: that style, once
	} else {
		f.anim.preview = false // nothing to preview (the style is off or unknown)
	}
	if !plain || style == config.DigitAnimOff || !config.ValidDigitAnim(style) {
		f.anim.idle()
		return fr
	}
	step := time.Duration(config.AnimSpeed(c.DigitAnimSpeed)) * time.Millisecond
	var digits [4]byte
	copy(digits[:], fr.A[:])
	before := f.anim.on
	if f.anim.preview { // as if the minute had just changed: the digits of a minute before give way
		f.anim.preview = false
		var pf display.Frame
		pf.Big(clockText(now.Add(-time.Minute), c.Clock24h))
		var from [4]byte
		copy(from[:], pf.A[:])
		f.anim.begin(from, digits, now, style, step)
	} else {
		f.anim.feed(digits, now, style, step)
	}
	if f.anim.on && !before { // the segments as the face has them (see internal/display)
		f.log.Debug("digit change", "style", f.anim.style, "from", fmt.Sprintf("%x", f.anim.from), "to", fmt.Sprintf("%x", digits), "step_ms", f.anim.speed.Milliseconds())
	}
	return f.anim.frame(fr, now)
}

// playAnim plays a digit-change style once over the time, at the face's next
// plain pass: the digits of a minute before give way to the ones now.
func (f *face) playAnim(style string) {
	f.mu.Lock()
	f.anim.preview, f.anim.previewStyle = true, style
	f.mu.Unlock()
}

// animating: the digits animate just now (the web UI's face picture follows
// moving digits closely).
func (f *face) animating() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.anim.on
}
