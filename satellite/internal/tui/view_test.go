package tui

import (
	"slices"

	"lenovo-satellite/internal/faceimg"

	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden screens")

// fixture is a clock like the test bed, with nothing private in it: the
// 80x24 picture of it is the golden file.
func fixture() *Model {
	dbm := -43
	ambient := 64.0
	eet := 2 * 3600
	m := NewModel(StyleTrue, true, false, true)
	m.Host = "192.0.2.10:80"
	m.Now = time.Date(2026, 11, 30, 11, 6, 30, 0, time.FixedZone("EET", eet))
	m.StatusAt = m.Now.Add(-90 * time.Second)
	m.Status = &Status{
		Version:           "1.7.5",
		LocalTime:         "2026-11-30 11:05:00 EET",
		UTCOffset:         &eet,
		Timezone:          "Europe/Helsinki",
		TimezoneKnown:     true,
		TimeSource:        "homeassistant",
		LastSync:          true,
		LastSyncAge:       3480,
		HaConnected:       true,
		HaClient:          "Home Assistant 2026.11.3",
		State:             "idle",
		MicAlive:          true,
		WakeWords:         []string{"okay nabu"},
		Volume:            0.43,
		NightLight:        10, // 0..255
		IP:                []string{"192.0.2.10"},
		EsphomeName:       "kitchen-clock",
		WeatherAge:        3480,
		WeatherEntity:     "weather.home",
		LastSyncSource:    "homeassistant",
		WeatherCondition:  "cloudy",
		WeatherTemp:       "1 °C", // clockd sends it with the unit
		AmbientLight:      &ambient,
		DisplayBrightness: 1,
		DisplayOff:        false,
		NightActive:       true,
		Sunset:            "14:52",
		Sunrise:           "09:39",
		Uptime:            4080,
		ClockdUptime:      3720,
		Load:              "0.91 0.99 1.00",
		MemTotalMB:        480,
		MemAvailableMB:    401,
		SocTemp:           44.0,
		WifiDbm:           &dbm,
	}
	m.SSID = "home"
	m.Alarms = &Alarms{Alarms: []Alarm{{ID: "a1", Time: "07:00", Days: []int{1, 2, 3, 4, 5}, On: true}}}
	m.Alarms.Next = &Next{At: "2026-12-01T07:00:00+02:00", ID: "a1"}
	m.Clocks = []Peer{
		{ID: "lenovo-clock-10", Name: "Kitchen clock", Version: "1.7.5", URL: "http://192.0.2.10/", Self: true, Online: true, Kind: "clock"},
		{ID: "halo-11", Name: "Echo Dot 7A8B", Label: "Living room", Version: "1.9.0", URL: "http://192.0.2.11/", Online: true, Kind: "dot"},
	}
	m.Cfg = &Config{}
	m.Cfg.Config.Display.Clock24h = true
	m.Hist.Temp = []float64{43.1, 43.4, 43.9, 44.0, 43.7, 43.2, 43.5, 44.0}
	m.Hist.Load = []float64{0.5, 0.8, 1.2, 0.9, 0.7, 0.6, 0.91, 0.99}
	return m
}

// draw renders the model; a dim cell (an unlit segment, a hint) shows as a
// faint mark, so the golden files tell lit and unlit segments apart.
// rawText: the screen's text as drawn (draw marks dim dots for the goldens).
func rawText(m *Model, w, h int) string {
	s := NewScreen(w, h)
	m.Draw(s)
	return s.Text()
}

func draw(m *Model, w, h int) string {
	s := NewScreen(w, h)
	m.Draw(s)
	lines := strings.Split(s.Text(), "\n") // a blank last row leaves a trailing "" after it: fine
	for y := 0; y < s.H; y++ {
		row := []rune(lines[y])
		for x := range row {
			// an unlit segment (dim _, | or .) shows faint; dim text stays
			// readable, as on a terminal
			if s.c[y*s.W+x].Attr&Dim != 0 && strings.ContainsRune("_|.", row[x]) {
				row[x] = '·'
			}
			// an unlit block segment (the ghost colour) shows as a light shade
			if int(s.c[y*s.W+x].Attr>>8) == CGhost {
				row[x] = '░'
			}
		}
		lines[y] = string(row)
	}
	if len(lines) > s.H {
		lines = lines[:s.H]
	}
	return strings.Join(lines, "\n") + "\n"
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".txt")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden file (run go test -update): %v", err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n--- got\n%s--- want\n%s", name, got, want)
	}
}

// The dashboard at the sizes a terminal comes in: the layout must keep every
// line in order and lose only what does not fit.
func TestDashboardGolden(t *testing.T) {
	cases := []struct {
		name string
		w, h int
	}{
		{"dash-80x24", 80, 24},
		{"dash-40x12", 40, 12},
		{"dash-120x40", 120, 40},
		{"dash-140x30", 140, 30},
	}
	for _, c := range cases {
		golden(t, c.name, draw(fixture(), c.w, c.h))
	}
	// 12-hour clock, dim digits at night
	m := fixture()
	m.Cfg.Config.Display.Clock24h = false
	m.Status.LocalTime = "2026-11-30 00:05:00 EET"
	golden(t, "dash-80x24-12h", draw(m, 80, 24))
}

// Overlays sit in a frame over the dashboard.
func TestOverlayGolden(t *testing.T) {
	m := fixture()
	m.View, m.Pick = ViewPicker, 1
	golden(t, "picker-80x24", draw(m, 80, 24))
	m = fixture()
	m.View = ViewHelp
	golden(t, "help-80x24", draw(m, 80, 24))
	m = fixture()
	m.View = ViewHelp
	golden(t, "help-40x12", draw(m, 40, 12))
	m = fixture()
	m.Status = nil
	golden(t, "connecting-60x20", draw(m, 60, 20))
	m.Status = nil
	m.Err = "192.0.2.10:80: no answer in time"
	golden(t, "error-60x20", draw(m, 60, 20))
}

// The login view: before, while a code waits, and with a password typed.
func TestLoginGolden(t *testing.T) {
	m := fixture()
	m.View = ViewLogin
	m.Login = Login{Host: m.Host}
	golden(t, "login-80x12", draw(m, 80, 12))
	m.Login = Login{Host: m.Host, Running: true, Code: "1234", Left: 42}
	golden(t, "login-waiting-80x12", draw(m, 80, 12))
	m.Login = Login{Host: m.Host, Pw: true, Typing: true, Text: "hunter2"}
	golden(t, "login-typing-80x12", draw(m, 80, 12))
	m.Login = Login{Host: m.Host, Info: "wrong password", Err: true}
	golden(t, "login-wrong-80x12", draw(m, 80, 12))
}

// The views behind the number keys.
func TestViewsGolden(t *testing.T) {
	m := fixture()
	m.Status.NowPlaying = &NowPlaying{Source: "Music Assistant", Title: "Song for someone", Detail: "U2"}
	m.View, m.Ctl.Sel = ViewControls, 0
	golden(t, "controls-80x24", draw(m, 80, 24))
	golden(t, "controls-40x12", draw(m, 40, 12))
	m.View, m.Ctl.Sel = ViewControls, 1
	m.Ctl.Local = map[string]float64{"volume": 0.6}
	m.Ctl.local = m.Now
	golden(t, "controls-80x24-sel1", draw(m, 80, 24))
	m = fixture()
	m.Alarms.Alarms = append(m.Alarms.Alarms, Alarm{ID: "a2", Time: "09:30", Days: []int{0, 6}, On: false, Label: "Slow", Skip: "2026-12-05"})
	m.Alarms.SnoozedUntil = "2026-12-01T07:15:00+02:00"
	m.View, m.Alm.Sel = ViewAlarms, 1
	golden(t, "alarms-80x24", draw(m, 80, 24))
	golden(t, "alarms-40x12", draw(m, 40, 12))
	m = fixture()
	m.editAlarm(m.Alarms.Alarms[0])
	golden(t, "alarm-edit-80x24", draw(m, 80, 24))
	golden(t, "alarm-edit-40x12", draw(m, 40, 12))
	m.Alm.Edit.repeat, m.Alm.Edit.field = "Days", fDays
	golden(t, "alarm-edit-days-80x24", draw(m, 80, 24))
	m = fixture()
	m.View = ViewPlayer
	m.Play = PlayerUI{Loaded: true, Sel: 1,
		USB:   &USB{Mode: "host", Device: "/dev/sda1", Mounted: true},
		Lib:   &Library{Count: 2, Tracks: []Track{{Path: "a.mp3", Title: "Song for someone", Artist: "U2", Secs: 201}, {Path: "b.mp3", Title: "One", Artist: "U2", Secs: 266}}},
		Radio: &Radio{Stick: "RTL2838UHIDIR", Found: true, Playing: 91200000, Name: "Radio Rock", Stereo: true, Band: []int{76000000, 108000000}, Favs: []int{91200000, 95400000}, Stations: []RadioStation{{Hz: 91200000, Name: "Radio Rock"}, {Hz: 95400000}, {Hz: 87800000, Name: "Kiss"}}},
		Hz:    91200000}
	m.Status.NowPlaying = &NowPlaying{Source: "radio", Title: "Radio Rock", Detail: "91.2 MHz"}
	golden(t, "player-80x24", draw(m, 80, 24))
	golden(t, "player-40x12", draw(m, 40, 12))
}

// fixtureConfig is a clock's settings as /api/config returns them (flat,
// dotted keys; nothing private in it).
func fixtureConfig() map[string]any {
	return map[string]any{
		"display.enabled": true, "display.clock_24h": true, "display.colon_blink": true, "display.eyes": true,
		"display.startup_animation": true, "display.digit_anim": "off", "display.digit_anim_speed": 120.0, "display.auto_brightness": true, "display.brightness_min": 1.0, "display.brightness": 16.0,
		"display.ha_lost_hint": "small", "display.timer_on_face": true, "display.timer_tick": "minus", "display.scroll_ms": 250.0, "weather_entity": "weather.home",
		"leds.brightness": 100.0, "leds.animate": true, "leds.listening": "#ffffff", "leds.muted": "",
		"night.enabled": true, "night.schedule": "times", "night.start": "22:00", "night.end": "07:00", "night.fade_minutes": 1.0,
		"night.display": "dim", "night.display_brightness": 1.0, "night.night_light": "on", "night.night_light_level": 10.0,
		"dnd.schedule": "none", "chime.sound": "", "chime.quiet": "night",
		"voice.snooze_minutes": 10.0, "voice.alarm_sound": "gentle", "voice.wake_sensitivity": "slight", "voice.mic_gain_db": 0.0,
		"sendspin.enabled": true, "sendspin.name": "", "sendspin.delay_ms": 0.0,
		"radio.region": "europe", "time_source": "homeassistant", "ntp_server": "", "update_check": false, "ha_api.url": "http://192.0.2.1:8123",
	}
}

func settingsFixture() *Model {
	m := fixture()
	m.View = ViewSettings
	m.setConfig(fixtureConfig())
	return m
}

func TestSettingsGolden(t *testing.T) {
	m := settingsFixture()
	golden(t, "settings-80x24", draw(m, 80, 24))
	golden(t, "settings-40x12", draw(m, 40, 12))
	// scrolled down to the night schedule, with a time typed
	m.Set.Sel = 15
	golden(t, "settings-80x24-scrolled", draw(m, 80, 24))
}

// The settings list: the page's cards, fields and "only while" rules.
func (m *Model) allSettingsRows() []settingsRow {
	var rows []settingsRow
	for i := range settingsCards {
		rows = append(rows, m.cardFields(i)...)
	}
	return rows
}

func TestSettingsRows(t *testing.T) {
	m := settingsFixture()
	rows := m.allSettingsRows()
	var paths []string
	for _, r := range rows {
		if r.f != nil {
			paths = append(paths, r.f.path)
		}
	}
	has := func(p string) bool {
		for _, x := range paths {
			if x == p {
				return true
			}
		}
		return false
	}
	for _, p := range []string{"display.enabled", "display.brightness_min", "night.start", "night.display_brightness", "night.night_light_level", "sendspin.name", "leds.listening"} {
		if !has(p) {
			t.Errorf("%s must show", p)
		}
	}
	// the page always shows the chime's options, the NTP fields and the
	// night's times (the fallback in sun mode)
	for _, p := range []string{"chime.half", "ntp_server"} {
		if !has(p) {
			t.Errorf("%s must show, as on the page", p)
		}
	}
	for _, p := range []string{"night.sunset_offset", "dnd.start", "chime.quiet_start"} {
		if has(p) {
			t.Errorf("%s must be hidden", p)
		}
	}
	// the rules follow the settings
	c := fixtureConfig()
	c["night.schedule"], c["chime.sound"], c["chime.quiet"], c["time_source"] = "sun", "soft", "times", "ntp"
	c["display.auto_brightness"] = false
	m.setConfig(c)
	rows = m.allSettingsRows()
	paths = paths[:0]
	for _, r := range rows {
		if r.f != nil {
			paths = append(paths, r.f.path)
		}
	}
	for _, p := range []string{"night.sunset_offset", "chime.half", "chime.quiet_start", "ntp_server"} {
		if !has(p) {
			t.Errorf("%s must show now", p)
		}
	}
	for _, p := range []string{"display.brightness_min"} {
		if has(p) {
			t.Errorf("%s must be hidden now", p)
		}
	}
	if !has("night.start") {
		t.Error("night.start stays in sun mode: the fallback")
	}
	// every field of the page has a label, and the table covers the clock's keys
	paths = paths[:0]
	for _, c := range settingsCards {
		for _, f := range c.fields {
			paths = append(paths, f.path)
		}
	}
	for _, f := range settingsExtra {
		paths = append(paths, f.path)
	}
	for _, c := range settingsCards {
		for _, f := range c.fields {
			if f.label == "" || f.kind == "" {
				t.Errorf("%s: label %q kind %q", f.path, f.label, f.kind)
			}
		}
	}
	for k := range fixtureConfig() {
		if !has(k) && k != "wake_words" {
			t.Errorf("the clock's setting %s is not on the page", k)
		}
	}
}

// Changing a setting: on screen at once, sent once the user stops, only the
// changed keys on top of the clock's fresh settings.
func TestSettingsKeys(t *testing.T) {
	m := settingsFixture()
	// Enter on the cards pane moves to the fields; the first field: display.enabled
	m.Set.Sel = 0
	if m.Set.Pane != 0 {
		t.Fatal("the settings open on the cards")
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Set.Pane != 1 {
		t.Fatal("Enter moves to the fields")
	}
	m.Key(Event{Kind: KeyRune, R: 'h'})
	if m.Set.Pane != 0 {
		t.Fatal("h goes back to the cards")
	}
	m.Key(Event{Kind: KeyDown})
	if m.Set.Card != 1 {
		t.Fatalf("Down on the cards: %d", m.Set.Card)
	}
	m.Key(Event{Kind: KeyRune, R: 'l'})
	if m.Set.Pane != 1 || m.Set.Card != 1 {
		t.Fatal("l goes to the fields of the chosen card")
	}
	m.chooseCard(0)
	m.Set.Pane = 1
	m.Key(Event{Kind: KeyEnter})
	if truth(m.cfgGet("display.enabled")) || m.Pending == nil || !m.Pending.cfg {
		t.Fatal("Enter turns the clock face off and queues the save")
	}
	if len(m.cfgChanged()) != 1 {
		t.Fatalf("changed: %v", m.cfgChanged())
	}
	// numbers step, and stop at the limits; PageUp steps ten times
	m.Set.Sel = 7 // display.brightness_min: 1/16 with auto brightness
	m.Key(Event{Kind: KeyRight})
	if m.cfgGet("display.brightness_min") != 1.0 {
		t.Fatal("Right outside an edit changes nothing")
	}
	m.Key(Event{Kind: KeyEnter}) // start changing it
	m.Key(Event{Kind: KeyRight})
	if m.cfgGet("display.brightness_min") != 2.0 {
		t.Fatalf("step: %v", m.cfgGet("display.brightness_min"))
	}
	m.Key(Event{Kind: KeyPgUp})
	if m.cfgGet("display.brightness_min") != 12.0 {
		t.Fatalf("page up: %v", m.cfgGet("display.brightness_min"))
	}
	m.Key(Event{Kind: KeyPgUp})
	if m.cfgGet("display.brightness_min") != 16.0 {
		t.Fatalf("the maximum holds: %v", m.cfgGet("display.brightness_min"))
	}
	for i := 0; i < 5; i++ {
		m.Key(Event{Kind: KeyLeft})
	}
	if m.cfgGet("display.brightness_min") != 11.0 {
		t.Fatalf("left: %v", m.cfgGet("display.brightness_min"))
	}
	// a number typed while changing it: within the limits only
	for _, r := range "30" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	if !m.Set.Typing {
		t.Fatal("a digit while changing a number types it")
	}
	m.Key(Event{Kind: KeyEnter})
	if m.cfgGet("display.brightness_min") != 11.0 || m.Note != "Out of range" {
		t.Fatalf("out of range: %v %q", m.cfgGet("display.brightness_min"), m.Note)
	}
	m.Key(Event{Kind: KeyEnter}) // change it again
	for _, r := range "5" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.cfgGet("display.brightness_min") != 5.0 || m.Set.Typing {
		t.Fatalf("typed: %v", m.cfgGet("display.brightness_min"))
	}
	// an enum: Enter opens its list, Down + Enter picks, Esc keeps the old
	m.Set.Sel = 9 // display.ha_lost_hint: small
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || m.Drop.Opts[m.Drop.Cur] == "" {
		t.Fatal("Enter on a choice opens its list, the current one marked")
	}
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyEnter})
	if m.Drop != nil || m.cfgGet("display.ha_lost_hint") != "message" {
		t.Fatalf("enum: %v", m.cfgGet("display.ha_lost_hint"))
	}
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyEsc})
	if m.Drop != nil || m.cfgGet("display.ha_lost_hint") != "message" {
		t.Fatalf("Esc keeps the old value: %v", m.cfgGet("display.ha_lost_hint"))
	}
	// text: Enter types (the current value pre-filled, as in a form), Esc
	// drops it, Enter keeps it
	m.chooseCard(1) // Weather: its one field, the entity
	m.Set.Sel = 0
	m.Key(Event{Kind: KeyEnter})
	for range "weather.home" {
		m.Key(Event{Kind: KeyBackspace})
	}
	for _, r := range "weather.Kitchen" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.cfgGet("weather_entity") != "weather.Kitchen" {
		t.Fatalf("text: %v", m.cfgGet("weather_entity"))
	}
	m.Key(Event{Kind: KeyEnter})
	for range "xyz" {
		m.Key(Event{Kind: KeyBackspace})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.cfgGet("weather_entity") != "weather.Kitc" {
		t.Fatalf("backspace: %v", m.cfgGet("weather_entity"))
	}
	// the same value again is no change
	m.cfgSet("weather_entity", "weather.home")
	if _, ok := m.cfgChanged()["weather_entity"]; ok {
		t.Fatal("a value back to the clock's is not a change")
	}
	// the save keeps the rest of the clock's settings: the diff is only the edits
	changed := m.cfgChanged()
	if len(changed) != 3 {
		t.Fatalf("changed %d: %v", len(changed), changed)
	}
	// a poll while an edit waits changes nothing
	m.Pending = &pend{cfg: true, due: m.Now.Add(time.Second)}
	c2 := fixtureConfig()
	c2["display.brightness"] = 9.0
	m.setConfig(c2)
	if m.cfgGet("display.brightness") != 16.0 {
		t.Fatal("a poll must not pull an edit back")
	}
	m.Pending = nil
	m.setConfig(c2)
	if m.cfgGet("display.brightness") != 9.0 {
		t.Fatal("without edits the clock's settings apply")
	}
	// the face follows: eyes off in the settings, off on the face
	m.CfgEdit = nil
	c2["display.eyes"] = false
	m.setConfig(c2)
	if m.Eyes {
		t.Fatal("the face's eyes follow the settings")
	}
	m.Key(Event{Kind: KeyEsc})
	m.Key(Event{Kind: KeyEsc})
	if m.View != ViewSettings || m.Set.Pane != 0 {
		t.Fatal("Esc goes back one level: the fields, then the cards; never leaves the tab")
	}
	m.Key(Event{Kind: KeyRune, R: '5'})
	if m.View != ViewSettings {
		t.Fatal("5 is the settings")
	}
}

// An enum the clock keeps as a number (voice.snooze_minutes, the page's
// data-num select): shown as its option, stepped as its option and saved
// as a number, or the clock refuses the whole POST /api/config.
func TestSettingsNumericEnum(t *testing.T) {
	m := settingsFixture()
	for i, c := range settingsCards {
		if c.name == "Alarms" {
			m.chooseCard(i)
		}
	}
	m.Set.Pane = 1
	f := m.fieldAt(0)
	if f == nil || f.path != "voice.snooze_minutes" || f.kind != "enum" {
		t.Fatalf("the Alarms card's field: %+v", f)
	}
	if got := valueText(f, m.cfgGet(f.path)); got != "10 min" {
		t.Fatalf("the clock's 10 shows as %q", got)
	}
	m.Key(Event{Kind: KeyEnter}) // its list
	m.Key(Event{Kind: KeyDown})  // 10 -> 15
	m.Key(Event{Kind: KeyEnter})
	if v := m.cfgGet(f.path); v != 15.0 {
		t.Fatalf("snooze after a pick: %v %T, want the number 15", v, v)
	}
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyUp})
	m.Key(Event{Kind: KeyEnter})
	if v := m.cfgGet(f.path); v != 10.0 {
		t.Fatalf("snooze after Left: %v %T", v, v)
	}
	if len(m.cfgChanged()) != 0 {
		t.Fatalf("back to the clock's value is no change: %v", m.cfgChanged())
	}
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyEnd})
	m.Key(Event{Kind: KeyEnter})
	if v := m.cfgGet(f.path); v != 20.0 {
		t.Fatalf("End picks the last: %v", v)
	}
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyUp})
	m.Key(Event{Kind: KeyEnter}) // 15: what would be POSTed
	// the save's body: the clock's fresh settings with the change on top
	fresh := fixtureConfig()
	for k, v := range m.cfgChanged() {
		fresh[k] = v
	}
	b, err := json.Marshal(nest(fresh))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"snooze_minutes":15`) || strings.Contains(string(b), `"snooze_minutes":"`) {
		t.Fatalf("the POSTed config must carry a number: %s", b)
	}
	// the other enums are strings on the clock and stay strings
	m.chooseCard(0)
	m.Set.Sel = 9 // display.ha_lost_hint
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, `Scroll "no home assistant" once a minute`)
	if v := m.cfgGet("display.ha_lost_hint"); v != "message" {
		t.Fatalf("a string enum: %v %T", v, v)
	}
}

func sysFixture() *Model {
	m := fixture()
	m.View = ViewSystem
	m.Sys = SystemUI{
		Page: sysLogs, Loaded: true,
		Logs: []string{
			"time=2026-11-30T02:07:14.345+02:00 level=INFO msg=\"web: login requested\" ip=192.0.2.5",
			"time=2026-11-30T02:07:15.101+02:00 level=WARN msg=\"Wi-Fi: weak signal\" dbm=-80",
			"time=2026-11-30T02:07:16.220+02:00 level=ERROR msg=\"boom\"",
		},
		Wake: &WakeHistory{Sens: "slight", Events: []WakeEvent{
			{At: "2026-11-30T02:05:00+02:00", Kind: "detected", Word: "Okay Nabu", Score: 0.98, Threshold: 0.97, LevelDB: -30},
			{At: "2026-11-30T02:04:00+02:00", Kind: "near_miss", Word: "Hey Jarvis", Score: 0.5, Threshold: 0.9, LevelDB: -40, Playing: true},
		}},
		Wifi: &WifiInfo{Status: WifiStatus{State: "COMPLETED", SSID: "home", IP: "192.0.2.10", Signal: -45},
			Saved: []SavedNetwork{{ID: 0, SSID: "home", Current: true}, {ID: 1, SSID: "other"}}},
		Nets: []WifiNetwork{{SSID: "home", Signal: -45, Freq: 5180, Security: "WPA2/WPA3", Saved: true, Current: true},
			{SSID: "cafe", Signal: -70, Freq: 2437, Security: "open"}, {SSID: "neighbour", Signal: -80, Freq: 2472, Security: "WPA2"}},
		Update: &UpdateInfo{Version: "1.7.5", Go: "go1.27.3", Last: "1.7.4 1.7.5 2026-11-27T23:33:23Z"},
		Sessions: []Session{
			{ID: "self1", Label: "Browser", IP: "127.0.0.1", Method: "button", LastSeen: "2026-11-30T02:33:25+02:00", Current: true},
			{ID: "user1", Label: "Firefox on Linux", IP: "192.0.2.5", Method: "button", LastSeen: "2026-11-30T01:10:00+02:00"},
		},
		SSH:   &SSHInfo{Available: true, Enabled: true, Running: true, HostKey: "SHA256:example", Max: 20},
		Procs: &Procs{Cores: 4, CPUBusy: 11.5, MemAvail: 400, MemTotal: 480, Processes: []Proc{{PID: 8325, Name: "clockd", CPU: 8.7, MemMB: 28.3, Threads: 15, UpS: 6600}, {PID: 1, Name: "init", CPU: 0, MemMB: 2, Threads: 1, UpS: 7000}}},
		USB:   &USB{Mode: "adb"},
	}
	return m
}

func TestSystemGolden(t *testing.T) {
	m := sysFixture()
	golden(t, "system-menu-80x24", draw(m, 80, 24))
	for page, name := range map[int]string{sysLogs: "logs", sysWake: "wake", sysWifi: "wifi", sysUpdate: "update", sysSessions: "sessions", sysProcs: "procs"} {
		m.Sys.Page, m.Sys.Sel, m.Sys.In = page, 0, true
		golden(t, "system-"+name+"-80x24", draw(m, 80, 24))
	}
	m.Sys.Page, m.Sys.Filter = sysLogs, "warn"
	golden(t, "system-logs-filtered-80x24", draw(m, 80, 24))
	m.Sys.Page, m.Sys.Confirm, m.Sys.Sel = sysSessions, "revoke", 1
	golden(t, "system-sessions-confirm-80x24", draw(m, 80, 24))
}

// The USB page in host mode with a drive attached: /api/usb's attached is
// a list of names, and the page says what is plugged in.
func TestSystemUSB(t *testing.T) {
	m := sysFixture()
	m.Sys.Page, m.Sys.In = sysUSB, true
	m.Sys.USB = &USB{Mode: "host", Device: "/dev/sda1", Mounted: true, Attached: []string{"Acme USB Disk"}}
	golden(t, "system-usb-80x24", draw(m, 80, 24))
	m.Sys.USB.Mounted = false
	if got := usbText(m.Sys.USB); got != "no drive on it: Acme USB Disk" {
		t.Fatalf("attached, not mounted: %q", got)
	}
	m.Sys.USB.Attached = nil
	if got := usbText(m.Sys.USB); got != "host mode, no drive" {
		t.Fatalf("no drive: %q", got)
	}
	// a player load that failed is said on the status row, not dropped
	a := &App{Model: m}
	a.got(context.Background(), result{kind: rPlayer, err: errors.New("USB: bad answer")})
	if !strings.Contains(m.Err, "USB: bad answer") {
		t.Fatalf("the error is shown: %q", m.Err)
	}
	a.got(context.Background(), result{kind: rPlayer, radio: &Radio{}})
	if m.Err != "" || m.Play.Radio == nil {
		t.Fatalf("a good load clears it: %q", m.Err)
	}
}

// The update page as the web page words it: a trial says so and offers no
// way back (it goes back by itself), a version with a previous one does.
func TestSystemUpdateHint(t *testing.T) {
	m := sysFixture()
	m.Sys.Page, m.Sys.In = sysUpdate, true
	m.Sys.Update.Trial, m.Sys.Update.ConfirmIn, m.Sys.Update.Prev = "1.7.4 1.7.5", 42, "1.7.4"
	got := draw(m, 80, 24)
	golden(t, "system-update-trial-80x24", got)
	if !strings.Contains(got, "trying it out") || !strings.Contains(got, "42 s left") || strings.Contains(got, "Go back") {
		t.Fatalf("the trial:\n%s", got)
	}
	m.Sys.Update.Trial = ""
	if got := rawText(m, 80, 24); !strings.Contains(got, "[ Go back to 1.7.4  v ]") || !strings.Contains(got, "Updated from 1.7.4 on 2026-11-27") {
		t.Fatalf("after the trial:\n%s", got)
	}
	if m.bindingKey("press") == "" || m.bindingKey("no such label") != "" {
		t.Fatal("bindingKey reads the view's bindings")
	}
	// a package waiting: its preview, and an older one installs only as "older"
	m.Sys.Update.Pending = &struct {
		Version   string       `json:"version"`
		Created   string       `json:"created"`
		Changed   []string     `json:"changed"`
		Downgrade bool         `json:"downgrade"`
		Notes     []UpdateNote `json:"notes"`
	}{Version: "1.7.3", Created: "2026-11-29T10:00:00Z", Changed: []string{"clockd"}, Downgrade: true}
	got = rawText(m, 100, 30)
	if !strings.Contains(got, "1.7.5 → 1.7.3") || !strings.Contains(got, "older version than the running one") || !strings.Contains(got, "Install the older version") {
		t.Fatalf("the preview:\n%s", got)
	}
	m.Key(Event{Kind: KeyRune, R: 'i'})
	for _, r := range "install" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.ActName != "install-older" {
		t.Fatalf("an older package: %q", m.ActName)
	}
}

// The system pages: every change waits for a y, an update install for the
// word, and a login is revoked by its exact id.
func TestSystemKeys(t *testing.T) {
	m := sysFixture()
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyDown})
	if m.View != ViewSystem || m.Sys.Page != sysWifi || m.Sys.In || m.Act != actSysLoad {
		t.Fatalf("moving through the menu shows Wi-Fi and loads it: %d %d", m.Sys.Page, m.Act)
	}
	m.Key(Event{Kind: KeyEnter})
	if !m.Sys.In {
		t.Fatal("Enter goes into the page")
	}
	m.Sys.Loaded = true
	m.Sys.Sel = 0
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || len(m.Drop.Opts) != 1 || m.Drop.Opts[0] != "Forget it" {
		t.Fatal("the current network: only Forget it")
	}
	m.Key(Event{Kind: KeyEsc})
	m.Sys.Sel = 1
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || m.Drop.Opts[0] != "Switch to it" {
		t.Fatal("a saved network: what to do with it")
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Dlg == nil || m.Act != actNone {
		t.Fatal("a switch asks first")
	}
	m.Key(Event{Kind: KeyRune, R: 'n'})
	if m.Dlg != nil || m.Act != actNone {
		t.Fatal("n does nothing")
	}
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyEnter})
	if m.Dlg == nil {
		t.Fatal("the question again")
	}
	m.Key(Event{Kind: KeyLeft}) // OK
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actWifiOp || m.ActName != "switch:1" {
		t.Fatalf("OK switches: %d %q", m.Act, m.ActName)
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: 'd'})
	if m.Dlg == nil {
		t.Fatal("d asks")
	}
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.Act != actWifiOp || m.ActName != "forget:1" {
		t.Fatalf("d + y forgets: %d %q", m.Act, m.ActName)
	}
	m.Act = actNone
	m.Sys.Sel = 2 // cafe, open
	m.Key(Event{Kind: KeyEnter})
	if m.Dlg == nil || m.Sys.Typing {
		t.Fatalf("open network: a question, no password (dlg %v)", m.Dlg != nil)
	}
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.Act != actWifiConnect || m.Sys.ConnectSSID != "cafe" {
		t.Fatalf("join: %d %q", m.Act, m.Sys.ConnectSSID)
	}
	m.Act = actNone
	m.Sys.Sel = 3 // neighbour, WPA2
	m.Key(Event{Kind: KeyEnter})
	if !m.Sys.Typing {
		t.Fatal("a secured network asks for the password")
	}
	for _, r := range "hunter2" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Sys.Typing || m.Dlg == nil || m.Sys.Pw != "hunter2" || m.Act != actNone {
		t.Fatalf("password typed: typing %v dlg %v %q", m.Sys.Typing, m.Dlg != nil, m.Sys.Pw)
	}
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.Act != actWifiConnect || m.Sys.ConnectSSID != "neighbour" {
		t.Fatal("y joins")
	}
	m.Act = actNone
	m.Sys.Sel = 3
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyEsc})
	if m.Sys.Typing || m.Dlg != nil || m.Act != actNone {
		t.Fatal("Esc drops the password")
	}
	m.Sys.Page, m.Act = sysUpdate, actNone
	m.Key(Event{Kind: KeyRune, R: 'i'})
	if m.Sys.Typing {
		t.Fatal("nothing to install: i does nothing")
	}
	m.Sys.Update.Prev = "1.7.4"
	m.Sys.Update.Online.Enabled = true
	m.Sys.Update.Pending = &struct {
		Version   string       `json:"version"`
		Created   string       `json:"created"`
		Changed   []string     `json:"changed"`
		Downgrade bool         `json:"downgrade"`
		Notes     []UpdateNote `json:"notes"`
	}{Version: "1.7.6", Changed: []string{"clockd"}}
	m.Key(Event{Kind: KeyRune, R: 'i'})
	for _, r := range "instal" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actNone || m.Note == "" {
		t.Fatal("a misspelt word installs nothing")
	}
	m.Note = ""
	m.Key(Event{Kind: KeyRune, R: 'i'})
	for _, r := range "install" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actUpdateOp || m.ActName != "install" {
		t.Fatalf("the word installs: %d %q", m.Act, m.ActName)
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: 'v'})
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.Act != actUpdateOp || m.ActName != "revert" || m.Dlg != nil {
		t.Fatal("v + y reverts")
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: 'c'})
	if m.ActName != "check" {
		t.Fatal("c checks")
	}
	m.Sys.Page, m.Sys.Sel, m.Act = sysSessions, 0, actNone
	m.Key(Event{Kind: KeyEnter})
	if m.Sys.Confirm != "" {
		t.Fatal("this TUI's own session is not offered")
	}
	m.Sys.Sel = 1
	m.Key(Event{Kind: KeyEnter})
	if m.Dlg == nil {
		t.Fatal("revoking asks")
	}
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.Act != actRevoke || m.Sys.RevokeID != "user1" {
		t.Fatalf("revoke: %d %q", m.Act, m.Sys.RevokeID)
	}
	m.Sys.Page, m.Act = sysLogs, actNone
	m.Key(Event{Kind: KeyRune, R: 'f'})
	if !m.Sys.Follow || m.Act != actSysLoad {
		t.Fatal("f follows and loads")
	}
	m.Key(Event{Kind: KeyRune, R: '/'})
	for _, r := range "warn" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Sys.Filter != "warn" || m.Sys.Typing {
		t.Fatalf("filter %q", m.Sys.Filter)
	}
	m.Key(Event{Kind: KeyRune, R: 'c'})
	if m.Sys.Filter != "" {
		t.Fatal("c clears the filter")
	}
	m.Key(Event{Kind: KeyEsc})
	if m.Sys.In || m.Sys.Page != sysLogs {
		t.Fatal("Esc returns to the menu, the page still shown")
	}
	m.Key(Event{Kind: KeyEsc})
	if m.View != ViewSystem || m.Sys.In {
		t.Fatal("Esc on the menu (a tab's top level) does nothing")
	}
	for range len(sysPages) {
		m.Key(Event{Kind: KeyDown})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Sys.Page != sysBackup || !m.Sys.In {
		t.Fatal("Down to the last page, Enter opens it")
	}
}

func TestChannel(t *testing.T) {
	for mhz, want := range map[int]string{2412: "2.4 GHz ch 1", 2472: "2.4 GHz ch 13", 5180: "5 GHz ch 36", 0: ""} {
		if got := channel(mhz); got != want {
			t.Errorf("%d: %q, want %q", mhz, got, want)
		}
	}
}

// The redesign: every tab at the three sizes, the ASCII fallback, the
// splash's last frame, a dialog, toasts, and the palette as the renderer
// sends it.
func TestRedesignGoldens(t *testing.T) {
	tabs := map[string]View{"home": ViewDash, "controls": ViewControls, "alarms": ViewAlarms, "player": ViewPlayer, "settings": ViewSettings, "system": ViewSystem}
	for name, v := range tabs {
		m := settingsFixture()
		m.Play = PlayerUI{Loaded: true, USB: &USB{Mode: "host", Mounted: true}, Radio: &Radio{Found: true, Band: []int{76000000, 108000000}, Favs: []int{91200000}, Stations: []RadioStation{{Hz: 91200000, Name: "Rock"}}}, Hz: 91200000}
		m.View = v
		golden(t, "tab-"+name+"-120x40", draw(m, 120, 40))
		golden(t, "tab-"+name+"-40x12", draw(m, 40, 12))
	}
	// the ASCII fallback: plain frames, # bars, [*] LEDs, no Unicode
	for name, v := range tabs {
		m := settingsFixture()
		m.Style = StylePlain
		m.View = v
		golden(t, "ascii-"+name+"-80x24", draw(m, 80, 24))
	}
	// the splash: the last frame, the link line typed
	m := fixture()
	m.SplashAt = m.Now.Add(-1300 * time.Millisecond)
	golden(t, "splash-last-80x24", draw(m, 80, 24))
	m = fixture()
	m.SplashAt = m.Now.Add(-200 * time.Millisecond)
	golden(t, "splash-frames-80x24", draw(m, 80, 24))
	// a dialog over Home, Cancel first
	m = fixture()
	m.ask("Delete the alarm at 07:00?", func(*Model) {})
	golden(t, "dialog-80x24", draw(m, 80, 24))
	m.Dlg.Sel = 0
	golden(t, "dialog-ok-80x24", draw(m, 80, 24))
	// toasts: an error and a note
	m = fixture()
	m.Note, m.NoteUntil = "Saved", m.Now.Add(time.Second)
	golden(t, "toast-80x24", draw(m, 80, 24))
	// the command palette
	m = fixture()
	m.View, m.Cmd.Text = ViewPalette, "set"
	golden(t, "palette-cmd-80x24", draw(m, 80, 24))
}

// The palette as the renderer sends it: each colour as truecolour and as
// the nearest of 256.
func TestPaletteGolden(t *testing.T) {
	sc := NewScreen(8, 1)
	for i, c := range []int{0, CBad, COk, CWarn, CAcc, CAcc2, CDim, CLine} {
		sc.Write(i, 0, "x", C(c))
	}
	for style, name := range map[Style]string{StyleTrue: "true", Style256: "256"} {
		var out bytes.Buffer
		r := NewRenderer(&out, style, paletteDark)
		if err := r.Flush(sc); err != nil {
			t.Fatal(err)
		}
		golden(t, "palette-"+name, strings.ReplaceAll(out.String(), "\x1b", "ESC")+"\n")
	}
	var out bytes.Buffer
	NewRenderer(&out, StyleMono, paletteDark).Flush(sc)
	if strings.Contains(out.String(), "38;") {
		t.Fatalf("a NO_COLOR terminal gets no colour codes: %q", out.String())
	}
}

// A frame piece is three bytes in UTF-8: a box drawn with the first byte of
// "─" shows "â" lines (it happened: the splash was right, the views were
// not). No cell of any view may hold a Latin-1 character except the two the
// texts use on purpose (the degree sign, the middle dot).
func TestNoSplitRunes(t *testing.T) {
	m := settingsFixture()
	for _, view := range []View{ViewDash, ViewControls, ViewAlarms, ViewAlarmEdit, ViewPlayer, ViewSettings, ViewSystem, ViewHelp, ViewPicker, ViewPalette} {
		m.View = view
		for _, size := range [][2]int{{80, 24}, {40, 12}, {120, 40}} {
			s := NewScreen(size[0], size[1])
			m.Draw(s)
			for i, c := range s.c {
				if c.Ch >= 0x80 && c.Ch < 0x100 && c.Ch != '°' && c.Ch != '·' {
					t.Fatalf("view %d %dx%d cell %d,%d holds %q (a split UTF-8 piece)", view, size[0], size[1], i%s.W, i/s.W, c.Ch)
				}
			}
		}
	}
	// and a box's corners and edges are the runes themselves
	s := NewScreen(10, 3)
	m.box(s, Rect{0, 0, 10, 3}, "", false)
	for _, c := range [][3]any{{0, 0, '╭'}, {9, 0, '╮'}, {0, 2, '╰'}, {9, 2, '╯'}, {0, 1, '│'}, {9, 1, '│'}, {4, 0, '─'}, {4, 2, '─'}} {
		if got := s.c[c[1].(int)*10+c[0].(int)].Ch; got != c[2].(rune) {
			t.Errorf("cell %d,%d is %q, want %q", c[0], c[1], got, c[2])
		}
	}
}

// Every line and every glyph stays inside the screen, at any size.
func TestDrawStaysInside(t *testing.T) {
	m := settingsFixture()
	for _, size := range [][2]int{{20, 6}, {24, 8}, {33, 10}, {41, 13}, {79, 24}, {81, 25}, {139, 29}, {200, 60}} {
		for _, view := range []View{ViewDash, ViewLogin, ViewPicker, ViewHelp, ViewControls, ViewAlarms, ViewPlayer, ViewSettings, ViewSystem} {
			m.View = view
			m.Login = Login{Host: m.Host, Running: true, Code: "1234", Left: 42, Pw: true, Typing: true, Text: "secret"}
			s := NewScreen(size[0], size[1])
			m.Draw(s)
			for i, c := range s.c {
				if c.Ch == 0 {
					t.Fatalf("%dx%d view %d: cell %d never written", size[0], size[1], view, i)
				}
			}
		}
	}
}

// What the keys do, per view.
func TestModelKeys(t *testing.T) {
	m := fixture()
	// the dashboard
	m.Key(Event{Kind: KeyRune, R: 'q'})
	if !m.Quit {
		t.Error("q must quit")
	}
	m = fixture()
	m.Key(Event{Kind: KeyCtrl, R: 'c'})
	if !m.Quit {
		t.Error("Ctrl-C must quit")
	}
	m = fixture()
	m.Key(Event{Kind: KeyRune, R: '?'})
	if m.View != ViewHelp {
		t.Error("? must open the help")
	}
	m.Key(Event{Kind: KeyRune, R: 'x'})
	if m.View != ViewDash {
		t.Error("any key must close the help")
	}
	m.Key(Event{Kind: KeyRune, R: 'r'})
	if m.Act != actRefresh {
		t.Error("r must refresh")
	}
	m.Key(Event{Kind: KeyCtrl, R: 'l'})
	if m.Act != actRedraw {
		t.Error("Ctrl-L must redraw")
	}
	// Tab goes round the tabs, Shift-Tab back, the numbers jump, Left/Right on Home
	m.Key(Event{Kind: KeyTab})
	if m.View != ViewControls {
		t.Errorf("Tab: the next tab, got %d", m.View)
	}
	m.Key(Event{Kind: KeyTab})
	if m.View != ViewAlarms {
		t.Error("Tab again: alarms")
	}
	m.Key(Event{Kind: KeyBacktab})
	if m.View != ViewControls {
		t.Error("Shift-Tab: back")
	}
	m.Key(Event{Kind: KeyRune, R: '6'})
	if m.View != ViewSystem {
		t.Error("6: system")
	}
	m.Key(Event{Kind: KeyRune, R: '1'})
	if m.View != ViewDash {
		t.Error("1: home")
	}
	m.Key(Event{Kind: KeyRight})
	m.Key(Event{Kind: KeyLeft})
	if m.View != ViewDash || m.Act != actNone {
		t.Error("arrows never switch tabs")
	}
	m.Key(Event{Kind: KeyEsc})
	if m.View != ViewDash {
		t.Error("Esc on Home does nothing")
	}
	m.Key(Event{Kind: KeyRune, R: '1'})
	m.Key(Event{Kind: KeyRune, R: ':'})
	if m.View != ViewPalette {
		t.Error(": opens the command palette")
	}
	m.Key(Event{Kind: KeyRune, R: 'a'})
	m.Key(Event{Kind: KeyRune, R: 'l'})
	m.Key(Event{Kind: KeyRune, R: 'a'})
	m.Key(Event{Kind: KeyRune, R: 'r'})
	m.Key(Event{Kind: KeyRune, R: 'm'})
	m.Key(Event{Kind: KeyEnter})
	if m.View != ViewAlarms {
		t.Errorf("the palette's first match for \"alarm\" opens the alarms, got %d", m.View)
	}
	m.Key(Event{Kind: KeyRune, R: '1'})
	// one clock: c does nothing
	m.Clocks = m.Clocks[:1]
	m.Key(Event{Kind: KeyRune, R: 'c'})
	if m.View != ViewDash {
		t.Errorf("c needs a second clock (view %d, dlg %v)", m.View, m.Dlg != nil)
	}
	m.Clocks = fixture().Clocks
	m.Key(Event{Kind: KeyRune, R: 'c'})
	if m.View != ViewPicker || m.Pick != 0 {
		t.Error("c must open the picker on this clock")
	}
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyDown}) // wraps back to the top
	if m.Pick != 0 {
		t.Errorf("Down wraps: pick %d", m.Pick)
	}
	m.Key(Event{Kind: KeyUp}) // wraps to the end
	if m.Pick != 1 {
		t.Errorf("Up wraps: pick %d", m.Pick)
	}
	m.Key(Event{Kind: KeyEnter})
	if m.View != ViewDash || m.Act != actSwitchClock {
		t.Error("Enter on another clock must switch")
	}
	m.Act = actNone
	m.Pick = 0
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actNone {
		t.Error("Enter on this clock only closes the picker")
	}
	m.Key(Event{Kind: KeyRune, R: 'c'})
	m.Key(Event{Kind: KeyEsc})
	if m.View != ViewDash {
		t.Error("Esc closes the picker")
	}
	m.Key(Event{Kind: KeyRune, R: 'c'})
	m.Pick = 1
	m.Key(Event{Kind: KeyEsc})
	if m.View != ViewDash || m.Act != actNone {
		t.Error("Esc from the picker must not act")
	}
	// the login view
	m = fixture()
	m.View = ViewLogin
	m.Login = Login{Host: m.Host}
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actStartLogin {
		t.Error("Enter starts the button login")
	}
	m.Login.Running = true
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actNone {
		t.Error("Enter while waiting does nothing")
	}
	m.Key(Event{Kind: KeyEsc})
	if m.Act != actCancelLogin {
		t.Error("Esc while waiting cancels")
	}
	m.Login = Login{Host: m.Host, Pw: true}
	m.Key(Event{Kind: KeyRune, R: 'h'})
	m.Key(Event{Kind: KeyRune, R: 'i'})
	if m.Login.Text != "hi" || !m.Login.Typing {
		t.Errorf("typed %q", m.Login.Text)
	}
	m.Key(Event{Kind: KeyBackspace})
	if m.Login.Text != "h" {
		t.Errorf("backspace: %q", m.Login.Text)
	}
	m.Key(Event{Kind: KeyRune, R: 'q'}) // q is a letter once typing
	if m.Quit || m.Login.Text != "hq" {
		t.Error("q must type, not quit, while a password is typed")
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actPasswordLogin {
		t.Error("Enter sends the typed password")
	}
	m.Key(Event{Kind: KeyEsc})
	if m.Login.Text != "" || m.Act != actNone {
		t.Error("Esc clears what was typed")
	}
	m.Login.Text = ""
	m.Key(Event{Kind: KeyRune, R: 'q'})
	if !m.Quit {
		t.Error("q with nothing typed quits")
	}
}

// The model's readings of the status.
func TestModelReadings(t *testing.T) {
	m := fixture()
	if got := m.Clock().Format("15:04:05"); got != "11:06:30" {
		t.Errorf("the clock's time runs on from local_time: %s", got)
	}
	if got := m.Name(); got != "Kitchen clock" {
		t.Errorf("name %q", got)
	}
	g, colon := m.faceGlyphs()
	want := [4]byte{Glyph('1'), Glyph('1'), Glyph('0'), Glyph('6')}
	if g != want || !colon {
		t.Errorf("face %x colon %v", g, colon)
	}
	// nothing loaded: the PC's time, no face yet
	m = NewModel(StyleTrue, true, false, true)
	m.Now = time.Date(2026, 11, 30, 11, 6, 30, 0, time.UTC)
	if got := m.Clock(); !got.Equal(m.Now) {
		t.Error("without a status the time is this machine's")
	}
	if got := m.Name(); got != "kitchen-clock" && got != "clock" {
		t.Errorf("name %q", got)
	}
	// a malformed local_time is not trusted
	m = fixture()
	m.Status.LocalTime = "not a time"
	if got := m.Clock(); !got.Equal(m.Now) {
		t.Error("a bad local_time falls back to this machine's time")
	}
	// the intro teaser starts with the first status
	m = NewModel(StyleTrue, true, true, true)
	m.SetStatus(fixture().Status, m.Now)
	if m.teaser == nil || m.Intro {
		t.Error("the first status starts the teaser")
	}
	m = NewModel(StyleTrue, true, false, true)
	m.SetStatus(fixture().Status, m.Now)
	if m.teaser != nil {
		t.Error("no intro asked, no teaser")
	}
}

// The controls: sliders wait for the debounce, switches and buttons go at
// once, and the clock's answer lets the local value go.
func TestControlsKeys(t *testing.T) {
	m := fixture()
	m.View, m.Ctl.Sel = ViewControls, 0
	m.Key(Event{Kind: KeyRight})
	if m.Pending != nil || m.Act != actNone || m.Ctl.Sel != ctlIndex(m, "night_light") {
		t.Fatalf("Right outside an edit goes to the Night panel (sel %d), the volume stays", m.Ctl.Sel)
	}
	m.Key(Event{Kind: KeyLeft})
	if m.Ctl.Sel != 0 {
		t.Fatalf("Left: back to the Sound panel's first control, sel %d", m.Ctl.Sel)
	}
	m.Key(Event{Kind: KeyEnter}) // start changing it
	m.Key(Event{Kind: KeyRight}) // volume +5 %
	if m.Act != actNone || m.Pending == nil || m.Pending.name != "volume" || m.Pending.value != 0.48 {
		t.Fatalf("a slider waits: act %d pending %+v", m.Act, m.Pending)
	}
	if m.Ctl.Local["volume"] != 0.48 || volumeCtl(m) != 0.48 {
		t.Fatal("the slider shows the new value at once")
	}
	m.Key(Event{Kind: KeyRight})
	if m.Pending.value != 0.53 {
		t.Fatalf("second step: %v", m.Pending.value)
	}
	if next := m.Next(); next.After(m.Pending.due) {
		t.Fatal("the frame clock must wake by the debounce")
	}
	// the next poll brings the new value: the local one is dropped
	m.Now = m.Now.Add(700 * time.Millisecond)
	m.Key(Event{Kind: KeyRune, R: 'r'})
	if m.Act != actRefresh || m.Pending == nil {
		t.Fatal("a key does not send the slider; the loop does at the due time")
	}
	st := *m.Status
	st.Volume = 0.53
	m.SetStatus(&st, m.Now)
	if _, ok := m.Ctl.Local["volume"]; ok {
		t.Fatal("a confirmed value clears the local one")
	}
	// switches and buttons go at once
	m.Key(Event{Kind: KeyEnter}) // done with the volume
	m.Ctl.Sel = 1
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actAction || m.ActName != "mute" || m.ActValue != 1 {
		t.Fatalf("mute: %d %q %v", m.Act, m.ActName, m.ActValue)
	}
	m.Ctl.Sel = ctlIndex(m, "night_light")
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyLeft})
	if m.Pending == nil || m.Pending.name != "night_light" || m.Pending.value != 0 {
		t.Fatalf("night light to zero: %+v", m.Pending)
	}
	m.Key(Event{Kind: KeyEnter}) // done
	for i := 0; i < 10; i++ {
		m.Key(Event{Kind: KeyDown})
	}
	if nav := m.ctlNav(); m.Ctl.Sel != nav[len(nav)-1] {
		t.Fatalf("sel %d, the last is %d", m.Ctl.Sel, nav[len(nav)-1])
	}
	m.Ctl.Sel = ctlIndex(m, "set_time")
	m.Key(Event{Kind: KeyEnter}) // set time from this PC
	if m.Act != actAction || m.ActName != "set_time" || m.ActValue != float64(m.Now.Unix()) {
		t.Fatalf("set_time: %q %v", m.ActName, m.ActValue)
	}
	// the previews
	m.Ctl.Sel = ctlIndex(m, "alarm_preview")
	m.Key(Event{Kind: KeyEnter})
	if m.ActName != "alarm_preview" {
		t.Fatalf("timer sound: %q", m.ActName)
	}
	// stop playing only while something plays
	m.Act = actNone
	m.Ctl.Sel = ctlIndex(m, "stop_playing")
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actNone {
		t.Fatal("nothing plays: Stop does nothing")
	}
	m.Status.NowPlaying = &NowPlaying{Title: "x"}
	m.Key(Event{Kind: KeyEnter})
	if m.ActName != "stop_playing" {
		t.Fatal("Stop while something plays")
	}
	// Esc and the number keys
	m.Key(Event{Kind: KeyEsc})
	if m.View != ViewControls {
		t.Fatal("Esc on a tab's top level does nothing")
	}
	m.Key(Event{Kind: KeyRune, R: '3'})
	if m.View != ViewAlarms {
		t.Fatal("3 is the alarms")
	}
	m.Key(Event{Kind: KeyRune, R: '4'})
	if m.View != ViewPlayer || m.Act != actLoadPlayer {
		t.Fatal("4 loads the player")
	}
	m.Play.Loaded = true
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: '4'})
	if m.Act != actLoadPlayer || !m.Play.Loaded {
		t.Fatal("opened again: reloaded (a stick may be in now), the page stays as it is meanwhile")
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: '1'})
	if m.View != ViewDash {
		t.Fatal("1 is the dashboard")
	}
	m.Key(Event{Kind: KeyRune, R: '2'})
	if m.View != ViewControls {
		t.Fatal("2 is the controls")
	}
}

// The alarm list and its editor: every change saves the whole list.
func TestAlarmsKeys(t *testing.T) {
	m := fixture()
	m.Alarms.Alarms = append(m.Alarms.Alarms, Alarm{ID: "a2", Time: "09:30", Days: []int{0, 6}, On: true})
	m.View, m.Alm.Sel = ViewAlarms, 1
	m.Key(Event{Kind: KeyRune, R: ' '})
	if m.Act != actSaveAlarms || m.Alarms.Alarms[1].On {
		t.Fatalf("Space turns the alarm off and saves: %d", m.Act)
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: ' '}) // on again
	m.Act = actNone
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || m.Drop.Opts[0] != "Edit" || m.Drop.Opts[2] != "Skip the next ring" {
		t.Fatalf("Enter lists what to do with it: %+v", m.Drop)
	}
	pick(t, m, "Skip the next ring")
	if m.Act != actSkipAlarm {
		t.Fatal("picked: skip")
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: 's'})
	if m.Act != actSkipAlarm {
		t.Fatal("s skips")
	}
	m.Act, m.ActName = actNone, ""
	m.Key(Event{Kind: KeyRune, R: 'u'})
	if m.ActName != "" {
		t.Fatal("no snooze: u does nothing")
	}
	m.Alarms.SnoozedUntil = "2026-11-30T11:20:00+02:00"
	if b := m.alarmButtons(); b[len(b)-1].label != "Cancel the snooze" {
		t.Fatalf("the snooze's button: %+v", b)
	}
	m.Key(Event{Kind: KeyRune, R: 'u'})
	if m.ActName != "snooze_cancel" {
		t.Fatal("u cancels the snooze")
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: 'd'})
	if m.Dlg == nil {
		t.Fatal("d asks with a dialog")
	}
	m.Key(Event{Kind: KeyRune, R: 'n'})
	if m.Dlg != nil || m.Act != actNone {
		t.Fatal("n closes the dialog")
	}
	m.Key(Event{Kind: KeyRune, R: 'd'})
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.Act != actSaveAlarms || len(m.Alarms.Alarms) != 1 || m.Alarms.Alarms[0].ID != "a1" || m.Dlg != nil {
		t.Fatalf("y deletes: %d %+v", m.Act, m.Alarms)
	}
	m.Key(Event{Kind: KeyRune, R: 'n'})
	if m.View != ViewAlarmEdit || m.Alm.Edit == nil || m.Alm.Edit.Time != "07:00" {
		t.Fatal("n opens a new alarm")
	}
	ed := m.Alm.Edit
	// the time: typed
	m.Key(Event{Kind: KeyRune, R: '0'})
	m.Key(Event{Kind: KeyRune, R: '6'})
	m.Key(Event{Kind: KeyRune, R: '4'})
	if !ed.typing || ed.text != "064" {
		t.Fatalf("typing %q", ed.text)
	}
	m.Key(Event{Kind: KeyRune, R: '5'})
	if ed.typing || ed.Time != "06:45" {
		t.Fatalf("four digits make the time: %q %v", ed.Time, ed.typing)
	}
	// Left/Right while changing it: a quarter of an hour
	m.Key(Event{Kind: KeyLeft})
	if ed.Time != "06:45" {
		t.Fatal("Left outside an edit changes nothing")
	}
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyLeft})
	if ed.Time != "06:30" {
		t.Fatalf("left %q", ed.Time)
	}
	m.Key(Event{Kind: KeyPgUp})
	if ed.Time != "07:30" {
		t.Fatalf("page up %q", ed.Time)
	}
	// repeat
	m.Key(Event{Kind: KeyDown}) // ends the time's edit, on to Repeat
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, "Every day")
	if ed.repeat != "Every day" || dayList(ed.Days) != "every day" {
		t.Fatalf("repeat %q %v", ed.repeat, ed.Days)
	}
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, "Weekends")
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, "Days")                                            // Days
	if ed.repeat != "Days" || dayList(ed.Days) != "Sat and Sun" { // custom keeps the days it had
		t.Fatalf("custom days %q %v", ed.repeat, ed.Days)
	}
	m.Key(Event{Kind: KeyDown})         // the days row
	m.Key(Event{Kind: KeyRune, R: '1'}) // Monday on
	if dayList(ed.Days) != "Sun, Mon, Sat" {
		t.Fatalf("Monday: %v", ed.Days)
	}
	m.Key(Event{Kind: KeyEnter})        // choose days: the cursor
	m.Key(Event{Kind: KeyRight})        // cursor Tue
	m.Key(Event{Kind: KeyRune, R: ' '}) // Tue on
	if dayList(ed.Days) != "Sun, Mon, Tue, Sat" {
		t.Fatalf("Tue on: %v", ed.Days)
	}
	m.Key(Event{Kind: KeyRune, R: '7'}) // Sunday off
	if dayList(ed.Days) != "Mon, Tue, Sat" {
		t.Fatalf("Sunday off: %v", ed.Days)
	}
	// the label
	for ed.field != fLabel {
		m.Key(Event{Kind: KeyDown})
	}
	m.Key(Event{Kind: KeyRune, R: 'W'})
	m.Key(Event{Kind: KeyRune, R: 'o'})
	m.Key(Event{Kind: KeyRune, R: 'r'})
	m.Key(Event{Kind: KeyRune, R: 'k'})
	m.Key(Event{Kind: KeyEnter})
	if ed.Label != "Work" || ed.typing {
		t.Fatalf("label %q", ed.Label)
	}
	// sunrise, sound, fade
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyEnter})
	if !ed.Sunrise {
		t.Fatal("Enter on sunrise")
	}
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, "Gentle beeps")
	if ed.Sound != "gentle" {
		t.Fatalf("sound %q", ed.Sound)
	}
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyEnter})
	if ed.Fade != 1 {
		t.Fatalf("fade %d", ed.Fade)
	}
	// save: the new alarm at the end, on, with the clock to give it an id
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actSaveAlarms || m.View != ViewAlarms || len(m.Alarms.Alarms) != 2 {
		t.Fatalf("save: %d %v %d", m.Act, m.View, len(m.Alarms.Alarms))
	}
	a := m.Alarms.Alarms[1]
	if a.ID != "" || !a.On || a.Time != "07:30" || a.Label != "Work" || a.Sound != "gentle" || a.Fade != 1 || !a.Sunrise || a.Skip != "" {
		t.Fatalf("saved alarm %+v", a)
	}
	// editing an existing one keeps its id and moves it to the end, as the web UI does
	m.Alm.Sel = 0
	m.Key(Event{Kind: KeyRune, R: 'e'})
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyLeft})  // 07:00 -> 06:45
	m.Key(Event{Kind: KeyEnter}) // done
	m.Alm.Edit.field = fSave
	m.Key(Event{Kind: KeyEnter})
	if len(m.Alarms.Alarms) != 2 || m.Alarms.Alarms[1].Time != "06:45" || m.Alarms.Alarms[1].ID != "a1" {
		t.Fatalf("edit: %+v", m.Alarms.Alarms)
	}
	// Esc leaves without saving; q too
	m.Key(Event{Kind: KeyRune, R: 'e'})
	m.Key(Event{Kind: KeyEsc})
	if m.View != ViewAlarms {
		t.Fatal("Esc backs out of the editor")
	}
	m.Key(Event{Kind: KeyRune, R: 'd'})
	m.Key(Event{Kind: KeyEsc})
	if m.View != ViewAlarms || m.Dlg != nil {
		t.Fatal("Esc closes the dialog first")
	}
	m.Key(Event{Kind: KeyEsc})
	if m.View != ViewAlarms {
		t.Fatal("Esc on the alarm list (a tab's top level) does nothing")
	}
}

// An alarm that rings with the radio or a song of the drive ("fm:89.3",
// "usb:/Music/a.mp3") shows that sound in the list and the editor, keeps
// it through the sound cycle and an edit, and p sends nothing for it.
func TestAlarmRadioUsbSound(t *testing.T) {
	for id, label := range map[string]string{"fm:89.3": "FM 89.3 MHz", "usb:/Music/a.mp3": "USB: a.mp3", "usb:": "USB: ", "chime": "Chime", "": "Same as timers"} {
		if got := alarmSoundLabel(id); got != label {
			t.Errorf("%q: %q, want %q", id, got, label)
		}
	}
	m := fixture()
	m.Alarms.Next = &Next{At: "2026-12-01T06:30:00+02:00", ID: "a1", Label: "News"}
	m.Alarms.Alarms = []Alarm{
		{ID: "a1", Time: "06:30", Days: []int{1, 2, 3, 4, 5}, On: true, Label: "News", Sound: "fm:89.3"},
		{ID: "a2", Time: "07:30", On: true, Sound: "usb:/Music/a.mp3"},
	}
	m.View, m.Alm.Sel = ViewAlarms, 0
	golden(t, "alarms-fm-usb-80x24", draw(m, 80, 24))
	m.editAlarm(m.Alarms.Alarms[0])
	ed := m.Alm.Edit
	if ed.Sound != "fm:89.3" || ed.ownSound != "fm:89.3" {
		t.Fatalf("the editor opens on the alarm's station: %+v", ed.Alarm)
	}
	golden(t, "alarm-edit-fm-80x24", draw(m, 80, 24))
	// the list: the built-ins, then the alarm's own station as one entry
	ed.field = fSound
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || m.Drop.Opts[len(m.Drop.Opts)-1] != "FM 89.3 MHz" || m.Drop.Cur != len(m.Drop.Opts)-1 {
		t.Fatalf("the station is in the list, marked: %+v", m.Drop)
	}
	pick(t, m, "Cuckoo")
	if ed.Sound != "cuckoo" {
		t.Fatalf("picked: %q", ed.Sound)
	}
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, "FM 89.3 MHz")
	if ed.Sound != "fm:89.3" {
		t.Fatalf("the station stays in the list: %q", ed.Sound)
	}
	// p sends nothing for it and says why; a built-in still previews
	m.Key(Event{Kind: KeyRune, R: 'p'})
	if m.Act != actNone || m.ActName != "" || m.Note != "No preview for radio, USB or your own sounds here" {
		t.Fatalf("p on the station: %d %q %q", m.Act, m.ActName, m.Note)
	}
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, "Cuckoo")
	m.Key(Event{Kind: KeyRune, R: 'p'})
	if m.ActName != "sound_cuckoo" {
		t.Fatalf("a built-in previews: %q", m.ActName)
	}
	m.Act, m.ActName = actNone, ""
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, "FM 89.3 MHz") // back to the station, which the list kept
	// edit the label and save: the sound is kept, with the alarm's id
	ed.field = fLabel
	m.Key(Event{Kind: KeyEnter})
	for _, r := range "Radio" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	ed.field = fSave
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actSaveAlarms || len(m.Alarms.Alarms) != 2 {
		t.Fatalf("save: %d %d", m.Act, len(m.Alarms.Alarms))
	}
	if a := m.Alarms.Alarms[1]; a.ID != "a1" || a.Sound != "fm:89.3" || a.Label != "Radio" {
		t.Fatalf("the saved alarm: %+v", a)
	}
	// the USB one: its file name in the editor, p sends nothing, saved as it was
	for i, a := range m.alarmRows() {
		if a.ID == "a2" {
			m.Alm.Sel = i
		}
	}
	m.Key(Event{Kind: KeyRune, R: 'e'})
	ed = m.Alm.Edit
	if ed.Sound != "usb:/Music/a.mp3" || ed.ownSound != "usb:/Music/a.mp3" {
		t.Fatalf("the editor opens on the song: %+v", ed.Alarm)
	}
	m.Key(Event{Kind: KeyRune, R: 'p'})
	if m.ActName != "" || m.Note != "No preview for radio, USB or your own sounds here" {
		t.Fatalf("p on the song: %q %q", m.ActName, m.Note)
	}
	m.Alm.Edit.field = fSave
	m.Key(Event{Kind: KeyEnter})
	if a := m.Alarms.Alarms[1]; a.ID != "a2" || a.Sound != "usb:/Music/a.mp3" {
		t.Fatalf("the saved USB alarm: %+v", a)
	}
}

// The player: Enter plays the chosen entry, the keys act on what plays.
func TestPlayerKeys(t *testing.T) {
	m := fixture()
	m.View = ViewPlayer
	m.Play = PlayerUI{Loaded: true, USB: &USB{Mode: "host", Mounted: true},
		Lib:   &Library{Tracks: []Track{{Path: "a.mp3", Title: "A"}, {Path: "b.mp3", Title: "B"}}},
		Radio: &Radio{Found: true, Band: []int{76000000, 108000000}, Favs: []int{91200000}, Stations: []RadioStation{{Hz: 91200000, Name: "Rock"}}},
		Hz:    91200000}
	if len(m.entries()) != 3 {
		t.Fatalf("entries %d", len(m.entries()))
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actUsbPlay || m.Play.Path != "a.mp3" || len(m.Play.Queue) != 2 {
		t.Fatalf("usb play: %d %q %v", m.Act, m.Play.Path, m.Play.Queue)
	}
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyEnter})
	if m.Play.Path != "b.mp3" || len(m.Play.Queue) != 1 {
		t.Fatalf("the queue runs from the chosen song: %q %v", m.Play.Path, m.Play.Queue)
	}
	m.Key(Event{Kind: KeyDown})
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actRadioPlay || m.Play.Hz != 91200000 {
		t.Fatalf("radio play: %d %d", m.Act, m.Play.Hz)
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRight})
	if m.Play.Hz != 91200000 || m.Act != actNone {
		t.Fatal("arrows don't tune: tuning is on - and +")
	}
	m.Key(Event{Kind: KeyRune, R: '+'})
	if m.Play.Hz != 91300000 || m.Act != actRadioPlay {
		t.Fatalf("tune: %d", m.Play.Hz)
	}
	m.Key(Event{Kind: KeyRune, R: '-'})
	m.Key(Event{Kind: KeyRune, R: '-'})
	if m.Play.Hz != 91100000 {
		t.Fatalf("tune back: %d", m.Play.Hz)
	}
	m.Play.Hz = 108000000
	m.Key(Event{Kind: KeyRune, R: '+'})
	if m.Play.Hz != 76000000 {
		t.Fatal("the band wraps")
	}
	m.Play.Hz = 95400000
	m.Key(Event{Kind: KeyRune, R: 'f'})
	if m.Act != actRadioFavs || len(m.Play.Favs) != 2 || m.Play.Favs[1] != 95400000 {
		t.Fatalf("favourite: %d %v", m.Act, m.Play.Favs)
	}
	m.Key(Event{Kind: KeyRune, R: 'f'})
	if len(m.Play.Favs) != 1 {
		t.Fatal("a second f takes it out")
	}
	m.Key(Event{Kind: KeyRune, R: 'F'})
	if m.Act != actRadioSearch {
		t.Fatal("F finds stations")
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: 'n'})
	if m.Act != actNone {
		t.Fatal("nothing plays: n does nothing")
	}
	// a song plays: n/p skip on the drive, space pauses, s and e set shuffle and repeat
	m.Status.NowPlaying = &NowPlaying{Source: "usb", Title: "A", Paused: false}
	m.Key(Event{Kind: KeyRune, R: 'n'})
	if m.Act != actUsbSkip || m.Play.Steps != 1 {
		t.Fatal("n skips forward")
	}
	m.Key(Event{Kind: KeyRune, R: 'p'})
	if m.Play.Steps != -1 {
		t.Fatal("p skips back")
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: ' '})
	if m.Act != actUsbPause || !m.Play.Paused {
		t.Fatal("space pauses")
	}
	m.Key(Event{Kind: KeyRune, R: 's'})
	if m.Act != actUsbOpts || m.ActName != "shuffle:on" {
		t.Fatalf("s: %q", m.ActName)
	}
	m.Status.UsbRepeat = "all"
	m.Key(Event{Kind: KeyRune, R: 'e'})
	if m.ActName != "repeat:one" {
		t.Fatalf("e: %q", m.ActName)
	}
	// the radio plays: n/p step through the stations, space does nothing
	m.Act = actNone
	m.Status.NowPlaying = &NowPlaying{Source: "fm", Title: "Rock"}
	m.Play.Radio.Stations = append(m.Play.Radio.Stations, RadioStation{Hz: 99000000})
	m.Play.Radio.Playing = 91200000
	m.Key(Event{Kind: KeyRune, R: ' '})
	if m.Act != actNone {
		t.Fatal("the radio has no pause")
	}
	m.Key(Event{Kind: KeyRune, R: 'n'})
	if m.Act != actRadioPlay || m.Play.Hz != 99000000 {
		t.Fatalf("next station: %d", m.Play.Hz)
	}
	m.Key(Event{Kind: KeyRune, R: 'n'}) // from 91.2 again: 99.0; wraps from the top
	m.Play.Radio.Playing = 99000000
	m.Key(Event{Kind: KeyRune, R: 'n'})
	if m.Play.Hz != 91200000 {
		t.Fatalf("wraps: %d", m.Play.Hz)
	}
	// Up from the first entry reaches the card's buttons; Enter presses one
	m.Act = actNone
	m.Play.Sel = 0
	m.Key(Event{Kind: KeyUp})
	if !m.Play.InBtns {
		t.Fatal("Up from the top: the buttons")
	}
	m.Key(Event{Kind: KeyRight})
	m.Key(Event{Kind: KeyEnter}) // Next station
	if m.Act != actRadioPlay {
		t.Fatalf("the button: %d", m.Act)
	}
	m.Key(Event{Kind: KeyDown})
	if m.Play.InBtns {
		t.Fatal("Down back to the list")
	}
	// the filter: typed, digits are text
	m.Key(Event{Kind: KeyRune, R: '/'})
	m.Key(Event{Kind: KeyRune, R: 'b'})
	if len(m.entries()) != 3 || m.entries()[0].title != "B" {
		t.Fatalf("filtered: %+v", m.entries())
	}
	m.Key(Event{Kind: KeyRune, R: '4'})
	if m.View != ViewPlayer || m.Play.Filter != "b4" {
		t.Fatal("a digit is text while filtering")
	}
	m.Key(Event{Kind: KeyEsc})
	if m.Play.Filter != "" || m.Play.Typing {
		t.Fatal("Esc clears")
	}
	m.Key(Event{Kind: KeyRune, R: 'x'})
	if m.ActName != "stop_playing" {
		t.Fatal("x stops")
	}
}

// The format helpers.
func TestFormat(t *testing.T) {
	durs := []struct {
		sec  float64
		want string
	}{
		{0, "0m"}, {59, "0m"}, {60, "1m"}, {599, "9m"}, {3600, "1h 0m"}, {3725, "1h 2m"},
		{86400, "1d 0m"}, {90000, "1d 1h 0m"}, {-5, "0m"},
	}
	for _, c := range durs {
		if got := dur(c.sec); got != c.want {
			t.Errorf("dur(%v) = %q, want %q", c.sec, got, c.want)
		}
	}
	agos := []struct {
		sec  float64
		want string
	}{
		{0, "just now"}, {30, "just now"}, {89, "just now"}, {90, "1m ago"}, {3725, "1h 2m ago"}, {90000, "1d 1h 0m ago"},
	}
	for _, c := range agos {
		if got := ago(c.sec); got != c.want {
			t.Errorf("ago(%v) = %q, want %q", c.sec, got, c.want)
		}
	}
	days := []struct {
		in   []int
		want string
	}{
		{[]int{1, 2, 3, 4, 5}, "Mon to Fri"}, {[]int{0, 6}, "Sat and Sun"}, {nil, "once"},
		{[]int{1, 3, 5}, "Mon, Wed, Fri"}, {[]int{2}, "Tue"}, {[]int{0, 1, 2, 3, 4, 5, 6}, "every day"},
		{[]int{9, -1}, "once"},
	}
	for _, c := range days {
		if got := dayList(c.in); got != c.want {
			t.Errorf("dayList(%v) = %q, want %q", c.in, got, c.want)
		}
	}
	for v, want := range map[float64]int{0.436: 44, 0.004: 0, 1: 100, 0.995: 100} {
		if got := pct(v); got != want {
			t.Errorf("pct(%v) = %d, want %d", v, got, want)
		}
	}
	if got := hhmm(time.Date(2026, 1, 2, 7, 5, 0, 0, time.UTC)); got != "07:05" {
		t.Errorf("hhmm %q", got)
	}
	if _, ok := clock("2026-11-30 11:05:00 EET", nil); !ok {
		t.Error("local_time parses")
	}
	if _, ok := clock("2026-11-30 11:05:00 +0200", nil); !ok {
		t.Error("local_time with a numeric zone parses")
	}
	if _, ok := clock("2026-11-30 11:05:00", new(int)); ok {
		t.Error("a local_time without a zone must not parse")
	}
	if _, ok := clock("garbage", nil); ok {
		t.Error("garbage must not parse")
	}
	if got := wrap("the quick brown fox jumps", 10); strings.Join(got, "|") != "the quick|brown fox|jumps" {
		t.Errorf("wrap %q", got)
	}
}

// pick chooses the option with this label in the open dropdown.
func pick(t *testing.T, m *Model, label string) {
	t.Helper()
	if m.Drop == nil {
		t.Fatalf("no list open to pick %q from", label)
	}
	for i, o := range m.Drop.Opts {
		if o == label {
			m.Drop.Sel = i
			m.Key(Event{Kind: KeyEnter})
			return
		}
	}
	t.Fatalf("%q is not in the list %v", label, m.Drop.Opts)
}

// ctlIndex: where a control sits in controls().
func ctlIndex(m *Model, name string) int {
	for i, c := range m.controls() {
		if c.name == name {
			return i
		}
	}
	return -1
}

// The sleep card: shown once the clock answered, a dropdown for the sound
// and the timer, the timer counting down between reads.
func TestControlsSleep(t *testing.T) {
	m := fixture()
	m.View = ViewControls
	if c := m.controls()[ctlIndex(m, "sleep_sound")]; c.available(m) {
		t.Fatal("no sleep card before the clock answered")
	}
	m.Sleep, m.SleepAt = &Sleep{Sound: "rain_tin", TimerChoices: []int{15, 30, 60}, TimerLeft: 125, TimerTotal: 1800}, m.Now
	m.Sleep.Sounds = append(m.Sleep.Sounds, struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}{"rain_tin", "Rain on a tin roof"}, struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}{"pink", "Pink noise"})
	m.Now = m.Now.Add(5 * time.Second)
	if got := sleepTimerText(m, 0); got != "stops in 2:00" {
		t.Fatalf("the timer counts down: %q", got)
	}
	m.Ctl.Sel = ctlIndex(m, "sleep_sound")
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || m.Drop.Cur != 1 || m.Drop.Opts[2] != "Pink noise" {
		t.Fatalf("the sounds, the playing one ticked: %+v", m.Drop)
	}
	pick(t, m, "Pink noise")
	if m.Act != actSleep || m.ActName != "sound:pink" {
		t.Fatalf("pick: %d %q", m.Act, m.ActName)
	}
	m.Ctl.Sel = ctlIndex(m, "sleep_timer")
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || m.Drop.Opts[m.Drop.Cur] != "30 min" {
		t.Fatalf("the running timer ticked: %+v", m.Drop)
	}
	pick(t, m, "Off")
	if m.ActName != "timer:0" {
		t.Fatalf("timer off: %q", m.ActName)
	}
	if out := draw(m, 100, 30); !strings.Contains(out, "Sleep sound") || !strings.Contains(out, "Rain on a tin roof") {
		t.Fatalf("the Sleep card:\n%s", out)
	}
}

// Wi-Fi: a hidden network is typed (name, then password, shown as dots) and
// joined with hidden set; every typing field on a System page is shown.
func TestSystemWifiHidden(t *testing.T) {
	m := sysFixture()
	m.Sys.Page, m.Sys.In = sysWifi, true
	m.Key(Event{Kind: KeyRune, R: 'h'})
	for _, r := range "attic" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	if got := rawText(m, 100, 30); !strings.Contains(got, "Hidden network's name: attic_") {
		t.Fatalf("the name prompt:\n%s", got)
	}
	m.Key(Event{Kind: KeyEnter})
	for _, r := range "s3cret" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	if got := rawText(m, 100, 30); !strings.Contains(got, "Password (empty for an open network): ••••••_") || strings.Contains(got, "s3cret") {
		t.Fatalf("the password prompt:\n%s", got)
	}
	m.Key(Event{Kind: KeyEnter})
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.Act != actWifiConnect || m.Sys.ConnectSSID != "\x00hidden:attic" || m.Sys.Pw != "s3cret" {
		t.Fatalf("join: %d %q %q", m.Act, m.Sys.ConnectSSID, m.Sys.Pw)
	}
	// the setup hotspot: on asks first, off does not
	m.Act = actNone
	m.Status.Setup = &SetupInfo{Available: true, Hotspot: "Luna-setup", Secured: true}
	m.Key(Event{Kind: KeyRune, R: 't'})
	if m.Dlg == nil || !strings.Contains(m.Dlg.Text, "a network with a password") {
		t.Fatal("turning the hotspot on asks")
	}
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.Act != actAction || m.ActName != "setup_mode" || m.ActValue != 1 {
		t.Fatalf("hotspot on: %d %q %v", m.Act, m.ActName, m.ActValue)
	}
	m.Status.Setup.Active = true
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: 't'})
	if m.Dlg != nil || m.ActValue != 0 || m.ActName != "setup_mode" {
		t.Fatal("off at once")
	}
}

// LED colours: the page's presets in a dropdown, a custom colour typed and
// checked, Off, and the preview on the clock.
func TestSettingsLEDs(t *testing.T) {
	m := fixture()
	m.View = ViewSettings
	for i, c := range settingsCards {
		if c.name == "Status LEDs" {
			m.chooseCard(i)
		}
	}
	m.Set.Pane = 1
	rows := m.settingsRows()
	for i, r := range rows {
		if r.f.path == "leds.thinking" {
			m.Set.Sel = i
		}
	}
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, "Classic, dim")
	if v := m.cfgGet("leds.thinking"); v != "classic_dim" {
		t.Fatalf("preset: %v", v)
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || m.Drop.Opts[m.Drop.Cur] != "Classic, dim" {
		t.Fatal("the current one ticked")
	}
	pick(t, m, "Custom colour…")
	m.Set.Text = ""
	for _, r := range "#12ab9z" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if v := m.cfgGet("leds.thinking"); v != "classic_dim" || m.Note == "" {
		t.Fatalf("a bad colour is refused: %v %q", v, m.Note)
	}
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, "Custom colour…")
	m.Set.Text = ""
	for _, r := range "#12AB9F" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if v := m.cfgGet("leds.thinking"); v != "#12ab9f" {
		t.Fatalf("custom: %v", v)
	}
	if got := valueText(rows[m.Set.Sel].f, "#12ab9f"); got != "Custom colour #12ab9f" {
		t.Fatalf("shown as %q", got)
	}
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, "Show it on the clock")
	if m.Act != actAction || m.ActName != "led_preview" || m.ActValue != 1 {
		t.Fatalf("preview: %d %q %v", m.Act, m.ActName, m.ActValue)
	}
}

// The hourly chimes and startup tunes play from their dropdown with p, by
// the page's play-button index (the list without Off / None).
func TestSettingsSoundPreview(t *testing.T) {
	m := fixture()
	m.View = ViewSettings
	for i, c := range settingsCards {
		for _, f := range c.fields {
			if f.path == "chime.sound" {
				m.chooseCard(i)
			}
		}
	}
	m.Set.Pane = 1
	for i, r := range m.settingsRows() {
		if r.f.path == "chime.sound" {
			m.Set.Sel = i
		}
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || m.Drop.Preview == nil {
		t.Fatal("the chime list plays")
	}
	m.Drop.Sel = 2 // Two notes: the page's data-chplay="1"
	m.Key(Event{Kind: KeyRune, R: 'p'})
	if m.Act != actAction || m.ActName != "chime_preview" || m.ActValue != 1 || m.Drop == nil {
		t.Fatalf("p plays and keeps the list open: %d %q %v", m.Act, m.ActName, m.ActValue)
	}
	if b := m.bindings(); b[1].Label != "play on the clock" {
		t.Fatalf("the key bar says so: %+v", b)
	}
}

// Typed controls: a message for the face (digits and q are text, not tab
// switches or quit) and the time set by hand.
func TestControlsTyped(t *testing.T) {
	m := fixture()
	m.View = ViewControls
	m.Ctl.Sel = ctlIndex(m, "message")
	m.Key(Event{Kind: KeyEnter})
	for _, r := range "Tea at 4, q" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	if m.View != ViewControls || m.Quit {
		t.Fatal("typing stays typing")
	}
	if got := rawText(m, 100, 30); !strings.Contains(got, "Message (scrolls across the big digits): Tea at 4, q_") {
		t.Fatalf("the prompt:\n%s", got)
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actText || m.ActName != "Tea at 4, q" || m.Ctl.Typing {
		t.Fatalf("send: %d %q", m.Act, m.ActName)
	}
	m.Act = actNone
	m.Ctl.Sel = ctlIndex(m, "set_time_hand")
	m.Key(Event{Kind: KeyEnter})
	for _, r := range "2026-12-24 18:30" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	want := time.Date(2026, 12, 24, 18, 30, 0, 0, m.Now.Location()).Unix()
	if m.Act != actAction || m.ActName != "set_time" || m.ActValue != float64(want) {
		t.Fatalf("set by hand: %d %q %v", m.Act, m.ActName, m.ActValue)
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyEnter})
	for _, r := range "tomorrow" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actNone || m.Note == "" {
		t.Fatal("a time that doesn't parse sends nothing and says how to type it")
	}
}

// The alarm editor's Profile: shown once profiles exist, the page's choices
// (the default named, none, each profile), and saved with the alarm.
func TestAlarmProfile(t *testing.T) {
	m := fixture()
	m.View = ViewAlarms
	m.Key(Event{Kind: KeyRune, R: 'n'})
	ed := m.Alm.Edit
	if m.profileShown(ed) {
		t.Fatal("no profiles: no row")
	}
	c := fixtureConfig()
	c["voice.alarm_profiles"] = []any{map[string]any{"id": "iogwkr", "name": "Test morning"}}
	c["voice.alarm_profile"] = "iogwkr"
	m.setConfig(c)
	for ed.field != fProfile {
		before := ed.field
		m.Key(Event{Kind: KeyDown})
		if ed.field == before {
			t.Fatal("Down never reached Profile")
		}
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || m.Drop.Opts[0] != "Default (Test morning)" || m.Drop.Opts[1] != "None for this alarm" || m.Drop.Opts[2] != "Test morning" {
		t.Fatalf("choices: %+v", m.Drop)
	}
	pick(t, m, "None for this alarm")
	m.Key(Event{Kind: KeyDown}) // Save
	m.Key(Event{Kind: KeyEnter})
	got := m.Alarms.Alarms[len(m.Alarms.Alarms)-1]
	if m.Act != actSaveAlarms || got.Profile != "none" {
		t.Fatalf("saved: %d %+v", m.Act, got)
	}
	if out := rawText(m, 100, 30); !strings.Contains(out, "no profile") {
		t.Fatalf("the list says it:\n%s", out)
	}
}

// The alarm editor's sounds: the built-ins, your music (uploads with the
// music role, plus the alarm's own), the FM stations; an upload by its name.
func TestAlarmSoundList(t *testing.T) {
	m := fixture()
	m.View = ViewAlarms
	m.Key(Event{Kind: KeyRune, R: 'n'})
	if m.Act != actAlarmSounds {
		t.Fatal("the editor asks for the lists")
	}
	m.Uploads = []Upload{{ID: "aa", Sound: "upload:aa", Name: "Rain", Role: "music"}, {ID: "bb", Sound: "upload:bb", Name: "Wake up!", Role: "message"}}
	m.Play.Radio = &Radio{Stations: []RadioStation{{Hz: 89300000, Name: "News"}}}
	ed := m.Alm.Edit
	var labels []string
	for _, o := range m.soundOptions(ed) {
		labels = append(labels, o.label)
	}
	got := strings.Join(labels, "|")
	if !strings.Contains(got, "|Your music: Rain|FM 89.3 MHz · News") || strings.Contains(got, "Wake up!") {
		t.Fatalf("sounds: %s", got)
	}
	if m.soundLabel("upload:aa") != "Rain" || m.soundLabel("upload:zz") != "Your sound" {
		t.Fatal("an upload by its name")
	}
}

// Login sessions: a waiting browser is approved after a y (the code shown),
// the password login set (8+ characters, typed as dots) or removed, and
// this TUI logs out; the Home Assistant page's token and test.
func TestSystemLoginsAndHA(t *testing.T) {
	m := sysFixture()
	m.Sys.Page, m.Sys.In = sysSessions, true
	m.Sys.Pending = &PendingLogin{Code: "4711", Browser: "Firefox on Linux", IP: "192.0.2.7"}
	if b := m.sysButtons(); b[0].label != "Approve the login from Firefox on Linux (192.0.2.7)" {
		t.Fatalf("buttons: %+v", b)
	}
	m.Key(Event{Kind: KeyRune, R: 'A'})
	if m.Dlg == nil || !strings.Contains(m.Dlg.Text, "4711") {
		t.Fatal("approving shows the code first")
	}
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.Act != actSysOp || m.ActName != "auth:approve:4711" {
		t.Fatalf("approve: %q", m.ActName)
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: 'P'})
	for _, r := range "short" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	if got := rawText(m, 100, 30); strings.Contains(got, "short") {
		t.Fatal("a password shows as dots")
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actNone || m.Note == "" {
		t.Fatal("under 8 characters: refused here")
	}
	m.Key(Event{Kind: KeyRune, R: 'P'})
	for _, r := range "longenough" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.ActName != "auth:password" || m.Sys.NewKey != "longenough" {
		t.Fatalf("set: %q", m.ActName)
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: 'X'})
	if m.Act != actNone {
		t.Fatal("no password set: X does nothing")
	}
	m.Key(Event{Kind: KeyRune, R: 'L'})
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.ActName != "auth:logout" {
		t.Fatal("log out")
	}
	// Home Assistant
	m.Act = actNone
	m.Sys.Page = sysHA
	m.Sys.HA = &HAInfo{TokenSet: true, Configured: true}
	m.Key(Event{Kind: KeyRune, R: 'C'})
	if m.ActName != "ha:test" {
		t.Fatal("test")
	}
	m.Sys.HATest = &HATest{Error: "certificate not trusted", Fingerprint: "AB:CD", Subject: "homeassistant.local"}
	m.Key(Event{Kind: KeyRune, R: 'U'})
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if v := m.cfgGet("ha_api.tls_fingerprint"); v != "AB:CD" {
		t.Fatalf("trusted: %v", v)
	}
	m.Sys.ESPKey = "c2VjcmV0"
	m.Sys.In = false
	m.Key(Event{Kind: KeyUp})
	if m.Sys.ESPKey != "" {
		t.Fatal("the key is dropped when the page goes")
	}
}

// Wake word models: one or two on, switched from a row's list, saved as the
// settings' wake_words; a model that is on can't be removed.
func TestSystemWakeModels(t *testing.T) {
	m := sysFixture()
	c := fixtureConfig()
	c["wake_words"] = []any{"okay_nabu"}
	m.setConfig(c)
	m.Sys.Page, m.Sys.In, m.Sys.Loaded = sysModels, true, true
	m.Sys.Models = []WakeModel{{ID: "okay_nabu", Phrase: "Okay Nabu"}, {ID: "hey_luna", Phrase: "Hey Luna", Source: "https://example/x"}, {ID: "hey_jarvis", Phrase: "Hey Jarvis"}}
	m.Sys.Mic = &MicLevel{RMSDB: -40, PeakDB: -28, Fresh: true}
	if got := rawText(m, 100, 30); !strings.Contains(got, "-40 dBFS average, -28 peak") || !strings.Contains(got, "Hey Luna") {
		t.Fatalf("the page:\n%s", got)
	}
	m.Key(Event{Kind: KeyEnter}) // Okay Nabu, the only one on
	pick(t, m, "Switch off")
	if m.Note == "" || len(m.wakeActive()) != 1 {
		t.Fatal("the last one stays on")
	}
	m.Sys.Sel = 1
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || len(m.Drop.Opts) != 2 {
		t.Fatalf("an added model that is off can be removed: %+v", m.Drop)
	}
	pick(t, m, "Switch on")
	if got := m.wakeActive(); len(got) != 2 || got[1] != "hey_luna" {
		t.Fatalf("on: %v", got)
	}
	m.Sys.Sel = 2
	m.Note = ""
	m.Key(Event{Kind: KeyEnter})
	pick(t, m, "Switch on")
	if m.Note == "" || len(m.wakeActive()) != 2 {
		t.Fatal("a third is refused")
	}
	m.Sys.Sel = 1
	m.Key(Event{Kind: KeyEnter})
	if len(m.Drop.Opts) != 1 {
		t.Fatal("a model that is on can't be removed")
	}
}

// The weather entity: Home Assistant's list as a dropdown, or typed.
func TestSettingsWeatherList(t *testing.T) {
	m := fixture()
	m.View = ViewSettings
	for i, c := range settingsCards {
		for _, f := range c.fields {
			if f.path == "weather_entity" {
				m.chooseCard(i)
			}
		}
	}
	m.Set.Pane = 1
	for i, r := range m.settingsRows() {
		if r.f.path == "weather_entity" {
			m.Set.Sel = i
		}
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Drop != nil || !m.Set.Typing {
		t.Fatal("no list: typed")
	}
	m.Key(Event{Kind: KeyEsc})
	m.WxEntities = []HAEntity{{ID: "weather.home", Name: "Home"}, {ID: "weather.cabin"}}
	m.Key(Event{Kind: KeyEnter})
	if m.Drop == nil || m.Drop.Opts[0] != "Home (weather.home)" || m.Drop.Opts[2] != "Type one…" {
		t.Fatalf("the list: %+v", m.Drop)
	}
	pick(t, m, "weather.cabin")
	if v := m.cfgGet("weather_entity"); v != "weather.cabin" {
		t.Fatalf("picked: %v", v)
	}
}

// Host mode with a stick in: the switch back is shown greyed with why, and
// does nothing.
func TestSystemUSBAttachedButton(t *testing.T) {
	m := sysFixture()
	m.Sys.Page, m.Sys.In = sysUSB, true
	m.Sys.USB = &USB{Mode: "host", Attached: []string{"RTL2838UHIDIR"}}
	if got := rawText(m, 100, 30); !strings.Contains(got, "[ Switch the socket back to adb (unplug RTL2838UHIDIR first) ]") {
		t.Fatalf("the greyed button:\n%s", got)
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actNone || m.Dlg != nil || !strings.Contains(m.Note, "Not possible now") {
		t.Fatalf("Enter: %d %q", m.Act, m.Note)
	}
	m.Key(Event{Kind: KeyRune, R: 'm'})
	if m.Dlg != nil {
		t.Fatal("m asks nothing while the stick is in")
	}
}

// A long question wraps inside the dialog on an 80-column terminal.
func TestDialogWraps(t *testing.T) {
	m := sysFixture()
	m.Sys.Page, m.Sys.In = sysUSB, true
	m.Sys.USB = &USB{Mode: "adb"}
	m.Key(Event{Kind: KeyRune, R: 'm'})
	if m.Dlg == nil {
		t.Fatal("no dialog")
	}
	got := rawText(m, 80, 24)
	if !strings.Contains(got, "Confirm") || !strings.Contains(got, "[ OK ]") || !strings.Contains(got, "adb over Wi-Fi is not") {
		t.Fatalf("the dialog:\n%s", got)
	}
	for _, l := range strings.Split(got, "\n") {
		if strings.Contains(l, "Switch the USB socket") && !strings.Contains(l, "│") {
			t.Fatalf("outside the box: %q", l)
		}
	}
}

// Braille graphs: dots instead of blocks, twice the history a column.
func TestBrailleGraph(t *testing.T) {
	m := fixture()
	for i := range 120 {
		m.Hist.add(40+float64(i%20), float64(i%10)/10)
	}
	m.Braille = true
	got := rawText(m, 120, 40)
	if !strings.ContainsAny(got, "⣀⣤⣶⣿⡀⢀⠀⢠⣠⣴⣾") {
		t.Fatalf("no braille:\n%s", got)
	}
	m.Braille = false
	if strings.ContainsAny(rawText(m, 120, 40), "⣀⣤⣶⣿") {
		t.Fatal("blocks mode has braille")
	}
}

// The live face: Home's clock card from the clock's display (segments,
// weekday, marks, small number, LEDs in their colours); f switches back.
func TestLiveFace(t *testing.T) {
	m := fixture()
	f := &faceimg.Face{Live: true, Brightness: 16, LEDs: [][3]int{{0, 0, 255}, {0, 0, 0}, {0, 0, 0}, {0, 0, 0}}}
	for _, n := range []string{"a0.b", "a0.c", "colon", "W3", "alarm", "sun", "b0.a", "b0.b", "b0.g", "b0.e", "b0.d", "celsius"} {
		for _, s := range faceimg.Table {
			if s.Name == n {
				if s.Chip == 'a' {
					f.A[s.Grid] |= s.Mask
				} else {
					f.B[s.Grid] |= s.Mask
				}
			}
		}
	}
	m.LiveFace, m.LiveFaceAt = f, m.Now
	got := rawText(m, 110, 30)
	for _, want := range []string{"Sun Mon Tue Wed", "alarm", "AM", "2°C", "☼"} {
		if !strings.Contains(got, want) {
			t.Fatalf("no %q:\n%s", want, got)
		}
	}
	sc := NewScreen(110, 30)
	m.Draw(sc)
	blue := false
	for _, c := range sc.c {
		blue = blue || (c.Ch == '●' && c.RGB == RGBOn|0x0000ff)
	}
	if !blue {
		t.Fatal("the lit LED is not blue")
	}
	m.Key(Event{Kind: KeyRune, R: 'f'})
	if m.liveFace() != nil || strings.Contains(rawText(m, 110, 30), "Sun Mon") {
		t.Fatal("f: back to the time")
	}
	m.FaceMode = FaceText
	m.Now = m.Now.Add(5 * time.Second)
	if m.liveFace() != nil {
		t.Fatal("a stale face is not drawn")
	}
}

// Controls: Down walks the panels as drawn, the left column (Sound, Sleep,
// Face) and then the right (Night, Time), never back and forth.
func TestControlsWalkOrder(t *testing.T) {
	m := fixture()
	m.View = ViewControls
	m.Ctl.Sel = 0
	var panels []int
	for range 40 {
		p := ctlPanelOf(m.controls()[m.Ctl.Sel].name)
		if len(panels) == 0 || panels[len(panels)-1] != p {
			panels = append(panels, p)
		}
		m.Key(Event{Kind: KeyDown})
	}
	// the shown panels (no sleep sounds here: no Sleep card), each once, in ctlOrder
	last := -1
	for _, p := range panels {
		at := slices.Index(ctlOrder, p)
		if at <= last {
			t.Fatalf("panels walked: %v, want them in %v", panels, ctlOrder)
		}
		last = at
	}
	if len(panels) != 4 || panels[1] != 4 {
		t.Fatalf("panels walked: %v (Sound, Face, Night, Time)", panels)
	}
}

// The picture face: f cycles text, picture (only where the terminal shows
// pictures) and the time; the picture mode keeps the card's cells for it.
func TestFacePicture(t *testing.T) {
	m := fixture()
	f := &faceimg.Face{Live: true, Brightness: 16}
	m.LiveFace, m.LiveFaceAt = f, m.Now
	m.Key(Event{Kind: KeyRune, R: 'f'})
	if m.FaceMode != FaceTime {
		t.Fatal("no pictures in this terminal: text, then the time")
	}
	m.Key(Event{Kind: KeyRune, R: 'f'})
	m.Pictures, m.CellW, m.CellH = true, 11, 28
	m.Key(Event{Kind: KeyRune, R: 'f'})
	if m.FaceMode != FacePicture {
		t.Fatalf("mode %d", m.FaceMode)
	}
	got := rawText(m, 110, 30)
	p := m.Picture
	if p == nil || p.Cols < 10 || p.Rows < 3 || p.PxW <= 0 || strings.Contains(got, "Sun Mon") {
		t.Fatalf("the spot %+v:\n%s", p, got)
	}
	if p.PxW*690/1120 > p.Rows*28 || p.PxW > p.Cols*11 {
		t.Fatalf("the picture doesn't fit its cells: %+v", p)
	}
	m.Dlg = &Dialog{Text: "x", OnOK: func(*Model) {}}
	rawText(m, 110, 30)
	if m.Picture != nil {
		t.Fatal("a dialog hides the picture")
	}
}

// The clock's time is the same instant whatever this PC's zone is: Go parses
// a zone name the PC's zone doesn't know ("EET" in New York) as UTC, which
// put the next-alarm countdown off by the clock's offset (GitHub #8's note).
func TestClockAnyPCZone(t *testing.T) {
	defer func(l *time.Location) { time.Local = l }(time.Local)
	time.Local = time.FixedZone("EST", -5*3600)
	m := fixture()
	want := time.Date(2026, 11, 30, 11, 6, 30, 0, time.FixedZone("EET", 2*3600))
	if got := m.Clock(); !got.Equal(want) || got.Format("15:04 -07:00") != "11:06 +02:00" {
		t.Errorf("Clock() = %v, want %v", got, want)
	}
	if txt := rawText(m, 80, 24); !strings.Contains(txt, "in 19 h 54 min") {
		t.Errorf("next alarm countdown wrong in another PC zone:\n%s", txt)
	}
}
