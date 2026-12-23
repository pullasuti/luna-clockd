package tui

import (
	"strings"
	"testing"
)

// The animation speed is a setting of the Clock face card, shown only while
// a digit-change style is chosen (as on the page), and Right steps it by its
// 40 ms within 80-400; the style itself is a list with Off first, whose
// options the clock can play (p).
func TestAnimRows(t *testing.T) {
	m := settingsFixture()
	rowOf := func(path string) int {
		for i, r := range m.cardFields(0) { // the Clock face card
			if r.f != nil && r.f.path == path {
				return i
			}
		}
		return -1
	}
	if rowOf("display.digit_anim_speed") != -1 {
		t.Fatal("the speed shows while the digit change is off")
	}
	// the style: nine choices, Off first; each of the others plays on the clock
	m.chooseCard(0)
	style := rowOf("display.digit_anim")
	if style == -1 {
		t.Fatal("no Digit change row")
	}
	f := m.cardFields(0)[style].f
	if len(f.opts) != 9 || f.opts[0].id != "off" || previewAction(f.path) != "digit_anim" {
		t.Fatalf("the style's choices: %v (action %q)", f.opts, previewAction(f.path))
	}
	var ids []string
	for _, o := range f.opts {
		ids = append(ids, o.id)
	}
	if strings.Join(ids, ",") != "off,slide,glitch,morph,draw,roll,fall,wipe,blink" {
		t.Errorf("the styles: %v", ids)
	}
	m.Set.Pane, m.Set.Sel = 1, style
	m.Key(Event{Kind: KeyEnter}) // the list opens on the current choice
	if m.Drop == nil || m.Drop.Cur != 0 {
		t.Fatalf("the list: %+v", m.Drop)
	}
	m.Key(Event{Kind: KeyRune, R: 'p'}) // nothing plays for Off
	if m.Act != actNone || m.Drop == nil {
		t.Fatalf("p on Off: %d %q %v", m.Act, m.ActName, m.ActValue)
	}
	for range 3 {
		m.Key(Event{Kind: KeyDown})
	}
	m.Key(Event{Kind: KeyRune, R: 'p'}) // morph, the third of the list, plays on the clock; the list stays open
	if m.Act != actAction || m.ActName != "digit_anim" || m.ActValue != 2 || m.Drop == nil {
		t.Fatalf("p on morph: %d %q %v", m.Act, m.ActName, m.ActValue)
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Drop != nil || m.cfgGet("display.digit_anim") != "morph" {
		t.Fatalf("picked: %v", m.cfgGet("display.digit_anim"))
	}
	// the speed shows under the style once one is chosen
	m = settingsFixture()
	c := fixtureConfig()
	c["display.digit_anim"] = "slide"
	m.setConfig(c)
	i := rowOf("display.digit_anim_speed")
	if i == -1 || i != style+1 {
		t.Fatalf("with a style on, the speed is row %d (the style: %d)", i, style)
	}
	m.chooseCard(0)
	m.Set.Pane, m.Set.Sel = 1, i
	m.Key(Event{Kind: KeyEnter})                                                     // start changing it: Left/Right step
	for _, k := range []Event{{Kind: KeyRight}, {Kind: KeyRight}, {Kind: KeyPgUp}} { // +40, +40, ten steps more: the limit
		m.Key(k)
	}
	if v := m.cfgGet("display.digit_anim_speed"); v != 400.0 {
		t.Errorf("after +40, +40 and ten more steps: %v", v)
	}
	m.Key(Event{Kind: KeyPgDn})
	if v := m.cfgGet("display.digit_anim_speed"); v != 80.0 {
		t.Errorf("ten steps down from the limit: %v", v)
	}
	if _, ok := m.cfgChanged()["display.digit_anim_speed"]; !ok {
		t.Errorf("the stepped speed is not among the changes: %v", m.cfgChanged())
	}
}
