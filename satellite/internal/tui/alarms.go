package tui

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// The alarms view (key 3): the list with on/off, skip and snooze, and an
// editor in the same list style as the web UI's form (time, repeat, days,
// label, sunrise light, sound, fade). Everything saves the whole list, as
// the web UI does (alSave); the clock answers with what it kept.
//
// A ringing alarm is stopped or snoozed with the clock's own buttons: the
// API has no stop/snooze for it (reported in the plan's Progress).

// AlarmsUI is the list's and the editor's state.
type AlarmsUI struct {
	Sel    int
	Edit   *alarmEdit // nil: the list
	Delete int        // the row a "y" deletes (-1: nobody asked)
}

// alarmEdit is one alarm being edited.
type alarmEdit struct {
	Alarm
	field    int
	day      int // the day cursor, 1 = Mon ... 7 = Sun (the web UI's order)
	repeat   string
	typing   bool // typing the time or the label
	text     string
	unsaved  bool
	editing  bool   // stepping the chosen field: Left/Right change it, Enter/Esc end
	ownSound string // the alarm's fm:/usb: sound, kept as one entry of the sound cycle
}

// soundOptions is the sound row's cycle: the built-ins, then the alarm's
// own radio or USB sound, so stepping through the built-ins does not lose it.
func (m *Model) soundOptions(ed *alarmEdit) []soundName {
	opts := append([]soundName{}, alarmSoundNames...)
	// your music (uploads with the music role, as the page lists them)
	for _, u := range m.Uploads {
		if u.Role == "music" || u.Sound == ed.Sound {
			opts = append(opts, soundName{u.Sound, "Your music: " + u.Name})
		}
	}
	// the FM stations found
	if r := m.Play.Radio; r != nil {
		for _, st := range r.Stations {
			id := "fm:" + strconv.FormatFloat(float64(st.Hz)/1e6, 'f', 1, 64)
			l := "FM " + id[3:] + " MHz"
			if st.Name != "" {
				l += " · " + st.Name
			}
			opts = append(opts, soundName{id, l})
		}
	}
	if ed.ownSound != "" {
		found := false
		for _, o := range opts {
			found = found || o.id == ed.ownSound
		}
		if !found { // a song of the drive or a station not found again: kept
			opts = append(opts, soundName{ed.ownSound, m.soundLabel(ed.ownSound)})
		}
	}
	return opts
}

// soundLabel words an alarm's sound, an upload by its name.
func (m *Model) soundLabel(id string) string {
	if u, ok := strings.CutPrefix(id, "upload:"); ok {
		for _, x := range m.Uploads {
			if x.ID == u {
				return x.Name
			}
		}
		return "Your sound"
	}
	return alarmSoundLabel(id)
}

const (
	fTime = iota
	fRepeat
	fDays
	fLabel
	fSunrise
	fSound
	fFade
	fProfile
	fSave
)

var repeatNames = []string{"Once", "Every day", "Weekdays", "Weekends", "Days"}

// builtInSound: one of the ids the clock previews (the empty one included).
func builtInSound(id string) bool {
	for _, s := range alarmSoundNames {
		if s.id == id {
			return true
		}
	}
	return false
}

// alarmSoundLabel words an alarm's sound as the page's list does: "fm:89.3"
// is the radio, "usb:/Music/a.mp3" a song of the drive (by its file name).
func alarmSoundLabel(id string) string {
	for _, s := range alarmSoundNames {
		if s.id == id {
			return s.label
		}
	}
	if mhz, ok := strings.CutPrefix(id, "fm:"); ok {
		return "FM " + mhz + " MHz"
	}
	if p, ok := strings.CutPrefix(id, "usb:"); ok {
		if i := strings.LastIndexByte(p, '/'); i >= 0 {
			p = p[i+1:]
		}
		return "USB: " + p
	}
	return id
}

// repeatOf names how the days repeat ("" = once).
func repeatOf(days []int) string {
	switch dayList(days) {
	case "once":
		return "Once"
	case "every day":
		return "Every day"
	case "Mon to Fri":
		return "Weekdays"
	case "Sat and Sun":
		return "Weekends"
	}
	return "Days"
}

// newAlarm is what "n" starts from: the web UI's defaults.
func newAlarm() Alarm {
	return Alarm{Time: "07:00", Days: nil, On: true, Label: "", Sound: ""}
}

func (m *Model) editAlarm(a Alarm) {
	ed := &alarmEdit{Alarm: a, repeat: repeatOf(a.Days), day: 1}
	if !builtInSound(a.Sound) {
		ed.ownSound = a.Sound
	}
	m.Alm.Edit = ed
	m.View = ViewAlarmEdit
	m.Act = actAlarmSounds // the sound list's uploads and stations, fresh
}

func (m *Model) closeEditor() {
	m.Alm.Edit = nil
	m.View = ViewAlarms
}

// alarmRows is the list in the order the clock keeps it.
func (m *Model) alarmRows() []Alarm {
	if m.Alarms == nil {
		return nil
	}
	// by time, as the web page lists them (the clock keeps its own order)
	l := append([]Alarm{}, m.Alarms.Alarms...)
	sort.SliceStable(l, func(i, j int) bool { return l[i].Time < l[j].Time })
	return l
}

// skipping: the alarm skips its next ring (a skip date before today is spent).
func (m *Model) skipping(a Alarm) bool {
	return a.Skip != "" && m.Alarms != nil && a.Skip >= m.Alarms.Today
}

// alarmButtons: the list card's actions, under the alarms.
func (m *Model) alarmButtons() []sysButton {
	var b []sysButton
	if al := m.Alarms; al != nil {
		if al.Max == 0 || len(al.Alarms) < al.Max {
			b = append(b, sysButton{"New alarm", 'n'})
		}
		if al.AllOff {
			b = append(b, sysButton{"Alarms back on", 'o'})
		} else {
			b = append(b, sysButton{"All alarms off", 'o'})
		}
		if al.SnoozedUntil != "" && !al.Ringing {
			b = append(b, sysButton{"Cancel the snooze", 'u'})
		}
	}
	return b
}

// keyAlarms handles a key on the list: Up/Down walk the alarms, then the
// buttons; Enter on an alarm lists what to do with it, Space switches it.
func (m *Model) keyAlarms(e Event) {
	rows := m.alarmRows()
	bs := m.alarmButtons()
	n := len(rows) + len(bs)
	if m.Alm.Sel >= n {
		m.Alm.Sel = max(0, n-1)
	}
	toggle := func(i int) {
		id := rows[i].ID
		list := append([]Alarm{}, m.Alarms.Alarms...)
		for k := range list {
			if list[k].ID == id {
				list[k].On = !list[k].On
			}
		}
		m.Alarms = m.Alarms.withList(list)
		m.Act = actSaveAlarms
	}
	switch e.Kind {
	case KeyUp:
		m.Alm.Sel = max(0, m.Alm.Sel-1)
	case KeyDown:
		m.Alm.Sel = min(max(0, n-1), m.Alm.Sel+1)
	case KeyEnter:
		switch i := m.Alm.Sel; {
		case i < len(rows):
			a := rows[i]
			verbs := []string{"Edit", map[bool]string{true: "Switch off", false: "Switch on"}[a.On]}
			if len(a.Days) > 0 && a.On {
				if m.skipping(a) {
					verbs = append(verbs, "Ring on "+skipDay(a.Skip)+" after all")
				} else {
					verbs = append(verbs, "Skip the next ring")
				}
			}
			verbs = append(verbs, "Delete…")
			m.dropdown("Alarm "+m.alarmClock(a.Time), verbs, -1, func(m *Model, k int) {
				switch v := verbs[k]; {
				case v == "Edit":
					m.editAlarm(a)
				case strings.HasPrefix(v, "Switch"):
					toggle(i)
				case v == "Delete…":
					m.keyAlarms(Event{Kind: KeyRune, R: 'd'})
				default:
					m.Act = actSkipAlarm
				}
			})
		case i-len(rows) < len(bs):
			m.keyAlarms(Event{Kind: KeyRune, R: bs[i-len(rows)].key})
		}
	case KeyRune:
		switch e.R {
		case ' ':
			if m.Alm.Sel < len(rows) {
				toggle(m.Alm.Sel)
			} else {
				m.keyAlarms(Event{Kind: KeyEnter})
			}
		case 'k':
			m.Alm.Sel = max(0, m.Alm.Sel-1)
		case 'j':
			m.Alm.Sel = min(max(0, n-1), m.Alm.Sel+1)
		case 's':
			if i := m.Alm.Sel; i < len(rows) && len(rows[i].Days) > 0 && rows[i].On {
				m.Act = actSkipAlarm
			}
		case 'u':
			if m.Alarms != nil && m.Alarms.SnoozedUntil != "" {
				m.fire("snooze_cancel", 0)
			}
		case 'o':
			if m.Alarms != nil {
				m.fire("alarms_off", boolFloat(!m.Alarms.AllOff))
			}
		case 'e':
			if m.Alm.Sel < len(rows) {
				m.editAlarm(rows[m.Alm.Sel])
			}
		case 'n':
			if m.Alarms == nil || m.Alarms.Max == 0 || len(m.Alarms.Alarms) < m.Alarms.Max {
				m.editAlarm(newAlarm())
			}
		case 'd':
			if i := m.Alm.Sel; i < len(rows) {
				id := rows[i].ID
				m.ask("Delete the alarm at "+m.alarmClock(rows[i].Time)+"?", func(m *Model) {
					var list []Alarm
					for _, a := range m.Alarms.Alarms {
						if a.ID != id {
							list = append(list, a)
						}
					}
					m.Alarms = m.Alarms.withList(list)
					m.Act = actSaveAlarms
				})
			}
		}
	}
}

// alarmClock: an alarm's "HH:MM" as the face shows times (12 h with AM/PM
// when the 24-hour clock is off), as the web page's alClock.
func (m *Model) alarmClock(t string) string {
	if v, ok := m.CfgMap["display.clock_24h"].(bool); !ok || v {
		return t
	}
	h, err1 := strconv.Atoi(t[:min(2, len(t))])
	mm := ""
	if len(t) >= 5 {
		mm = t[3:5]
	}
	if err1 != nil || mm == "" {
		return t
	}
	ap := " AM"
	if h >= 12 {
		ap = " PM"
	}
	if h%12 == 0 {
		return "12:" + mm + ap
	}
	return strconv.Itoa(h%12) + ":" + mm + ap
}

// alarmListRows: the list card's height: the head, the warning, the
// alarms, the buttons.
func (m *Model) alarmListRows() int {
	n := 3 + max(1, len(m.alarmRows())) + len(m.alarmButtons())
	if m.alarmRadioWarn() != "" {
		n++
	}
	return n
}

// alarmRadioWarn: a radio alarm rings the timer sound when the stick can't
// be reached; say so before it does (the page's alRadioWarn).
func (m *Model) alarmRadioWarn() string {
	al := m.Alarms
	if al == nil || al.RadioStick || al.AllOff {
		return ""
	}
	for _, a := range al.Alarms {
		if a.On && strings.HasPrefix(a.Sound, "fm:") {
			if al.USBMode == "host" {
				return "The radio stick isn't plugged in: a radio alarm rings the timer sound instead."
			}
			return "The radio stick can't be reached: the USB socket is in adb mode (System › USB), so a radio alarm rings the timer sound instead."
		}
	}
	return ""
}

// skipDay: a skip date's weekday, as the page names it.
func skipDay(iso string) string {
	t, err := time.Parse("2006-01-02", iso)
	if err != nil {
		return iso
	}
	return t.Format("Monday")
}

// profileName: an alarm profile's name from the settings.
func (m *Model) profileName(id string) string {
	list, _ := m.cfgGet("voice.alarm_profiles").([]any)
	for _, p := range list {
		if pm, ok := p.(map[string]any); ok && pm["id"] == id {
			if n, ok := pm["name"].(string); ok {
				return n
			}
		}
	}
	return ""
}

// keyAlarmEdit handles a key on the editor.
func (m *Model) keyAlarmEdit(e Event) {
	ed := m.Alm.Edit
	if ed.typing {
		switch e.Kind {
		case KeyRune:
			if e.R >= 0x20 && e.R != 0x7f {
				ed.text += string(e.R)
				if ed.field == fTime && len(ed.text) == 4 {
					ed.typing = false
					ed.Time = ed.text[:2] + ":" + ed.text[2:]
					ed.text = ""
					ed.unsaved = true
				}
				if ed.field == fLabel && len([]rune(ed.text)) >= 40 {
					ed.text = string([]rune(ed.text)[:40])
				}
			}
		case KeyBackspace:
			if r := []rune(ed.text); len(r) > 0 {
				ed.text = string(r[:len(r)-1])
			}
		case KeyEnter, KeyEsc:
			if ed.field == fLabel {
				ed.Label = strings.TrimSpace(ed.text)
				ed.unsaved = true
			} else if ed.field == fTime && len(ed.text) > 0 {
				// fewer than four digits: back to the time as it was
				ed.text = ""
			}
			ed.typing = false
		}
		return
	}
	if e.Kind == KeyRune && e.R == 'p' {
		// the clock previews its built-in sounds only: sound_fm:89.3 is
		// "unknown sound" to it, and a song or the radio would keep playing
		switch {
		case builtInSound(ed.Sound) && ed.Sound != "":
			m.fire("sound_"+ed.Sound, 0) // plays on the clock
		case ed.Sound != "":
			m.Note, m.NoteUntil = "No preview for radio, USB or your own sounds here", m.Now.Add(3e9)
		}
		return
	}
	// one model with the other views: Up/Down move, Enter (or Space) starts
	// changing a field, Left/Right change it only then, Enter or Esc ends it
	if e.Kind == KeyRune && e.R == ' ' {
		if ed.editing && ed.field == fDays { // Space ticks the day under the cursor
			ed.toggleDay(ed.day % 7)
			return
		}
		e = Event{Kind: KeyEnter}
	}
	switch e.Kind {
	case KeyUp, KeyDown, KeyEsc:
		if ed.editing {
			ed.editing = false
			if e.Kind == KeyEsc {
				return
			}
		}
	case KeyEnter:
		if ed.editing {
			ed.editing = false
			return
		}
		switch ed.field {
		case fTime, fDays:
			ed.editing = true
			return
		case fRepeat, fSound, fFade, fProfile: // a list to pick from
			m.alarmDropdown(ed)
			return
		}
	case KeyLeft, KeyRight:
		if !ed.editing {
			return
		}
	case KeyPgUp, KeyPgDn:
		if !ed.editing || ed.field != fTime {
			return
		}
	}
	switch e.Kind {
	case KeyUp, KeyDown:
		step := 1
		if e.Kind == KeyUp {
			step = -1
		}
		for f := ed.field + step; f >= fTime && f <= fSave; f += step {
			if m.fieldShown(ed, f) {
				ed.field = f
				break
			}
		}
	case KeyEsc: // closes the editor (asks first when something changed)
		if ed.unsaved {
			m.ask("Discard the changes to this alarm?", func(m *Model) { m.closeEditor() })
		} else {
			m.closeEditor()
		}
	case KeyEnter, KeyLeft, KeyRight:
		left := e.Kind == KeyLeft
		switch ed.field {
		case fTime:
			if e.Kind == KeyEnter {
				ed.typing, ed.text = true, ""
				return
			}
			t, err := time.Parse("15:04", ed.Time)
			if err != nil {
				t, _ = time.Parse("15:04", "07:00")
			}
			d := 15 * time.Minute
			if left {
				d = -d
			}
			ed.Time = t.Add(d).Format("15:04")
			ed.unsaved = true
		case fRepeat:
			i := 0
			for j, n := range repeatNames {
				if n == ed.repeat {
					i = j
				}
			}
			if e.Kind != KeyEnter {
				if left {
					i = (i + len(repeatNames) - 1) % len(repeatNames)
				} else {
					i = (i + 1) % len(repeatNames)
				}
			}
			ed.setRepeat(repeatNames[i])
		case fDays:
			if left {
				ed.day = (ed.day+5)%7 + 1
			} else if e.Kind == KeyRight {
				ed.day = ed.day%7 + 1
			}
			if e.Kind == KeyEnter {
				ed.toggleDay(ed.day % 7)
			}
		case fLabel:
			if e.Kind == KeyEnter {
				ed.typing, ed.text = true, ""
			}
		case fSunrise:
			if e.Kind != KeyLeft || !ed.Sunrise {
				ed.Sunrise = !ed.Sunrise
			}
			ed.unsaved = true
		case fSound:
			opts := m.soundOptions(ed)
			i := 0
			for j, s := range opts {
				if s.id == ed.Sound {
					i = j
				}
			}
			if e.Kind != KeyEnter {
				if left {
					i = (i + len(opts) - 1) % len(opts)
				} else {
					i = (i + 1) % len(opts)
				}
			}
			ed.Sound = opts[i].id
			ed.unsaved = true
		case fFade:
			if left {
				ed.Fade = max(0, ed.Fade-1)
			} else if e.Kind == KeyRight {
				ed.Fade = min(len(fadeNames)-1, ed.Fade+1)
			}
			ed.unsaved = true
		case fSave:
			if e.Kind == KeyEnter {
				m.saveAlarm()
			}
		}
	case KeyPgUp, KeyPgDn:
		t, _ := time.Parse("15:04", ed.Time)
		if e.Kind == KeyPgUp {
			ed.Time = t.Add(time.Hour).Format("15:04")
		} else {
			ed.Time = t.Add(-time.Hour).Format("15:04")
		}
		ed.unsaved = true
	case KeyRune:
		switch {
		case ed.field == fDays && e.R >= '1' && e.R <= '7':
			d := int(e.R - '0') // 1 = Mon ... 6 = Sat, 7 = Sun, as drawn
			if d == 7 {
				d = 0
			}
			ed.toggleDay(d)
		case ed.field == fLabel:
			// a letter starts the label with it
			ed.typing, ed.text = true, string(e.R)
		case ed.field == fTime && e.R >= '0' && e.R <= '9':
			ed.typing, ed.text = true, string(e.R)
		}
	}
}

// toggleDay flips a weekday (0 = Sunday ... 6 = Saturday) in the days.
func (ed *alarmEdit) toggleDay(d int) {
	for i, x := range ed.Days {
		if x == d {
			ed.Days = append(ed.Days[:i], ed.Days[i+1:]...)
			ed.repeat, ed.unsaved = repeatOf(ed.Days), true
			return
		}
	}
	ed.Days = append(ed.Days, d)
	ed.repeat, ed.unsaved = repeatOf(ed.Days), true
}

// saveAlarm puts the edited alarm in the list (a new one at the end) and
// asks the app to store the whole list.
func (m *Model) saveAlarm() {
	ed := m.Alm.Edit
	a := ed.Alarm
	a.On, a.Skip = true, ""
	var rows []Alarm
	if m.Alarms != nil {
		rows = m.Alarms.Alarms
	}
	list := make([]Alarm, 0, len(rows)+1)
	for _, x := range rows {
		if x.ID != a.ID {
			list = append(list, x)
		}
	}
	list = append(list, a)
	m.Alarms = m.Alarms.withList(list)
	m.Act = actSaveAlarms
	m.closeEditor()
}

func (m *Model) alarmHead() (head, sub string) {
	al := m.Alarms
	if al == nil {
		return "", ""
	}
	when := func(at string) string {
		t, err := time.Parse(time.RFC3339, at)
		if err != nil {
			return at
		}
		t = t.In(m.Now.Location())
		y1, m1, d1 := m.Now.Date()
		y2, m2, d2 := t.Date()
		days := int(time.Date(y2, m2, d2, 12, 0, 0, 0, time.UTC).Sub(time.Date(y1, m1, d1, 12, 0, 0, 0, time.UTC)).Hours() / 24)
		day := t.Format("Monday")
		switch days {
		case 0:
			day = "today"
		case 1:
			day = "tomorrow"
		}
		return day + " " + m.alarmClock(t.Format("15:04")) + " (in " + untilText(t.Sub(m.Now)) + ")"
	}
	switch {
	case al.Ringing:
		return "Ringing now", "The alarm button stops it, any other button snoozes it."
	case al.AllOff:
		return "All alarms off", "Nothing rings until you switch them back on."
	case al.TimeKnown != nil && !*al.TimeKnown:
		return "Waiting for the time", "The clock doesn't know the time yet (after a power cut); alarms ring once it does."
	case al.SnoozedUntil != "":
		return "Snoozed", "Rings again " + when(al.SnoozedUntil)
	case al.Next != nil && al.Next.At != "":
		sub := when(al.Next.At)
		if al.Next.Label != "" {
			sub += " · " + al.Next.Label
		}
		return "Next alarm", sub
	case len(al.Alarms) > 0:
		return "No alarm on", ""
	}
	return "No alarms", ""
}

func alarmLabel(l string) string {
	if l == "" {
		return ""
	}
	return ", " + l
}

// drawAlarms paints the list.
// drawAlarms paints the Alarms tab: the list, and the editor beside it
// (wide) or under it (narrow; the list folds to its title when short).
func (m *Model) drawAlarms(s *Screen) {
	n := len(m.alarmRows())
	summary := strconv.Itoa(n) + " alarms"
	if n == 1 {
		summary = "1 alarm"
	}
	if m.Alm.Edit != nil && m.Alm.Sel < n {
		summary = m.alarmClock(m.alarmRows()[m.Alm.Sel].Time) + " · " + summary
	}
	list := panel{name: "Alarms", summary: summary, rows: -1, draw: m.drawAlarmList}
	if m.baseView() != ViewAlarmEdit || m.Alm.Edit == nil {
		list.rows = m.alarmListRows()
		m.drawPanels(s, []panel{list}, 0, false, 0)
		return
	}
	t := "New alarm"
	if m.Alm.Edit.ID != "" {
		t = "Edit alarm"
	}
	fields := 7
	if m.Alm.Edit.repeat == "Days" {
		fields++
	}
	if m.profileShown(m.Alm.Edit) {
		fields++
	}
	list.rows = m.alarmListRows()
	edit := panel{name: t, rows: fields + 2, col: 1, draw: m.drawAlarmEdit}
	m.drawPanels(s, []panel{list, edit}, 1, s.W >= 100, 0)
}

// drawAlarmList paints the next alarm and the list; the window follows
// the chosen alarm.
func (m *Model) drawAlarmList(s *Screen) {
	p := m.palette()
	W := s.W
	head, sub := m.alarmHead()
	ha := p.val | Bold
	if m.Alarms != nil && (m.Alarms.AllOff || (m.Alarms.TimeKnown != nil && !*m.Alarms.TimeKnown)) {
		ha = p.err | Bold
	}
	x := s.Write(0, 0, Cut(head, W-1), ha)
	if sub != "" && W-x > 4 {
		s.Write(x+2, 0, Cut(sub, W-x-2), p.dim)
	}
	rows := m.alarmRows()
	bs := m.alarmButtons()
	y := 2
	if w := m.alarmRadioWarn(); w != "" {
		s.Write(0, 1, Cut(w, W-1), C(CWarn))
		y = 3
	}
	room := max(1, s.H-y-len(bs)-1)
	end := y + room
	first := window(min(m.Alm.Sel, len(rows)-1), len(rows), room)
	for i := first; i < len(rows); i++ {
		a := rows[i]
		if y >= end {
			break
		}
		mark, a2 := "  ", Attr(0)
		if i == m.Alm.Sel && m.View == ViewAlarms {
			mark, a2 = "> ", p.sel
		}
		ii := i
		m.click(s, 0, y, W, func(m *Model) {
			if m.View == ViewAlarms {
				m.Alm.Sel = ii
			}
		})
		s.Write(1, y, mark, a2)
		glyph, ga := m.switchGlyph(a.On), p.val // an alarm's on/off is a switch
		if !a.On {
			ga = p.dim
		}
		gx := s.Write(3, y, glyph, ga) + 1 // "( ●)" or ASCII's wider "[OFF]"
		s.Write(max(8, gx), y, Pad(m.alarmClock(a.Time), 9), p.val|Bold)
		// the page's line: days · skips <day> · label · sunrise · sound · profile
		parts := []string{dayList(a.Days)}
		if parts[0] == "once" {
			parts[0] = "Once"
		}
		if a.On && m.skipping(a) {
			parts = append(parts, "skips "+skipDay(a.Skip))
		}
		if a.Label != "" {
			parts = append(parts, a.Label)
		}
		if a.Sunrise {
			parts = append(parts, "sunrise")
		}
		if !builtInSound(a.Sound) { // radio, USB or an uploaded sound
			parts = append(parts, m.soundLabel(a.Sound))
		}
		if a.Profile != "" {
			if n := m.profileName(a.Profile); n != "" {
				parts = append(parts, "profile "+n)
			} else if a.Profile == "none" {
				parts = append(parts, "no profile")
			}
		}
		if W-18 > 0 {
			s.Write(18, y, Cut(strings.Join(parts, " · "), W-18), map[bool]Attr{true: 0, false: p.dim}[a.On])
		}
		y++
	}
	if len(rows) == 0 {
		s.Write(1, y, "No alarms yet", p.dim)
		y++
	}
	y++
	for k, b := range bs {
		if y >= s.H {
			break
		}
		sel := m.View == ViewAlarms && m.Alm.Sel == len(rows)+k
		a, mark := p.val, "  "
		if sel {
			a, mark = p.sel, "> "
		}
		s.Write(0, y, mark, a)
		s.Write(2, y, Cut("[ "+b.label+"  "+string(b.key)+" ]", W-2), a)
		kk := len(rows) + k
		m.click(s, 0, y, W, func(m *Model) {
			if m.View == ViewAlarms {
				m.Alm.Sel = kk
				m.keyAlarms(Event{Kind: KeyEnter})
			}
		})
		y++
	}
}

// drawAlarmEdit paints the editor.
func (m *Model) drawAlarmEdit(s *Screen) {
	p := m.palette()
	W := s.W
	ed := m.Alm.Edit
	if ed == nil {
		return
	}
	// the fields shown; the window follows the chosen one when short
	var fs []int
	cur := 0
	for f := fTime; f <= fSave; f++ {
		if !m.fieldShown(ed, f) {
			continue
		}
		if f == ed.field {
			cur = len(fs)
		}
		fs = append(fs, f)
	}
	y, room := 1, s.H-2 // a row of air above and under the fields
	if room < len(fs) {
		y, room = 0, s.H
	}
	first := window(cur, len(fs), room)
	for _, f := range fs[first:] {
		if room == 0 {
			break
		}
		room--
		mark, a := "  ", Attr(0)
		if f == ed.field {
			mark, a = "> ", p.sel
		}
		s.Write(1, y, mark, a)
		label, value := "", ""
		switch f {
		case fTime:
			label = "Time"
			value = ed.Time
			if ed.typing {
				value = Pad(ed.text, 4)
			}
		case fRepeat:
			label, value = "Repeat", ed.repeat
		case fDays:
			label = "Days"
		case fLabel:
			label, value = "Label", ed.Label
			if ed.typing {
				value = ed.text + "_"
			}
			if value == "" {
				value = "(none)"
			}
		case fSunrise:
			label, value = "Sunrise light", onOff(float64(boolInt(ed.Sunrise)))
		case fSound:
			label = "Sound"
			value = m.soundLabel(ed.Sound)
		case fFade:
			label, value = "Fade in", fadeNames[min(len(fadeNames)-1, max(0, ed.Fade))]
		case fProfile:
			ids, labels := m.profileChoices()
			label, value = "Profile", ed.Profile
			for i, id := range ids {
				if id == ed.Profile {
					value = labels[i]
				}
			}
		case fSave:
			label = "Save"
			if ed.unsaved {
				value = "(changed)"
			}
		}
		s.Write(3, y, Pad(Cut(label, 16), 16), a)
		if f == fDays {
			// [x]Mon [ ]Tue ...: the day under the cursor in reverse
			x := 20
			for i := 1; i <= 7 && x+7 <= W; i++ {
				d := i % 7 // 1..6 = Mon..Sat, 0 = Sun
				box := "[ ]"
				for _, z := range ed.Days {
					if z == d {
						box = "[x]"
					}
				}
				da := Attr(0)
				if i == ed.day && ed.editing && ed.field == fDays { // the day cursor shows while choosing days
					da = p.sel
				}
				s.Write(x, y, box+"", da)
				s.Write(x+3, y, dayNames[d]+" ", da)
				x += 8
			}
			y++
			continue
		}
		va := p.val
		if f == ed.field && ed.editing { // being changed: the arrows say it turns
			if m.U() {
				value = "‹ " + value + " ›"
			} else {
				value = "< " + value + " >"
			}
			va = p.sel
		}
		if W-20 > 0 {
			s.Write(20, y, Cut(value, W-20), va)
		}
		y++
	}
}

var alarmsHints = "Enter on/off   s skip   c cancel snooze   e edit   n new   d delete   Esc back"
var alarmEditHints = "Up/Down field   Left/Right change   Enter type/toggle   p play sound   Esc back"

// setRepeat chooses a repeat and the days that go with it.
func (ed *alarmEdit) setRepeat(r string) {
	ed.repeat = r
	switch r {
	case "Once":
		ed.Days = nil
	case "Every day":
		ed.Days = []int{0, 1, 2, 3, 4, 5, 6}
	case "Weekdays":
		ed.Days = []int{1, 2, 3, 4, 5}
	case "Weekends":
		ed.Days = []int{0, 6}
	case "Days":
		if len(ed.Days) == 0 {
			ed.Days = []int{1, 2, 3, 4, 5}
		}
	}
	ed.unsaved = true
}

// alarmDropdown opens the chosen field's list (repeat, sound, fade in).
func (m *Model) alarmDropdown(ed *alarmEdit) {
	switch ed.field {
	case fRepeat:
		cur := 0
		for i, n := range repeatNames {
			if n == ed.repeat {
				cur = i
			}
		}
		m.dropdown("Repeat", repeatNames, cur, func(m *Model, i int) {
			if ed := m.Alm.Edit; ed != nil {
				ed.setRepeat(repeatNames[i])
			}
		})
	case fSound:
		opts := m.soundOptions(ed)
		labels, cur := make([]string, len(opts)), 0
		for i, o := range opts {
			labels[i] = o.label
			if o.id == ed.Sound {
				cur = i
			}
		}
		m.dropdown("Sound", labels, cur, func(m *Model, i int) {
			if ed := m.Alm.Edit; ed != nil {
				ed.Sound, ed.unsaved = opts[i].id, true
			}
		})
	case fFade:
		m.dropdown("Fade in", fadeNames, min(len(fadeNames)-1, max(0, ed.Fade)), func(m *Model, i int) {
			if ed := m.Alm.Edit; ed != nil {
				ed.Fade, ed.unsaved = i, true
			}
		})
	case fProfile:
		ids, labels := m.profileChoices()
		cur := 0
		for i, id := range ids {
			if id == ed.Profile {
				cur = i
			}
		}
		m.dropdown("Profile", labels, cur, func(m *Model, i int) {
			if ed := m.Alm.Edit; ed != nil {
				ed.Profile, ed.unsaved = ids[i], true
			}
		})
	}
}

// profileChoices: an alarm's profile choices as the web page's editor lists
// them: the default (named), none, then each profile.
func (m *Model) profileChoices() (ids, labels []string) {
	def, _ := m.cfgGet("voice.alarm_profile").(string)
	dn := "none"
	if n := m.profileName(def); n != "" {
		dn = n
	}
	ids, labels = []string{"", "none"}, []string{"Default (" + dn + ")", "None for this alarm"}
	list, _ := m.cfgGet("voice.alarm_profiles").([]any)
	for _, p := range list {
		if pm, ok := p.(map[string]any); ok {
			id, _ := pm["id"].(string)
			n, _ := pm["name"].(string)
			ids, labels = append(ids, id), append(labels, n)
		}
	}
	return ids, labels
}

// fieldShown: the editor shows this field now.
func (m *Model) fieldShown(ed *alarmEdit, f int) bool {
	return !(f == fDays && ed.repeat != "Days" || f == fProfile && !m.profileShown(ed))
}

// profileShown: the editor's Profile row, only once there are profiles or
// the alarm has one (the page's rule).
func (m *Model) profileShown(ed *alarmEdit) bool {
	list, _ := m.cfgGet("voice.alarm_profiles").([]any)
	return len(list) > 0 || ed.Profile != ""
}
