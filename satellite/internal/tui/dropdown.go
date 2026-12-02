package tui

// A dropdown: Enter on a field with several options opens its list over
// the screen, the current one marked, like the web page's select. Up/Down
// (j/k, Home/End) choose, Enter (or Space) picks, Esc keeps the old value;
// a click on an option picks it.
//
//	╭─ Sound ──────────────────╮
//	│   Same as timers         │
//	│ > Gentle beeps        ✓  │
//	│   Chime                  │
//	╰──────────────────────────╯

type Dropdown struct {
	Title string
	Opts  []string
	Cur   int // the value now (marked); -1: none
	Sel   int
	Pick  func(m *Model, i int)
	// Preview plays option i on the clock (p); nil: the options are not sounds
	Preview func(m *Model, i int)
}

// dropdown opens a list; sel starts on the current value.
func (m *Model) dropdown(title string, opts []string, cur int, pick func(m *Model, i int)) {
	if len(opts) == 0 {
		return
	}
	m.Drop = &Dropdown{Title: title, Opts: opts, Cur: cur, Sel: max(0, min(cur, len(opts)-1)), Pick: pick}
}

// keyDropdown handles a key while a dropdown is open.
func (m *Model) keyDropdown(e Event) {
	d := m.Drop
	switch e.Kind {
	case KeyUp:
		d.Sel = max(0, d.Sel-1)
	case KeyDown:
		d.Sel = min(len(d.Opts)-1, d.Sel+1)
	case KeyHome, KeyPgUp:
		d.Sel = 0
	case KeyEnd, KeyPgDn:
		d.Sel = len(d.Opts) - 1
	case KeyEnter:
		m.Drop = nil
		d.Pick(m, d.Sel)
	case KeyEsc, KeyLeft:
		m.Drop = nil
	case KeyRune:
		switch e.R {
		case 'k':
			d.Sel = max(0, d.Sel-1)
		case 'j':
			d.Sel = min(len(d.Opts)-1, d.Sel+1)
		case ' ':
			m.Drop = nil
			d.Pick(m, d.Sel)
		case 'q':
			m.Drop = nil
		case 'p':
			if d.Preview != nil {
				d.Preview(m, d.Sel)
			}
		}
	}
}

// drawDropdown paints the open list centred; a long one scrolls with the
// choice.
func (m *Model) drawDropdown(s *Screen) {
	d := m.Drop
	if d == nil {
		return
	}
	p := m.palette()
	w := runeLen(d.Title) + 8
	for _, o := range d.Opts {
		w = max(w, runeLen(o)+8)
	}
	w = min(w, s.W-2)
	h := min(len(d.Opts)+2, s.H-2)
	x, y := (s.W-w)/2, max(1, (s.H-h)/2)
	if w < 8 || h < 3 {
		return
	}
	// the band it covers is cleared: text peeking beside a frame reads as broken
	for yy := y; yy < y+h; yy++ {
		s.Fill(x, yy, w, ' ', 0)
	}
	in := m.box(s, Rect{x, y, w, h}, d.Title, true)
	first := window(d.Sel, len(d.Opts), in.H)
	mark := "✓"
	if !m.U() {
		mark = "*"
	}
	for r := 0; r < in.H && first+r < len(d.Opts); r++ {
		i := first + r
		a, lead := Attr(0), "  "
		if i == d.Sel {
			a, lead = p.sel, "> "
		}
		line := lead + Cut(d.Opts[i], in.W-5)
		s.Write(in.X, in.Y+r, Pad(line, in.W-2), a)
		if i == d.Cur {
			s.Write(in.X+in.W-2, in.Y+r, mark, p.val)
		}
		ii := i
		m.hits = append(m.hits, hit{Rect{in.X, in.Y + r, in.W, 1}, func(m *Model) {
			if dd := m.Drop; dd != nil {
				m.Drop = nil
				dd.Pick(m, ii)
			}
		}})
	}
}
