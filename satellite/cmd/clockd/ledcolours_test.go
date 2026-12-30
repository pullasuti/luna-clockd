package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
	"lenovo-satellite/internal/is31/is31test"
)

// The status LEDs never show the classic palette on the Smart Clock with
// Alexa, whose five sit behind one diffuser: once its settings know their
// board, a classic colour set that arrives any way (a saved setting, the
// page's or a backup's whole config, a file from another clock) is white by
// the time the LEDs' frame is built, and the five light white. The Essential
// keeps the classic colours, and its four light them.
func TestLEDsNoClassicOnIris(t *testing.T) {
	dev := is31test.New()
	d := statusDaemon(t, board.Iris)
	d.log = quietLog(&syncBuf{})
	if err := d.cfg.SetBoard(board.Iris); err != nil {
		t.Fatal(err)
	}
	d.hw.leds5 = hw.NewChipLEDs(startedChip(dev))
	d.mu.Lock()
	d.st = stListening
	d.mu.Unlock()

	// a whole config as a backup from another clock has it: the classic sets
	c := d.cfg.Get()
	c.LEDs.Animate, c.LEDs.Brightness = false, 100
	c.LEDs.Listening, c.LEDs.Thinking, c.LEDs.Responding, c.LEDs.Muted, c.LEDs.Ringing = "classic", "classic_dim", "classic", "classic", "classic_dim"
	if err := d.cfg.Update(func(x *config.Config) { *x = c }); err != nil {
		t.Fatal(err)
	}
	lc := d.cfg.Get().LEDs
	if lc.Listening != "#ffffff" || lc.Thinking != "#333333" || lc.Responding != "#ffffff" || lc.Muted != "#ffffff" || lc.Ringing != "#333333" {
		t.Fatalf("the saved colours: %q %q %q %q %q", lc.Listening, lc.Thinking, lc.Responding, lc.Muted, lc.Ringing)
	}
	dev.Reset()
	d.updateLEDs()
	for i := 0; i < 5; i++ {
		if r, g, b := dev.Value(ledReg(i, 0)), dev.Value(ledReg(i, 1)), dev.Value(ledReg(i, 2)); r != 255 || g != 255 || b != 255 {
			t.Errorf("LED %d: %02x%02x%02x, want white", i+1, r, g, b)
		}
	}
	white := hw.RGB{R: 255, G: 255, B: 255}
	if last := d.hw.leds.Last(); last != [4]hw.RGB{white, white, white, white} {
		t.Errorf("the page's four: %v", last)
	}
	// the dim set, dim white (0x33, as the default settings' speaking colour)
	d.cfg.Update(func(x *config.Config) { x.LEDs.Listening = "classic_dim" })
	dev.Reset()
	d.updateLEDs()
	if r, g, b := dev.Value(ledReg(2, 0)), dev.Value(ledReg(2, 1)), dev.Value(ledReg(2, 2)); r != 0x33 || g != 0x33 || b != 0x33 {
		t.Errorf("classic_dim on LED 3: %02x%02x%02x, want dim white", r, g, b)
	}

	// a settings file from another clock: loaded there as white, written back once
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"leds":{"listening":"classic","thinking":"classic_dim","ringing":"classic"}}`), 0o600)
	s, err := config.Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetBoard(board.Iris); err != nil {
		t.Fatal(err)
	}
	if l := s.Get().LEDs; l.Listening != "#ffffff" || l.Thinking != "#333333" || l.Ringing != "#ffffff" {
		t.Errorf("the file's colours on this board: %q %q %q", l.Listening, l.Thinking, l.Ringing)
	}
	if data, _ := os.ReadFile(p); !bytes.Contains(data, []byte(`"listening": "#ffffff"`)) {
		t.Errorf("the file was not brought up to date:\n%s", data)
	}

	// the Essential: the classic sets stay, and its four light them
	var got [4]hw.RGB
	old := statusLEDsHW
	statusLEDsHW = func(_ *hw.StatusLEDs, c4 [4]hw.RGB) error { got = c4; return nil }
	t.Cleanup(func() { statusLEDsHW = old })
	e := statusDaemon(t, board.Luna)
	if err := e.cfg.SetBoard(board.Luna); err != nil {
		t.Fatal(err)
	}
	e.log = quietLog(&syncBuf{})
	e.cfg.Update(func(x *config.Config) { x.LEDs.Animate, x.LEDs.Brightness, x.LEDs.Listening = false, 100, "classic" })
	e.mu.Lock()
	e.st = stListening
	e.mu.Unlock()
	e.updateLEDs()
	if want := [4]hw.RGB{hw.Classic(0), hw.Classic(1), hw.Classic(2), hw.Classic(3)}; got != want {
		t.Errorf("the Essential's four: %v, want the classic palette %v", got, want)
	}
	if l := e.cfg.Get().LEDs; l.Listening != "classic" {
		t.Errorf("the Essential's setting: %q", l.Listening)
	}
}
