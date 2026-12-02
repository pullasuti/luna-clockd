package termgfx

import (
	"math"
	"strings"
)

// BrailleBlank is the empty braille cell (U+2800). Every Braille line and
// bar has one rune per cell, and a cell without dots is this, not a space:
// a braille font keeps its metrics, and the caller can still TrimRight it.
const BrailleBlank = '\u2800'

// brailleBits maps a dot of a cell (column 0-1, row 0-3) to its bit in
// U+2800 + bits: the Unicode numbering has dots 1-3 down the left, 4-6
// down the right and 7-8 across the bottom.
var brailleBits = [2][4]rune{{0x01, 0x02, 0x04, 0x40}, {0x08, 0x10, 0x20, 0x80}}

// Braille plots values as an area graph of braille cells: rows lines of
// cols cells, each 2 x 4 dots. The last 2*cols values show, the newest at
// the right; fewer values sit right-aligned. A value fills its dot column
// from the bottom up to its level: lo is one dot, hi all 4*rows, rounded in
// between. Values are clipped to [lo, hi]; NaN (or Inf) leaves its column
// empty, a gap. lo == hi takes the range from the plotted values; a flat
// or empty series gets one unit, so the lowest value is one dot above the
// bottom, never a gap. cols or rows <= 0 gives nil.
func Braille(values []float64, cols, rows int, lo, hi float64) []string {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	if len(values) > 2*cols {
		values = values[len(values)-2*cols:]
	}
	lo, hi = valueRange(values, lo, hi)
	levels := rows * 4
	bits := make([]rune, rows*cols)
	first := 2*cols - len(values) // the first drawn dot column; before it, blank
	for i, v := range values {
		if !finite(v) {
			continue
		}
		n := 1 + int(level(clamp(v, lo, hi), lo, hi)*float64(levels-1)+0.5)
		for k := 0; k < n; k++ {
			y := levels - 1 - k
			col := first + i
			bits[(y/4)*cols+col/2] |= brailleBits[col%2][y%4]
		}
	}
	out := make([]string, rows)
	for y := range out {
		r := make([]rune, cols)
		for x := range r {
			r[x] = BrailleBlank + bits[y*cols+x]
		}
		out[y] = string(r)
	}
	return out
}

// BrailleBar returns a horizontal level bar cols cells wide. Every cell has
// two dot columns, so the bar moves in half-cell steps: ⣿ is a full cell,
// ⡇ a half one, U+2800 an empty one. frac is clipped to [0, 1] (NaN is 0)
// and rounded to the nearest half cell. cols <= 0 gives "".
func BrailleBar(frac float64, cols int) string {
	if cols <= 0 {
		return ""
	}
	if math.IsNaN(frac) {
		frac = 0
	}
	filled := int(clamp(frac, 0, 1)*float64(2*cols) + 0.5)
	var b strings.Builder
	for x := 0; x < cols; x++ {
		var c rune
		if 2*x < filled {
			c |= 0x47 // left dot column: dots 1, 2, 3 and 7
		}
		if 2*x+1 < filled {
			c |= 0xb8 // right dot column: dots 4, 5, 6 and 8
		}
		b.WriteRune(BrailleBlank + c)
	}
	return b.String()
}

// blocks are the height glyphs of the fallback, lowest first.
var blocks = [...]rune{'▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

// Blocks plots values with the block glyphs ▁ to █, one rune per value:
// the last cols values, the newest at the right (right-aligned when fewer),
// lo as ▁, hi as █, NaN (or Inf) as a space. lo == hi takes the range from
// the plotted values, as Braille does, so a flat series is a row of ▁.
// cols <= 0 gives "".
func Blocks(values []float64, cols int, lo, hi float64) string {
	if cols <= 0 {
		return ""
	}
	if len(values) > cols {
		values = values[len(values)-cols:]
	}
	lo, hi = valueRange(values, lo, hi)
	var b strings.Builder
	b.Grow(cols * 3)
	b.WriteString(strings.Repeat(" ", cols-len(values)))
	for _, v := range values {
		if !finite(v) {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(blocks[int(level(clamp(v, lo, hi), lo, hi)*float64(len(blocks)-1)+0.5)])
	}
	return b.String()
}

// valueRange settles the scale: a finite lo below hi is taken as given (the
// values are clipped to it); otherwise the plotted values set it, and a
// flat or empty series gets one unit.
func valueRange(values []float64, lo, hi float64) (float64, float64) {
	if lo < hi && finite(lo) && finite(hi) {
		return lo, hi
	}
	lo, hi = math.Inf(1), math.Inf(-1)
	for _, v := range values {
		if finite(v) {
			lo, hi = math.Min(lo, v), math.Max(hi, v)
		}
	}
	switch {
	case lo > hi:
		return 0, 1 // no values
	case lo == hi:
		return lo, lo + 1
	}
	return lo, hi
}

func level(v, lo, hi float64) float64 { return (v - lo) / (hi - lo) }

func clamp(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }
