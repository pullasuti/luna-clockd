package tui

import "strings"

// Bindings: one table per view, the single source of the key bar, the help
// overlay and the command palette (a hand-written footer drifts: one once
// said "1-4 views" when there were six).

type Binding struct {
	Key, Label string
}

func (m *Model) arrows() (lr, ud, enter string) {
	if m.U() {
		return "←→", "↑↓", "⏎"
	}
	return "Left/Right", "Up/Down", "Enter"
}

// bindings is what works on the view shown now, in the order the key bar
// and the help list them.
func (m *Model) bindings() []Binding {
	lr, ud, enter := m.arrows()
	common := []Binding{{":", "command"}, {"?", "help"}, {"q", "quit"}}
	if m.Drop != nil {
		if m.Drop.Preview != nil {
			return []Binding{{ud, "choose"}, {"p", "play on the clock"}, {enter, "pick"}, {"Esc", "keep as it was"}}
		}
		return []Binding{{ud, "choose"}, {enter, "pick"}, {"Esc", "keep as it was"}}
	}
	switch m.View {
	case ViewLogin:
		return []Binding{{enter, "code"}, {"Esc", "back"}, {"?", "help"}, {"q", "quit"}}
	case ViewPicker, ViewHelp, ViewPalette:
		return []Binding{{ud, "choose"}, {enter, "choose"}, {"Esc", "close"}}
	case ViewDash:
		return append([]Binding{{"Tab", "next tab"}, {"1-6", "tabs"}, {"c", "clocks"}, {"f", "face"}, {"r", "refresh"}}, common...)
	case ViewControls:
		if m.Ctl.Editing {
			return []Binding{{lr, "change"}, {enter, "done"}, {"Esc", "done"}}
		}
		return append([]Binding{{ud, "choose"}, {enter, "change/toggle"}, {"Tab", "next tab"}}, common...)
	case ViewAlarms:
		return append([]Binding{{ud, "choose"}, {enter, "what to do"}, {"space", "on/off"}}, common...)
	case ViewAlarmEdit:
		if ed := m.Alm.Edit; ed != nil && ed.editing {
			if ed.field == fDays {
				return []Binding{{lr, "day"}, {"space", "tick"}, {enter, "done"}, {"Esc", "done"}}
			}
			return []Binding{{lr, "change"}, {enter, "done"}, {"Esc", "done"}, {"p", "play sound"}}
		}
		return []Binding{{ud, "field"}, {enter, "change"}, {"p", "play sound"}, {"Esc", "close"}, {"q", "quit"}}
	case ViewPlayer:
		if m.Play.InBtns {
			return append([]Binding{{lr, "button"}, {enter, "press"}, {ud, "back to the list"}}, common...)
		}
		if m.Play.Typing {
			return []Binding{{"type", "filter"}, {enter, "keep"}, {"Esc", "clear"}}
		}
		return append([]Binding{{ud, "choose"}, {enter, "play"}, {"-/+", "tune"}, {"f", "favourite"}, {"/", "filter songs"}}, common...)
	case ViewSettings:
		switch {
		case m.Set.Editing:
			return []Binding{{lr, "change"}, {enter, "done"}, {"Esc", "done"}}
		case m.Set.Pane == 0:
			return append([]Binding{{ud, "card"}, {enter, "fields"}, {"/", "filter"}}, common...)
		}
		return append([]Binding{{ud, "move"}, {enter, "change"}, {"Esc", "cards"}, {"/", "filter"}}, common...)
	case ViewSystem:
		if !m.Sys.In {
			return append([]Binding{{ud, "page"}, {enter, "open"}}, common...)
		}
		switch m.Sys.Page {
		case sysWifi:
			return append([]Binding{{ud, "choose"}, {enter, "switch/join/press"}, {"Esc", "menu"}}, common...)
		case sysSessions:
			return append([]Binding{{ud, "choose"}, {enter, "revoke"}, {"Esc", "menu"}}, common...)
		}
		if len(m.sysButtons()) > 0 {
			return append([]Binding{{ud, "choose"}, {enter, "press"}, {"Esc", "menu"}}, common...)
		}
		return append([]Binding{{ud, "choose"}, {"Esc", "menu"}}, common...)
	}
	return common
}

// bindingKey is the key bound to a label on the view shown now ("": none),
// so a page's own hint line cannot drift from its bindings.
func (m *Model) bindingKey(label string) string {
	for _, b := range m.bindings() {
		if b.Label == label {
			return b.Key
		}
	}
	return ""
}

// Command is one entry of the command palette.
type Command struct {
	Label string
	View  View   // open this view (ViewDash = 0 counts: say so with a label)
	Page  int    // the system page for ViewSystem
	Card  string // a settings card to open
	Run   func(m *Model)
}

// commands lists every view, every settings card and every action.
func (m *Model) commands() []Command {
	out := []Command{
		{Label: "View: Home", View: ViewDash},
		{Label: "View: Controls", View: ViewControls},
		{Label: "View: Alarms", View: ViewAlarms},
		{Label: "View: Player", View: ViewPlayer},
		{Label: "View: Settings", View: ViewSettings},
		{Label: "View: System", View: ViewSystem, Page: sysMenu},
	}
	for i, name := range sysPages {
		out = append(out, Command{Label: "System: " + name, View: ViewSystem, Page: i + 1})
	}
	for _, c := range settingsCards {
		out = append(out, Command{Label: "Setting: " + c.name, View: ViewSettings, Card: c.name})
	}
	act := func(label, name string, v float64) Command {
		return Command{Label: "Action: " + label, Run: func(m *Model) { m.fire(name, v) }}
	}
	out = append(out,
		act("Sync time now", "sync_time", 0),
		act("Stop playing", "stop_playing", 0),
		act("Cancel snooze", "snooze_cancel", 0),
		Command{Label: "Action: Skip the next alarm", Run: func(m *Model) {
			if rows := m.alarmRows(); m.Alm.Sel < len(rows) {
				m.Act = actSkipAlarm
			}
		}},
		Command{Label: "Action: Scan for Wi-Fi networks", Run: func(m *Model) { m.Sys.Page = sysWifi; m.Act = actWifiScan; m.View = ViewSystem }},
		Command{Label: "Action: Check for updates", Run: func(m *Model) { m.Sys.Page = sysUpdate; m.Act, m.ActName = actUpdateOp, "check"; m.View = ViewSystem }},
		Command{Label: "Show the keys", Run: func(m *Model) { m.openOverlay(ViewHelp) }},
		Command{Label: "Switch clock", Run: func(m *Model) {
			if len(m.Clocks) > 1 {
				m.Pick = 0
				m.openOverlay(ViewPicker)
			}
		}},
		Command{Label: "Quit", Run: func(m *Model) { m.Quit = true }},
	)
	return out
}

// ViewPalette: the command palette (`:`).
const ViewPalette View = 100

// PaletteUI is the command palette's state.
type PaletteUI struct {
	Text string
	Sel  int
}

// paletteMatches filters the commands: a fuzzy match (the typed letters in
// order) on the lower-cased labels.
func (m *Model) paletteMatches() []Command {
	q := strings.ToLower(m.Cmd.Text)
	var out []Command
	for _, c := range m.commands() {
		if fuzzy(strings.ToLower(c.Label), q) {
			out = append(out, c)
		}
	}
	return out
}

// fuzzy: are the letters of q in s, in order?
func fuzzy(s, q string) bool {
	if q == "" {
		return true
	}
	i := 0
	for _, r := range s {
		if i < len(q) && r == rune(q[i]) {
			i++
		}
	}
	return i == len(q)
}

// keyPalette handles a key on the palette.
func (m *Model) keyPalette(e Event) {
	p := &m.Cmd
	switch e.Kind {
	case KeyBackspace:
		if r := []rune(p.Text); len(r) > 0 {
			p.Text = string(r[:len(r)-1])
		}
		p.Sel = 0
	case KeyUp:
		p.Sel = max(0, p.Sel-1)
	case KeyDown:
		p.Sel = min(len(m.paletteMatches())-1, p.Sel+1)
	case KeyEnter:
		cs := m.paletteMatches()
		if p.Sel < len(cs) {
			c := cs[p.Sel]
			m.closeOverlay() // an action runs over the view the palette was opened from
			m.Cmd = PaletteUI{}
			if c.Run != nil {
				c.Run(m)
			} else {
				m.View = c.View
				if c.View == ViewSystem {
					m.Sys.Page, m.Sys.In, m.Sys.Sel = max(sysLogs, c.Page), c.Page != sysMenu, 0
					m.sysLoad()
				}
				if c.View == ViewSettings {
					if c.Card != "" {
						for i, card := range settingsCards {
							if card.name == c.Card {
								m.Set.Card = i
								m.Set.Sel = 0
							}
						}
					}
					if m.CfgMap == nil {
						m.Act = actRefresh
					}
				}
				if c.View == ViewPlayer && !m.Play.Loaded {
					m.Act = actLoadPlayer
				}
			}
			return
		}
		m.closeOverlay()
	case KeyEsc:
		m.closeOverlay()
		p.Text, p.Sel = "", 0
	case KeyRune:
		if e.R >= 0x20 && e.R != 0x7f {
			p.Text += string(e.R)
		}
		p.Sel = 0
	case EventEOF:
		m.closeOverlay()
	}
}
