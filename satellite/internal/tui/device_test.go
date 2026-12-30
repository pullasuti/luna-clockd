package tui

import (
	"slices"
	"strings"
	"testing"

	"lenovo-satellite/internal/faceimg"
)

// The Smart Clock with Alexa as its status tells it (board "iris", the night
// light and the USB socket in "without"): no night light control, no night
// light or USB drive settings, no classic colour presets in the picker; and
// every view draws. The Essential, and a status that names no board, are as
// before.
func TestIrisDevice(t *testing.T) {
	m := settingsFixture()
	m.Status.Board, m.Status.Without = "iris", []string{"usb", "nightlight"}
	if !m.oneColourLEDs() || !m.without(partNightLight) || !m.without(partUSB) || m.without("proximity") {
		t.Fatalf("the device: one colour %v, without night light %v usb %v", m.oneColourLEDs(), m.without(partNightLight), m.without(partUSB))
	}

	// the settings: the night light's three and the USB drive's are gone
	// (the night light is on in the fixture, so they would show), the rest
	// stays, the filter lists them neither
	hidden := []string{"leds.speak_night_light", "night.night_light", "night.night_light_level", "dlna.server"}
	has := settingPaths(m)
	for _, p := range hidden {
		if slices.Contains(has, p) {
			t.Errorf("%s listed", p)
		}
	}
	for _, p := range []string{"leds.brightness", "leds.animate", "night.display", "night.display_brightness", "dlna.renderer"} {
		if !slices.Contains(has, p) {
			t.Errorf("%s missing", p)
		}
	}
	for _, q := range []string{"night", "light", "usb", "dlna"} {
		m.Set.Filter = q
		for _, p := range settingPaths(m) {
			if slices.Contains(hidden, p) {
				t.Errorf("filter %q lists %s", q, p)
			}
		}
	}
	m.Set.Filter = ""

	// the colour picker: the two whites, no classic set; a pick sets the colour
	for i, c := range settingsCards {
		if c.name == "Status LEDs" {
			m.chooseCard(i)
		}
	}
	m.Set.Pane = 1
	for i, r := range m.settingsRows() {
		if r.f.path == "leds.listening" {
			m.Set.Sel = i
		}
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || !slices.Equal(m.Drop.Opts, []string{"White", "White, dim", "Custom colour…", "Off", "Show it on the clock"}) {
		t.Fatalf("the picker: %+v", m.Drop)
	}
	if m.Drop.Cur != 0 { // the fixture's listening colour is white
		t.Errorf("the current one not ticked: %d", m.Drop.Cur)
	}
	pick(t, m, "White, dim")
	if v := m.cfgGet("leds.listening"); v != "#333333" {
		t.Errorf("picked %v", v)
	}

	// the controls: no night light slider, not drawn, and the navigation
	// skips it
	m.View = ViewControls
	if c := m.controls()[ctlIndex(m, "night_light")]; c.available(m) {
		t.Error("the night light control is available")
	}
	m.Ctl.Sel = ctlIndex(m, "dnd")
	m.Key(Event{Kind: KeyUp})
	if name := m.controls()[m.Ctl.Sel].name; name == "night_light" {
		t.Errorf("Up landed on %s", name)
	}
	for _, size := range [][2]int{{80, 24}, {40, 12}, {120, 40}} {
		m.Ctl.Sel = ctlIndex(m, "volume")
		if got := rawText(m, size[0], size[1]); strings.Contains(got, "Night light") {
			t.Errorf("%dx%d: the night light drawn:\n%s", size[0], size[1], got)
		}
	}

	// every view draws with the live face of that clock (its second small
	// pair, its four reported LEDs), in each face mode
	m.LiveFace = &faceimg.Face{Live: true, Brightness: 10, A: [6]int{0x06, 0x5b, 0x7f, 0x3f, 0x06, 0x7f}, B: [6]int{0x3f, 0x06, 0x08, 0x10, 0x01, 0x04},
		LEDs: [][3]int{{255, 255, 255}, {255, 255, 255}, {255, 255, 255}, {255, 255, 255}}}
	m.LiveFaceAt = m.Now
	for mode := FaceText; mode <= FaceTime; mode++ {
		m.FaceMode = mode
		for _, v := range []View{ViewDash, ViewControls, ViewAlarms, ViewPlayer, ViewSettings, ViewSystem} {
			m.View = v
			for _, size := range [][2]int{{80, 24}, {40, 12}, {110, 30}} {
				draw(m, size[0], size[1])
			}
		}
	}
	// the live face shows the clock's big digits (0 2 here) and the LEDs
	m.View, m.FaceMode = ViewDash, FaceText
	if got := rawText(m, 110, 30); !strings.Contains(got, "AM") || !strings.Contains(got, "PM") {
		t.Errorf("the face:\n%s", got)
	}

	// the Essential, and a status that names no board (an older clockd): as before
	for _, board := range []string{"", "luna"} {
		e := settingsFixture()
		e.Status.Board = board
		if e.oneColourLEDs() || e.without(partNightLight) || len(e.ledChoices()) != len(ledPresets) {
			t.Errorf("%q: changed", board)
		}
		if has := settingPaths(e); !slices.Contains(has, "night.night_light") || !slices.Contains(has, "leds.speak_night_light") || !slices.Contains(has, "dlna.server") {
			t.Errorf("%q: a setting hidden", board)
		}
		e.View = ViewControls
		if c := e.controls()[ctlIndex(e, "night_light")]; !c.available(e) || !strings.Contains(rawText(e, 80, 24), "Night light") {
			t.Errorf("%q: the night light control", board)
		}
	}

	// the Echo Dots have no night light either, but their status does not
	// say so in "without" (the page goes by the missing face), and their ring
	// takes the classic sets: as before
	d := settingsFixture()
	d.Status.Board, d.Status.Without = "halo", []string{"usb", "proximity", "soc_temp"}
	if d.oneColourLEDs() || d.without(partNightLight) || len(d.ledChoices()) != len(ledPresets) {
		t.Error("the Echo Dots changed")
	}
}

// settingPaths: the settings the screens list now.
func settingPaths(m *Model) []string {
	var ps []string
	for _, r := range m.allSettingsRows() {
		if r.f != nil {
			ps = append(ps, r.f.path)
		}
	}
	return ps
}
