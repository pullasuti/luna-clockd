package tui

// Panels: every tab is a set of titled boxes, the web UI's cards. Wide
// screens put them in two columns; narrow ones stack them in one. When a
// column is too short for all of them, the panels away from the focus fold
// to a one-line header (its title and a summary) instead of vanishing, so
// a list you came from is always on screen and Left/Esc visibly lead to it.
//
//	╭─ Alarms ─────────────╮╭─ Edit alarm ─────────╮   wide
//	│ ( ●) 07:00 Weekdays  ││ > Time    07:00      │
//	╰──────────────────────╯╰──────────────────────╯
//
//	▸ Alarms · 3 alarms ──────────────────────────     narrow: folded
//	╭─ Edit alarm ────────────────────────────────╮
//	│ > Time    07:00                             │

type panel struct {
	name    string
	summary string // shown on the folded header ("3 alarms")
	rows    int    // the content rows it wants; -1: as many as there are
	col     int    // 0 left, 1 right (wide layouts only)
	fold    bool   // always folded: the pane a narrow layout came from
	draw    func(s *Screen)
}

// hit is a clickable rectangle (screen coordinates) recorded while drawing:
// the mouse follows whatever layout the panels got.
type hit struct {
	r  Rect
	fn func(m *Model)
}

// click records a clickable row of a sub-screen.
func (m *Model) click(s *Screen, x, y, w int, fn func(m *Model)) {
	ax, ay := s.Abs(x, y)
	m.hits = append(m.hits, hit{Rect{ax, ay, w, 1}, fn})
}

// drawPanels lays ps out between the tab bar and the key bar and draws
// them; focus is the index of the focused panel. wide: two columns, the
// left one leftW wide (0: half).
func (m *Model) drawPanels(s *Screen, ps []panel, focus int, wide bool, leftW int) {
	area := Rect{1, 2, s.W - 2, s.H - 4}
	if area.W < 4 || area.H < 1 {
		return
	}
	cols := []Rect{area}
	if wide {
		if leftW <= 0 {
			leftW = (area.W - 1) / 2
		}
		cols = []Rect{{area.X, area.Y, leftW, area.H}, {area.X + leftW + 1, area.Y, area.W - leftW - 1, area.H}}
	}
	for c, col := range cols {
		var idx []int
		for i, p := range ps {
			if !wide || p.col == c {
				idx = append(idx, i)
			}
		}
		m.drawColumn(s, col, ps, idx, focus)
	}
}

// drawColumn places the panels idx (indexes into ps) top to bottom in col.
func (m *Model) drawColumn(s *Screen, col Rect, ps []panel, idx []int, focus int) {
	if len(idx) == 0 {
		return
	}
	// the column's own focus: the focused panel if it is here, else the
	// first that stretches, else the first
	f := -1
	for k, i := range idx {
		if i == focus {
			f = k
		}
	}
	if f < 0 {
		f = 0
		for k, i := range idx {
			if ps[i].rows < 0 {
				f = k
				break
			}
		}
	}
	want := make([]int, len(idx))
	for k, i := range idx {
		want[k] = 2 + max(1, ps[i].rows)
	}
	folded := make([]bool, len(idx))
	for k, i := range idx {
		folded[k] = ps[i].fold
	}
	total := func() int {
		t := 0
		for k := range idx {
			if folded[k] {
				t++
			} else {
				t += want[k]
			}
		}
		return t
	}
	// fold the panels farthest from the focus first
	for d := len(idx); total() > col.H && d > 0; d-- {
		for _, k := range []int{f - d, f + d} {
			if k >= 0 && k < len(idx) && total() > col.H {
				folded[k] = true
			}
		}
	}
	h := make([]int, len(idx))
	for k := range idx {
		h[k] = want[k]
		if folded[k] {
			h[k] = 1
		}
	}
	// spare rows go to a list (a panel that stretches), else stay empty
	// under the panels as on the web page; too few rows come off the focus
	grow := -1
	if total() > col.H {
		grow = f
		if folded[f] {
			grow = -1
		}
	} else {
		for k, i := range idx {
			if !folded[k] && ps[i].rows < 0 {
				grow = k
				break
			}
		}
	}
	if grow >= 0 {
		h[grow] = max(3, h[grow]+col.H-total())
	}
	y := col.Y
	for k, i := range idx {
		if y >= col.Y+col.H {
			break
		}
		hh := min(h[k], col.Y+col.H-y)
		p := ps[i]
		if folded[k] || hh < 3 {
			m.foldedHeader(s, Rect{col.X, y, col.W, 1}, p)
			y++
			continue
		}
		in := m.box(s, Rect{col.X, y, col.W, hh}, p.name, i == focus)
		if in.W > 20 { // a column of air inside the frame, as the web's cards have
			in.X, in.W = in.X+1, in.W-2
		}
		if in.W > 0 && in.H > 0 && p.draw != nil {
			p.draw(s.Sub(in))
		}
		y += hh
	}
}

// foldedHeader draws a folded panel as one line: "▸ Name · summary ───".
func (m *Model) foldedHeader(s *Screen, r Rect, p panel) {
	pal := m.palette()
	mark, line := "▸ ", '─'
	if !m.U() {
		mark, line = "> ", '-'
	}
	x := s.Write(r.X, r.Y, mark, pal.frame)
	x = s.Write(x, r.Y, Cut(p.name, max(0, r.X+r.W-x)), pal.title)
	if p.summary != "" && r.X+r.W-x > 4 {
		x = s.Write(x, r.Y, Cut(" · "+p.summary, r.X+r.W-x-1), pal.dim)
	}
	if r.X+r.W-x > 1 {
		x = s.Write(x, r.Y, " ", pal.frame)
		s.Fill(x, r.Y, r.X+r.W-x, line, pal.frame)
	}
}

// window is the first row of a list of n rows shown h at a time so that
// sel stays in view.
func window(sel, n, h int) int {
	if h <= 0 || n <= h {
		return 0
	}
	return max(0, min(sel-h/2, n-h))
}
