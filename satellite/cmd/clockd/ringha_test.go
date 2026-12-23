package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
)

// dotRig is the profile rig as the Echo Dot 2, with the ring (a fake) or
// without one (a Dot whose ring did not open).
func dotRig(t *testing.T, ring bool) *profileRig {
	t.Helper()
	r := newProfileRig(t)
	r.d.board = board.Biscuit
	if ring {
		r.d.ledRing = &ringDisplay{dev: &fakeRing{}, log: r.d.log, kick: make(chan struct{}, 1), state: -1}
	}
	return r
}

// speakStyleEntity finds the "LED speaking style" dropdown in an entity list
// (nil: not there).
func speakStyleEntity(ents []esphome.Entity) *esphome.Select {
	for _, e := range ents {
		if sel, ok := e.(*esphome.Select); ok && sel.ObjectID == "led_speaking_style" {
			return sel
		}
	}
	return nil
}

// The "LED speaking style" dropdown in Home Assistant: only on a device with
// a ring; Steps, Dots, Voicebox and Column by name and the saved style as its state; a
// choice saves the style at once (the setting, the file, the status) and
// shows in the dropdown; anything else is refused, changes nothing and puts
// the dropdown back on what is saved; a save from the web page (the Light
// ring card) shows in the dropdown, as the LED brightness does. The Lenovo
// clock and a Dot without a ring have no such entity.
func TestHALedSpeakingStyle(t *testing.T) {
	// the names and the config values
	for value, name := range map[string]string{"": "Steps", config.SpeakStyleSteps: "Steps", config.SpeakStyleDots: "Dots", config.SpeakStyleVoicebox: "Voicebox", config.SpeakStyleColumn: "Column", "disco": "Steps"} {
		if got := speakStyleName(value); got != name {
			t.Errorf("style %q is named %q, want %q", value, got, name)
		}
	}
	for name, value := range map[string]string{"Steps": config.SpeakStyleSteps, "Dots": config.SpeakStyleDots, "Voicebox": config.SpeakStyleVoicebox, "Column": config.SpeakStyleColumn} {
		got, ok := speakStyleValue(name)
		if !ok || got != value {
			t.Errorf("option %q is the style %q (ok %v), want %q", name, got, ok, value)
		}
	}
	if _, ok := speakStyleValue("disco"); ok {
		t.Error("\"disco\" is not an option")
	}
	if got := strings.Join(speakStyleOptions(), "|"); got != "Steps|Dots|Voicebox|Column" {
		t.Errorf("options %q", got)
	}

	// which devices have it: not the clock, not a Dot without a ring
	clock := newProfileRig(t)
	for name, r := range map[string]*profileRig{"the clock": clock, "a Dot without a ring": dotRig(t, false)} {
		if sel := r.d.ledSpeakStyleEntity(); sel != nil {
			t.Errorf("%s: a speaking style dropdown %v, want none", name, sel.ObjectID)
		}
		if sel := speakStyleEntity(r.d.buildPeripherals()); sel != nil {
			t.Errorf("%s: the peripherals list has the dropdown, want none", name)
		}
	}

	r := dotRig(t, true)
	d := r.d
	ents := d.buildPeripherals() // the list main.go hands Home Assistant
	sel := speakStyleEntity(ents)
	n := 0
	for _, e := range ents {
		if s, ok := e.(*esphome.Select); ok && s.ObjectID == "led_speaking_style" {
			n++
		}
	}
	if sel == nil || n != 1 {
		t.Fatalf("the Dot's peripherals list has the dropdown %d times, want once", n)
	}
	if sel.Name != "LED speaking style" || sel.Category != esphome.CategoryConfig || strings.Join(sel.Options, "|") != "Steps|Dots|Voicebox|Column" {
		t.Fatalf("dropdown: %q %v %v", sel.Name, sel.Category, sel.Options)
	}
	if sel.Get() != "Steps" {
		t.Errorf("a new Dot shows %q, want Steps (the default)", sel.Get())
	}
	// a style set another way (the file, the config API): the list is built
	// after it, and the dropdown shows it
	d.cfg.Update(func(c *config.Config) { c.LEDs.SpeakStyle = config.SpeakStyleDots })
	if sel := speakStyleEntity(d.buildPeripherals()); sel == nil || sel.Get() != "Dots" {
		t.Errorf("with mirror saved the dropdown shows %v", sel)
	}
	sel = speakStyleEntity(d.buildPeripherals()) // the one the daemon keeps
	file := d.cfg.Path
	read := func() string {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	// a choice: saved at once, in the file, in the status, in the dropdown
	for _, c := range []struct{ name, value string }{{"Dots", config.SpeakStyleDots}, {"Voicebox", config.SpeakStyleVoicebox}, {"Column", config.SpeakStyleColumn}, {"Steps", config.SpeakStyleSteps}} {
		sel.OnCommand(c.name)
		if got := d.cfg.Get().LEDs.SpeakStyle; got != c.value {
			t.Errorf("%s chosen: the setting is %q", c.name, got)
		}
		if !strings.Contains(read(), `"speak_style": "`+c.value+`"`) {
			t.Errorf("%s chosen: the file does not say it: %s", c.name, read())
		}
		if sel.Get() != c.name {
			t.Errorf("%s chosen: the dropdown shows %q", c.name, sel.Get())
		}
		if got := d.ringStatus()["speaking"]; got != c.value {
			t.Errorf("%s chosen: the status tells %v", c.name, got)
		}
	}
	// the same choice again is no rewrite of the file
	sel.OnCommand("Dots")
	before := read()
	info, _ := os.Stat(file)
	sel.OnCommand("Dots")
	if after := read(); after != before {
		t.Errorf("the same choice rewrote the file:\n%s\n%s", before, after)
	}
	if info2, _ := os.Stat(file); !info2.ModTime().Equal(info.ModTime()) {
		t.Error("the same choice touched the file")
	}
	// anything else: refused, nothing changed, the dropdown back on what is saved
	sel.OnCommand("disco")
	sel.OnCommand("")
	if got := d.cfg.Get().LEDs.SpeakStyle; got != config.SpeakStyleDots || sel.Get() != "Dots" {
		t.Errorf("a refused option: the setting %q, the dropdown %q; want dots", got, sel.Get())
	}
	if got := read(); got != before {
		t.Errorf("a refused option rewrote the file:\n%s", got)
	}
	// the web page's save (POST /api/config): the dropdown follows
	c := d.cfg.Get()
	c.LEDs.SpeakStyle = config.SpeakStyleColumn
	if err := r.b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	if sel.Get() != "Column" {
		t.Errorf("after a save from the web page the dropdown shows %q, want Column", sel.Get())
	}
	c.LEDs.SpeakStyle = config.SpeakStyleSteps
	if err := r.b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	if sel.Get() != "Steps" {
		t.Errorf("after a save from the web page the dropdown shows %q, want Steps", sel.Get())
	}
	// a refused style from the page changes nothing on either side
	c.LEDs.SpeakStyle = "disco"
	if err := r.b.ApplyConfig(c); err == nil || !strings.Contains(err.Error(), "speaking style") {
		t.Errorf("an unknown style from the page: %v, want refused", err)
	}
	if sel.Get() != "Steps" || d.cfg.Get().LEDs.SpeakStyle != config.SpeakStyleSteps {
		t.Errorf("a refused page save: the dropdown %q, the setting %q", sel.Get(), d.cfg.Get().LEDs.SpeakStyle)
	}
	// the status the page's card goes by: the ring is there, with its frame
	// and the style; the clock has no "ring" at all
	var buf bytes.Buffer
	rd, _ := ringDaemon(t, &buf)
	rd.cfg.Update(func(c *config.Config) { c.LEDs.SpeakStyle = config.SpeakStyleDots })
	s := (&webBackend{d: rd, tk: rd.tk, usb: &usbSock{}}).Status()
	ring, ok := s["ring"].(map[string]any)
	if !ok || ring["present"] != true || ring["speaking"] != config.SpeakStyleDots {
		t.Fatalf("the Dot's status: ring %v", s["ring"])
	}
	if segs, ok := ring["segments"].([][3]int); !ok || len(segs) != 12 {
		t.Errorf("the Dot's status: segments %v", ring["segments"])
	}
	ld := statusDaemon(t, board.Luna)
	if _, ok := (&webBackend{d: ld, tk: ld.tk, usb: &usbSock{}}).Status()["ring"]; ok {
		t.Errorf("the clock's status has a ring")
	}
}
