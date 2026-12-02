package termgfx

import (
	"math"
	"testing"
)

// br is a line of cells, each given by its dot bits above U+2800.
func br(bits ...rune) string {
	r := make([]rune, len(bits))
	for i, b := range bits {
		r[i] = 0x2800 + b
	}
	return string(r)
}

func eq(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: got %q, want %q", what, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s: got %q, want %q", what, got, want)
		}
	}
}

// Braille bit references (see brailleBits): the left dot column is bits
// 01, 02, 04, 40 from top to bottom, the right one 08, 10, 20, 80. A level
// of n dots lights the lowest n bits of its column: one dot at the bottom
// is 40 (left) or 80 (right), two are 44 (a0), three 46 (b0), four 47 (b8).

func TestBrailleRamp(t *testing.T) {
	// one row is four levels: 0..3 fill 1..4 dots of each half-cell column
	eq(t, "ramp", Braille([]float64{0, 1, 2, 3}, 2, 1, 0, 3), br(0xe0, 0xfe))
}

func TestBrailleRows(t *testing.T) {
	// two rows are eight levels; only the last two values fit one cell:
	// 7 dots leave the top-left dot dark, 8 light every dot
	eq(t, "two rows", Braille([]float64{0, 1, 2, 3, 4, 5, 6, 7}, 1, 2, 0, 7), br(0xfe), br(0xff))
	// a value at lo is one dot above the bottom, in the bottom row
	eq(t, "low", Braille([]float64{0}, 1, 2, 0, 7), br(0x00), br(0x80))
}

func TestBrailleGapAndClip(t *testing.T) {
	eq(t, "gap", Braille([]float64{0, math.NaN(), 2, 3}, 2, 1, 0, 3), br(0x40, 0xfe))
	eq(t, "inf gap", Braille([]float64{0, math.Inf(1)}, 1, 1, 0, 3), br(0x40))
	eq(t, "clip", Braille([]float64{-5, 2}, 1, 1, 0, 1), br(0xf8))
}

func TestBrailleAlignsRight(t *testing.T) {
	// fewer values than dot columns: the newest is still at the right
	eq(t, "one value, one cell", Braille([]float64{3}, 1, 1, 0, 3), br(0xb8))
	eq(t, "one value, two cells", Braille([]float64{3}, 2, 1, 0, 3), br(0x00, 0xb8))
	eq(t, "three values", Braille([]float64{3, 0, 3}, 2, 1, 0, 3), br(0xb8, 0xf8))
	// more values than dot columns: the oldest drop off
	eq(t, "window", Braille([]float64{0, 1, 2, 3, 0, 1}, 2, 1, 0, 3), br(0xfe, 0xe0))
}

func TestBrailleRange(t *testing.T) {
	// lo == hi: the plotted values set the range; three values in four dot
	// columns sit right-aligned, and 15 is the middle, so half-way up:
	// 1 + round(1.5) = 3 dots
	eq(t, "auto", Braille([]float64{10, 15, 20}, 2, 1, 0, 0), br(0x80, 0xfe))
	// a flat series sits at the bottom, a given range is taken as is
	eq(t, "flat", Braille([]float64{5, 5}, 2, 1, 0, 0), br(0x00, 0xc0))
	eq(t, "given", Braille([]float64{5, 5}, 2, 1, 0, 10), br(0x00, 0xf6))
	eq(t, "reversed is auto", Braille([]float64{10, 20}, 2, 1, 20, 10), br(0x00, 0xf8))
}

func TestBrailleEmpty(t *testing.T) {
	if Braille(nil, 0, 1, 0, 1) != nil || Braille(nil, 1, 0, 0, 1) != nil {
		t.Fatal("no cells must give nil")
	}
	eq(t, "no values", Braille(nil, 2, 2, 0, 0), br(0, 0), br(0, 0))
	eq(t, "only gaps", Braille([]float64{math.NaN()}, 1, 1, 0, 1), br(0x00))
}

func TestBrailleBar(t *testing.T) {
	// every dot column lit is 47 (left) or b8 (right): a full cell ff, a
	// half one 47, an empty one 00
	for _, c := range []struct {
		frac float64
		cols int
		want string
	}{
		{0, 4, br(0, 0, 0, 0)},
		{1, 3, br(0xff, 0xff, 0xff)},
		{0.5, 4, br(0xff, 0xff, 0, 0)},
		{0.3, 2, br(0x47, 0)},  // 1.2 half cells round to 1
		{0.4, 1, br(0x47)},     // 0.8 rounds to 1
		{0.24, 1, br(0x00)},    // 0.48 rounds to 0
		{2, 2, br(0xff, 0xff)}, // clipped
		{-1, 2, br(0, 0)},      // clipped
		{math.NaN(), 2, br(0, 0)},
		{0.5, 0, ""},
	} {
		if got := BrailleBar(c.frac, c.cols); got != c.want {
			t.Errorf("BrailleBar(%v, %d) = %q, want %q", c.frac, c.cols, got, c.want)
		}
	}
}

func TestBlocks(t *testing.T) {
	for _, c := range []struct {
		name   string
		values []float64
		cols   int
		lo, hi float64
		want   string
	}{
		{"ramp", []float64{0, 1, 2, 3}, 4, 0, 3, "▁▃▆█"},
		{"window", []float64{0, 1, 2, 3}, 2, 0, 3, "▆█"},
		{"right-aligned", []float64{3}, 3, 0, 3, "  █"},
		{"gap", []float64{math.NaN(), 3}, 2, 0, 3, " █"},
		{"inf gap", []float64{math.Inf(-1), 3}, 2, 0, 3, " █"},
		{"clip", []float64{-1, 9}, 2, 0, 3, "▁█"},
		{"rounding", []float64{1.5}, 1, 0, 3, "▅"},
		{"auto", []float64{10, 20, 30}, 2, 0, 0, "▁█"},
		{"flat", []float64{5, 5}, 2, 0, 0, "▁▁"},
		{"no values", nil, 3, 0, 0, "   "},
		{"no cols", []float64{1}, 0, 0, 1, ""},
	} {
		if got := Blocks(c.values, c.cols, c.lo, c.hi); got != c.want {
			t.Errorf("%s: Blocks(%v, %d, %v, %v) = %q, want %q", c.name, c.values, c.cols, c.lo, c.hi, got, c.want)
		}
	}
}
