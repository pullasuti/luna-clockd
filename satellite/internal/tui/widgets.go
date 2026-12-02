package tui

import (
	"strings"

	"lenovo-satellite/internal/termgfx"
)

// Widgets: boxes with titles, the tab bar, the key bar, gauges, switches,
// LEDs, sparklines, toasts and dialogs. Each has a Unicode and an ASCII
// face; the ASCII one is the fallback for dumb terminals and -ascii.

// Rect is a box on the screen.
type Rect struct{ X, Y, W, H int }

// Inner is the rect inside a box's frame.
func (r Rect) Inner() Rect {
	if r.W < 2 || r.H < 2 {
		return Rect{r.X, r.Y, 0, 0}
	}
	return Rect{r.X + 1, r.Y + 1, r.W - 2, r.H - 2}
}

// box draws a frame with a title and returns the inner rect (empty when the
// box is too small). A focused box gets the accent.
func (m *Model) box(s *Screen, r Rect, title string, focused bool) Rect {
	if r.W < 2 || r.H < 2 || r.X < 0 || r.Y < 0 || r.X+r.W > s.W || r.Y+r.H > s.H {
		return Rect{r.X, r.Y, 0, 0}
	}
	p := m.palette()
	fa := p.frame
	if focused {
		fa = p.focus
	}
	// runes, not strings: a frame piece is three bytes in UTF-8
	var tl, tr, bl, br, h, v rune = '╭', '╮', '╰', '╯', '─', '│'
	if !m.U() {
		tl, tr, bl, br, h, v = '+', '+', '+', '+', '-', '|'
	}
	// the title row: corner, a dash, the title, dashes to the corner
	title = Cut(strings.TrimSpace(title), max(0, r.W-6))
	s.Set(r.X, r.Y, tl, fa)
	s.Set(r.X+r.W-1, r.Y, tr, fa)
	x := s.Write(r.X+1, r.Y, string(h), fa)
	if title != "" {
		x = s.Write(x, r.Y, " ", fa)
		x = s.Write(x, r.Y, title, p.title)
		x = s.Write(x, r.Y, " ", fa)
	}
	s.Fill(x, r.Y, r.X+r.W-1-x, h, fa)
	for y := r.Y + 1; y < r.Y+r.H-1; y++ {
		s.Set(r.X, y, v, fa)
		s.Set(r.X+r.W-1, y, v, fa)
	}
	s.Set(r.X, r.Y+r.H-1, bl, fa)
	s.Set(r.X+r.W-1, r.Y+r.H-1, br, fa)
	s.Fill(r.X+1, r.Y+r.H-1, r.W-2, h, fa)
	return r.Inner()
}

// glyph sets
func (m *Model) ledGlyph(l led, off bool) string {
	if !m.U() {
		return ledText(l, off)
	}
	if off {
		return "○"
	}
	switch l {
	case ledWarn:
		return "◐"
	case ledBad:
		return "◉"
	}
	return "●"
}

// led draws a status LED with its colour.
func (m *Model) led(s *Screen, x, y int, l led, off bool) int {
	a := C(COk) | Bold
	switch {
	case off:
		a = Dim
	case l == ledWarn:
		a = C(CWarn) | Bold
	case l == ledBad:
		a = C(CBad) | Bold
	}
	return s.Write(x, y, m.ledGlyph(l, off), a)
}

// switchGlyph is a setting's state (a control, not a status LED).
func (m *Model) switchGlyph(on bool) string {
	if m.U() {
		if on {
			return "( ●)"
		}
		return "(○ )"
	}
	if on {
		return "[ON ]"
	}
	return "[OFF]"
}

// gauge is a value between 0 and 1 as a bar of width cells, the value's
// label after it.
func (m *Model) gauge(s *Screen, x, y, width int, v float64, label string, focused bool) int {
	p := m.palette()
	v = max(0, min(1, v))
	fill := int(v*float64(width) + 0.5)
	fa, ea := C(CAcc)|Bold, C(CLine)
	if focused {
		fa = p.focus
	}
	if m.U() {
		x = s.Write(x, y, strings.Repeat("█", fill), fa)
		x = s.Write(x, y, strings.Repeat("░", width-fill), ea)
	} else {
		x = s.Write(x, y, "[", p.dim)
		x = s.Write(x, y, strings.Repeat("#", fill), fa)
		x = s.Write(x, y, strings.Repeat("-", width-fill), ea)
		x = s.Write(x, y, "]", p.dim)
	}
	if label != "" {
		x = s.Write(x, y, " "+label, p.val)
	}
	return x
}

// spark is a history as one row of height glyphs (braille-like blocks),
// the newest at the right.
func (m *Model) spark(s *Screen, x, y, width int, hist []float64) int {
	if width <= 0 || len(hist) == 0 {
		return x
	}
	lo, hi := hist[0], hist[0]
	for _, v := range hist {
		lo, hi = min(lo, v), max(hi, v)
	}
	levels := []rune("▁▂▃▄▅▆▇█")
	if !m.U() {
		levels = []rune("_.-=+*#%")
	}
	start := max(0, len(hist)-width)
	for _, v := range hist[start:] {
		l := 0
		if hi > lo {
			l = int((v-lo)/(hi-lo)*float64(len(levels)-1) + 0.5)
		}
		s.Set(x, y, levels[l], C(CAcc)|Bold)
		x++
	}
	return x
}

// graph is hist as a bar graph h rows tall and w columns wide, newest on
// the right. The scale starts at lo (lo < 0: the history's low) and is at
// least span wide, so a 1 °C wobble is not drawn as a cliff. One row is the
// sparkline.
func (m *Model) graph(s *Screen, x, y, w, h int, hist []float64, lo0, span float64) {
	if w <= 0 || h <= 0 {
		return
	}
	if m.Braille && m.U() { // two values a column, four dots a row
		m.brailleGraph(s, x, y, w, h, hist, lo0, span)
		return
	}
	if h == 1 {
		m.spark(s, x, y, w, hist)
		return
	}
	levels := []rune(" ▁▂▃▄▅▆▇█")
	if !m.U() {
		levels = []rune(" ..--==##")
	}
	start := max(0, len(hist)-w)
	vals := hist[start:]
	lo, hi := 0.0, 0.0
	for i, v := range vals {
		if i == 0 || v < lo {
			lo = v
		}
		if i == 0 || v > hi {
			hi = v
		}
	}
	if lo0 >= 0 {
		lo = lo0
	}
	if hi-lo < span {
		if lo0 >= 0 {
			hi = lo + span
		} else {
			lo = hi - span
		}
	}
	x0 := x + w - len(vals) // right-aligned: the graph fills in from the right
	steps := h * (len(levels) - 1)
	for i, v := range vals {
		n := 1 // the lowest value still shows
		if hi > lo {
			n = max(1, int((v-lo)/(hi-lo)*float64(steps)+0.5))
		}
		for r := 0; r < h; r++ {
			k := min(len(levels)-1, max(0, n-r*(len(levels)-1)))
			if k > 0 {
				s.Set(x0+i, y+h-1-r, levels[k], C(CAcc))
			}
		}
	}
}

// wifiBars words a signal in dBm as four bars.
func (m *Model) wifiBars(dbm int) string {
	n := 0
	switch {
	case dbm > -55:
		n = 4
	case dbm > -65:
		n = 3
	case dbm > -72:
		n = 2
	case dbm > -80:
		n = 1
	}
	if m.U() {
		return string([]rune("▂▄▆█")[:n]) + strings.Repeat(" ", 4-n)
	}
	return "[" + strings.Repeat("|", n) + strings.Repeat(".", 4-n) + "]"
}

// tabNames are the views in the tab bar's order.
var tabNames = []string{"Home", "Controls", "Alarms", "Player", "Settings", "System"}

// viewOfTab maps a tab index to its view (the dashboard is 0).
func viewOfTab(i int) View {
	switch i {
	case 1:
		return ViewControls
	case 2:
		return ViewAlarms
	case 3:
		return ViewPlayer
	case 4:
		return ViewSettings
	case 5:
		return ViewSystem
	}
	return ViewDash
}

// tabOfView is the tab a view is shown under (overlays belong to the view
// they were opened from; the login view has none).
func (m *Model) tabOfView() int {
	switch m.baseView() {
	case ViewControls, ViewAlarmEdit:
		if m.View == ViewAlarmEdit {
			return 2
		}
		return 1
	case ViewAlarms:
		return 2
	case ViewPlayer:
		return 3
	case ViewSettings:
		return 4
	case ViewSystem:
		return 5
	}
	return 0
}

// drawTabBar paints the views on row 1: the current one in reverse with
// the accent, the others dim with their number in the accent.
func (m *Model) drawTabBar(s *Screen, row int) {
	p := m.palette()
	x := 0
	cur := m.tabOfView()
	for i, name := range tabNames {
		label := " " + string(rune('1'+i)) + " " + name + " "
		if i == cur {
			if m.U() {
				label = "[" + strings.Trim(label, " ") + "]"
			} else {
				label = "[" + strings.Trim(label, " ") + "]"
			}
			x = s.Write(x, row, label, Reverse|Bold|C(CAcc))
		} else {
			x = s.Write(x, row, " "+string(rune('1'+i)), C(CAcc)|Bold)
			x = s.Write(x, row, " "+name+" ", p.dim)
		}
		if x >= s.W {
			break
		}
	}
}

// drawKeyBar paints the active view's bindings on the last row: the key in
// reverse, the word after it, as many as fit.
func (m *Model) drawKeyBar(s *Screen) {
	row := s.H - 1
	p := m.palette()
	x := 0
	for _, b := range m.bindings() {
		item := b.Key
		if x+runeLen(item)+1+runeLen(b.Label)+2 > s.W {
			break
		}
		x = s.Write(x, row, " "+item+" ", Reverse)
		x = s.Write(x, row, " "+b.Label+"  ", p.dim)
	}
}

// brailleGraph is graph in braille dots: twice the history in the same
// width, the same scale rules (from lo0, at least span wide).
func (m *Model) brailleGraph(s *Screen, x, y, w, h int, hist []float64, lo0, span float64) {
	vals := hist[max(0, len(hist)-2*w):]
	if len(vals) == 0 {
		return
	}
	lo, hi := vals[0], vals[0]
	for _, v := range vals {
		lo, hi = min(lo, v), max(hi, v)
	}
	if lo0 >= 0 {
		lo = lo0
	}
	if hi-lo < span {
		if lo0 >= 0 {
			hi = lo + span
		} else {
			lo = hi - span
		}
	}
	for r, row := range termgfx.Braille(vals, w, h, lo, hi) {
		cx := x
		for _, ch := range row {
			if ch != termgfx.BrailleBlank {
				s.Set(cx, y+r, ch, C(CAcc))
			}
			cx++
		}
	}
}
