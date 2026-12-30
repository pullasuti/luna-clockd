package tui

import (
	"slices"

	"strconv"
	"strings"
	"time"
)

// The controls view (key 2): what the web UI has on its status page for
// every day, as one list. A slider changes on screen at once and is sent
// once the user stops changing it (debounce: never a save per keypress, the
// same rule as the web UI); switches and buttons go at once.

type ctlKind int

const (
	ctlSlider ctlKind = iota
	ctlSwitch
	ctlButton
	ctlChoice // Enter opens a dropdown (choices, pick)
	ctlText   // Enter asks for a line of text (prompt), Enter again sends it (submit)
)

// debounce: how long after the last change a slider is sent.
const debounce = 600 * time.Millisecond

// pend is a change waiting for its debounce.
type pend struct {
	name  string
	value float64
	cfg   bool // a settings change (the app posts it) rather than an action
	due   time.Time
}

type control struct {
	name      string // the action
	label     string
	kind      ctlKind
	min, max  float64
	step      float64
	get       func(m *Model) float64
	available func(m *Model) bool
	text      func(m *Model, v float64) string
	choices   func(m *Model) (labels []string, cur int) // ctlChoice
	pick      func(m *Model, i int)                     // ctlChoice
	prompt    string                                    // ctlText
	submit    func(m *Model, text string)               // ctlText
}

// Controls is the view's state: the chosen row and what the user changed
// here and the clock has not confirmed yet (so a poll with the old value
// does not pull the slider back).
type Controls struct {
	Sel     int
	Editing bool // a slider is being changed: Left/Right change it, Enter/Esc end
	Typing  bool // a ctlText control's line: Text
	Text    string
	Local   map[string]float64
	local   time.Time // when the last local change was made
}

func onOff(v float64) string {
	if v != 0 {
		return "on"
	}
	return "off"
}

func volumeCtl(m *Model) float64     { return m.ctlValue("volume", m.Status.Volume) }
func nightLightCtl(m *Model) float64 { return m.ctlValue("night_light", m.Status.NightLight) }

// ctlValue is the user's own change while it is fresh (by the model's clock,
// so a test with a fixed time sees the same), else the clock's.
func (m *Model) ctlValue(name string, fromClock float64) float64 {
	if v, ok := m.Ctl.Local[name]; ok && m.Now.Sub(m.Ctl.local) < 8*time.Second {
		return v
	}
	delete(m.Ctl.Local, name)
	return fromClock
}

// controlsConfirmed: a new status arrived; drop the local changes it shows.
func (m *Model) controlsConfirmed() {
	if m.Status == nil || len(m.Ctl.Local) == 0 {
		return
	}
	if v, ok := m.Ctl.Local["volume"]; ok && m.Status.Volume == v {
		delete(m.Ctl.Local, "volume")
	}
	if v, ok := m.Ctl.Local["night_light"]; ok && m.Status.NightLight == v {
		delete(m.Ctl.Local, "night_light")
	}
	if m.Now.Sub(m.Ctl.local) >= 8*time.Second { // the clock did not take it
		m.Ctl.Local = map[string]float64{}
	}
}

// queue remembers a change for its debounce.
func (m *Model) queue(name string, value float64) {
	m.Pending = &pend{name: name, value: value, due: m.Now.Add(debounce)}
	if m.Ctl.Local == nil {
		m.Ctl.Local = map[string]float64{}
	}
	m.Ctl.Local[name], m.Ctl.local = value, m.Now
}

// fire sends a change at once.
func (m *Model) fire(name string, value float64) {
	m.Pending = nil
	m.Act, m.ActName, m.ActValue = actAction, name, value
}

func (m *Model) controls() []control {
	return []control{
		{name: "volume", label: "Volume", kind: ctlSlider, min: 0, max: 1, step: 0.05, get: volumeCtl,
			text: func(_ *Model, v float64) string { return strconv.Itoa(pct(v)) + "%" }},
		{name: "mute", label: "Mute microphone", kind: ctlSwitch,
			get: func(m *Model) float64 { return float64(boolInt(m.Status.MicMutedSoft)) },
			text: func(m *Model, v float64) string {
				if m.Status.MicMutedSwitch {
					return onOff(v) + " (the switch on the back mutes it too)"
				}
				return onOff(v)
			}},
		{name: "chime", label: "Test sound", kind: ctlButton,
			text: func(*Model, float64) string { return "the hourly chime, at its volume" }},
		{name: "alarm_preview", label: "Play timer sound", kind: ctlButton,
			text: func(*Model, float64) string { return "a few seconds of it" }},
		{name: "stop_playing", label: "Stop playing", kind: ctlButton,
			available: func(m *Model) bool { return m.playingText() != "" },
			text:      func(m *Model, _ float64) string { return m.playingText() }},
		{name: "sleep_sound", label: "Sleep sound", kind: ctlChoice,
			available: func(m *Model) bool { return m.Sleep != nil && len(m.Sleep.Sounds) > 0 },
			text:      func(m *Model, _ float64) string { l, i := sleepSounds(m); return l[i] },
			choices:   sleepSounds,
			pick: func(m *Model, i int) {
				id := ""
				if i > 0 {
					id = m.Sleep.Sounds[i-1].ID
				}
				m.Act, m.ActName = actSleep, "sound:"+id
			}},
		{name: "sleep_timer", label: "Sleep timer", kind: ctlChoice,
			available: func(m *Model) bool { return m.Sleep != nil && len(m.Sleep.Sounds) > 0 },
			text:      sleepTimerText,
			choices:   sleepTimers,
			pick: func(m *Model, i int) {
				n := 0
				if i > 0 {
					n = m.Sleep.TimerChoices[i-1]
				}
				m.Act, m.ActName = actSleep, "timer:"+strconv.Itoa(n)
			}},
		{name: "night_light", label: "Night light", kind: ctlSlider, min: 0, max: 255, step: 13, get: nightLightCtl,
			available: func(m *Model) bool { return !m.without(partNightLight) }, // the Smart Clock with Alexa has none
			text:      func(_ *Model, v float64) string { return strconv.Itoa(int(v/2.55+.5)) + "%" }},
		{name: "dnd", label: "Do not disturb", kind: ctlSwitch,
			get:  func(m *Model) float64 { return float64(boolInt(m.Status.Dnd)) },
			text: func(_ *Model, v float64) string { return onOff(v) + " (by hand until the schedule changes)" }},
		{name: "night_mode", label: "Night mode now", kind: ctlSwitch,
			get:  func(m *Model) float64 { return float64(boolInt(m.Status.NightActive)) },
			text: func(_ *Model, v float64) string { return onOff(v) + " (by hand until the schedule changes)" }},
		{name: "sync_time", label: "Sync time now", kind: ctlButton,
			text: func(m *Model, _ float64) string {
				return "from " + m.Status.TimeSource + ", " + ago(m.Status.LastSyncAge)
			}},
		{name: "set_time", label: "Set from this PC", kind: ctlButton,
			get: func(m *Model) float64 { return float64(m.Now.Unix()) },
			text: func(m *Model, _ float64) string {
				return m.Now.Format("15:04:05") + " (" + m.Now.Format("-07:00") + ")"
			}},
		{name: "set_time_hand", label: "Set by hand…", kind: ctlText, prompt: "Date and time (YYYY-MM-DD HH:MM, this PC's zone " + time.Now().Format("-07:00") + "): ",
			text: func(*Model, float64) string { return "a date and time you type" },
			submit: func(m *Model, t string) {
				at, err := time.ParseInLocation("2006-01-02 15:04", strings.TrimSpace(t), m.Now.Location())
				if err != nil {
					m.Note, m.NoteUntil = "Type it as 2026-12-01 07:30", m.Now.Add(4e9)
					return
				}
				m.fire("set_time", float64(at.Unix()))
			}},
		{name: "message", label: "Message…", kind: ctlText, prompt: "Message (scrolls across the big digits): ",
			text: func(*Model, float64) string { return "scrolls across the face" },
			submit: func(m *Model, t string) {
				if t != "" {
					m.Act, m.ActName = actText, t
				}
			}},
		{name: "clear_text", label: "Clear message", kind: ctlButton,
			text: func(*Model, float64) string { return "" }},
		{name: "face_teaser", label: "Luna teaser", kind: ctlButton,
			text: func(*Model, float64) string { return "the startup animation" }},
	}
}

// keyControls handles a key on the controls view.
func (m *Model) keyControls(e Event) {
	cs := m.controls()
	if m.Ctl.Sel >= len(cs) {
		m.Ctl.Sel = len(cs) - 1
	}
	c := cs[m.Ctl.Sel]
	shown := func(i int) bool { c := cs[i]; return c.available == nil || c.available(m) }
	if m.Ctl.Typing { // a line of text for a ctlText control
		switch e.Kind {
		case KeyRune:
			if e.R >= 0x20 && e.R != 0x7f && len([]rune(m.Ctl.Text)) < 200 {
				m.Ctl.Text += string(e.R)
			}
		case KeyBackspace:
			if r := []rune(m.Ctl.Text); len(r) > 0 {
				m.Ctl.Text = string(r[:len(r)-1])
			}
		case KeyEnter:
			t := strings.TrimSpace(m.Ctl.Text)
			m.Ctl.Typing, m.Ctl.Text = false, ""
			if c.submit != nil {
				c.submit(m, t)
			}
		case KeyEsc:
			m.Ctl.Typing, m.Ctl.Text = false, ""
		}
		return
	}
	if m.Ctl.Editing && c.kind != ctlSlider {
		m.Ctl.Editing = false
	}
	if e.Kind == KeyRune && e.R == ' ' { // Space is Enter: start or end a change, toggle
		e = Event{Kind: KeyEnter}
	}
	switch e.Kind {
	case KeyUp, KeyDown:
		m.Ctl.Editing = false
	}
	switch e.Kind {
	case KeyEsc:
		m.Ctl.Editing = false // and on the top level: nothing (Tab and the digits leave)
	case KeyUp, KeyDown:
		nav := m.ctlNav()
		at := slices.Index(nav, m.Ctl.Sel)
		step := 1
		if e.Kind == KeyUp {
			step = -1
		}
		for j := at + step; j >= 0 && j < len(nav); j += step {
			if shown(nav[j]) {
				m.Ctl.Sel = nav[j]
				break
			}
		}
	case KeyLeft, KeyRight:
		// outside a change: the neighbouring panel (never a value: an
		// arrow pressed to move around never turns the volume up)
		if !m.Ctl.Editing || c.kind != ctlSlider {
			col := 1 // the other column's first control (one column: the next panel's)
			if e.Kind == KeyLeft {
				col = 0
			}
			for i := range cs {
				if ctlPanels[ctlPanelOf(cs[i].name)].col == col && shown(i) && ctlPanelOf(cs[i].name) != ctlPanelOf(c.name) {
					m.Ctl.Sel = i
					return
				}
			}
			return
		}
		dir := -1.0
		if e.Kind == KeyRight {
			dir = 1
		}
		v := c.get(m) + dir*c.step
		v = max(c.min, min(c.max, v))
		m.queue(c.name, v)
	case KeyEnter:
		switch c.kind {
		case ctlSlider:
			m.Ctl.Editing = !m.Ctl.Editing
		case ctlChoice:
			labels, cur := c.choices(m)
			m.dropdown(c.label, labels, cur, c.pick)
		case ctlText:
			m.Ctl.Typing, m.Ctl.Text = true, ""
		case ctlSwitch:
			m.fire(c.name, 1-c.get(m))
		case ctlButton:
			if c.available == nil || c.available(m) {
				var v float64
				if c.get != nil {
					v = c.get(m)
				}
				m.fire(c.name, v)
			}
		}
	case KeyRune:
		switch e.R {
		case 'k':
			m.keyControls(Event{Kind: KeyUp})
		case 'j':
			m.keyControls(Event{Kind: KeyDown})
		case 'h':
			m.keyControls(Event{Kind: KeyLeft})
		case 'l':
			m.keyControls(Event{Kind: KeyRight})
		}
	}
}

// bar is a slider as text: ten cells of # and -.
func bar(v float64, width int) string {
	fill := int(v*float64(width) + 0.5)
	fill = max(0, min(width, fill))
	return "[" + strings.Repeat("#", fill) + strings.Repeat("-", width-fill) + "]"
}

// The Controls tab's panels, as the web UI groups them; controls() lists
// the controls in this order, so Down walks a panel, then the next.
var ctlPanels = []struct {
	name string
	col  int
}{{"Sound", 0}, {"Sleep", 0}, {"Night", 1}, {"Time", 1}, {"Face", 0}}

// ctlOrder: the panels as drawn and walked: down the left column, then the
// right (one column on a narrow screen: the same order), so Down never
// jumps back and forth between the columns.
var ctlOrder = []int{0, 1, 4, 2, 3}

// ctlNav: the controls' indexes in ctlOrder's order.
func (m *Model) ctlNav() []int {
	cs := m.controls()
	var out []int
	for _, k := range ctlOrder {
		for i, c := range cs {
			if ctlPanelOf(c.name) == k {
				out = append(out, i)
			}
		}
	}
	return out
}

// ctlPanelOf: the panel of a control (by its place in controls()).
func ctlPanelOf(name string) int {
	switch name {
	case "sleep_sound", "sleep_timer":
		return 1
	case "night_light", "dnd", "night_mode":
		return 2
	case "sync_time", "set_time", "set_time_hand":
		return 3
	case "message", "clear_text", "face_teaser":
		return 4
	}
	return 0
}

// sleepSounds: Off and the clock's sleep sounds, the playing one chosen.
func sleepSounds(m *Model) ([]string, int) {
	l, cur := []string{"Off"}, 0
	for i, s := range m.Sleep.Sounds {
		l = append(l, s.Name)
		if s.ID == m.Sleep.Sound {
			cur = i + 1
		}
	}
	return l, cur
}

func minutesText(n int) string {
	if n%60 == 0 {
		return strconv.Itoa(n/60) + " h"
	}
	return strconv.Itoa(n) + " min"
}

// sleepTimers: Off and the timer's lengths, the running one chosen.
func sleepTimers(m *Model) ([]string, int) {
	l, cur := []string{"Off"}, 0
	total := 0
	if m.sleepLeft() > 0 {
		total = (m.Sleep.TimerTotal + 30) / 60
	}
	for i, n := range m.Sleep.TimerChoices {
		l = append(l, minutesText(n))
		if n == total {
			cur = i + 1
		}
	}
	return l, cur
}

// sleepLeft: the timer's seconds left, counted down since the last read.
func (m *Model) sleepLeft() int {
	if m.Sleep == nil {
		return 0
	}
	return max(0, m.Sleep.TimerLeft-int(m.Now.Sub(m.SleepAt).Seconds()))
}

func sleepTimerText(m *Model, _ float64) string {
	if left := m.sleepLeft(); left > 0 {
		return "stops in " + strconv.Itoa(left/60) + ":" + fmt2(left%60)
	}
	if m.Sleep.Sound == "" && m.Sleep.LastTimer > 0 {
		return "Off (a sleep sound gets " + minutesText(m.Sleep.LastTimer) + " again)"
	}
	return "Off"
}

func fmt2(n int) string { return string(rune('0'+n/10)) + string(rune('0'+n%10)) }

// drawControls paints the controls as panels: sliders as gauges, switches
// as switches, buttons as buttons, the chosen row in reverse.
func (m *Model) drawControls(s *Screen) {
	cs := m.controls()
	var ps []panel
	for _, k := range ctlOrder {
		cp := ctlPanels[k]
		var idx []int
		for i, c := range cs {
			if ctlPanelOf(c.name) == k && (c.available == nil || c.available(m)) {
				idx = append(idx, i)
			}
		}
		if len(idx) == 0 {
			continue
		}
		summary := ""
		if k == 0 && m.Status != nil {
			summary = strconv.Itoa(pct(volumeCtl(m))) + "%"
		}
		rows := idx
		ps = append(ps, panel{name: cp.name, summary: summary, rows: len(idx), col: cp.col,
			draw: func(s *Screen) { m.drawControlRows(s, rows) }})
	}
	// the focus: the panel holding the chosen control
	focus := 0
	for k, p := range ps {
		for i, c := range cs {
			if i == m.Ctl.Sel && p.name == ctlPanels[ctlPanelOf(c.name)].name {
				focus = k
			}
		}
	}
	if m.Ctl.Typing && s.H > 4 { // the line being typed, under the cards
		c := cs[m.Ctl.Sel]
		s.Write(1, s.H-2, Cut(c.prompt+m.Ctl.Text+"_   Enter: send  Esc: cancel", s.W-1), m.palette().val) // above the key bar
		s = s.Sub(Rect{0, 0, s.W, s.H - 2})
	}
	// compact cards, as on Home and the web page: they don't stretch across a wide screen
	m.drawPanels(s.Sub(Rect{0, 0, min(s.W, 124), s.H}), ps, focus, s.W >= 100, 0)
}

// drawControlRows paints the controls idx, one row each.
func (m *Model) drawControlRows(s *Screen, idx []int) {
	p := m.palette()
	W := s.W
	cs := m.controls()
	for y, i := range idx {
		if y >= s.H {
			break
		}
		c := cs[i]
		sel := i == m.Ctl.Sel
		var v float64
		if c.get != nil {
			v = c.get(m)
		}
		lw := max(8, min(22, W/3))
		label := Pad(Cut(c.label, lw), lw)
		if sel {
			s.Write(0, y, "> "+label, p.sel)
		} else {
			s.Write(0, y, "  "+label, p.val)
		}
		ii := i
		m.click(s, 0, y, W, func(m *Model) { m.Ctl.Sel = ii; m.Key(Event{Kind: KeyEnter}) })
		x := lw + 3
		switch c.kind {
		case ctlSlider:
			width := max(4, min(20, W-x-18))
			x = m.gauge(s, x, y, width, (v-c.min)/(c.max-c.min), c.text(m, v), sel)
			if sel && m.Ctl.Editing && W-x > 2 { // changing: say how to change and end it
				lr, _, enter := m.arrows()
				s.Write(x+1, y, Cut(lr+" change, "+enter+" done", W-x-1), p.focus)
			}
		case ctlSwitch:
			x = s.Write(x, y, m.switchGlyph(v != 0), p.val)
			if W-x > 0 {
				s.Write(x+1, y, Cut(c.text(m, v), W-x-1), p.dim)
			}
		case ctlChoice:
			arrow := " ▾"
			if !m.U() {
				arrow = " v"
			}
			s.Write(x, y, Cut(c.text(m, v)+arrow, max(0, W-x)), p.val)
		case ctlButton, ctlText:
			if W-x-10 > 0 {
				s.Write(x, y, Cut(c.text(m, v), W-x-10), p.dim)
			}
			if W-10 > x {
				s.Write(W-10, y, "[", p.dim)
				s.Write(W-9, y, " Enter ", selAttr(p, sel))
				s.Write(W-2, y, "]", p.dim)
			}
		}
	}
}

func selAttr(p palette, yes bool) Attr {
	if yes {
		return p.sel
	}
	return p.val
}

// the view's key hints for the help and the status row.
var controlsHints = "Up/Down choose   Left/Right change   Enter   Esc back"
