package tui

import (
	"strconv"
	"strings"
)

// The Settings tab (5): two panes like htop's setup and nmtui: the web
// UI's cards on the left, the chosen card's fields on the right, the
// focused field's one-line description under them; `/` filters fields
// across all cards. A change goes to the clock 600 ms after the last key,
// the way the web UI saves: the clock's current settings fetched fresh,
// only the changed keys put on top, the whole object posted. Fields the
// page shows only while another setting is on are shown here under the
// same rule.

type settingsOption struct{ id, label string }

type settingsField struct {
	path, label, kind string // bool, num, enum, text
	min, max, step    string
	opts              []settingsOption
	help              string
}

type settingsCard struct {
	name   string
	fields []settingsField
}

// settingsExtra: what the page draws another way (the LED colours are
// swatches there): "classic", "classic_dim", "#rrggbb" or "" (off), picked
// from the page's presets in a dropdown that can also show it on the clock.
var settingsExtra = []settingsField{
	{"leds.listening", "Listening", "led", "", "", "", nil, "The lights while the clock listens"},
	{"leds.thinking", "Thinking", "led", "", "", "", nil, "While it waits for the answer"},
	{"leds.responding", "Speaking", "led", "", "", "", nil, "While it speaks"},
	{"leds.muted", "Muted", "led", "", "", "", nil, "While the microphone is muted"},
	{"leds.ringing", "Timer ringing", "led", "", "", "", nil, "While a timer or an alarm rings"},
}

// previewAction: the clock's action that plays an option of this setting
// (its index without the leading Off / None, the page's play buttons).
func previewAction(path string) string {
	return map[string]string{"chime.sound": "chime_preview", "voice.startup_sound": "startup_preview", "display.digit_anim": "digit_anim"}[path]
}

// ledPresets: the page's swatches (LEDPAL in index.html).
var ledPresets = [][2]string{{"classic", "Classic"}, {"classic_dim", "Classic, dim"}, {"#ffffff", "White"}, {"#333333", "White, dim"}}

// ledName words a colour setting as the page does.
func ledName(spec string) string {
	if spec == "" {
		return "Off"
	}
	for _, p := range ledPresets {
		if strings.EqualFold(p[0], spec) {
			return p[1]
		}
	}
	return "Custom colour " + spec
}

// ledColour: a #rrggbb colour as the clock takes it.
func ledColour(s string) bool {
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	_, err := strconv.ParseUint(s[1:], 16, 32)
	return err == nil
}

// SettingsUI is the view's state.
type SettingsUI struct {
	Card         int  // the chosen card (the left pane)
	Sel          int  // the chosen field of the card (the right pane)
	Pane         int  // 0 cards, 1 fields
	Editing      bool // stepping a number or a choice: Left/Right change it, Enter/Esc end
	Filter       string
	Typing       bool // typing a value (Text is the value) or the filter (FilterTyping)
	FilterTyping bool
	Text         string
}

// shown: the page's "only while" rules.
func (f *settingsField) shown(c map[string]any) bool {
	str := func(k string) string { s, _ := c[k].(string); return s }
	on := func(k string) bool { b, _ := c[k].(bool); return b }
	switch f.path {
	case "display.brightness_min":
		return on("display.auto_brightness")
	case "display.digit_anim_speed": // as on the page: only while a style is chosen
		return str("display.digit_anim") != "" && str("display.digit_anim") != "off"
	case "night.sunset_offset", "night.sunrise_offset":
		return str("night.schedule") == "sun"
	case "night.display_brightness", "night.dim_follow":
		return str("night.display") == "dim"
	case "night.dark_level":
		return str("night.display") == "off_dark" || str("night.night_light") == "dark"
	case "night.night_light_level":
		return str("night.night_light") != "none"
	case "dnd.start", "dnd.end":
		return str("dnd.schedule") == "times"
	case "chime.quiet_start", "chime.quiet_end":
		return str("chime.quiet") == "times"
	case "update_ha":
		return on("update_check")
	}
	return true
}

func (f *settingsField) num(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

// settingsRow is one field of the right pane, with the card it comes from
// (the filter lists fields across the cards).
type settingsRow struct {
	card string
	f    *settingsField
}

// cardFields is a card's fields as the page shows them now.
func (m *Model) cardFields(i int) []settingsRow {
	c := &settingsCards[i]
	cfg := m.cfgValues()
	var rows []settingsRow
	for j := range c.fields {
		if c.fields[j].shown(cfg) && m.settingShown(&c.fields[j]) {
			rows = append(rows, settingsRow{f: &c.fields[j]})
		}
	}
	if c.name == "Status LEDs" {
		for j := range settingsExtra {
			rows = append(rows, settingsRow{f: &settingsExtra[j]})
		}
	}
	return rows
}

// settingsRows is the right pane's list: the chosen card's fields, or with
// a filter every field whose label, path or card matches.
func (m *Model) settingsRows() []settingsRow {
	if m.Set.Filter == "" {
		return m.cardFields(m.Set.Card)
	}
	q := strings.ToLower(m.Set.Filter)
	var rows []settingsRow
	for i := range settingsCards {
		for _, r := range m.cardFields(i) {
			if strings.Contains(strings.ToLower(r.f.label), q) || strings.Contains(strings.ToLower(r.f.path), q) ||
				strings.Contains(strings.ToLower(settingsCards[i].name), q) {
				r.card = settingsCards[i].name
				rows = append(rows, r)
			}
		}
	}
	return rows
}

// cfgValues: the clock's settings with this screen's edits on top.
func (m *Model) cfgValues() map[string]any {
	if m.CfgMap == nil {
		return map[string]any{}
	}
	return m.CfgMap
}

// cfgGet is a setting's value as the screen shows it.
func (m *Model) cfgGet(path string) any {
	if v, ok := m.CfgEdit[path]; ok {
		return v
	}
	return m.CfgMap[path]
}

// cfgSet changes a setting on screen and queues the save.
func (m *Model) cfgSet(path string, v any) {
	if m.CfgEdit == nil {
		m.CfgEdit = map[string]any{}
	}
	m.CfgEdit[path] = v
	m.Pending = &pend{cfg: true, due: m.Now.Add(debounce)}
}

// cfgChanged: the edits that differ from what the clock had when the
// editing started (what goes on top of the clock's fresh settings).
func (m *Model) cfgChanged() map[string]any {
	out := map[string]any{}
	for k, v := range m.CfgEdit {
		if b, ok := m.CfgBase[k]; !ok || formatJSON(b) != formatJSON(v) {
			out[k] = v
		}
	}
	return out
}

func formatJSON(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case string:
		return x
	}
	return ""
}

// fieldAt is the chosen field of the right pane.
func (m *Model) fieldAt(sel int) *settingsField {
	rows := m.settingsRows()
	if sel >= 0 && sel < len(rows) {
		return rows[sel].f
	}
	return nil
}

// chooseCard picks a card and resets the field cursor.
func (m *Model) chooseCard(i int) {
	m.Set.Card = max(0, min(len(settingsCards)-1, i))
	m.Set.Sel = 0
}

// keySettings handles a key on the settings view.
func (m *Model) keySettings(e Event) {
	st := &m.Set
	if st.Typing {
		f := m.fieldAt(st.Sel)
		switch e.Kind {
		case KeyRune:
			if e.R >= 0x20 && e.R != 0x7f && len([]rune(st.Text)) < 40 {
				st.Text += string(e.R)
			}
		case KeyBackspace:
			if r := []rune(st.Text); len(r) > 0 {
				st.Text = string(r[:len(r)-1])
			}
		case KeyEnter:
			if st.FilterTyping {
				st.Filter, st.FilterTyping = strings.TrimSpace(st.Text), false
				st.Sel = 0
			} else if f != nil {
				if f.kind == "num" {
					if v, err := strconv.ParseFloat(st.Text, 64); err == nil {
						if mn, mx := f.num(f.min), f.num(f.max); (f.min == "" || v >= mn) && (f.max == "" || v <= mx) {
							m.cfgSet(f.path, v)
						} else {
							m.Note, m.NoteUntil = "Out of range", m.Now.Add(3e9)
						}
					} else {
						m.Note, m.NoteUntil = "Not a number", m.Now.Add(3e9)
					}
				} else if f.kind == "led" {
					if c := strings.ToLower(strings.TrimSpace(st.Text)); ledColour(c) {
						m.cfgSet(f.path, c)
					} else {
						m.Note, m.NoteUntil = "A colour is #rrggbb", m.Now.Add(3e9)
					}
				} else {
					m.cfgSet(f.path, strings.TrimSpace(st.Text))
				}
			}
			st.Typing, st.Text = false, ""
		case KeyEsc:
			st.Typing, st.Text, st.FilterTyping = false, "", false
		}
		return
	}
	rows := m.settingsRows()
	if e.Kind == KeyRune && e.R == ' ' { // Space is Enter
		e = Event{Kind: KeyEnter}
	}
	if st.Editing {
		switch e.Kind {
		case KeyLeft, KeyRight, KeyPgUp, KeyPgDn:
			m.changeSetting(e)
			return
		case KeyEnter, KeyEsc:
			st.Editing = false
			return
		case KeyRune:
			switch {
			case e.R == 'h':
				m.changeSetting(Event{Kind: KeyLeft})
				return
			case e.R == 'l':
				m.changeSetting(Event{Kind: KeyRight})
				return
			case e.R >= '0' && e.R <= '9' || e.R == '-' || e.R == '.':
				if f := m.fieldAt(st.Sel); f != nil && f.kind == "num" { // a typed number replaces it
					st.Editing, st.Typing, st.Text = false, true, string(e.R)
					return
				}
			}
		case KeyUp, KeyDown:
			st.Editing = false // and move on
		}
	}
	switch e.Kind {
	case KeyUp:
		if st.Pane == 0 {
			m.chooseCard(st.Card - 1)
		} else {
			st.Sel = max(0, st.Sel-1)
		}
	case KeyDown:
		if st.Pane == 0 {
			m.chooseCard(st.Card + 1)
		} else {
			st.Sel = min(max(0, len(rows)-1), st.Sel+1)
		}
	case KeyRight:
		if st.Pane == 0 {
			st.Pane = 1
		}
	case KeyLeft: // the fields pane is never a trap: Left goes back to the cards
		st.Pane = 0
	case KeyEnter:
		if st.Pane == 0 {
			st.Pane = 1
			return
		}
		f := m.fieldAt(st.Sel)
		if f == nil {
			return
		}
		switch f.kind {
		case "bool":
			m.cfgSet(f.path, !truth(m.cfgGet(f.path)))
		case "num":
			st.Editing = true // Left/Right step it, a typed number replaces it
		case "enum":
			labels := make([]string, len(f.opts))
			for i, o := range f.opts {
				labels[i] = o.label
			}
			m.dropdown(f.label, labels, enumIndex(f, m.cfgGet(f.path)), func(m *Model, i int) {
				m.cfgSet(f.path, enumValue(f, f.opts[i].id, m.cfgGet(f.path)))
			})
			if act := previewAction(f.path); act != "" {
				m.Drop.Preview = func(m *Model, i int) {
					if i > 0 { // the first option is Off / None
						m.fire(act, float64(i-1))
					}
				}
			}
		case "text":
			s, _ := m.cfgGet(f.path).(string)
			if f.path == "weather_entity" && len(m.WxEntities) > 0 { // Home Assistant's list, as the page's select
				labels, cur := []string{}, -1
				for i, e := range m.WxEntities {
					l := e.ID
					if e.Name != "" {
						l = e.Name + " (" + e.ID + ")"
					}
					labels = append(labels, l)
					if e.ID == s {
						cur = i
					}
				}
				labels = append(labels, "Type one…")
				m.dropdown(f.label, labels, cur, func(m *Model, i int) {
					if i < len(m.WxEntities) {
						m.cfgSet(f.path, m.WxEntities[i].ID)
					} else {
						m.Set.Typing, m.Set.Text = true, s
					}
				})
				break
			}
			st.Typing, st.Text = true, s
		case "led":
			cur, _ := m.cfgGet(f.path).(string)
			presets := m.ledChoices()
			labels := []string{}
			at := -1
			for i, p := range presets {
				labels = append(labels, p[1])
				if strings.EqualFold(p[0], cur) {
					at = i
				}
			}
			labels = append(labels, "Custom colour…", "Off", "Show it on the clock")
			if cur == "" {
				at = len(presets) + 1
			} else if at < 0 {
				at = len(presets)
			}
			state := 0
			for i := range settingsExtra {
				if settingsExtra[i].path == f.path {
					state = i
				}
			}
			m.dropdown(f.label+" lights", labels, at, func(m *Model, i int) {
				switch {
				case i < len(presets):
					m.cfgSet(f.path, presets[i][0])
				case i == len(presets):
					m.Set.Typing, m.Set.Text = true, cur
				case i == len(presets)+1:
					m.cfgSet(f.path, "")
				default:
					m.fire("led_preview", float64(state)) // what is saved now, shown for a moment
				}
			})
		}
	case KeyEsc: // one level back: the fields pane, then the filter; on the cards: nothing
		switch {
		case st.Pane == 1:
			st.Pane = 0
		case st.Filter != "":
			st.Filter = ""
		}
	case KeyRune:
		switch e.R {
		case 'k':
			m.keySettings(Event{Kind: KeyUp})
		case 'j':
			m.keySettings(Event{Kind: KeyDown})
		case 'h':
			m.keySettings(Event{Kind: KeyLeft})
		case 'l':
			m.keySettings(Event{Kind: KeyRight})
		case '/':
			st.Typing, st.FilterTyping, st.Text = true, true, st.Filter
		case 'c':
			st.Filter = ""
		}
	}
}

// changeSetting steps the chosen field's value (Left/Right, PageUp/PageDown).
func (m *Model) changeSetting(e Event) {
	st := &m.Set
	f := m.fieldAt(st.Sel)
	if f == nil {
		return
	}
	dir := 1.0
	if e.Kind == KeyLeft || e.Kind == KeyPgDn {
		dir = -1
	}
	switch f.kind {
	case "bool":
		m.cfgSet(f.path, !truth(m.cfgGet(f.path)))
	case "num":
		step := f.num(f.step)
		if step == 0 {
			step = 1
		}
		if e.Kind == KeyPgUp || e.Kind == KeyPgDn {
			step *= 10
		}
		v, _ := m.cfgGet(f.path).(float64)
		v += dir * step
		if f.min != "" {
			v = max(f.num(f.min), v)
		}
		if f.max != "" {
			v = min(f.num(f.max), v)
		}
		if f.min == "" && v < 0 {
			v = 0
		}
		m.cfgSet(f.path, v)
	case "enum":
		// the option's id in the setting's own JSON type: the clock keeps
		// voice.snooze_minutes as a number, and a string makes it refuse
		// the whole POST /api/config
		cur := m.cfgGet(f.path)
		i := enumIndex(f, cur)
		if i < 0 {
			i = 0
		} else {
			i = (int(dir) + i + len(f.opts)) % len(f.opts)
		}
		m.cfgSet(f.path, enumValue(f, f.opts[i].id, cur))
	case "text":
		s, _ := m.cfgGet(f.path).(string)
		st.Typing, st.Text = true, s
	}
}

// enumIndex is where a setting's value sits in an enum's options. The ids
// are text, so compare both as the JSON they make (10 and "10" are the
// same option); -1: not one of them.
func enumIndex(f *settingsField, v any) int {
	if v == nil {
		return -1
	}
	s := formatJSON(v) // "" is an option too (chime Off, startup None)
	for j, o := range f.opts {
		if o.id == s {
			return j
		}
	}
	return -1
}

// enumValue is an option's id with the setting's own JSON type: a number
// stays a number.
func enumValue(f *settingsField, id string, cur any) any {
	if _, ok := cur.(float64); ok {
		if n, err := strconv.ParseFloat(id, 64); err == nil {
			return n
		}
	}
	return id
}

func truth(v any) bool {
	b, _ := v.(bool)
	return b
}

// valueText words a setting's value for the list.
func valueText(f *settingsField, v any) string {
	switch f.kind {
	case "bool":
		return onOff(boolFloat(truth(v)))
	case "num":
		x, _ := v.(float64)
		s := strconv.FormatFloat(x, 'f', -1, 64)
		if f.max == "16" {
			s += "/16"
		}
		return s
	case "enum":
		s := formatJSON(v)
		for _, o := range f.opts {
			if o.id == s {
				return o.label
			}
		}
		if s == "" || s == "null" {
			return "(none)"
		}
		return s
	}
	s, _ := v.(string)
	if f.kind == "led" {
		return ledName(s)
	}
	if s == "" {
		return "(none)"
	}
	return s
}

func boolFloat(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// drawSettings paints the two panes (the card list, the fields) with the
// focused field's description under them; under 60 columns one box with
// the chosen card's fields and h/l moving between cards.
func (m *Model) drawSettings(s *Screen) {
	p := m.palette()
	if m.CfgMap == nil {
		in := s.Sub(m.box(s, Rect{1, 2, s.W - 2, s.H - 4}, "Settings", true))
		in.Write(0, 0, "Loading...", p.dim)
		return
	}
	title := settingsCards[m.Set.Card].name
	if m.Set.Filter != "" {
		title = "/" + m.Set.Filter
	}
	wide := s.W >= 60
	cards := panel{name: "Cards", summary: title, rows: -1, draw: m.drawSetCards}
	fields := panel{name: title, rows: -1, col: 1, draw: m.drawSetFields}
	if !wide { // narrow: the pane you are not in folds to its title
		if m.Set.Pane == 0 {
			fields.fold, fields.summary = true, "Enter shows them"
		} else {
			cards.fold = true
		}
	}
	m.drawPanels(s, []panel{cards, fields}, m.Set.Pane, wide, max(18, min(26, s.W/4)))
}

// drawSetCards: the card list; the window follows the chosen card.
func (m *Model) drawSetCards(l *Screen) {
	p := m.palette()
	first := max(0, m.Set.Card-l.H+1)
	for i := first; i < len(settingsCards) && i-first < l.H; i++ {
		mark, a := "  ", Attr(0)
		if i == m.Set.Card {
			mark, a = "> ", p.sel
			if m.Set.Pane == 1 {
				a = p.val // chosen; the focus is on its fields
			}
		}
		ii := i
		m.click(l, 0, i-first, l.W, func(m *Model) { m.Set.Pane = 0; m.chooseCard(ii) })
		l.Write(0, i-first, mark, a)
		l.Write(2, i-first, Cut(settingsCards[i].name, l.W-2), a)
	}
}

// drawSetFields: the chosen card's fields (or the filter's), the focused
// field's description on the last row.
func (m *Model) drawSetFields(right *Screen) {
	p := m.palette()
	rows := m.settingsRows()
	// the window follows the chosen field; the last inner row is the description
	body := right.H - 1
	first := 0
	if m.Set.Sel >= body {
		first = m.Set.Sel - body + 1
	}
	y := 0
	for i := first; i < len(rows) && y < body; i++ {
		r := rows[i]
		if r.card != "" {
			if y > 0 {
				y++
			}
			if y < body {
				right.Write(0, y, Cut(r.card, right.W), p.dim)
			}
			y++
			continue
		}
		sel := i == m.Set.Sel && m.Set.Pane == 1
		ii := i
		m.click(right, 0, y, right.W, func(m *Model) { m.Set.Pane, m.Set.Sel = 1, ii })
		mark, a := "  ", Attr(0)
		if sel {
			mark, a = "> ", p.sel
		}
		right.Write(0, y, mark, a)
		f := r.f
		v := m.cfgGet(f.path)
		labelW := max(12, min(30, right.W-26))
		if f.kind == "bool" {
			right.Write(2, y, m.switchGlyph(truth(v)), p.val)
			right.Write(7, y, Pad(Cut(f.label, labelW), labelW), a)
		} else {
			right.Write(2, y, Pad(Cut(f.label, labelW+4), labelW+4), a)
		}
		val := valueText(f, v)
		va := p.val
		if sel && m.Set.Editing { // being changed: the arrows say it turns
			if m.U() {
				val = "‹ " + val + " ›"
			} else {
				val = "< " + val + " >"
			}
			va = p.sel
		}
		if m.Set.Typing && sel {
			val = m.Set.Text + "_"
		}
		if right.W-labelW-8 > 0 {
			right.Write(labelW+8, y, Cut(val, right.W-labelW-8), va)
		}
		y++
	}
	if right.H > 1 {
		if m.Set.FilterTyping {
			right.Write(0, right.H-1, Cut("/"+m.Set.Text+"_", right.W), p.val)
		} else if m.Set.Editing {
			lr, _, enter := m.arrows()
			right.Write(0, right.H-1, Cut(lr+" change   "+enter+" or Esc done", right.W), p.focus)
		} else if f := m.fieldAt(m.Set.Sel); f != nil && f.help != "" {
			right.Write(0, right.H-1, Cut(f.help, right.W), p.dim)
		}
	}
}
