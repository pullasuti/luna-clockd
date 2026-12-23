package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
	"lenovo-satellite/internal/output"
)

// The "Light ring" card's settings, part 2: a colour for every state the
// ring has, and which states light it. The defaults are the colours the ring
// showed before there were settings, so nothing changes until the user picks.

func TestRingSettingsDefaults(t *testing.T) {
	l := config.DefaultLEDs()
	err, lost, setup, volume := config.DefaultRingColours()
	if l.Error != "#ff0000" || err != l.Error || l.Lost != "#ffffff" || lost != l.Lost || l.Setup != "#0000ff" || setup != l.Setup {
		t.Errorf("the ring's own colours default to error %q (def %q), lost %q (%q), setup %q (%q); want red, white, blue", l.Error, err, l.Lost, lost, l.Setup, setup)
	}
	if l.Volume != "#ffffff" || volume != l.Volume {
		t.Errorf("the volume cue defaults to %q (def %q), want white", l.Volume, volume)
	}
	if l.HiddenStates == nil || len(l.HiddenStates) != 0 || len(config.Defaults().LEDs.HiddenStates) != 0 {
		t.Errorf("every state lights the ring by default: %v", l.HiddenStates)
	}
	// the five the clock's LEDs share are as they were; the setup colour is
	// the classic blue the ring showed (hw.ClassicColours' first)
	if l.Listening != "#ffffff" || l.Thinking != "#ffffff" || l.Responding != "#333333" || l.Muted != "" || l.Ringing != "#ffffff" {
		t.Errorf("the shared colours changed: %+v", l)
	}
	if ledColours(l.Setup)[0] != hw.ClassicColours[0] || hw.ClassicColours[0] != (hw.RGB{B: 255}) {
		t.Errorf("setup default %v, want the classic blue %v", ledColours(l.Setup)[0], hw.ClassicColours[0])
	}
	// the names a state can be switched off by are the status's
	for _, s := range []int{ledListening, ledThinking, ledSpeaking, ledMuted, ledRinging, ledError, ledLost, ledSetup, ledVolume} {
		if !config.ValidRingState(ledStateName(s)) {
			t.Errorf("%s cannot be switched off", ledStateName(s))
		}
	}
	for _, s := range []string{"idle", "notify", "stock", "sweep", "", "Listening", "disco"} {
		if config.ValidRingState(s) {
			t.Errorf("%q is a ring state", s)
		}
	}
	if len(config.RingStates) != 9 || config.ValidHiddenStates(nil) != nil || config.ValidHiddenStates([]string{"thinking", "muted"}) != nil {
		t.Errorf("hidden states: %v", config.RingStates)
	}
	if err := config.ValidHiddenStates([]string{"thinking", "disco"}); err == nil || !strings.Contains(err.Error(), `unknown ring state "disco"`) {
		t.Errorf("an unknown hidden state: %v, want refused", err)
	}
	var zero config.LEDs
	if zero.Hides("thinking") || !(config.LEDs{HiddenStates: []string{"thinking"}}).Hides("thinking") {
		t.Error("Hides")
	}
}

// The file: a config from before the settings gets the defaults (and is
// rewritten with them at the next save), the settings round-trip, and junk
// in them loads as the default (a hidden state of another clockd is dropped).
func TestRingSettingsLoad(t *testing.T) {
	for _, c := range []struct {
		file   string
		err    string
		lost   string
		setup  string
		volume string
		hidden []string
	}{
		{`{"leds":{"brightness":40}}`, "#ff0000", "#ffffff", "#0000ff", "#ffffff", nil},
		{`{"leds":{"error":"#00ff00","lost":"#ff0000","setup":"#ff8000","volume":"#00ffff","hidden_states":["thinking","muted","volume"]}}`, "#00ff00", "#ff0000", "#ff8000", "#00ffff", []string{"thinking", "muted", "volume"}},
		{`{"leds":{"error":"","lost":"red","setup":"classic","volume":"red","hidden_states":["thinking","disco","thinking"]}}`, "#ff0000", "#ffffff", "#0000ff", "#ffffff", []string{"thinking"}},
		{`{"leds":{"hidden_states":["disco","sweep"]}}`, "#ff0000", "#ffffff", "#0000ff", "#ffffff", nil},
	} {
		p := filepath.Join(t.TempDir(), "config.json")
		os.WriteFile(p, []byte(c.file), 0o600)
		s, err := config.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		l := s.Get().LEDs
		if l.Error != c.err || l.Lost != c.lost || l.Setup != c.setup || l.Volume != c.volume || strings.Join(l.HiddenStates, ",") != strings.Join(c.hidden, ",") {
			t.Errorf("%s: error %q lost %q setup %q volume %q hidden %v; want %q %q %q %q %v", c.file, l.Error, l.Lost, l.Setup, l.Volume, l.HiddenStates, c.err, c.lost, c.setup, c.volume, c.hidden)
			continue
		}
		// a save spells the settings out, and a reload keeps them
		if err := s.Update(func(x *config.Config) { x.LEDs.HiddenStates = append(x.LEDs.HiddenStates, "setup") }); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(p)
		for _, want := range []string{`"error": "` + c.err + `"`, `"lost": "` + c.lost + `"`, `"setup": "` + c.setup + `"`, `"volume": "` + c.volume + `"`, `"hidden_states"`, `"setup"`} {
			if !strings.Contains(string(data), want) {
				t.Errorf("%s: the file does not tell %s: %s", c.file, want, data)
			}
		}
		again, err := config.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := again.Get().LEDs; got.Error != c.err || !got.Hides("setup") || len(got.HiddenStates) != len(c.hidden)+1 {
			t.Errorf("%s: reloaded %+v", c.file, got)
		}
	}
	// a file with no hidden state tells an empty list, and the defaults
	p := filepath.Join(t.TempDir(), "config.json")
	fresh, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if l := fresh.Get().LEDs; l.HiddenStates == nil || len(l.HiddenStates) != 0 {
		t.Errorf("a fresh file's hidden states: %v", l.HiddenStates)
	}
	if data, _ := os.ReadFile(p); !strings.Contains(string(data), `"hidden_states": []`) || !strings.Contains(string(data), `"error": "#ff0000"`) || !strings.Contains(string(data), `"volume": "#ffffff"`) {
		t.Errorf("a fresh file: %s", data)
	}
}

// The config API: the colours save and persist, "" is the default (a page or
// a backup that does not know the setting), a bad colour and an unknown
// hidden state are refused and change nothing.
func TestRingSettingsAPI(t *testing.T) {
	r := newProfileRig(t)
	path := r.d.cfg.Path
	c := r.d.cfg.Get()
	c.LEDs.Error, c.LEDs.Lost, c.LEDs.Setup, c.LEDs.Volume = "", "", "", ""
	if err := r.b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	if l := r.d.cfg.Get().LEDs; l.Error != "#ff0000" || l.Lost != "#ffffff" || l.Setup != "#0000ff" || l.Volume != "#ffffff" {
		t.Errorf("unset ring colours saved as %q %q %q %q, want the defaults", l.Error, l.Lost, l.Setup, l.Volume)
	}
	c = r.d.cfg.Get()
	c.LEDs.Error, c.LEDs.Lost, c.LEDs.Setup, c.LEDs.Volume, c.LEDs.HiddenStates = "#00ff00", "#ff0000", "#ff8000", "#ff40a0", []string{"thinking", "muted", "volume"}
	if err := r.b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	if l := r.d.cfg.Get().LEDs; l.Error != "#00ff00" || l.Lost != "#ff0000" || l.Setup != "#ff8000" || l.Volume != "#ff40a0" || !l.Hides("thinking") || !l.Hides("muted") || !l.Hides("volume") || l.Hides("speaking") {
		t.Errorf("saved %+v", l)
	}
	data, _ := os.ReadFile(path)
	// as the file nests it: config > leds > the list
	nested, _ := json.MarshalIndent(struct{ LEDs config.LEDs }{config.LEDs{HiddenStates: []string{"thinking", "muted", "volume"}}}, "", "  ")
	list := string(nested[strings.Index(string(nested), `"hidden_states"`):])
	list = list[:strings.Index(list, "]")+1]
	for _, want := range []string{`"error": "#00ff00"`, `"volume": "#ff40a0"`, list} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the file does not tell %s: %s", want, data)
		}
	}
	again, err := config.Load(path)
	if err != nil || len(again.Get().LEDs.HiddenStates) != 3 || again.Get().LEDs.Volume != "#ff40a0" {
		t.Errorf("reloaded: %v %v", again.Get().LEDs, err)
	}
	// refused: nothing changes, on either side
	for _, bad := range []struct {
		name, want string
		set        func(c *config.Config)
	}{
		{"error colour", "bad ring error colour", func(c *config.Config) { c.LEDs.Error = "red" }},
		{"lost colour", "bad ring lost colour", func(c *config.Config) { c.LEDs.Lost = "classic" }},
		{"setup colour", "bad ring setup colour", func(c *config.Config) { c.LEDs.Setup = "#12345" }},
		{"volume colour", "bad ring volume colour", func(c *config.Config) { c.LEDs.Volume = "white" }},
		{"hidden state", "unknown ring state", func(c *config.Config) { c.LEDs.HiddenStates = []string{"speaking", "disco"} }},
		{"hidden name", "unknown ring state", func(c *config.Config) { c.LEDs.HiddenStates = []string{"Speaking"} }},
	} {
		c := r.d.cfg.Get()
		bad.set(&c)
		err := r.b.ApplyConfig(c)
		if err == nil {
			t.Errorf("%s: %+v saved, want refused", bad.name, c.LEDs)
			continue
		}
		if !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%s: %v, want %q in it", bad.name, err, bad.want)
		}
		if l := r.d.cfg.Get().LEDs; l.Error != "#00ff00" || l.Lost != "#ff0000" || l.Setup != "#ff8000" || l.Volume != "#ff40a0" || len(l.HiddenStates) != 3 {
			t.Errorf("%s refused but the setting is now %+v", bad.name, l)
		}
	}
	// the empty list is every state on
	c = r.d.cfg.Get()
	c.LEDs.HiddenStates = []string{}
	if err := r.b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	if len(r.d.cfg.Get().LEDs.HiddenStates) != 0 {
		t.Errorf("the empty list saved as %v", r.d.cfg.Get().LEDs.HiddenStates)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), `"hidden_states": []`) {
		t.Errorf("the file does not tell the empty list: %s", data)
	}
}

// A custom colour per state reaches the ring, at the state's share, scaled by
// Brightness and the night schedule as before; a config built without the
// settings (not through config.Load) still shows the defaults.
func TestRingColours(t *testing.T) {
	d, _ := ringDaemon(t, &bytes.Buffer{})
	d.cfg.Update(func(c *config.Config) {
		c.LEDs.Animate = false
		c.LEDs.Listening, c.LEDs.Thinking, c.LEDs.Responding, c.LEDs.Muted, c.LEDs.Ringing = "#0000ff", "#ff8000", "#ff0000", "#00ff00", "#ff00ff"
		c.LEDs.Error, c.LEDs.Lost, c.LEDs.Setup = "#00ff00", "#ff0000", "#ffffff"
	})
	d.mu.Lock()
	d.hw.errorUntil = at(0).Add(time.Second)
	d.mu.Unlock()
	one := func(v float64) [3]float64 { return [3]float64{v, v, v} }
	for _, c := range []struct {
		state string
		ms    int
		want  [3]float64
	}{
		{"listening", 0, [3]float64{0, 0, 255 * ringTurn}},
		{"thinking", 0, [3]float64{255 * ringThink, 128 * ringThink, 0}},
		{"speaking", 0, [3]float64{255, 0, 0}},
		{"muted", 0, [3]float64{0, 255, 0}},
		{"ringing", 0, [3]float64{255 * ringAlarm, 0, 255 * ringAlarm}},
		{"error", 175, [3]float64{0, 255 * ringError, 0}},
		{"error", 450, [3]float64{}},
		{"setup", 1000, one(255 * ringSetup)},
		{"lost", 600, [3]float64{255 * ringLost, 0, 0}},
	} {
		if got := seg(d.ringTarget(ringNamed(c.state), at(c.ms)), 3); !near(got, c.want) {
			t.Errorf("%s at %d ms: %v, want %v", c.state, c.ms, got, c.want)
		}
	}
	// Brightness and the night schedule scale them (the alarm not)
	d.cfg.Update(func(c *config.Config) { c.LEDs.Brightness = 50 })
	d.night.mu.Lock()
	d.night.active = true
	d.mu.Lock()
	d.hw.errorUntil = at(0).Add(time.Second)
	d.mu.Unlock()
	d.night.mu.Unlock()
	f := 0.5 * ringNight
	for _, c := range []struct {
		state string
		ms    int
		want  [3]float64
	}{
		{"error", 175, [3]float64{0, 255 * ringError * f, 0}},
		{"setup", 1000, one(255 * ringSetup * f)},
		{"lost", 600, [3]float64{255 * ringLost * f, 0, 0}},
		{"ringing", 0, [3]float64{255 * ringAlarm, 0, 255 * ringAlarm}},
	} {
		if got := seg(d.ringTarget(ringNamed(c.state), at(c.ms)), 3); !near(got, c.want) {
			t.Errorf("%s at night, 50 %%: %v, want %v", c.state, got, c.want)
		}
	}
	d.night.mu.Lock()
	d.night.active = false
	d.night.mu.Unlock()
	// a LEDs setting with nothing for the ring's own states (as the tests
	// build one): the defaults, the colours the ring had before
	d.cfg.Update(func(c *config.Config) { c.LEDs = config.LEDs{Brightness: 100} })
	for _, c := range []struct {
		state string
		ms    int
		want  [3]float64
	}{
		{"error", 175, [3]float64{255 * ringError, 0, 0}},
		{"setup", 1000, [3]float64{0, 0, 255 * ringSetup}},
		{"lost", 600, one(255 * ringLost)},
	} {
		if got := seg(d.ringTarget(ringNamed(c.state), at(c.ms)), 3); !near(got, c.want) {
			t.Errorf("%s without the setting: %v, want the default %v", c.state, got, c.want)
		}
	}
}

// Which states light the ring (leds.hidden_states): a state that is off is
// left out, so the ring shows what it would if that state were not on (idle
// and dark when nothing else is); the clock's LEDs are not touched; a
// preview shows an off state too.
func TestRingHiddenStates(t *testing.T) {
	d, _ := ringDaemon(t, &bytes.Buffer{})
	d.sat = &esphome.VoiceSatellite{}
	hide := func(names ...string) { d.cfg.Update(func(c *config.Config) { c.LEDs.HiddenStates = names }) }
	// the situation: the assistant's state, the mic, Home Assistant seen or
	// not, the hotspot, a ringing alarm
	situation := func(st state, speaking, mic, haSeen, hotspot, ringing bool) {
		d.mu.Lock()
		d.st, d.speaking, d.muted = st, speaking, mic
		d.haSeen = time.Now()
		if !haSeen {
			d.haSeen = time.Now().Add(-40 * time.Second)
		}
		d.alarm = nil
		if ringing {
			d.alarm = &output.Voice{} // ledStateChain only asks whether there is one
		}
		d.mu.Unlock()
		d.setup = nil
		if hotspot {
			d.setup = &setupMode{active: true}
		}
	}
	now := at(5000)
	want := func(name string) {
		t.Helper()
		if s, _ := d.ringStateAt(now); s != ringNamed(name) {
			t.Errorf("hidden %v, state %d, speaking %v, muted %v: the ring shows %s, want %s", d.cfg.Get().LEDs.HiddenStates, d.st, d.speaking, d.muted, ledStateName(s), name)
		}
	}
	// nothing hidden: the order of ring.go's header (a turn over all, the
	// hotspot over the lost cue)
	hide()
	situation(stResponding, true, true, true, true, true)
	want("ringing")
	situation(stIdle, false, true, false, true, false)
	want("setup")
	situation(stIdle, false, true, false, false, false)
	want("lost")
	// thinking off: a turn's thinking is nothing on the ring (idle, dark),
	// while the clock's LEDs still show it; speaking still lights
	hide("thinking")
	situation(stResponding, false, false, true, false, false)
	want("idle")
	if s := d.ledState(); s != ledThinking {
		t.Errorf("the clock's LEDs with thinking off on the ring: %s, want thinking", ledStateName(s))
	}
	if f := d.ringTarget(d.ledState(), now); f == ([36]float64{}) {
		t.Error("the clock's thinking frame is dark")
	}
	s, _ := d.ringStateAt(now)
	if f := d.ringTarget(s, now); f != ([36]float64{}) {
		t.Errorf("a switched-off thinking is not dark: %v", seg(f, 0))
	}
	if d.ringMoves(s) || ringEvery(s) != ringSlow {
		t.Error("idle moves")
	}
	situation(stResponding, true, false, true, false, false)
	want("speaking")
	// an error flash off during a turn: the ring keeps showing the turn
	hide("error")
	situation(stListening, false, false, true, false, false)
	d.mu.Lock()
	d.hw.errorUntil = now.Add(time.Second)
	d.mu.Unlock()
	want("listening")
	if s, until := d.ringStateAt(now); s != ledListening || !until.IsZero() {
		t.Errorf("an off error flash still ends by itself: %s %v", ledStateName(s), until)
	}
	d.mu.Lock()
	d.hw.errorUntil = time.Time{}
	d.mu.Unlock()
	// the alarm off: what is under it (a turn, muted, idle)
	hide("ringing")
	situation(stIdle, false, true, true, false, true)
	want("muted")
	situation(stIdle, false, false, true, false, true)
	want("idle")
	situation(stListening, false, false, true, false, true)
	want("listening")
	// muted off: idle; lost off: the muted under it shows; setup off: idle or muted
	hide("muted")
	situation(stIdle, false, true, true, false, false)
	want("idle")
	hide("lost")
	situation(stIdle, false, true, false, false, false)
	want("muted")
	situation(stIdle, false, false, false, false, false)
	want("idle")
	hide("setup")
	situation(stIdle, false, true, true, true, false)
	want("muted")
	situation(stIdle, false, false, true, true, false)
	want("idle")
	if s := d.ledState(); s != ledIdle {
		t.Errorf("the clock's LEDs with the setup hotspot on: %s", ledStateName(s))
	}
	// two off at once, then everything: the ring never lights, not even under
	// a ringing alarm (the alarm is off too); the clock's LEDs do as before
	hide("listening", "thinking")
	situation(stListening, false, false, true, false, false)
	want("idle")
	situation(stResponding, false, false, true, false, false)
	want("idle")
	situation(stResponding, true, false, true, false, false)
	want("speaking")
	hide("listening", "thinking", "speaking", "muted", "ringing", "error", "lost", "setup")
	situation(stResponding, true, false, false, true, true)
	want("idle")
	if s := d.ledState(); s != ledRinging {
		t.Errorf("the clock's LEDs with everything off on the ring: %s, want ringing", ledStateName(s))
	}
	// a preview shows a switched-off state: it was asked for
	d.previewLEDs(ledSpeaking)
	if s, until := d.ringStateAt(time.Now()); s != ledSpeaking || time.Until(until) > 3*time.Second {
		t.Errorf("a preview of an off state: %s, %v", ledStateName(s), until)
	}
	d.mu.Lock()
	d.hw.previewUntil = time.Time{}
	d.mu.Unlock()
	// nothing hidden: as before
	hide()
	situation(stListening, false, false, true, false, false)
	want("listening")
}

// The web previews the ring's own states too (led_preview 6 error, 9 setup,
// 10 lost, 12 volume): a preview of the error repeats its second, one of the
// lost cue starts with its swell; the clock's LEDs take the five they know,
// as before; anything else is refused.
func TestRingPreviewStates(t *testing.T) {
	d, _ := ringDaemon(t, &bytes.Buffer{})
	for i, ok := range map[int]bool{ledListening: true, ledThinking: true, ledSpeaking: true, ledMuted: true, ledRinging: true,
		ledError: true, ledSetup: true, ledLost: true, ledIdle: false, ledStock: false, ledNotify: false, ledSweep: false, ledVolume: true, -1: false, 13: false} {
		if got := d.previewableLEDs(i); got != ok {
			t.Errorf("the Dot previews %d = %v, want %v", i, got, ok)
		}
	}
	d.previewLEDs(ledError)
	if s, until := d.ringStateAt(time.Now()); s != ledError || time.Until(until) <= 2*time.Second {
		t.Errorf("an error preview: %s, %v", ledStateName(s), until)
	}
	d.mu.Lock()
	d.hw.previewState, d.hw.previewUntil = ledError, at(3000)
	d.mu.Unlock()
	if !d.ringPreview(ledError, at(0)) || d.ringPreview(ledError, at(3000)) || d.ringPreview(ledLost, at(1000)) || d.ringPreview(ledError, at(-1)) {
		t.Error("ringPreview: the preview's own time only")
	}
	for ms, want := range map[int][3]float64{175: {255 * ringError, 0, 0}, 450: {}, 1175: {255 * ringError, 0, 0}, 2900: {}} {
		if got := seg(d.ringTarget(ledError, at(ms)), 0); !near(got, want) {
			t.Errorf("the error preview at %d ms: %v, want %v", ms, got, want)
		}
	}
	d.mu.Lock()
	d.hw.previewState = ledLost
	d.mu.Unlock()
	for ms, want := range map[int][3]float64{600: {255 * ringLost, 255 * ringLost, 255 * ringLost}, 2600: {}} {
		if got := seg(d.ringTarget(ledLost, at(ms)), 0); !near(got, want) {
			t.Errorf("the lost preview at %d ms: %v, want %v", ms, got, want)
		}
	}
	d.mu.Lock()
	d.hw.previewState, d.hw.previewUntil = ledSetup, at(3000)
	d.mu.Unlock()
	if got := seg(d.ringTarget(ledSetup, at(1000)), 0); !near(got, [3]float64{0, 0, 255 * ringSetup}) {
		t.Errorf("the setup preview: %v", got)
	}
	// the clock's LEDs: the five they know, clamped as before; the ring's own are refused
	c := statusDaemon(t, board.Luna)
	for i, ok := range map[int]bool{ledListening: true, ledRinging: true, ledError: false, ledSetup: false, ledLost: false} {
		if got := c.previewableLEDs(i); got != ok {
			t.Errorf("the clock previews %d = %v, want %v", i, got, ok)
		}
	}
	c.previewLEDs(ledLost)
	c.mu.Lock()
	got := c.hw.previewState
	c.mu.Unlock()
	if got != ledRinging {
		t.Errorf("the clock's preview of a ring state is %s, want ringing (clamped, as before)", ledStateName(got))
	}
	// through the web API
	r := newProfileRig(t)
	if err := r.b.Action("led_preview", 6); err == nil || !strings.Contains(err.Error(), "no such state") {
		t.Errorf("the clock: led_preview 6: %v, want refused", err)
	}
	for _, v := range []float64{-1, 1.5, 5, 7, 8, 9, 10, 11, 12} {
		if err := r.b.Action("led_preview", v); err == nil {
			t.Errorf("the clock: led_preview %v: saved, want refused", v)
		}
	}
	if err := r.b.Action("led_preview", 2); err != nil {
		t.Errorf("led_preview 2: %v", err)
	}
	r.d.board = board.Biscuit
	for _, v := range []float64{0, 4, 6, 9, 10, 12} {
		if err := r.b.Action("led_preview", v); err != nil {
			t.Errorf("the Dot: led_preview %v: %v", v, err)
		}
	}
	r.d.mu.Lock()
	got = r.d.hw.previewState
	r.d.mu.Unlock()
	if got != ledVolume {
		t.Errorf("the Dot's last preview is %s, want volume", ledStateName(got))
	}
	for _, v := range []float64{5, 7, 8, 11, 13} {
		if err := r.b.Action("led_preview", v); err == nil {
			t.Errorf("the Dot: led_preview %v: saved, want refused", v)
		}
	}
}
