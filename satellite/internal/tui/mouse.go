package tui

import (
	"strings"
	"time"
)

// Mouse (SGR): a click on the tab bar switches tabs, a click on a row
// chooses it (a switch or a tab is activated at once), the wheel is Up and
// Down. The rows' places are recorded as the panels draw them (m.hits).

// Click handles a mouse event at cell (x, y); w and h are the screen's.
func (m *Model) Click(e Event, w, h int) {
	if m.View == ViewLogin || m.Dlg != nil {
		return
	}
	if !m.SplashAt.IsZero() {
		m.SplashAt = time.Time{}
		return
	}
	if e.Wheel != 0 {
		k := KeyUp
		if e.Wheel < 0 {
			k = KeyDown
		}
		m.Key(Event{Kind: k})
		return
	}
	if e.Button == 3 { // the release of a press already handled
		return
	}
	if m.Drop != nil { // an option, else outside: the list closes
		for k := len(m.hits) - 1; k >= 0; k-- {
			if r := m.hits[k].r; e.X >= r.X && e.X < r.X+r.W && e.Y == r.Y {
				m.hits[k].fn(m)
				return
			}
		}
		m.Drop = nil
		return
	}
	switch m.View {
	case ViewPicker, ViewHelp, ViewPalette:
		m.Key(Event{Kind: KeyEsc})
		return
	}
	if e.Y == 1 { // the tab bar: the tab under the cell
		x := 0
		for i, name := range tabNames {
			label := " " + string(rune('1'+i)) + " " + name + " "
			if i == m.tabOfView() {
				label = "[" + strings.Trim(label, " ") + "]"
			}
			if e.X >= x && e.X < x+runeLen(label) {
				m.openTab(i)
				return
			}
			x += runeLen(label)
		}
		return
	}
	if e.Y == h-1 { // the key bar: nothing to press there yet
		return
	}
	// a row of the view's list: inner row = y - 3 (header, tab bar, frame)
	row := e.Y - 3
	if row < 0 {
		return
	}
	// a row a panel drew as clickable (panels.go); the last drawn wins
	for k := len(m.hits) - 1; k >= 0; k-- {
		if r := m.hits[k].r; e.X >= r.X && e.X < r.X+r.W && e.Y == r.Y {
			m.hits[k].fn(m)
			return
		}
	}
	if m.View == ViewDash && e.Y >= 2 && e.Y < 8 && e.X > w/2 {
		// the Assistant box's volume row opens the controls on the volume
		m.openTab(1)
		m.Ctl.Sel = 0
	}
}
