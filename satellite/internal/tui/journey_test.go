package tui

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// The navigation model (W9), walked as a user would:
//   - Tab and the digits move between tabs; arrows never do
//   - Up/Down move; Enter (or Space) starts changing a value; Left/Right
//     change it only then; Enter or Esc end the change
//   - Esc goes back one level and does nothing on a tab's top level
//   - help, the palette and the clock picker return to the view they opened over

// snapshot is what a stray key must not change: the view, the values sent
// to the clock and the config being edited.
type snapshot struct {
	view    View
	act     int
	pending bool
	cfg     string
	alarm   string
	hz      int
}

func snap(m *Model) snapshot {
	s := snapshot{view: m.View, act: m.Act, pending: m.Pending != nil, cfg: fmt.Sprint(m.CfgEdit), hz: m.Play.Hz}
	if m.Alm.Edit != nil {
		s.alarm = fmt.Sprint(m.Alm.Edit.Alarm)
	}
	return s
}

func journeyModel() *Model {
	m := fixture()
	m.setConfig(fixtureConfig())
	return m
}

// On every tab's top level, the arrows and Esc never change a value or the
// tab (Left/Right move between panels; on System, Right opens the page).
func TestJourneyStrayKeysOnTopLevels(t *testing.T) {
	for _, tab := range []rune("123456") {
		m := journeyModel()
		m.Key(Event{Kind: KeyRune, R: tab})
		m.Act = actNone
		before := snap(m)
		keys := []Key{KeyLeft, KeyRight, KeyEsc, KeyLeft, KeyEsc}
		if tab == '6' {
			keys = []Key{KeyLeft, KeyEsc, KeyLeft, KeyEsc}
		}
		for _, k := range keys {
			m.Key(Event{Kind: k})
			if got := snap(m); !reflect.DeepEqual(got, before) {
				t.Fatalf("tab %c: key %d changed %+v -> %+v", tab, k, before, got)
			}
		}
	}
}

// Tab and the digits are the only way between tabs, and they work from
// every top level.
func TestJourneyTabs(t *testing.T) {
	m := journeyModel()
	order := []View{ViewDash, ViewControls, ViewAlarms, ViewPlayer, ViewSettings, ViewSystem, ViewDash}
	for i := 1; i < len(order); i++ {
		m.Key(Event{Kind: KeyTab})
		if m.View != order[i] {
			t.Fatalf("Tab %d: view %d, want %d", i, m.View, order[i])
		}
	}
	m.Key(Event{Kind: KeyBacktab})
	if m.View != ViewSystem {
		t.Fatalf("Shift-Tab goes back: %d", m.View)
	}
	for r, v := range map[rune]View{'1': ViewDash, '2': ViewControls, '3': ViewAlarms, '4': ViewPlayer, '5': ViewSettings, '6': ViewSystem} {
		m.Key(Event{Kind: KeyRune, R: r})
		if m.View != v {
			t.Fatalf("%c: view %d", r, m.View)
		}
	}
}

// Help, the palette and the picker go back to where they were opened,
// with that view's keys in the help.
func TestJourneyOverlaysReturn(t *testing.T) {
	m := journeyModel()
	for _, tab := range []rune("23456") {
		m.Key(Event{Kind: KeyRune, R: tab})
		v := m.View
		m.Key(Event{Kind: KeyRune, R: '?'})
		if m.View != ViewHelp || m.baseView() != v {
			t.Fatalf("help over %d: %d/%d", v, m.View, m.baseView())
		}
		m.Key(Event{Kind: KeyEsc})
		if m.View != v {
			t.Fatalf("help closes back to %d, got %d", v, m.View)
		}
		m.Key(Event{Kind: KeyRune, R: ':'})
		m.Key(Event{Kind: KeyEsc})
		if m.View != v {
			t.Fatalf("palette closes back to %d, got %d", v, m.View)
		}
	}
	m.Key(Event{Kind: KeyRune, R: '1'})
	m.Key(Event{Kind: KeyRune, R: 'c'})
	if m.View != ViewPicker {
		t.Fatalf("c opens the picker: %d", m.View)
	}
	m.Key(Event{Kind: KeyRune, R: '?'}) // help over the picker goes back to the dashboard
	m.Key(Event{Kind: KeyEsc})
	if m.View != ViewDash {
		t.Fatalf("help over the picker: back to %d", m.View)
	}
}

// Controls: the volume changes only between Enter and Enter/Esc; moving
// off a slider ends its change.
func TestJourneyControlsEdit(t *testing.T) {
	m := journeyModel()
	m.Key(Event{Kind: KeyRune, R: '2'})
	m.Key(Event{Kind: KeyRight})
	if m.Pending != nil {
		t.Fatal("Right on the volume without Enter")
	}
	m.Key(Event{Kind: KeyRune, R: ' '}) // Space starts it too
	if !m.Ctl.Editing {
		t.Fatal("Space starts changing a slider")
	}
	m.Key(Event{Kind: KeyRight})
	if m.Pending == nil {
		t.Fatal("Right while changing the volume")
	}
	m.Key(Event{Kind: KeyEsc})
	if m.Ctl.Editing || m.View != ViewControls {
		t.Fatal("Esc ends the change and stays")
	}
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyDown})
	if m.Ctl.Editing {
		t.Fatal("moving off the slider ends its change")
	}
	if k := m.bindings(); k[0].Label != "choose" {
		t.Fatalf("keys after the change: %+v", k)
	}
}

// The alarm editor: arrows change a field only while it is being changed;
// Esc ends the change, then closes (asking when something changed).
func TestJourneyAlarmEditor(t *testing.T) {
	m := journeyModel()
	m.Key(Event{Kind: KeyRune, R: '3'})
	m.Key(Event{Kind: KeyRune, R: 'e'})
	ed := m.Alm.Edit
	if ed == nil {
		t.Fatal("e opens the editor")
	}
	m.Act = actNone // the editor's sound lists, asked for once
	t0 := ed.Time
	for _, f := range []int{fTime, fRepeat, fSound, fFade} {
		ed.field = f
		before := snap(m)
		m.Key(Event{Kind: KeyLeft})
		m.Key(Event{Kind: KeyRight})
		if got := snap(m); !reflect.DeepEqual(got, before) {
			t.Fatalf("field %d: an arrow outside an edit changed it", f)
		}
	}
	ed.field = fTime
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyRight})
	if ed.Time == t0 || !ed.editing {
		t.Fatal("Right while changing the time")
	}
	if b := m.bindings(); b[1].Label != "done" {
		t.Fatalf("keys while changing: %+v", b)
	}
	m.Key(Event{Kind: KeyEsc})
	if ed.editing || m.View != ViewAlarmEdit {
		t.Fatal("the first Esc ends the change")
	}
	m.Key(Event{Kind: KeyEsc})
	if m.Dlg == nil {
		t.Fatal("Esc with a changed alarm asks first")
	}
	m.Key(Event{Kind: KeyEsc})
	if m.View != ViewAlarmEdit {
		t.Fatal("Esc on the question keeps the editor")
	}
	m.Key(Event{Kind: KeyEsc})
	m.Key(Event{Kind: KeyRune, R: 'y'}) // yes, discard (Enter would be Cancel: chosen first)
	if m.View != ViewAlarms {
		t.Fatalf("discarding goes back to the list: %d", m.View)
	}
}

// Settings: Left never traps (back to the cards); a value changes only
// while being changed; Esc goes one level back and stays on the tab.
func TestJourneySettings(t *testing.T) {
	m := journeyModel()
	m.Key(Event{Kind: KeyRune, R: '5'})
	m.Key(Event{Kind: KeyRight})
	if m.Set.Pane != 1 {
		t.Fatal("Right opens the fields")
	}
	m.Set.Sel = 6 // a number
	before := snap(m)
	m.Key(Event{Kind: KeyRight})
	if got := snap(m); !reflect.DeepEqual(got, before) {
		t.Fatal("Right on a number without Enter")
	}
	m.Key(Event{Kind: KeyLeft})
	if m.Set.Pane != 0 {
		t.Fatal("Left goes back to the cards")
	}
	m.Key(Event{Kind: KeyEnter})
	m.Set.Sel = 6
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyRight})
	if reflect.DeepEqual(snap(m), before) {
		t.Fatal("Right while changing a number")
	}
	m.Key(Event{Kind: KeyRune, R: '1'})
	if m.View != ViewSettings {
		t.Fatal("a digit while changing a number is the number, not a tab")
	}
	m.Key(Event{Kind: KeyEsc}) // drops the typed number
	m.Key(Event{Kind: KeyEsc}) // the cards
	m.Key(Event{Kind: KeyEsc}) // nothing
	if m.View != ViewSettings || m.Set.Pane != 0 || m.Set.Editing || m.Set.Typing {
		t.Fatalf("Esc steps back and stays: view %d pane %d", m.View, m.Set.Pane)
	}
}

// Player: arrows never tune; - and + do.
func TestJourneyPlayerTune(t *testing.T) {
	m := journeyModel()
	m.Key(Event{Kind: KeyRune, R: '4'})
	m.Play.Radio = &Radio{Found: true, Band: []int{87500000, 108000000}}
	m.Play.Hz = 91200000
	m.Key(Event{Kind: KeyLeft})
	m.Key(Event{Kind: KeyRight})
	if m.Play.Hz != 91200000 {
		t.Fatal("arrows tuned the radio")
	}
	m.Key(Event{Kind: KeyRune, R: '+'})
	if m.Play.Hz != 91300000 {
		t.Fatalf("+ tunes up: %d", m.Play.Hz)
	}
}

// A value being changed shows it: the arrows around it and "done" in the
// hints; it goes when the change ends.
func TestJourneyEditingShows(t *testing.T) {
	m := journeyModel()
	m.Key(Event{Kind: KeyRune, R: '5'})
	m.Key(Event{Kind: KeyRight})
	m.Set.Sel = 6
	m.Key(Event{Kind: KeyEnter})
	if out := draw(m, 80, 24); !strings.Contains(out, "‹ 1/16 ›") || !strings.Contains(out, "or Esc done") {
		t.Fatalf("settings while changing:\n%s", out)
	}
	m.Key(Event{Kind: KeyEsc})
	if out := draw(m, 80, 24); strings.Contains(out, "‹ 1/16 ›") {
		t.Fatalf("settings after the change:\n%s", out)
	}
	m.Key(Event{Kind: KeyRune, R: '3'})
	m.Key(Event{Kind: KeyRune, R: 'e'})
	m.Key(Event{Kind: KeyEnter})
	if out := draw(m, 80, 24); !strings.Contains(out, "‹ 07:00 ›") || !strings.Contains(out, "done") {
		t.Fatalf("alarm editor while changing:\n%s", out)
	}
	m = journeyModel()
	m.Key(Event{Kind: KeyRune, R: '2'})
	m.Key(Event{Kind: KeyEnter})
	if out := draw(m, 80, 24); !strings.Contains(out, "change, ⏎ done") {
		t.Fatalf("controls while changing:\n%s", out)
	}
}

// Narrow screens fold the panel you came from to a title line: the list
// stays on screen instead of vanishing.
func TestJourneyNarrowFolds(t *testing.T) {
	m := journeyModel()
	m.Key(Event{Kind: KeyRune, R: '3'})
	m.Key(Event{Kind: KeyRune, R: 'e'})
	if out := draw(m, 40, 12); !strings.Contains(out, "▸ Alarms · 07:00") || !strings.Contains(out, "Edit alarm") {
		t.Fatalf("the editor folds the list, keeps it:\n%s", out)
	}
	m = journeyModel()
	m.Key(Event{Kind: KeyRune, R: '5'})
	m.Key(Event{Kind: KeyRight})
	if out := draw(m, 40, 12); !strings.Contains(out, "▸ Cards · Clock face") {
		t.Fatalf("settings fields keep the cards as a title:\n%s", out)
	}
	m = journeyModel()
	m.Key(Event{Kind: KeyRune, R: '6'})
	m.Key(Event{Kind: KeyEnter})
	if out := draw(m, 40, 12); !strings.Contains(out, "▸ System · Logs") {
		t.Fatalf("a system page keeps the menu as a title:\n%s", out)
	}
	m.Key(Event{Kind: KeyLeft})
	if m.Sys.In || m.Sys.Page != sysLogs {
		t.Fatalf("Left from a page: the menu, the page still shown (page %d)", m.Sys.Page)
	}
}

// A click lands on the row a panel drew, wherever the layout put it.
func TestJourneyClickPanels(t *testing.T) {
	m := journeyModel()
	m.Key(Event{Kind: KeyRune, R: '2'})
	out := draw(m, 120, 30)
	y := -1
	for i, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "Night light") {
			y = i
		}
	}
	m.Click(Event{Kind: EventMouse, X: 70, Y: y, Button: 0}, 120, 30)
	if m.Ctl.Sel != ctlIndex(m, "night_light") {
		t.Fatalf("a click on Night light (row %d) chooses it: sel %d", y, m.Ctl.Sel)
	}
}

// System: moving through the menu shows each page at once (no Enter);
// a page's actions are buttons inside it, reached with Down, pressed with
// Enter, their letter a shortcut.
func TestJourneySystemMenuAndButtons(t *testing.T) {
	m := journeyModel()
	m.Key(Event{Kind: KeyRune, R: '6'})
	if m.Sys.Page != sysLogs || m.Sys.In || m.Act != actSysLoad {
		t.Fatalf("the tab shows the first page beside the menu: page %d act %d", m.Sys.Page, m.Act)
	}
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyDown})
	if m.Sys.Page != sysUpdate || m.Sys.In || m.Act != actSysLoad {
		t.Fatalf("Down shows the next pages: page %d", m.Sys.Page)
	}
	m.Sys.Update, m.Sys.Loaded = &UpdateInfo{Version: "1.7.5"}, true
	m.Sys.Update.Online.Enabled, m.Sys.Update.Online.Available, m.Sys.Update.Online.Latest = true, true, "1.7.6"
	if out := draw(m, 100, 30); !strings.Contains(out, "[ Check now  c ]") {
		t.Fatalf("the page's buttons show beside the menu:\n%s", out)
	}
	m.Key(Event{Kind: KeyEnter})
	m.Act = actNone
	m.Key(Event{Kind: KeyEnter}) // the first button: Check now
	if m.Act != actUpdateOp || m.ActName != "check" {
		t.Fatalf("Enter on Check now: %d %q", m.Act, m.ActName)
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actUpdateOp || m.ActName != "download" {
		t.Fatalf("Enter on Download: %d %q", m.Act, m.ActName)
	}
}

// A dropdown: the current value marked, Esc keeps it, a click picks.
func TestJourneyDropdown(t *testing.T) {
	m := journeyModel()
	m.Key(Event{Kind: KeyRune, R: '3'})
	m.Key(Event{Kind: KeyRune, R: 'e'})
	ed := m.Alm.Edit
	ed.field = fFade
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || m.Drop.Cur != 0 || m.Drop.Title != "Fade in" {
		t.Fatalf("Enter on Fade in opens its list: %+v", m.Drop)
	}
	out := draw(m, 80, 24)
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyEsc})
	if m.Drop != nil || ed.Fade != 0 {
		t.Fatal("Esc keeps the old value")
	}
	m.Key(Event{Kind: KeyEnter})
	out = draw(m, 80, 24)
	y := -1
	for i, l := range strings.Split(out, "\n") {
		if strings.Contains(l, fadeNames[2]) {
			y = i
		}
	}
	x := strings.Index(strings.Split(out, "\n")[y], fadeNames[2])
	m.Click(Event{Kind: EventMouse, X: x, Y: y}, 80, 24)
	if m.Drop != nil || ed.Fade != 2 {
		t.Fatalf("a click picks: fade %d", ed.Fade)
	}
}

// Overlays draw over the tab they were opened on and nothing else (the
// palette once painted Home under itself, over the open tab).
func TestJourneyOverlayKeepsTab(t *testing.T) {
	for _, tab := range []rune("23456") {
		m := journeyModel()
		m.Key(Event{Kind: KeyRune, R: tab})
		base := draw(m, 100, 30)
		for _, open := range []rune{':', '?'} {
			m.Key(Event{Kind: KeyRune, R: open})
			got := draw(m, 100, 30)
			// rows the overlay doesn't cover stay as the tab drew them
			bl, gl := strings.Split(base, "\n"), strings.Split(got, "\n")
			for _, y := range []int{1, len(bl) - 4} {
				if bl[y] != gl[y] {
					t.Fatalf("tab %c, overlay %c: row %d changed:\n%s\n%s", tab, open, y, bl[y], gl[y])
				}
			}
			if strings.Contains(got, "╭─ Clock ─") || strings.Contains(got, "╭─ Assistant ─") {
				t.Fatalf("tab %c, overlay %c: Home drawn under it:\n%s", tab, open, got)
			}
			m.Key(Event{Kind: KeyEsc})
		}
	}
}
