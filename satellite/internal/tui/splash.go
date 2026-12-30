package tui

import (
	"strconv"
	"time"
)

// The splash: an instrument panel powering up, built from the clock's own
// face (the seven-segment digits with the teaser, the LED glyphs). Under
// 1.5 s, any key skips it, -no-intro and reduced motion leave it out.
//
//	0 - 450 ms   the boxes' frames draw in, all at once, each from its corner
//	450 - 1000  the titles and the header appear letter by letter, the LEDs
//	            light one after the other, the tab bar comes up
//	1000 - 1400 the link line types in: Home Assistant, Wi-Fi, the time

const splashTotal = 1400 * time.Millisecond

// startSplash begins the splash and the teaser on the digits (once the
// first status is in).
func (m *Model) startSplash(at time.Time) {
	if m.Intro && m.Motion {
		board := ""
		if m.Status != nil {
			board = m.Status.Board
		}
		m.SplashAt = at
		m.teaser = NewTeaser(at, board)
	}
	m.Intro = false
}

// splashDone: the splash is over or was skipped.
func (m *Model) splashDone() bool {
	if m.SplashAt.IsZero() {
		return true
	}
	if m.Now.Sub(m.SplashAt) >= splashTotal {
		m.SplashAt = time.Time{}
		return true
	}
	return false
}

// perimeter lists a box's frame cells in drawing order: from the top-left
// corner along the top, down the right side, back along the bottom, up the
// left side.
func perimeter(r Rect) [][2]int {
	var out [][2]int
	for x := r.X; x < r.X+r.W; x++ {
		out = append(out, [2]int{x, r.Y})
	}
	for y := r.Y + 1; y < r.Y+r.H; y++ {
		out = append(out, [2]int{r.X + r.W - 1, y})
	}
	for x := r.X + r.W - 2; x >= r.X; x-- {
		out = append(out, [2]int{x, r.Y + r.H - 1})
	}
	for y := r.Y + r.H - 2; y > r.Y; y-- {
		out = append(out, [2]int{r.X, y})
	}
	return out
}

var frameRunes = [][2]rune{{'╭', '╮'}, {'╰', '╯'}, {'─', '+'}, {'│', '|'}}

// drawSplash paints the Home boxes powering up; the teaser plays on the
// digits meanwhile.
func (m *Model) drawSplash(s *Screen) {
	t := m.Now.Sub(m.SplashAt)
	p := m.palette()
	// the clock's digits are there from the start: the face is the machine
	boxes := m.homeLayout(s.W, s.H)
	for _, b := range boxes {
		frac := min(1, float64(t)/float64(450*time.Millisecond))
		per := perimeter(b.r)
		n := int(frac * float64(len(per)))
		fa := p.focus
		if !b.focus {
			fa = p.frame
		}
		u := 0
		if !m.U() {
			u = 1
		}
		for i, c := range per[:n] {
			var ch rune
			switch {
			case i == 0:
				ch = frameRunes[0][u]
			case i == b.r.W-1:
				ch = frameRunes[0][1-u]
			case i == b.r.W+b.r.H-2:
				ch = frameRunes[1][u]
			case i == len(per)-1:
				ch = frameRunes[1][1-u]
			case i < b.r.W-1 || i >= b.r.W+b.r.H-2 && i < 2*b.r.W+b.r.H-3:
				ch = frameRunes[2][u]
			default:
				ch = frameRunes[3][u]
			}
			s.Set(c[0], c[1], ch, fa)
		}
		// the frames complete: the titles type in, then the contents
		if frac < 1 {
			continue
		}
		if t < 1000*time.Millisecond {
			in := b.r.Inner()
			title := b.name
			k := runeLen(title) * int(min(1, float64(t-450*time.Millisecond)/float64(550*time.Millisecond)))
			if in.W > 0 && in.H > 0 {
				s.Write(in.X, b.r.Y, " "+Cut(title, max(0, int(k)))+" ", p.title)
			}
			continue
		}
		in := m.box(s, b.r, b.name, b.focus)
		if in.W > 0 && in.H > 0 {
			b.draw(m, s.Sub(in))
		}
	}
	if t < 700*time.Millisecond {
		return
	}
	// the header: the clock's name and address, typed in
	k := int(float64(runeLen(m.Name()+" · "+m.Host)) * min(1, float64(t-700*time.Millisecond)/float64(300*time.Millisecond)))
	name := m.Name() + " · " + m.Host
	s.Write(1, 0, Cut(name, max(0, k)), p.title)
	// the tab bar appears at 900 ms
	if t >= 900*time.Millisecond {
		m.drawTabBar(s, 1)
	}
	// the link line types in at the end
	if t < 1000*time.Millisecond {
		return
	}
	st := m.Status
	link := "link: "
	if st != nil && st.HaConnected {
		link += "Home Assistant ok   "
	} else {
		link += "Home Assistant --   "
	}
	if st != nil && st.WifiDbm != nil {
		link += "Wi-Fi " + strconv.Itoa(*st.WifiDbm) + " dBm   "
	} else {
		link += "Wi-Fi --   "
	}
	link += m.Clock().Format("15:04:05")
	n := int(float64(runeLen(link)) * min(1, float64(t-1000*time.Millisecond)/float64(400*time.Millisecond)))
	x := s.Write(1, s.H-1, "» "+Cut(link, max(0, n)), C(CAcc)|Bold)
	s.Fill(x, s.H-1, max(0, s.W-x), ' ', 0)
}
