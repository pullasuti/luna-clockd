package tui

import "lenovo-satellite/internal/display"

// The big time as seven-segment digits, the clock's own font (the segment
// bits of internal/display: a=0 .. g=6), so the eyes and the teaser glyphs
// port unchanged. Two renderings:
//
//   - Blocks (Unicode terminals): solid digits from half blocks, two pixels
//     per cell, like btop's clock. Three scales: 3x3 cells (40 columns),
//     5x5 and 8x7. A segment includes its corners, so the digits read as
//     blocks, not as line drawings. Unlit segments get their own
//     near-background colour (the LCD's ghost segments), never the lit
//     glyphs dimmed: dim is barely dimmer on many terminals and every digit
//     read as 8 (review 2026-11-30). Without colour they are not drawn.
//
//   - Lines (the ASCII fallback): `_` and `|`, 3x5 or 5x5, lit segments only.
//
//     ___      _
//     |   |    | |
//     |___|    |_|
//     |   |    | |
//     |___|    |_|
type segment struct {
	ch      byte
	x, y, n int // n cells: along the row for '_', along the column for '|'
}

var (
	segLarge = [7]segment{
		{'_', 1, 0, 3}, // a
		{'|', 4, 1, 2}, // b
		{'|', 4, 3, 2}, // c
		{'_', 1, 4, 3}, // d
		{'|', 0, 3, 2}, // e
		{'|', 0, 1, 2}, // f
		{'_', 1, 2, 3}, // g
	}
	segSmall = [7]segment{
		{'_', 1, 0, 1}, // a
		{'|', 2, 1, 2}, // b
		{'|', 2, 3, 2}, // c
		{'_', 1, 4, 1}, // d
		{'|', 0, 3, 2}, // e
		{'|', 0, 1, 2}, // f
		{'_', 1, 2, 1}, // g
	}
)

// Glyph returns the segments for a character (digits, '-', letters as the
// clock's font shows them; unknown = blank).
func Glyph(r rune) byte { return display.Glyph(r) }

// blockScale is one size of the block digits in pixels (a cell is one pixel
// wide and two high).
type blockScale struct {
	w, h   int    // a digit: w cells wide, h pixels high
	tv, th int    // segment thickness: vertical in cells, horizontal in pixels
	gap    int    // cells between the digits of a pair, and each side of the colon
	cw     int    // the colon's width in cells
	dots   [2]int // the colon dots' first pixel rows
}

var blockScales = [3]blockScale{
	{w: 3, h: 5, tv: 1, th: 1, gap: 1, cw: 1, dots: [2]int{1, 3}},
	{w: 5, h: 9, tv: 1, th: 1, gap: 1, cw: 1, dots: [2]int{2, 6}},
	{w: 8, h: 14, tv: 2, th: 2, gap: 2, cw: 2, dots: [2]int{4, 8}},
}

// Face is the big display: four seven-segment digits with the colon between
// the second and the third, as on the clock.
type Face struct {
	Scale  int  // 0 small .. 2 large (lines: 0 = 3x5, else 5x5)
	Blocks bool // Unicode block digits; else ASCII lines
}

// FaceFor picks the largest face that fits w x h cells.
func FaceFor(blocks bool, w, h int) Face {
	for sc := 2; sc > 0; sc-- {
		f := Face{Scale: sc, Blocks: blocks}
		if fw, fh := f.Dims(); fw <= w && fh <= h {
			return f
		}
	}
	return Face{Blocks: blocks}
}

func (f Face) scale() blockScale { return blockScales[max(0, min(2, f.Scale))] }

func (f Face) lines() ([7]segment, int) {
	if f.Scale > 0 {
		return segLarge, 5
	}
	return segSmall, 3
}

// Dims is the face's width and height in cells.
func (f Face) Dims() (w, h int) {
	if !f.Blocks {
		_, dw := f.lines()
		return 4 * (dw + 1), 5
	}
	b := f.scale()
	return 4*b.w + 4*b.gap + b.cw, (b.h + 1) / 2
}

// digitX is the left edge of digit i (blocks), relative to the face.
func (f Face) digitX(i int) int {
	b := f.scale()
	right := 2*b.w + 3*b.gap + b.cw // the second pair
	switch i {
	case 0:
		return 0
	case 1:
		return b.w + b.gap
	case 2:
		return right
	}
	return right + b.w + b.gap
}

// Draw shows glyphs (segment bits per digit) and the colon at x, y: lit
// segments in lit, the dark ones in unlit when showUnlit.
func (f Face) Draw(s *Screen, x, y int, glyphs [4]byte, colon, showUnlit bool, lit, unlit Attr) {
	if !f.Blocks {
		f.drawLines(s, x, y, glyphs, colon, lit)
		return
	}
	b := f.scale()
	fw, fh := f.Dims()
	px := make([]byte, fw*fh*2) // 0 dark, 1 unlit segment, 2 lit
	rect := func(x0, y0, w, h int, v byte) {
		for yy := y0; yy < y0+h; yy++ {
			for xx := x0; xx < x0+w; xx++ {
				if xx >= 0 && xx < fw && yy >= 0 && yy < fh*2 && px[yy*fw+xx] < v {
					px[yy*fw+xx] = v
				}
			}
		}
	}
	mid := (b.h - b.th) / 2
	segs := [7][4]int{ // x, y, w, h in pixels
		{0, 0, b.w, b.th},                  // a
		{b.w - b.tv, 0, b.tv, mid + b.th},  // b
		{b.w - b.tv, mid, b.tv, b.h - mid}, // c
		{0, b.h - b.th, b.w, b.th},         // d
		{0, mid, b.tv, b.h - mid},          // e
		{0, 0, b.tv, mid + b.th},           // f
		{0, mid, b.w, b.th},                // g
	}
	for i, g := range glyphs {
		dx := f.digitX(i)
		for k, r := range segs {
			v := byte(1)
			if g&(1<<k) != 0 {
				v = 2
			}
			rect(dx+r[0], r[1], r[2], r[3], v)
		}
	}
	cv := byte(1)
	if colon {
		cv = 2
	}
	for _, d := range b.dots {
		rect(f.digitX(1)+b.w+b.gap, d, b.cw, b.th, cv)
	}
	// a cell has one colour (no backgrounds are painted): a cell with a lit
	// pixel shows only its lit half
	for row := 0; row < fh; row++ {
		for col := 0; col < fw; col++ {
			up, lo := px[2*row*fw+col], px[(2*row+1)*fw+col]
			want, a := byte(2), lit
			if up < 2 && lo < 2 {
				if !showUnlit {
					continue
				}
				want, a = 1, unlit
			}
			var ch rune
			switch {
			case up == want && lo == want:
				ch = '█'
			case up == want:
				ch = '▀'
			case lo == want:
				ch = '▄'
			default:
				continue
			}
			s.Set(x+col, y+row, ch, a)
		}
	}
}

// drawLines is the ASCII face, lit segments only (a dimmed line reads as lit
// on a plain terminal).
func (f Face) drawLines(s *Screen, x, y int, glyphs [4]byte, colon bool, lit Attr) {
	font, dw := f.lines()
	dig := func(i int) int {
		d := x + i*(dw+1)
		if i >= 2 {
			d++
		}
		return d
	}
	for i, g := range glyphs {
		dx := dig(i)
		for k, seg := range font {
			if g&(1<<k) == 0 {
				continue
			}
			for j := 0; j < seg.n; j++ {
				if seg.ch == '_' {
					s.Set(dx+seg.x+j, y+seg.y, '_', lit)
				} else {
					s.Set(dx+seg.x, y+seg.y+j, '|', lit)
				}
			}
		}
	}
	if colon {
		cx := dig(1) + dw
		s.Set(cx, y+1, '.', lit)
		s.Set(cx, y+3, '.', lit)
	}
}
