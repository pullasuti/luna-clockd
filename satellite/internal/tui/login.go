package tui

import "strconv"

// The login view: the button login (a code on the clock's display, a long
// press of the action button approves it) and, when the clock has a
// password, typing that instead. It fills the screen until the clock lets
// us in; the app runs the waits and updates this state from its goroutines.

// Login is the login view's state.
type Login struct {
	Host    string // the clock's host:port
	Running bool   // a button login waits for the clock
	Code    string
	Left    int
	Pw      bool   // the clock has a password: typing is offered
	Typing  bool   // the typed text is a password
	Text    string // typed; shown as stars
	Info    string // "The login was denied", an error
	Err     bool   // Info is bad news
}

// Key handles a key on the login view; it returns the act for the app.
func (l *Login) Key(k Event) int {
	switch k.Kind {
	case KeyRune:
		if k.R == 'q' && l.Text == "" {
			return actNone // q quits (the app does that)
		}
		l.Text += string(k.R)
		l.Typing = true
		l.Info = ""
	case KeyBackspace:
		if r := []rune(l.Text); len(r) > 0 {
			l.Text = string(r[:len(r)-1])
		}
		l.Info = ""
	case KeyEnter:
		if l.Running {
			return actNone
		}
		if l.Typing && l.Text != "" {
			return actPasswordLogin
		}
		return actStartLogin
	case KeyEsc:
		if l.Running {
			return actCancelLogin
		}
		if l.Text != "" {
			l.Text, l.Typing, l.Info = "", false, ""
			return actNone
		}
	}
	return actNone
}

// drawLogin paints the login view.
func (m *Model) drawLogin(s *Screen) {
	p := m.palette()
	W, H := s.W, s.H
	l := &m.Login
	y := H/2 - 5
	if y < 1 {
		y = 1
	}
	x := 2
	if W >= 60 {
		x = W/2 - 30
	}
	cw := W - x - 2
	s.Write(x, y, Cut("Log in to "+l.Host, cw), p.val)
	y++
	if l.Running {
		y++
		if cw >= 20 {
			s.Write(x, y, Cut("Code "+l.Code+" is on the clock's display.", cw), p.lit)
			s.Write(x, y+1, Cut("Hold its action button (long press) to approve.", cw), 0)
		} else {
			s.Write(x, y, "Code "+l.Code, p.lit)
		}
		y += 2
		left := strconv.Itoa(l.Left) + " s left"
		if m.Motion {
			left = spinner[m.Now.UnixMilli()/150%4] + "  " + left
		}
		s.Write(x, y, Cut(left, cw), p.dim)
	} else {
		y++
		s.Write(x, y, Cut("Enter  ask for a code (approve it on the clock)", cw), 0)
		if l.Pw {
			y++
			s.Write(x, y, Cut("or type the web UI password and press Enter:", cw), 0)
			y++
			s.Write(x, y, Cut("  "+stars(len([]rune(l.Text))), cw-2), p.lit)
		}
	}
	if l.Info != "" {
		y += 2
		a := Attr(0)
		if l.Err {
			a = p.err
		}
		s.Write(x, y, Cut(l.Info, cw), a)
	}
	m.drawStatusLine(s, p, true)
}

func stars(n int) string {
	out := make([]byte, n)
	for i := range out {
		out[i] = '*'
	}
	return string(out)
}
