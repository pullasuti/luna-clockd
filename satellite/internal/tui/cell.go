package tui

import "strings"

// A Screen is a grid of character cells the model draws into. Rendering
// (render.go) sends only the cells that changed since the last frame, so a
// blink or a running spinner costs a few bytes over adb or ssh, never a
// redraw.

// Attr is a cell's attribute set: bold, dim or reverse in the low bits, a
// palette colour in the high byte (0: the terminal's own foreground). They
// carry the web UI's LED meaning: lit = bold, unlit = dim, error = red, the
// accent for the frame in focus, the current tab and values.
type Attr uint16

const (
	Bold Attr = 1 << iota
	Dim
	Reverse
)

// Palette colours (index in the high byte of an Attr).
const (
	CBad   = 1 + iota // error, a ringing alarm
	COk               // fine, lit
	CWarn             // needs a look
	CAcc              // the accent: focused frame, current tab, values
	CAcc2             // titles, links
	CDim              // dim text as a colour (where dim is not enough)
	CLine             // frames
	CGhost            // unlit segments of the big digits
)

// Red is the bad colour (the old name of the only colour there was).
const Red = Attr(CBad) << 8

// C returns the attribute of a palette colour.
func C(idx int) Attr { return Attr(idx) << 8 }

// Cell is one character with its attributes. RGB, when set (RGBOn|0xrrggbb),
// is an exact foreground colour instead of the palette one: the clock's
// own LED colours and the face's brightness.
type Cell struct {
	Ch   rune
	Attr Attr
	RGB  uint32
}

// RGBOn marks Cell.RGB as set (black is a colour too).
const RGBOn = 1 << 24

// Screen is a W x H grid. Drawing outside the grid is ignored, so a layout
// written for 80 columns on a 40-column terminal loses its right edge but
// never corrupts the screen.
type Screen struct {
	W, H   int
	c      []Cell
	parent *Screen // a sub-screen writes into its parent
	ox, oy int
}

// NewScreen returns a screen filled with spaces.
func NewScreen(w, h int) *Screen {
	s := &Screen{W: w, H: h}
	s.c = make([]Cell, w*h)
	for i := range s.c {
		s.c[i].Ch = ' '
	}
	return s
}

// Clear resets every cell to a plain space.
func (s *Screen) Clear() {
	for i := range s.c {
		s.c[i] = Cell{Ch: ' '}
	}
}

func (s *Screen) Set(x, y int, ch rune, a Attr) {
	if x < 0 || y < 0 || x >= s.W || y >= s.H {
		return
	}
	if s.parent != nil {
		s.parent.Set(s.ox+x, s.oy+y, ch, a)
		return
	}
	s.c[y*s.W+x] = Cell{Ch: ch, Attr: a}
}

// SetRGB is Set with an exact colour (shown in colour styles; the others
// keep a's attributes).
func (s *Screen) SetRGB(x, y int, ch rune, a Attr, r, g, b uint8) {
	if x < 0 || y < 0 || x >= s.W || y >= s.H {
		return
	}
	if s.parent != nil {
		s.parent.SetRGB(s.ox+x, s.oy+y, ch, a, r, g, b)
		return
	}
	s.c[y*s.W+x] = Cell{Ch: ch, Attr: a, RGB: RGBOn | uint32(r)<<16 | uint32(g)<<8 | uint32(b)}
}

// Sub returns a screen of the rect's size whose writes land in s (a box's
// inside): a view draws into it as if it had the whole screen.
func (s *Screen) Sub(r Rect) *Screen {
	return &Screen{W: max(0, r.W), H: max(0, r.H), parent: s, ox: r.X, oy: r.Y}
}

// Blank reports whether row y of this (sub-)screen holds only spaces.
func (s *Screen) Blank(y int) bool {
	root := s
	for root.parent != nil {
		root = root.parent
	}
	for x := 0; x < s.W; x++ {
		ax, ay := s.Abs(x, y)
		if ax < 0 || ay < 0 || ax >= root.W || ay >= root.H {
			continue
		}
		if c := root.c[ay*root.W+ax]; c.Ch != ' ' && c.Ch != 0 {
			return false
		}
	}
	return true
}

// Abs turns a cell of this (sub-)screen into the top screen's coordinates.
func (s *Screen) Abs(x, y int) (int, int) {
	for ; s.parent != nil; s = s.parent {
		x, y = x+s.ox, y+s.oy
	}
	return x, y
}

// Fill writes ch count times from x.
func (s *Screen) Fill(x, y, count int, ch rune, a Attr) {
	for i := 0; i < count; i++ {
		s.Set(x+i, y, ch, a)
	}
}

// Write draws a string from x and returns the column after it. It stops at
// the right edge; control characters become spaces (never raw escapes from
// a clock's name into the terminal). Every rune is one column: the output is
// ASCII or narrow text.
func (s *Screen) Write(x, y int, text string, a Attr) int {
	for _, r := range text {
		if x >= s.W {
			break
		}
		if r < 0x20 || r == 0x7f {
			r = ' '
		}
		s.Set(x, y, r, a)
		x++
	}
	return x
}

// WriteRight draws a string so that it ends in the last column.
func (s *Screen) WriteRight(y int, text string, a Attr) {
	s.Write(s.W-runeLen(text), y, text, a)
}

// Cut shortens text to width columns, ending it with "~" when it had to cut.
func Cut(text string, width int) string {
	if width <= 0 || runeLen(text) <= width {
		return text
	}
	r := []rune(text)
	if width == 1 {
		return "~"
	}
	return string(r[:width-1]) + "~"
}

// Pad follows text with spaces up to width columns (cut when longer).
func Pad(text string, width int) string {
	n := runeLen(text)
	if n >= width {
		return Cut(text, width)
	}
	return text + strings.Repeat(" ", width-n)
}

func runeLen(s string) int { return len([]rune(s)) }

// Text is the screen as plain lines without attributes: what the golden
// tests compare.
func (s *Screen) Text() string {
	out := make([]byte, 0, s.W*s.H+s.H)
	for y := 0; y < s.H; y++ {
		row := s.c[y*s.W : (y+1)*s.W]
		end := s.W
		for end > 0 && row[end-1].Ch == ' ' {
			end--
		}
		for _, c := range row[:end] {
			out = append(out, string(c.Ch)...)
		}
		if y < s.H-1 {
			out = append(out, '\n')
		}
	}
	return string(out)
}
