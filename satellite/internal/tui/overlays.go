package tui

import (
	"strings"
	"time"
)

// Overlays over the dashboard: the clock picker and the key help, in an
// ASCII frame. Key handling for every view lives here too (the login view
// has its own): a key only changes the model and leaves the doing to the
// app through Act.

// Key handles a key for the current view. Keys only change the model; the
// doing is left to the app through Act.
func (m *Model) Key(e Event) {
	m.Act = actNone
	if !m.SplashAt.IsZero() { // any key skips the splash
		m.SplashAt = time.Time{}
		return
	}
	if m.Dlg != nil {
		m.keyDialog(e)
		return
	}
	if m.Drop != nil {
		m.keyDropdown(e)
		return
	}
	if e.Kind == KeyEsc && m.Err != "" && !m.ErrUntil.IsZero() {
		m.dismissError()
	}
	switch m.View {
	case ViewLogin:
		if e.Kind == KeyRune && e.R == 'q' && !m.Login.Typing {
			m.Quit = true
			return
		}
		m.Act = m.Login.Key(e)
		return
	case ViewAlarmEdit:
		if e.Kind == KeyRune && e.R == 'q' && !m.Alm.Edit.typing {
			m.Quit = true
			return
		}
		m.keyAlarmEdit(e)
		return
	case ViewPalette:
		m.keyPalette(e)
		return
	case ViewPicker:
		switch e.Kind {
		case KeyUp:
			m.Pick--
		case KeyDown:
			m.Pick++
		case KeyRune:
			switch e.R {
			case 'k':
				m.Pick--
			case 'j':
				m.Pick++
			case 'q':
				m.Quit = true
			case '?':
				m.openOverlay(ViewHelp)
			}
		case KeyHome:
			m.Pick = 0
		case KeyEnd:
			m.Pick = len(m.Clocks) - 1
		case KeyEnter:
			m.closeOverlay()
			if m.Pick > 0 && m.Pick < len(m.Clocks) {
				m.Act = actSwitchClock
			}
		case KeyEsc, KeyBacktab:
			m.closeOverlay()
		}
		if len(m.Clocks) > 0 {
			m.Pick = (m.Pick + len(m.Clocks)) % len(m.Clocks)
		}
		return
	case ViewHelp: // any key closes it, back to where it was opened
		if e.Kind == KeyRune && e.R == 'q' {
			m.Quit = true
		}
		m.closeOverlay()
		return
	case ViewSettings:
		if m.Set.Typing || m.Set.Editing { // a typed digit is text or a value, not a tab
			m.keySettings(e)
			return
		}
	case ViewSystem:
		if m.Sys.Typing {
			m.keySystem(e)
			return
		}
	case ViewPlayer:
		if m.Play.Typing { // the song filter: digits and q are text
			m.keyPlayer(e)
			return
		}
	case ViewControls:
		if m.Ctl.Typing { // typed digits and q are text
			m.keyControls(e)
			return
		}
	}

	// the tabbed views: tabs, Esc back, the global keys, then the view's own
	switch e.Kind {
	case KeyTab:
		m.nextTab(1)
		return
	case KeyBacktab:
		m.nextTab(-1)
		return
	case KeyRune:
		switch e.R {
		case 'q':
			m.Quit = true
			return
		case '?':
			m.openOverlay(ViewHelp)
			return
		case ':':
			m.Cmd = PaletteUI{}
			m.openOverlay(ViewPalette)
			return
		case 'c':
			if m.View == ViewDash && len(m.Clocks) > 1 {
				m.Pick = 0
				m.openOverlay(ViewPicker)
				return
			}
		case 'f':
			if m.View == ViewDash { // the clock card: the clock's own display, or the time drawn here
				m.FaceMode = (m.FaceMode + 1) % 3
				if m.FaceMode == FacePicture && !m.Pictures { // the terminal shows no pictures
					m.FaceMode = FaceTime
				}
				m.Note, m.NoteUntil = []string{"Clock card: the clock's display", "Clock card: the clock's display as a picture", "Clock card: the time"}[m.FaceMode], m.Now.Add(3*time.Second)
				return
			}
		case 'r':
			if m.View == ViewDash || m.View == ViewControls || m.View == ViewPlayer {
				m.Act = actRefresh
				return
			}
		case '1', '2', '3', '4', '5', '6':
			m.openTab(int(e.R - '1')) // the tab bar's numbers, everywhere
			return
		}
	case KeyCtrl:
		switch e.R {
		case 'c':
			m.Quit = true
			return
		case 'l':
			m.Act = actRedraw
			return
		}
	}
	// Esc closes the innermost thing a view has open (an edit, a pane, a
	// page) and does nothing on a tab's top level; arrows never switch tabs
	switch m.View {
	case ViewControls:
		m.keyControls(e)
	case ViewAlarms:
		m.keyAlarms(e)
	case ViewPlayer:
		m.keyPlayer(e)
	case ViewSettings:
		m.keySettings(e)
	case ViewSystem:
		m.keySystem(e)
	}
}

// isOverlay: help, the clock picker and the palette are drawn over another
// view and return to it.
func isOverlay(v View) bool { return v == ViewHelp || v == ViewPicker || v == ViewPalette }

// openOverlay shows an overlay over the view shown now.
func (m *Model) openOverlay(v View) {
	if !isOverlay(m.View) {
		m.Back = m.View
	}
	m.View = v
}

// closeOverlay goes back to the view the overlay was opened over.
func (m *Model) closeOverlay() {
	m.View = m.Back
	if isOverlay(m.View) {
		m.View = ViewDash
	}
}

// baseView is the view on screen under any overlay.
func (m *Model) baseView() View {
	if isOverlay(m.View) {
		return m.Back
	}
	return m.View
}

// openTab shows a tab and starts what it needs.
func (m *Model) openTab(i int) {
	i = max(0, min(len(tabNames)-1, i))
	m.View = viewOfTab(i)
	switch m.View {
	case ViewControls:
		m.Act, m.ActName = actSleep, "load"
	case ViewPlayer: // every time: a stick plugged in or a socket switched since
		m.Act = actLoadPlayer
	case ViewSettings:
		if m.CfgMap == nil {
			m.Act = actRefresh
		} else if m.WxEntities == nil {
			m.Act = actWxEntities // the weather entity's list
		}
	case ViewSystem: // the menu, the page it was on beside it
		m.Sys.Page, m.Sys.In, m.Sys.Sel = max(sysLogs, m.Sys.Page), false, 0
		m.sysLoad()
	}
}

// nextTab goes to the neighbour of the tab shown (wrapping round).
func (m *Model) nextTab(d int) { m.openTab((m.tabOfView() + d + len(tabNames)) % len(tabNames)) }

// list draws lines in a centred box with a title; line sel is marked (sel <
// 0: none), hints go under the frame. notes (nil, or "" per line: none) is
// small print at the right of its line, dim, one column wide as the longest.
// The band of rows the box takes is cleared whole first: text peeking out
// beside a frame reads as a broken screen. On a screen too small for the
// frame the lines are written plainly from the top, their notes after them.
func (m *Model) list(s *Screen, title string, lines, notes []string, sel int, hints string) {
	p := m.palette()
	noteW := 0
	for i, n := range notes {
		if i < len(lines) {
			noteW = max(noteW, runeLen(n))
		}
	}
	w := runeLen(title) + 6
	for i, l := range lines {
		w = max(w, runeLen(l)+6+runeLen(noteOf(notes, i, noteW)))
	}
	if s.W < w+2 || s.H < len(lines)+4 {
		blank := strings.Repeat(" ", s.W)
		for r := 0; r < s.H-2; r++ {
			s.Write(0, r, blank, 0)
		}
		for i, l := range lines {
			if i >= s.H-2 {
				break
			}
			s.Write(0, i, Cut(l+noteOf(notes, i, noteW), s.W), 0)
		}
		return
	}
	w += 2
	x := (s.W - w) / 2
	y := (s.H - len(lines) - 3) / 2
	blank := strings.Repeat(" ", s.W)
	for r := y; r <= y+len(lines)+3 && r < s.H-1; r++ {
		s.Write(0, r, blank, 0)
	}
	in := m.box(s, Rect{x, y, w, len(lines) + 2}, title, true)
	for i, l := range lines {
		mark, a := "  ", Attr(0)
		if i == sel {
			mark, a = "> ", p.sel
		}
		s.Write(in.X, in.Y+i, mark, a)
		n := noteOf(notes, i, noteW)
		s.Write(in.X+2, in.Y+i, Pad(Cut(l, in.W-4-runeLen(n)), in.W-4-runeLen(n)), a)
		s.Write(in.X+2+in.W-4-runeLen(n), in.Y+i, n, a|p.dim)
	}
	s.Write(x, y+len(lines)+3, Pad(Cut(hints, w), w), p.dim)
}

// noteOf is line i's note as the frame shows it: a space, then the note cut
// and padded to noteW (so the notes form one column); "" without one.
func noteOf(notes []string, i, noteW int) string {
	if i >= len(notes) || notes[i] == "" {
		return ""
	}
	return " " + Pad(Cut(notes[i], noteW), noteW)
}

// drawPicker: the clocks of /api/clocks in a frame over the dashboard, each
// as "<label or name> · Clock|Echo Dot" with its version as small print.
func (m *Model) drawPicker(s *Screen) {
	lines, notes := make([]string, len(m.Clocks)), make([]string, len(m.Clocks))
	for i, c := range m.Clocks {
		kind := " · " + c.KindName()
		switch {
		case c.Self:
			lines[i] = "This clock" + kind
			if c.Label != "" {
				lines[i] = "This clock · " + c.Label + kind
			}
		case !c.Online:
			lines[i] = c.Shown() + " · offline" + kind
		default:
			lines[i] = c.Shown() + kind
		}
		notes[i] = c.Version
	}
	m.list(s, "Clocks", lines, notes, m.Pick, "Enter switch   Esc close")
}

// drawHelp: the key bar of the view the help was opened from, with the
// commands on top.
func (m *Model) drawHelp(s *Screen) {
	var lines []string
	v := m.View
	m.View = m.Back // the keys of the view it was opened over
	bs := m.bindings()
	m.View = v
	for _, b := range bs {
		lines = append(lines, Pad(b.Key, 14)+b.Label)
	}
	lines = append(lines, Pad(":", 14)+"command palette (views, settings, actions)")
	lines = append(lines, Pad("/  c", 14)+"search in lists, the clocks on the network")
	m.list(s, "Keys", lines, nil, -1, "any key closes")
}

// drawPalette: the command palette over the dashboard.
func (m *Model) drawPalette(s *Screen) {
	cs := m.paletteMatches()
	lines := []string{":" + m.Cmd.Text + "_"}
	for i, c := range cs {
		if i >= 12 {
			lines = append(lines, "…")
			break
		}
		lines = append(lines, "  "+c.Label)
	}
	sel := m.Cmd.Sel + 1
	if m.Cmd.Sel >= len(cs) {
		sel = -1
	}
	m.list(s, "Command", lines, nil, sel, "Enter run   Esc close")
}

// Dialog is a question with OK and Cancel (mc style): the focused button
// in reverse; y and n answer too.
type Dialog struct {
	Text string
	OnOK func(m *Model)
	Sel  int // 0 OK, 1 Cancel
}

// ask shows a dialog; ok runs on OK or y.
func (m *Model) ask(text string, ok func(m *Model)) {
	m.Dlg = &Dialog{Text: text, OnOK: ok, Sel: 1} // Cancel first: nothing happens by accident
}

// keyDialog handles a key while a dialog is up; it reports that the key was
// consumed.
func (m *Model) keyDialog(e Event) {
	d := m.Dlg
	switch e.Kind {
	case KeyLeft:
		d.Sel = 0
	case KeyRight:
		d.Sel = 1
	case KeyTab:
		d.Sel = 1 - d.Sel
	case KeyEnter:
		if d.Sel == 0 {
			m.Dlg = nil
			d.OnOK(m)
		} else {
			m.Dlg = nil
		}
	case KeyEsc:
		m.Dlg = nil
	case KeyRune:
		switch e.R {
		case 'y':
			m.Dlg = nil
			d.OnOK(m)
		case 'n', 'q':
			m.Dlg = nil
		case 'h':
			d.Sel = 0
		case 'l':
			d.Sel = 1
		}
	}
}

// drawDialog paints the question centred.
func (m *Model) drawDialog(s *Screen) {
	p := m.palette()
	d := m.Dlg
	if d == nil {
		return
	}
	// as wide as the text, at most 70 columns or the screen; longer text wraps
	w := min(max(runeLen(d.Text)+6, 30), 70, s.W-2)
	lines := wrap(d.Text, w-6)
	h := len(lines) + 4
	x, y := (s.W-w)/2, (s.H-h)/2
	if w < 20 || y < 1 || y+h > s.H-1 { // a tiny terminal: one line above the key bar
		s.Write(0, s.H-2, Cut(d.Text+"  (y/n)", s.W), p.val)
		return
	}
	for r := y; r < y+h; r++ { // nothing from the screen under it shows through
		s.Fill(x, r, w, ' ', 0)
	}
	in := m.box(s, Rect{x, y, w, h}, "Confirm", true)
	for i, l := range lines {
		s.Write(in.X+1, in.Y+i, l, p.val)
	}
	ok := " [ OK ] "
	cancel := " [ Cancel ] "
	oa, ca := Attr(0), Attr(0)
	if d.Sel == 0 {
		oa = p.sel
	} else {
		ca = p.sel
	}
	bx := in.X + max(0, (in.W-runeLen(ok+cancel))/2)
	s.Write(bx, in.Y+len(lines)+1, ok, oa)
	s.Write(bx+runeLen(ok), in.Y+len(lines)+1, cancel, ca)
}

// Toast is a short message in a corner: results leave after a few seconds,
// errors stay until dismissed (Esc, or the next thing that works).
type Toast struct {
	Text  string
	Bad   bool
	Until time.Time
}

// drawToasts paints the toasts under the tab bar at the right: the model's
// error (a bad toast) and its note (a good one).
func (m *Model) drawToasts(s *Screen) {
	p := m.palette()
	var ts []Toast
	if m.Err != "" {
		if m.ErrUntil.IsZero() || m.Now.Before(m.ErrUntil) {
			ts = append(ts, Toast{Text: m.Err, Bad: true})
		} else {
			m.Err, m.ErrUntil = "", time.Time{}
		}
	}
	if m.Note != "" {
		if m.Now.Before(m.NoteUntil) {
			ts = append(ts, Toast{Text: m.Note})
		} else {
			m.Note = ""
		}
	}
	for i, t := range ts {
		w := min(s.W-2, runeLen(t.Text)+6)
		x, y := s.W-w-1, 2+i*3
		if x < 1 || y+3 > s.H-2 {
			break
		}
		fa := C(COk) | Bold
		title := " ok "
		if t.Bad {
			fa, title = C(CBad)|Bold, " error "
		}
		in := m.box(s, Rect{x, y, w, 3}, "", false)
		s.Write(in.X, in.Y-1, Cut(title, in.W), fa)
		s.Write(in.X, in.Y, Cut(t.Text, in.W), p.val)
	}
}
