package tui

import (
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Style is how much a terminal gets beyond cursor movement: the plain
// look (ASCII, no attributes), Unicode with bold/dim/reverse but no
// colour, 256 colours, truecolour.

type Style int

const (
	StylePlain Style = iota // TERM=dumb or -ascii: ASCII glyphs, no attributes
	StyleMono               // NO_COLOR or the Linux console: Unicode, bold/dim/reverse
	Style256                // a colour terminal (xterm-256color)
	StyleTrue               // COLORTERM=truecolor
)

// Unicode says whether the rounded frames, the block gauges and the
// braille sparklines are drawn (every modern terminal, adb's pty, Termux).
func (s Style) Unicode() bool { return s != StylePlain }

func (s Style) colour() bool { return s >= Style256 }

// Renderer sends a Screen to the terminal as the difference to what it
// showed after the last Flush: a cursor move and the changed cells, in runs
// of equal attributes. A frame that changed nothing writes nothing.
type Renderer struct {
	w       io.Writer
	style   Style
	palette Palette
	prev    []Cell // what the terminal shows now (nil: nothing drawn yet)
	pw      int
	ph      int
	curX    int // -1: the cursor position is not known
	curY    int
	curA    Attr
	curRGB  uint32
	buf     []byte
	cleared bool // the last Flush cleared the screen
}

func NewRenderer(w io.Writer, style Style, pal Palette) *Renderer {
	return &Renderer{w: w, style: style, palette: pal, curX: -1}
}

// UTF8Locale says whether the environment promises UTF-8 (LC_ALL, LC_CTYPE
// or LANG name a UTF-8 charset). A terminal that gets UTF-8 frames without
// that shows them as "â" lines: the program falls back to the plain look
// then, and -utf8 forces the frames.
func UTF8Locale(getenv func(string) string) bool {
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := getenv(k); v != "" {
			return strings.Contains(strings.ToUpper(v), "UTF")
		}
	}
	return false
}

// DetectStyle reads what the terminal can show from the environment:
// TERM=dumb (or nothing) means the plain look, NO_COLOR means no colour
// but bold/dim/reverse, the Linux console the same, COLORTERM=truecolor
// means truecolour, a TERM that names colours 256 colours. The adb shell
// is dumb; the NO_COLOR convention (https://no-color.org) is honoured.
// The locale is not read here: the caller decides the plain look with
// UTF8Locale (main.go does).
func DetectStyle(getenv func(string) string) Style {
	term := getenv("TERM")
	if term == "" || term == "dumb" {
		return StylePlain
	}
	if getenv("NO_COLOR") != "" || term == "linux" {
		return StyleMono
	}
	ct := getenv("COLORTERM")
	if strings.Contains(ct, "truecolor") || strings.Contains(ct, "24bit") {
		return StyleTrue
	}
	if strings.Contains(term, "color") || strings.Contains(term, "colour") || ct != "" || modernTerm(term) {
		return Style256
	}
	return StyleMono
}

// modernTerm names terminals whose TERM lacks "color" but which have at
// least 256 colours (and Unicode): xterm-ghostty, xterm-kitty, alacritty,
// wezterm, foot.
func modernTerm(term string) bool {
	switch term {
	case "xterm-ghostty", "xterm-kitty", "alacritty", "wezterm", "foot":
		return true
	}
	return false
}

// asciiOf: a plain terminal's stand-in for a character outside ASCII (one
// cell each, so the layout stays): the punctuation the views use, then "?".
func asciiOf(ch rune) rune {
	switch ch {
	case '…', '·', '•':
		return map[rune]rune{'…': '.', '·': '.', '•': '*'}[ch]
	case '›', '→', '▸':
		return '>'
	case '‹', '←':
		return '<'
	case '▾', '↓':
		return 'v'
	case '↑':
		return '^'
	case '♪', '★':
		return '*'
	case '–', '—', '─':
		return '-'
	case '°':
		return 'o'
	case 'ä', 'å', 'á', 'à':
		return 'a'
	case 'ö', 'ó', 'ø':
		return 'o'
	case 'Ä', 'Å':
		return 'A'
	case 'Ö':
		return 'O'
	case 'é', 'è':
		return 'e'
	case 'ü':
		return 'u'
	case '✓':
		return '+'
	}
	return '?'
}

// attr drops what this terminal cannot show.
func (r *Renderer) attr(a Attr) Attr {
	switch r.style {
	case StylePlain:
		return 0
	case StyleMono:
		return a & 0xff
	}
	return a
}

func (r *Renderer) move(x, y int) {
	r.buf = append(r.buf, "\x1b["...)
	r.buf = strconv.AppendInt(r.buf, int64(y+1), 10)
	r.buf = append(r.buf, ';')
	r.buf = strconv.AppendInt(r.buf, int64(x+1), 10)
	r.buf = append(r.buf, 'H')
	r.curX, r.curY = x, y
}

// sgr selects a: always a full reset first, so the state never depends on
// what was set before (a half-written frame after a dropped session).
// rgbOf: a cell's exact colour where this terminal shows colour.
func (r *Renderer) rgbOf(c Cell) uint32 {
	if !r.style.colour() {
		return 0
	}
	return c.RGB
}

// sgrRGB is sgr with an exact foreground over the palette one.
func (r *Renderer) sgrRGB(a Attr, rgb uint32) {
	if rgb == 0 {
		r.sgr(a)
		return
	}
	r.sgr(a &^ (0xff << 8))
	r.buf = r.buf[:len(r.buf)-1] // reopen the sequence
	c := [3]uint8{uint8(rgb >> 16), uint8(rgb >> 8), uint8(rgb)}
	if r.style == StyleTrue {
		r.buf = append(r.buf, ";38;2"...)
		for _, v := range c {
			r.buf = append(r.buf, ';')
			r.buf = strconv.AppendInt(r.buf, int64(v), 10)
		}
	} else {
		r.buf = append(r.buf, ";38;5;"...)
		r.buf = strconv.AppendInt(r.buf, int64(xterm256(c)), 10)
	}
	r.buf = append(r.buf, 'm')
	r.curA, r.curRGB = a, rgb
}

func (r *Renderer) sgr(a Attr) {
	r.curRGB = 0
	r.buf = append(r.buf, "\x1b[0"...)
	if a&Bold != 0 {
		r.buf = append(r.buf, ";1"...)
	}
	if a&Dim != 0 {
		r.buf = append(r.buf, ";2"...)
	}
	if a&Reverse != 0 {
		r.buf = append(r.buf, ";7"...)
	}
	if c := int(a >> 8); c != 0 && r.style.colour() {
		rgb := r.palette.rgb(c)
		if r.style == StyleTrue {
			r.buf = append(r.buf, ";38;2"...)
			for _, v := range rgb {
				r.buf = append(r.buf, ';')
				r.buf = strconv.AppendInt(r.buf, int64(v), 10)
			}
		} else {
			r.buf = append(r.buf, ";38;5;"...)
			r.buf = strconv.AppendInt(r.buf, int64(xterm256(rgb)), 10)
		}
	}
	r.buf = append(r.buf, 'm')
	r.curA = a
}

// Reset forgets what the terminal shows, so the next Flush draws everything.
func (r *Renderer) Reset() { r.prev = nil }

// Flush sends the difference between the terminal and sc. A new size clears
// the screen first; trailing plain spaces are erased with one sequence
// instead of written cell by cell.
func (r *Renderer) Flush(sc *Screen) error {
	r.buf = r.buf[:0]
	r.cleared = false
	if r.prev == nil || r.pw != sc.W || r.ph != sc.H {
		r.cleared = true
		r.buf = append(r.buf, "\x1b[2J\x1b[H"...)
		r.prev = make([]Cell, sc.W*sc.H)
		for i := range r.prev {
			r.prev[i].Ch = ' '
		}
		r.pw, r.ph = sc.W, sc.H
		r.curX, r.curY, r.curA, r.curRGB = 0, 0, 0, 0
	}
	space := Cell{Ch: ' '}
	for y := 0; y < sc.H; y++ {
		x := 0
		for x < sc.W {
			i := y*sc.W + x
			if sc.c[i] == r.prev[i] {
				x++
				continue
			}
			end := x
			for end < sc.W && sc.c[y*sc.W+end] != r.prev[y*sc.W+end] {
				end++
			}
			// the run reaches the right edge: the plain spaces at its end
			// are erased, not drawn
			if end == sc.W {
				k := sc.W
				for k > x && sc.c[y*sc.W+k-1] == space {
					k--
				}
				if k < sc.W {
					r.run(sc, x, k, y)
					if r.curX != k || r.curY != y {
						r.move(k, y)
					}
					r.buf = append(r.buf, "\x1b[K"...)
					for ; k < sc.W; k++ {
						r.prev[y*sc.W+k] = space
					}
					x = sc.W
					continue
				}
			}
			r.run(sc, x, end, y)
			copy(r.prev[y*sc.W+x:y*sc.W+end], sc.c[y*sc.W+x:y*sc.W+end])
			x = end
		}
	}
	if len(r.buf) == 0 {
		return nil
	}
	if SyncOutput { // the terminal shows the frame at once, no half-drawn flicker
		r.buf = append(append([]byte("\x1b[?2026h"), r.buf...), "\x1b[?2026l"...)
	}
	_, err := r.w.Write(r.buf)
	return err
}

// Cleared: the last Flush cleared the whole screen (a new size, Reset).
func (r *Renderer) Cleared() bool { return r.cleared }

// CursorLost: something else wrote to the terminal (a picture) and moved
// the cursor; the next text moves it first.
func (r *Renderer) CursorLost() { r.curX = -1 }

// SyncOutput: wrap each frame in synchronized-output marks (mode 2026);
// set when the terminal said it knows them.
var SyncOutput bool

// run draws columns x0..x1-1 of row y, which all changed.
func (r *Renderer) run(sc *Screen, x0, x1, y int) {
	if r.curX != x0 || r.curY != y {
		r.move(x0, y)
	}
	c0 := sc.c[y*sc.W+x0]
	a, rgb := r.attr(c0.Attr), r.rgbOf(c0)
	if a != r.curA || rgb != r.curRGB {
		r.sgrRGB(a, rgb)
	}
	var b [utf8.UTFMax]byte
	for x := x0; x < x1; x++ {
		c := sc.c[y*sc.W+x]
		if na, nrgb := r.attr(c.Attr), r.rgbOf(c); na != a || nrgb != rgb {
			r.sgrRGB(na, nrgb)
			a, rgb = na, nrgb
		}
		ch := c.Ch
		if ch < 0x20 || ch == 0x7f {
			ch = ' '
		}
		if r.style == StylePlain && ch > 0x7e {
			ch = asciiOf(ch)
		}
		n := utf8.EncodeRune(b[:], ch)
		r.buf = append(r.buf, b[:n]...)
	}
	r.curX = x1
}
